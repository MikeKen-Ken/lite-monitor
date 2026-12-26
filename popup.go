package main

import (
	"fmt"
	"math"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	popupBaseWidth   = 296
	popupBaseHeight  = 436
	popupVisibleRows = 12
	popupFetchLimit  = 50
	popupGapPx       = 8

	wmActivate     = 0x0006
	wmKeyDown      = 0x0100
	wmMouseWheel   = 0x020A
	vkEscape       = 0x1B
	waInactive     = 0
	dtEndEllipsis  = 0x00008000
	swShow         = 5
	swHide         = 0
	wmPopupUpdated = 0x8000 + 20 // WM_APP + 20

	mfGrayed      = 0x00000001
	gmemMoveable  = 0x0002
	cfUnicodeText = 13

	cmdPopupOpenLoc  = 2001
	cmdPopupCopyName = 2002

	popupFooterNone    = 0
	popupFooterElevate = 1
	popupFooterResMon  = 2
)

var (
	procOpenClipboard    = modUser32.NewProc("OpenClipboard")
	procCloseClipboard   = modUser32.NewProc("CloseClipboard")
	procEmptyClipboard   = modUser32.NewProc("EmptyClipboard")
	procSetClipboardData = modUser32.NewProc("SetClipboardData")
	procGlobalAlloc      = modKernel32.NewProc("GlobalAlloc")
	procGlobalLock       = modKernel32.NewProc("GlobalLock")
	procGlobalUnlock     = modKernel32.NewProc("GlobalUnlock")
	procGlobalFree       = modKernel32.NewProc("GlobalFree")
)

var activePopup *DetailPopup

var popupTabOrder = [4]DetailKind{DetailCPU, DetailGPU, DetailMem, DetailNet}

func popupTabLabel(k DetailKind) string {
	switch k {
	case DetailCPU:
		return "CPU"
	case DetailGPU:
		return "GPU"
	case DetailMem:
		return "内存"
	case DetailNet:
		return "网络"
	default:
		return ""
	}
}

func detailKindToMainRow(k DetailKind) int {
	switch k {
	case DetailCPU:
		return 0
	case DetailGPU:
		return 1
	case DetailMem:
		return 2
	case DetailNet:
		return 3
	default:
		return -1
	}
}

func popupScaledSize(dpi uint32, scalePercent, fontScalePercent int) (int32, int32) {
	scale := effectiveScale(dpi, scalePercent)
	f := float64(NormalizeFontScalePercent(fontScalePercent)) / 100.0
	mul := 1.0
	if f > 1.0 {
		mul = 1.0 + (f-1.0)*0.32
	}
	return int32(math.Round(popupBaseWidth * scale * mul)), int32(math.Round(popupBaseHeight * scale * mul))
}

// PopupPlacement places the detail popup beside mainRect, preferring the left side
// (natural for right-edge docked widgets) and falling back to the right side if needed.
func PopupPlacement(mainRect Rect, popW, popH int32, work Rect, gap int32) (int32, int32) {
	x := mainRect.Left - popW - gap
	if x < work.Left {
		x = mainRect.Right + gap
	}
	y := mainRect.Top
	return SnapAndClamp(x, y, popW, popH, work, false, 0)
}

// HitTestRow maps a client Y coordinate inside the main floating card to row index 0..4,
// returning -1 when outside rows (such as on the divider gap or outer margin).
func HitTestRow(clientY, winH int32, dpi uint32, scalePercent int) int {
	w, _ := scaledSize(dpi, scalePercent, 100)
	for i := 0; i < 5; i++ {
		rc := MainCardRowRect(i, w, winH, dpi, scalePercent)
		if clientY >= rc.Top && clientY < rc.Bottom {
			return i
		}
	}
	return -1
}

// HitTestRowXY maps a client (X, Y) coordinate inside the main floating card to row index 0..4,
// matching MainCardRowRect pixel-for-pixel.
func HitTestRowXY(clientX, clientY, winW, winH int32, dpi uint32, scalePercent int) int {
	for i := 0; i < 5; i++ {
		rc := MainCardRowRect(i, winW, winH, dpi, scalePercent)
		if clientX >= rc.Left && clientX < rc.Right && clientY >= rc.Top && clientY < rc.Bottom {
			return i
		}
	}
	return -1
}

func pointInRect(x, y int32, rc Rect) bool {
	return x >= rc.Left && x < rc.Right && y >= rc.Top && y < rc.Bottom
}

type popupLayout struct {
	scale       float64
	padX        int32
	titleRC     Rect
	closeRC     Rect
	tabBarRC    Rect
	tabRCs      [4]Rect
	summaryRC   Rect
	sparkRC     Rect
	colHdrRC    Rect
	listRC      Rect
	rowH        float64
	footerDivY  int
	footerRC    Rect
	elevateRC   Rect
	resMonBtnRC Rect
}

func computePopupLayout(w, h int32, dpi uint32, scalePercent int) popupLayout {
	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	s := func(v float64) int32 { return int32(math.Round(v * scale)) }

	padX := s(12)
	titleTop := s(8)
	titleBot := s(30)
	closeSize := s(22)
	closeRC := Rect{Left: w - padX - closeSize, Top: titleTop, Right: w - padX, Bottom: titleTop + closeSize}
	titleRC := Rect{Left: padX + s(2), Top: titleTop, Right: closeRC.Left - s(4), Bottom: titleBot}

	tabBarRC := Rect{Left: padX, Top: s(36), Right: w - padX, Bottom: s(62)}
	tabPad := s(2)
	tabGap := s(2)
	innerTabW := (tabBarRC.Right - tabBarRC.Left) - tabPad*2 - tabGap*3
	var tabRCs [4]Rect
	curX := tabBarRC.Left + tabPad
	for i := 0; i < 4; i++ {
		tw := innerTabW / 4
		if i == 3 {
			tw = tabBarRC.Right - tabPad - curX
		}
		tabRCs[i] = Rect{
			Left:   curX,
			Top:    tabBarRC.Top + tabPad,
			Right:  curX + tw,
			Bottom: tabBarRC.Bottom - tabPad,
		}
		curX += tw + tabGap
	}

	summaryRC := Rect{Left: padX, Top: s(69), Right: w - padX, Bottom: s(129)}
	sparkRC := Rect{
		Left:   summaryRC.Left + s(128),
		Top:    summaryRC.Top + s(8),
		Right:  summaryRC.Right - s(8),
		Bottom: summaryRC.Bottom - s(8),
	}

	colHdrRC := Rect{Left: padX + s(4), Top: s(135), Right: w - padX - s(4), Bottom: s(150)}
	listTop := s(151)
	footerH := s(32)
	footerDivY := int(h - footerH - s(2))
	listBot := int32(footerDivY) - s(3)
	if listBot <= listTop {
		listBot = listTop + popupVisibleRows
	}
	listRC := Rect{Left: padX, Top: listTop, Right: w - padX, Bottom: listBot}
	rowH := float64(listBot-listTop) / float64(popupVisibleRows)

	footerRC := Rect{Left: padX, Top: int32(footerDivY) + s(3), Right: w - padX, Bottom: h - s(5)}
	btnGap := s(6)
	resMonW := s(78)
	resMonBtnRC := Rect{Left: footerRC.Right - resMonW, Top: footerRC.Top + s(1), Right: footerRC.Right, Bottom: footerRC.Bottom - s(1)}
	elevateRC := Rect{Left: footerRC.Left, Top: footerRC.Top + s(1), Right: resMonBtnRC.Left - btnGap, Bottom: footerRC.Bottom - s(1)}

	return popupLayout{
		scale:       scale,
		padX:        padX,
		titleRC:     titleRC,
		closeRC:     closeRC,
		tabBarRC:    tabBarRC,
		tabRCs:      tabRCs,
		summaryRC:   summaryRC,
		sparkRC:     sparkRC,
		colHdrRC:    colHdrRC,
		listRC:      listRC,
		rowH:        rowH,
		footerDivY:  footerDivY,
		footerRC:    footerRC,
		elevateRC:   elevateRC,
		resMonBtnRC: resMonBtnRC,
	}
}

func (l popupLayout) procRowRect(idx int) Rect {
	yt := l.listRC.Top + int32(math.Round(float64(idx)*l.rowH))
	yb := l.listRC.Top + int32(math.Round(float64(idx+1)*l.rowH))
	return Rect{Left: l.listRC.Left, Top: yt, Right: l.listRC.Right, Bottom: yb}
}

func PopupCloseHitTest(lx, ly, w, h int32, dpi uint32, scalePercent int) bool {
	lay := computePopupLayout(w, h, dpi, scalePercent)
	return pointInRect(lx, ly, lay.closeRC)
}

func PopupTabHitTest(lx, ly, w, h int32, dpi uint32, scalePercent int) DetailKind {
	lay := computePopupLayout(w, h, dpi, scalePercent)
	for i, rc := range lay.tabRCs {
		if pointInRect(lx, ly, rc) {
			return popupTabOrder[i]
		}
	}
	return DetailNone
}

func clampScrollOffset(offset, total, visible int) int {
	if visible <= 0 || total <= visible {
		return 0
	}
	maxOff := total - visible
	if offset < 0 {
		return 0
	}
	if offset > maxOff {
		return maxOff
	}
	return offset
}

func PopupProcRowHitTest(lx, ly, w, h int32, dpi uint32, scalePercent int, rowCount int) int {
	if rowCount <= 0 {
		return -1
	}
	if rowCount > popupVisibleRows {
		rowCount = popupVisibleRows
	}
	lay := computePopupLayout(w, h, dpi, scalePercent)
	for i := 0; i < rowCount; i++ {
		if pointInRect(lx, ly, lay.procRowRect(i)) {
			return i
		}
	}
	return -1
}

func PopupFooterHitTest(lx, ly, w, h int32, dpi uint32, scalePercent int, kind DetailKind, elevated bool) int {
	if kind != DetailNet {
		return popupFooterNone
	}
	lay := computePopupLayout(w, h, dpi, scalePercent)
	if pointInRect(lx, ly, lay.resMonBtnRC) {
		return popupFooterResMon
	}
	if !elevated && pointInRect(lx, ly, lay.elevateRC) {
		return popupFooterElevate
	}
	return popupFooterNone
}

// PopupRenderState holds all state required to render one frame of the detail popup.
type PopupRenderState struct {
	ThemeID          string
	FontScalePercent int
	Kind             DetailKind
	Metrics          Metrics
	History          HistorySnapshot
	Entries          []ProcEntry
	NetEntries       []NetProcEntry
	NetHasSpeed      bool
	Elevated         bool
	Primed           bool
	HoverTab         DetailKind
	HoverClose       bool
	HoverProcRow     int
	HoverFooter      int
	ScrollOffset     int
}

type DetailPopup struct {
	owner      uintptr
	hwnd       uintptr
	app        *App
	dpi        uint32
	sampler    *ProcSampler
	netTracker *NetSpeedTracker
	elevated   bool

	surface layeredSurface
	fonts   popupFontSet

	cursorArrow uintptr
	cursorHand  uintptr

	trackingMouse bool
	hoverTab      DetailKind
	hoverClose    bool
	hoverProcRow  int
	hoverFooter   int

	mu           sync.Mutex
	kind         DetailKind
	entries      []ProcEntry
	netEntries   []NetProcEntry
	netHasSpeed  bool
	primed       bool
	visible      bool
	scrollOffset int
	stopCh       chan struct{}
	wg           sync.WaitGroup
}

func NewDetailPopup(app *App, sampler *Sampler) *DetailPopup {
	arrow, _, _ := procLoadCursorW.Call(0, idcArrow)
	hand, _, _ := procLoadCursorW.Call(0, idcHand)
	dpi := getWindowDPI(app.hwnd)
	if dpi == 0 {
		dpi = app.dpi
	}
	d := &DetailPopup{
		owner:        app.hwnd,
		app:          app,
		dpi:          dpi,
		sampler:      NewProcSampler(sampler),
		netTracker:   NewNetSpeedTracker(),
		elevated:     IsProcessElevated(),
		cursorArrow:  arrow,
		cursorHand:   hand,
		hoverProcRow: -1,
	}
	activePopup = d

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("LiteMonitorDetailPopup")
	winTitle, _ := syscall.UTF16PtrFromString("LiteMonitor Details")

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(popupWndProc),
		HInstance:     hInst,
		HCursor:       arrow,
		LpszClassName: clsName,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	exStyle := uint32(wsExLayered | wsExToolWindow | wsExTopmost)
	w, h := popupScaledSize(dpi, app.cfg.ScalePercent, app.cfg.FontScalePercent)
	hwnd, _, _ := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(winTitle)),
		wsPopup,
		0, 0, uintptr(w), uintptr(h),
		0, 0, hInst, 0,
	)
	d.hwnd = hwnd
	return d
}

func (d *DetailPopup) currentDPI() uint32 {
	if d == nil {
		return 96
	}
	if d.owner != 0 {
		dpi := getWindowDPI(d.owner)
		if dpi > 0 {
			d.dpi = dpi
			return dpi
		}
	}
	if d.dpi > 0 {
		return d.dpi
	}
	if d.app != nil && d.app.dpi > 0 {
		return d.app.dpi
	}
	return 96
}

func (d *DetailPopup) IsVisible() bool {
	if d == nil {
		return false
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.visible
}

func (d *DetailPopup) ActiveKind() DetailKind {
	if d == nil {
		return DetailNone
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.kind
}

func (d *DetailPopup) clearHoverState() bool {
	changed := d.hoverTab != DetailNone || d.hoverClose || d.hoverProcRow != -1 || d.hoverFooter != popupFooterNone
	d.hoverTab = DetailNone
	d.hoverClose = false
	d.hoverProcRow = -1
	d.hoverFooter = popupFooterNone
	return changed
}

func (d *DetailPopup) syncNetTracker(wantActive bool) {
	if d == nil || d.netTracker == nil {
		return
	}
	if wantActive && d.elevated {
		d.netTracker.Start()
	} else if d.netTracker.Active() {
		d.netTracker.Stop()
	}
}

func (d *DetailPopup) OpenOrToggle(kind DetailKind) {
	if d == nil || d.hwnd == 0 {
		return
	}
	d.mu.Lock()
	if d.visible && d.kind == kind {
		d.mu.Unlock()
		d.Close()
		return
	}
	d.mu.Unlock()
	d.openKind(kind)
}

func (d *DetailPopup) SwitchTab(kind DetailKind) {
	if d == nil || d.hwnd == 0 || kind == DetailNone {
		return
	}
	d.mu.Lock()
	same := d.visible && d.kind == kind
	d.mu.Unlock()
	if same {
		return
	}
	d.openKind(kind)
}

func (d *DetailPopup) openKind(kind DetailKind) {
	d.mu.Lock()
	d.stopPollingLocked()
	d.kind = kind
	d.entries = nil
	d.netEntries = nil
	d.netHasSpeed = false
	d.primed = false
	d.visible = true
	d.scrollOffset = 0
	stopCh := make(chan struct{})
	d.stopCh = stopCh
	d.mu.Unlock()

	d.hoverProcRow = -1
	d.hoverFooter = popupFooterNone

	if kind == DetailCPU {
		d.sampler.ResetCPU()
	}
	d.syncNetTracker(kind == DetailNet)

	d.repositionAndPaint()
	_, _, _ = procShowWindow.Call(d.hwnd, swShow)
	_, _, _ = procSetForegroundWin.Call(d.hwnd)
	if d.app != nil && d.app.hwnd != 0 {
		d.app.repaint()
	}

	d.wg.Add(1)
	go d.pollLoop(kind, stopCh)
}

func (d *DetailPopup) stopPollingLocked() {
	if d.stopCh != nil {
		close(d.stopCh)
		d.stopCh = nil
	}
}

func (d *DetailPopup) Close() {
	if d == nil || d.hwnd == 0 {
		return
	}
	d.mu.Lock()
	wasVisible := d.visible
	d.visible = false
	d.kind = DetailNone
	d.stopPollingLocked()
	d.mu.Unlock()

	d.clearHoverState()
	d.trackingMouse = false
	d.syncNetTracker(false)

	if wasVisible {
		_, _, _ = procShowWindow.Call(d.hwnd, swHide)
		if d.app != nil && d.app.hwnd != 0 {
			d.app.repaint()
		}
	}
}

func (d *DetailPopup) Destroy() {
	if d == nil {
		return
	}
	d.Close()
	d.wg.Wait()
	d.syncNetTracker(false)
	d.fonts.Destroy()
	d.surface.Destroy()
	if d.hwnd != 0 {
		_, _, _ = procDestroyWindow.Call(d.hwnd)
		d.hwnd = 0
	}
}

func (d *DetailPopup) pollLoop(kind DetailKind, stopCh <-chan struct{}) {
	defer d.wg.Done()
	runtime.LockOSThread()
	runtime.UnlockOSThread()

	sampleAndPost := func() {
		if kind == DetailNet {
			netEntries, hasSpeed := SampleNetworkTop(popupFetchLimit, d.netTracker)
			d.mu.Lock()
			if !d.visible || d.kind != kind || d.stopCh != stopCh {
				d.mu.Unlock()
				return
			}
			d.netEntries = netEntries
			d.netHasSpeed = hasSpeed
			d.scrollOffset = clampScrollOffset(d.scrollOffset, len(netEntries), popupVisibleRows)
			d.primed = true
			d.mu.Unlock()
			_, _, _ = procPostMessageW.Call(d.hwnd, wmPopupUpdated, 0, 0)
			return
		}

		entries, primed := d.sampler.SampleTop(kind, popupFetchLimit)
		d.mu.Lock()
		if !d.visible || d.kind != kind || d.stopCh != stopCh {
			d.mu.Unlock()
			return
		}
		d.entries = entries
		d.scrollOffset = clampScrollOffset(d.scrollOffset, len(entries), popupVisibleRows)
		d.primed = primed
		d.mu.Unlock()
		_, _, _ = procPostMessageW.Call(d.hwnd, wmPopupUpdated, 0, 0)
	}

	sampleAndPost()
	if kind == DetailCPU {
		select {
		case <-stopCh:
			return
		case <-time.After(350 * time.Millisecond):
			sampleAndPost()
		}
	}

	ticker := time.NewTicker(1000 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-stopCh:
			return
		case <-ticker.C:
			sampleAndPost()
		}
	}
}

func monitorWorkForPoint(x, y int32, monitors []MonitorSnapshot, fallback Rect) Rect {
	for _, m := range monitors {
		if rectContainsPoint(m.Bounds, x, y) {
			return m.Work
		}
	}
	if m, ok := primaryMonitor(monitors); ok {
		return m.Work
	}
	return fallback
}

func resolvePopupWorkArea(mainRC Rect, monitors []MonitorSnapshot, fallbackWork Rect) Rect {
	if len(monitors) > 0 {
		if m, ok := findMonitorForRect(mainRC, monitors); ok {
			return m.Work
		}
		cx := mainRC.Left + (mainRC.Right-mainRC.Left)/2
		cy := mainRC.Top + (mainRC.Bottom-mainRC.Top)/2
		return monitorWorkForPoint(cx, cy, monitors, fallbackWork)
	}
	return fallbackWork
}

func resolvePopupOwnerRect(rawRC Rect, rawOK bool, iconic bool, fallbackX, fallbackY, fallbackW, fallbackH int32) Rect {
	if rawOK && IsValidWindowRect(rawRC, iconic) {
		return rawRC
	}
	if fallbackW <= 0 {
		fallbackW = baseWidth
	}
	if fallbackH <= 0 {
		fallbackH = baseHeight
	}
	return Rect{
		Left:   fallbackX,
		Top:    fallbackY,
		Right:  fallbackX + fallbackW,
		Bottom: fallbackY + fallbackH,
	}
}

func (d *DetailPopup) repositionAndPaint() {
	if d == nil || d.hwnd == 0 || d.app == nil {
		return
	}
	var rawRC Rect
	r1, _, _ := procGetWindowRect.Call(d.owner, uintptr(unsafe.Pointer(&rawRC)))
	mainRC := resolvePopupOwnerRect(
		rawRC,
		r1 != 0,
		isIconic(d.owner),
		d.app.cfg.X, d.app.cfg.Y, d.app.winW, d.app.winH,
	)
	monitors := enumMonitors()
	work := resolvePopupWorkArea(mainRC, monitors, getWindowWorkArea(d.owner))
	dpi := d.currentDPI()
	w, h := popupScaledSize(dpi, d.app.cfg.ScalePercent, d.app.cfg.FontScalePercent)
	x, y := PopupPlacement(mainRC, w, h, work, popupGapPx)
	_, _, _ = procSetWindowPos.Call(
		d.hwnd,
		hwndTopmost,
		uintptr(x), uintptr(y),
		uintptr(w), uintptr(h),
		swpNoActivate,
	)
	d.paint(w, h)
}

func (d *DetailPopup) snapshotRowCount() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	total := len(d.entries)
	if d.kind == DetailNet {
		total = len(d.netEntries)
	}
	vis := total - d.scrollOffset
	if vis < 0 {
		return 0
	}
	if vis > popupVisibleRows {
		return popupVisibleRows
	}
	return vis
}

func (d *DetailPopup) paint(w, h int32) {
	if d == nil || d.hwnd == 0 || d.app == nil {
		return
	}
	d.mu.Lock()
	kind := d.kind
	entries := append([]ProcEntry(nil), d.entries...)
	netEntries := append([]NetProcEntry(nil), d.netEntries...)
	netHasSpeed := d.netHasSpeed
	primed := d.primed
	total := len(entries)
	if kind == DetailNet {
		total = len(netEntries)
	}
	scrollOff := clampScrollOffset(d.scrollOffset, total, popupVisibleRows)
	d.scrollOffset = scrollOff
	d.mu.Unlock()

	if kind == DetailNone {
		return
	}
	var m Metrics
	var hist HistorySnapshot
	d.app.mu.Lock()
	m = d.app.metrics
	d.app.mu.Unlock()
	if d.app.sampler != nil {
		hist = d.app.sampler.History()
	}

	st := PopupRenderState{
		ThemeID:          d.app.cfg.Theme,
		FontScalePercent: d.app.cfg.FontScalePercent,
		Kind:             kind,
		Metrics:          m,
		History:          hist,
		Entries:          entries,
		NetEntries:       netEntries,
		NetHasSpeed:      netHasSpeed,
		Elevated:         d.elevated,
		Primed:           primed,
		HoverTab:         d.hoverTab,
		HoverClose:       d.hoverClose,
		HoverProcRow:     d.hoverProcRow,
		HoverFooter:      d.hoverFooter,
		ScrollOffset:     scrollOff,
	}
	dpi := d.currentDPI()
	_ = renderPopupCached(&d.surface, &d.fonts, d.hwnd, w, h, dpi, d.app.cfg.ScalePercent, st, d.app.cfg.Opacity)
}

func pointInWindow(pt point, hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	var rc Rect
	r1, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	if r1 == 0 || !IsValidWindowRect(rc, isIconic(hwnd)) {
		return false
	}
	return pt.X >= rc.Left && pt.X <= rc.Right && pt.Y >= rc.Top && pt.Y <= rc.Bottom
}

func copyTextToClipboard(hwnd uintptr, text string) bool {
	if text == "" {
		return false
	}
	u16, err := syscall.UTF16FromString(text)
	if err != nil {
		return false
	}
	r1, _, _ := procOpenClipboard.Call(hwnd)
	if r1 == 0 {
		return false
	}
	defer procCloseClipboard.Call()
	_, _, _ = procEmptyClipboard.Call()

	byteLen := uintptr(len(u16) * 2)
	hMem, _, _ := procGlobalAlloc.Call(gmemMoveable, byteLen)
	if hMem == 0 {
		return false
	}
	ptr, _, _ := procGlobalLock.Call(hMem)
	if ptr == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	_, _, _ = procRtlMoveMemory.Call(ptr, uintptr(unsafe.Pointer(&u16[0])), byteLen)
	_, _, _ = procGlobalUnlock.Call(hMem)

	res, _, _ := procSetClipboardData.Call(cfUnicodeText, hMem)
	if res == 0 {
		_, _, _ = procGlobalFree.Call(hMem)
		return false
	}
	return true
}

func openFileLocation(path string) {
	if path == "" {
		return
	}
	op, _ := syscall.UTF16PtrFromString("open")
	exe, _ := syscall.UTF16PtrFromString("explorer.exe")
	args, _ := syscall.UTF16PtrFromString(`/select,"` + path + `"`)
	_, _, _ = procShellExecuteW.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(exe)), uintptr(unsafe.Pointer(args)), 0, swShowNormal)
}

func relaunchSelfElevated() bool {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return false
	}
	verb, err1 := syscall.UTF16PtrFromString("runas")
	exePtr, err2 := syscall.UTF16PtrFromString(exe)
	argsPtr, err3 := syscall.UTF16PtrFromString("--relaunch")
	if err1 != nil || err2 != nil || err3 != nil {
		return false
	}
	r1, _, _ := procShellExecuteW.Call(
		0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(exePtr)),
		uintptr(unsafe.Pointer(argsPtr)),
		0,
		swShowNormal,
	)
	return r1 > 32
}

func (d *DetailPopup) showProcContextMenu(visibleRowIdx int) {
	d.mu.Lock()
	kind := d.kind
	rowIdx := d.scrollOffset + visibleRowIdx
	var name string
	var pid uint32
	if kind == DetailNet {
		if rowIdx >= 0 && rowIdx < len(d.netEntries) {
			name = d.netEntries[rowIdx].Name
			pid = d.netEntries[rowIdx].SamplePID
		}
	} else {
		if rowIdx >= 0 && rowIdx < len(d.entries) {
			name = d.entries[rowIdx].Name
			pid = d.entries[rowIdx].SamplePID
		}
	}
	d.mu.Unlock()

	if name == "" {
		return
	}
	imgPath := GetProcessImagePath(pid)

	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return
	}
	defer procDestroyMenu.Call(menu)

	locFlags := uint32(mfString)
	if imgPath == "" {
		locFlags |= mfGrayed
	}
	appendMenuItem(menu, locFlags, cmdPopupOpenLoc, "打开文件位置")
	appendMenuItem(menu, mfString, cmdPopupCopyName, "复制进程名")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(d.hwnd)
	cmd, _, _ := procTrackPopupMenuEx.Call(
		menu,
		tpmRightButton|tpmReturnCmd|tpmNonotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		d.hwnd,
		0,
	)
	switch uint32(cmd) {
	case cmdPopupOpenLoc:
		openFileLocation(imgPath)
	case cmdPopupCopyName:
		copyTextToClipboard(d.hwnd, name)
	}
}

func popupWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	d := activePopup
	if d == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}

	switch msg {
	case wmPopupUpdated:
		if d.IsVisible() {
			dpi := d.currentDPI()
			w, h := popupScaledSize(dpi, d.app.cfg.ScalePercent, d.app.cfg.FontScalePercent)
			d.paint(w, h)
		}
		return 0

	case wmDPIChanged:
		// Ignore Windows suggested rect; re-anchor to owner window using owner DPI.
		if d.IsVisible() {
			d.repositionAndPaint()
		} else {
			_ = d.currentDPI()
		}
		return 0

	case wmActivate:
		if uint32(wParam&0xFFFF) == waInactive {
			// If user clicked the main floating widget, let its click handler toggle/switch cleanly.
			if lParam == d.owner {
				return 0
			}
			var pt point
			_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			if pointInWindow(pt, d.owner) {
				return 0
			}
			// Keep open if cursor is still inside popup (e.g. context menu dismissed on popup).
			if pointInWindow(pt, d.hwnd) {
				return 0
			}
			d.Close()
		}
		return 0

	case wmKeyDown:
		if wParam == vkEscape {
			d.Close()
			return 0
		}

	case wmMouseWheel:
		delta := int16((wParam >> 16) & 0xFFFF)
		if delta != 0 {
			step := 3
			d.mu.Lock()
			total := len(d.entries)
			if d.kind == DetailNet {
				total = len(d.netEntries)
			}
			oldOff := d.scrollOffset
			nextOff := oldOff + step
			if delta > 0 {
				nextOff = oldOff - step
			}
			nextOff = clampScrollOffset(nextOff, total, popupVisibleRows)
			d.scrollOffset = nextOff
			d.mu.Unlock()
			if nextOff != oldOff {
				dpi := d.currentDPI()
				sp := d.app.cfg.ScalePercent
				w, h := popupScaledSize(dpi, sp, d.app.cfg.FontScalePercent)
				var pt point
				var rc Rect
				r1, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
				r2, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
				if r1 != 0 && r2 != 0 && IsValidWindowRect(rc, isIconic(hwnd)) {
					d.hoverProcRow = PopupProcRowHitTest(pt.X-rc.Left, pt.Y-rc.Top, w, h, dpi, sp, d.snapshotRowCount())
				} else {
					d.hoverProcRow = -1
				}
				d.paint(w, h)
			}
		}
		return 0

	case wmMouseMove:
		if !d.trackingMouse {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			r1, _, _ := procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			if r1 != 0 {
				d.trackingMouse = true
			}
		}
		lx := int32(int16(lParam & 0xFFFF))
		ly := int32(int16((lParam >> 16) & 0xFFFF))
		dpi := d.currentDPI()
		sp := d.app.cfg.ScalePercent
		w, h := popupScaledSize(dpi, sp, d.app.cfg.FontScalePercent)
		kind := d.ActiveKind()
		elevated := d.elevated

		hClose := PopupCloseHitTest(lx, ly, w, h, dpi, sp)
		hTab := PopupTabHitTest(lx, ly, w, h, dpi, sp)
		hProc := PopupProcRowHitTest(lx, ly, w, h, dpi, sp, d.snapshotRowCount())
		hFooter := PopupFooterHitTest(lx, ly, w, h, dpi, sp, kind, elevated)

		if hClose != d.hoverClose || hTab != d.hoverTab || hProc != d.hoverProcRow || hFooter != d.hoverFooter {
			d.hoverClose = hClose
			d.hoverTab = hTab
			d.hoverProcRow = hProc
			d.hoverFooter = hFooter
			d.paint(w, h)
		}
		if hClose || hTab != DetailNone || hFooter != popupFooterNone {
			_, _, _ = procSetCursor.Call(d.cursorHand)
		} else {
			_, _, _ = procSetCursor.Call(d.cursorArrow)
		}
		return 0

	case wmMouseLeave:
		d.trackingMouse = false
		if d.clearHoverState() && d.IsVisible() {
			dpi := d.currentDPI()
			w, h := popupScaledSize(dpi, d.app.cfg.ScalePercent, d.app.cfg.FontScalePercent)
			d.paint(w, h)
		}
		return 0

	case wmSetCursor:
		if (lParam & 0xFFFF) == 1 { // HTCLIENT
			if d.hoverClose || d.hoverTab != DetailNone || d.hoverFooter != popupFooterNone {
				_, _, _ = procSetCursor.Call(d.cursorHand)
			} else {
				_, _, _ = procSetCursor.Call(d.cursorArrow)
			}
			return 1
		}

	case wmLButtonUp:
		lx := int32(int16(lParam & 0xFFFF))
		ly := int32(int16((lParam >> 16) & 0xFFFF))
		dpi := d.currentDPI()
		sp := d.app.cfg.ScalePercent
		w, h := popupScaledSize(dpi, sp, d.app.cfg.FontScalePercent)
		kind := d.ActiveKind()
		elevated := d.elevated

		if PopupCloseHitTest(lx, ly, w, h, dpi, sp) {
			d.Close()
			return 0
		}
		if tab := PopupTabHitTest(lx, ly, w, h, dpi, sp); tab != DetailNone {
			d.SwitchTab(tab)
			return 0
		}
		switch PopupFooterHitTest(lx, ly, w, h, dpi, sp, kind, elevated) {
		case popupFooterElevate:
			if relaunchSelfElevated() {
				d.Close()
				if d.app != nil && d.app.hwnd != 0 {
					_, _, _ = procPostMessageW.Call(d.app.hwnd, wmRequestExit, 0, 0)
				}
			}
		case popupFooterResMon:
			openResourceMonitor()
		}
		return 0

	case wmRButtonUp:
		lx := int32(int16(lParam & 0xFFFF))
		ly := int32(int16((lParam >> 16) & 0xFFFF))
		dpi := d.currentDPI()
		w, h := popupScaledSize(dpi, d.app.cfg.ScalePercent, d.app.cfg.FontScalePercent)
		rowIdx := PopupProcRowHitTest(lx, ly, w, h, dpi, d.app.cfg.ScalePercent, d.snapshotRowCount())
		if rowIdx >= 0 {
			d.showProcContextMenu(rowIdx)
		}
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func formatGBPair(used, total uint64) string {
	const gb = 1024.0 * 1024.0 * 1024.0
	if total == 0 {
		return "--"
	}
	return fmt.Sprintf("%.1f / %.1f GB", float64(used)/gb, float64(total)/gb)
}

func formatCompactRate(bps uint64) string {
	const (
		kb = 1024.0
		mb = 1024.0 * kb
		gb = 1024.0 * mb
	)
	f := float64(bps)
	switch {
	case bps < 1024:
		return fmt.Sprintf("%dB", bps)
	case f < 100*kb:
		return fmt.Sprintf("%.1fK", f/kb)
	case f < mb:
		return fmt.Sprintf("%.0fK", f/kb)
	case f < 100*mb:
		return fmt.Sprintf("%.1fM", f/mb)
	case f < gb:
		return fmt.Sprintf("%.0fM", f/mb)
	default:
		return fmt.Sprintf("%.1fG", f/gb)
	}
}

func formatNetProcSpeed(up, down uint64) string {
	if up == 0 && down == 0 {
		return "空闲"
	}
	if up > 0 && down > 0 {
		return "↑" + formatCompactRate(up) + " ↓" + formatCompactRate(down)
	}
	if up > 0 {
		return "↑" + formatCompactRate(up)
	}
	return "↓" + formatCompactRate(down)
}

func formatConnSummary(tcp, udp int) string {
	switch {
	case tcp > 0 && udp > 0:
		return fmt.Sprintf("TCP %d · UDP %d", tcp, udp)
	case tcp > 0:
		return fmt.Sprintf("TCP %d", tcp)
	case udp > 0:
		return fmt.Sprintf("UDP %d", udp)
	default:
		return "0 连接"
	}
}

func intSliceToFloat64(in []int) []float64 {
	if len(in) == 0 {
		return nil
	}
	out := make([]float64, len(in))
	for i, v := range in {
		if v < 0 {
			out[i] = 0
		} else {
			out[i] = float64(v)
		}
	}
	return out
}

func uint64SliceToFloat64(in []uint64) []float64 {
	if len(in) == 0 {
		return nil
	}
	out := make([]float64, len(in))
	for i, v := range in {
		out[i] = float64(v)
	}
	return out
}

func withAlpha(argb uint32, alpha uint8) uint32 {
	return (argb & 0x00FFFFFF) | (uint32(alpha) << 24)
}

func makeUIFont(px int32, weight int32, primary, fallback string) uintptr {
	f := makeFont(px, weight, primary)
	if f == 0 {
		f = makeFont(px, weight, fallback)
	}
	return f
}

type popupFontSet struct {
	valid         bool
	key           fontCacheKey
	titleFont     uintptr
	tabFont       uintptr
	tabActiveFont uintptr
	bigFont       uintptr
	netValFont    uintptr
	rowFont       uintptr
	valFont       uintptr
	smallFont     uintptr
	hdrFont       uintptr
}

func (f *popupFontSet) ensure(dpi uint32, scalePercent, fontScalePercent int) {
	key := fontCacheKey{dpi: dpi, scalePercent: scalePercent, fontScalePercent: fontScalePercent}
	if f.valid && f.key == key {
		return
	}
	f.Destroy()
	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	fScale := effectiveFontScale(dpi, scalePercent, fontScalePercent)
	maxF := scale * 1.24
	if fScale > maxF {
		fScale = maxF
	}
	fs := func(v float64) int32 {
		px := int32(math.Round(v * fScale))
		if px < 9 {
			return 9
		}
		return px
	}
	f.titleFont = makeUIFont(fs(12.5), fwBold, "Microsoft YaHei UI", "Segoe UI")
	f.tabFont = makeUIFont(fs(11.0), fwSemiBold, "Microsoft YaHei UI", "Segoe UI")
	f.tabActiveFont = makeUIFont(fs(11.0), fwBold, "Microsoft YaHei UI", "Segoe UI")
	f.bigFont = makeUIFont(fs(21.5), fwBold, "Segoe UI", "Microsoft YaHei UI")
	f.netValFont = makeUIFont(fs(12.0), fwBold, "Segoe UI", "Microsoft YaHei UI")
	f.rowFont = makeUIFont(fs(11.0), fwSemiBold, "Microsoft YaHei UI", "Segoe UI")
	f.valFont = makeUIFont(fs(10.8), fwBold, "Segoe UI", "Microsoft YaHei UI")
	f.smallFont = makeUIFont(fs(9.8), fwSemiBold, "Microsoft YaHei UI", "Segoe UI")
	f.hdrFont = makeUIFont(fs(9.5), fwSemiBold, "Microsoft YaHei UI", "Segoe UI")
	f.key = key
	f.valid = true
}

func (f *popupFontSet) Destroy() {
	if f == nil {
		return
	}
	for _, h := range []*uintptr{
		&f.titleFont, &f.tabFont, &f.tabActiveFont,
		&f.bigFont, &f.netValFont, &f.rowFont,
		&f.valFont, &f.smallFont, &f.hdrFont,
	} {
		if *h != 0 {
			_, _, _ = procDeleteObject.Call(*h)
			*h = 0
		}
	}
	f.valid = false
}

// renderPopupPixels renders the complete 4-tab detail popup into canvasPx using maskDC/maskPx.
func renderPopupPixels(canvasPx, maskPx []byte, w, h int32, dpi uint32, scalePercent int, st PopupRenderState, maskDC uintptr) {
	renderPopupPixelsCached(canvasPx, maskPx, w, h, dpi, scalePercent, st, maskDC, nil, nil)
}

func renderPopupPixelsCached(canvasPx, maskPx []byte, w, h int32, dpi uint32, scalePercent int, st PopupRenderState, maskDC uintptr, cachedBg []byte, fonts *popupFontSet) {
	need := int(w) * int(h) * 4
	if w <= 0 || h <= 0 || len(canvasPx) < need {
		return
	}
	th := GetTheme(st.ThemeID)
	isLight := th.ID == ThemeLight
	lay := computePopupLayout(w, h, dpi, scalePercent)
	scale := lay.scale
	s := func(v float64) int32 { return int32(math.Round(v * scale)) }

	if len(cachedBg) == need {
		copy(canvasPx[:need], cachedBg)
	} else {
		drawGlassCard(canvasPx, int(w), int(h), 12.0*scale, math.Max(1.0, 1.0*scale), th)
	}

	var ownFonts popupFontSet
	if fonts == nil {
		ownFonts.ensure(dpi, scalePercent, st.FontScalePercent)
		defer ownFonts.Destroy()
		fonts = &ownFonts
	} else {
		fonts.ensure(dpi, scalePercent, st.FontScalePercent)
	}
	titleFont := fonts.titleFont
	tabFont := fonts.tabFont
	tabActiveFont := fonts.tabActiveFont
	bigFont := fonts.bigFont
	netValFont := fonts.netValFont
	rowFont := fonts.rowFont
	valFont := fonts.valFont
	smallFont := fonts.smallFont
	hdrFont := fonts.hdrFont

	// 1. Header bar
	dotSize := s(6)
	dotRC := Rect{
		Left:   lay.titleRC.Left,
		Top:    (lay.titleRC.Top+lay.titleRC.Bottom)/2 - dotSize/2,
		Right:  lay.titleRC.Left + dotSize,
		Bottom: (lay.titleRC.Top+lay.titleRC.Bottom)/2 + dotSize/2,
	}
	dotCol := th.AccentARGB
	switch st.Kind {
	case DetailCPU:
		dotCol = th.PercentColor(st.Metrics.CPU)
	case DetailGPU:
		dotCol = th.PercentColor(st.Metrics.GPU)
	case DetailMem:
		dotCol = th.PercentColor(st.Metrics.Mem)
	case DetailNet:
		dotCol = th.UploadARGB
	}
	drawRoundedPill(canvasPx, int(w), int(h), dotRC, float64(dotSize)*0.5, dotCol, 0)

	titleTextRC := Rect{Left: dotRC.Right + s(7), Top: lay.titleRC.Top, Right: lay.titleRC.Right, Bottom: lay.titleRC.Bottom}
	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, titleFont, st.Kind.Title(0),
		titleTextRC, dtLeft|dtVCenter|dtSingleLn, th.ValueDefaultARGB)

	closeFill := uint32(0)
	closeCol := th.MutedARGB
	if st.HoverClose {
		closeFill = th.HoverBgARGB
		closeCol = th.ValueDefaultARGB
	}
	drawRoundedPill(canvasPx, int(w), int(h), lay.closeRC, 6.0*scale, closeFill, 0)
	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, titleFont, "×",
		lay.closeRC, dtCenter|dtVCenter|dtSingleLn, closeCol)

	// 2. Segmented 4-tab switcher
	segFill := uint32(0x14FFFFFF)
	if isLight {
		segFill = 0x101F242D
	}
	drawRoundedPill(canvasPx, int(w), int(h), lay.tabBarRC, 7.5*scale, segFill, th.DividerARGB)
	for i, k := range popupTabOrder {
		rc := lay.tabRCs[i]
		isActive := k == st.Kind
		isHover := k == st.HoverTab && !isActive
		if isActive {
			activeBorder := withAlpha(th.AccentARGB, 0x52)
			if isLight {
				activeBorder = 0x261F242D
			}
			drawRoundedPill(canvasPx, int(w), int(h), rc, 6.0*scale, th.TabActiveBgARGB, activeBorder)
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, tabActiveFont, popupTabLabel(k),
				rc, dtCenter|dtVCenter|dtSingleLn, th.TabActiveTextARGB)
		} else {
			if isHover {
				drawRoundedPill(canvasPx, int(w), int(h), rc, 6.0*scale, th.HoverBgARGB, 0)
			}
			txtCol := th.TabTextARGB
			if isHover {
				txtCol = th.LabelARGB
			}
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, tabFont, popupTabLabel(k),
				rc, dtCenter|dtVCenter|dtSingleLn, txtCol)
		}
	}

	// 3. Live summary + 30s sparkline card
	wellFill := uint32(0x12FFFFFF)
	wellBorder := uint32(0x1CFFFFFF)
	if isLight {
		wellFill = 0x0B1F242D
		wellBorder = 0x1C1F242D
	}
	drawRoundedPill(canvasPx, int(w), int(h), lay.summaryRC, 8.0*scale, wellFill, wellBorder)

	// Subtle midline inside sparkline plot.
	midY := int((lay.sparkRC.Top + lay.sparkRC.Bottom) / 2)
	drawHLine(canvasPx, int(w), int(h), int(lay.sparkRC.Left), int(lay.sparkRC.Right), midY, withAlpha(th.DividerARGB, 0x18))

	infoLeft := lay.summaryRC.Left + s(10)
	infoRight := lay.sparkRC.Left - s(6)

	switch st.Kind {
	case DetailCPU:
		col := th.PercentColor(st.Metrics.CPU)
		bigRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(8), Right: infoRight, Bottom: lay.summaryRC.Top + s(38)}
		subRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(37), Right: infoRight, Bottom: lay.summaryRC.Bottom - s(6)}
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, bigFont, FormatPercent(st.Metrics.CPU),
			bigRC, dtLeft|dtVCenter|dtSingleLn, col)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, fmt.Sprintf("%d 逻辑核心", runtime.NumCPU()),
			subRC, dtLeft|dtVCenter|dtSingleLn, th.MutedARGB)
		drawSparkline(canvasPx, int(w), int(h), lay.sparkRC, intSliceToFloat64(st.History.CPU), 100.0, col, 0.24)

	case DetailGPU:
		col := th.PercentColor(st.Metrics.GPU)
		bigRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(4), Right: infoLeft + s(62), Bottom: lay.summaryRC.Top + s(30)}
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, bigFont, FormatPercent(st.Metrics.GPU),
			bigRC, dtLeft|dtVCenter|dtSingleLn, col)
		if st.Metrics.GPUTempC >= 0 {
			tempCol := th.MutedARGB
			if st.Metrics.GPUTempC >= 85 {
				tempCol = th.RedARGB
			} else if st.Metrics.GPUTempC >= 75 {
				tempCol = th.OrangeARGB
			}
			tempRC := Rect{Left: infoLeft + s(58), Top: lay.summaryRC.Top + s(10), Right: infoRight - s(3), Bottom: lay.summaryRC.Top + s(28)}
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, fmt.Sprintf("%d°C", st.Metrics.GPUTempC),
				tempRC, dtRight|dtVCenter|dtSingleLn, tempCol)
		}
		gpuName := st.Metrics.GPUName
		if gpuName == "" {
			gpuName = "GPU"
		}
		nameRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(30), Right: infoRight, Bottom: lay.summaryRC.Top + s(44)}
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, gpuName,
			nameRC, dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, th.LabelARGB)
		if st.Metrics.GPUVramTotal > 0 {
			vramRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(43), Right: infoRight, Bottom: lay.summaryRC.Bottom - s(3)}
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, hdrFont, formatGBPair(st.Metrics.GPUVramUsed, st.Metrics.GPUVramTotal),
				vramRC, dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, th.MutedARGB)
		}
		drawSparkline(canvasPx, int(w), int(h), lay.sparkRC, intSliceToFloat64(st.History.GPU), 100.0, col, 0.24)

	case DetailMem:
		col := th.PercentColor(st.Metrics.Mem)
		bigRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(8), Right: infoRight, Bottom: lay.summaryRC.Top + s(38)}
		subRC := Rect{Left: infoLeft, Top: lay.summaryRC.Top + s(37), Right: infoRight, Bottom: lay.summaryRC.Bottom - s(6)}
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, bigFont, FormatPercent(st.Metrics.Mem),
			bigRC, dtLeft|dtVCenter|dtSingleLn, col)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, formatGBPair(st.Metrics.MemUsedBytes, st.Metrics.MemTotalBytes),
			subRC, dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, th.MutedARGB)
		drawSparkline(canvasPx, int(w), int(h), lay.sparkRC, intSliceToFloat64(st.History.Mem), 100.0, col, 0.24)

	case DetailNet:
		upRowTop := lay.summaryRC.Top + s(11)
		upRowBot := lay.summaryRC.Top + s(29)
		dnRowTop := lay.summaryRC.Top + s(32)
		dnRowBot := lay.summaryRC.Top + s(50)
		arrowCX := float64(infoLeft) + 4.0*scale
		arrowSz := 9.0 * scale

		drawMicroArrow(canvasPx, int(w), int(h), arrowCX, float64(upRowTop+upRowBot)*0.5, arrowSz, true, th.UploadARGB)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, netValFont, FormatSpeed(st.Metrics.UpBps),
			Rect{Left: infoLeft + s(13), Top: upRowTop, Right: infoRight, Bottom: upRowBot},
			dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, th.UploadARGB)

		drawMicroArrow(canvasPx, int(w), int(h), arrowCX, float64(dnRowTop+dnRowBot)*0.5, arrowSz, false, th.DownloadARGB)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, netValFont, FormatSpeed(st.Metrics.DownBps),
			Rect{Left: infoLeft + s(13), Top: dnRowTop, Right: infoRight, Bottom: dnRowBot},
			dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, th.DownloadARGB)

		upSeries := uint64SliceToFloat64(st.History.UpBps)
		dnSeries := uint64SliceToFloat64(st.History.DownBps)
		maxBps := 1024.0
		for _, v := range upSeries {
			if v > maxBps {
				maxBps = v
			}
		}
		for _, v := range dnSeries {
			if v > maxBps {
				maxBps = v
			}
		}
		drawSparkline(canvasPx, int(w), int(h), lay.sparkRC, dnSeries, maxBps, th.DownloadARGB, 0.20)
		drawSparkline(canvasPx, int(w), int(h), lay.sparkRC, upSeries, maxBps, th.UploadARGB, 0.16)
	}

	// 4. Column header row
	totalRows := len(st.Entries)
	if st.Kind == DetailNet {
		totalRows = len(st.NetEntries)
	}
	startIdx := clampScrollOffset(st.ScrollOffset, totalRows, popupVisibleRows)
	endIdx := startIdx + popupVisibleRows
	if endIdx > totalRows {
		endIdx = totalRows
	}
	hasScroll := totalRows > popupVisibleRows

	leftHdr := "进程"
	rightHdr := "占用"
	switch st.Kind {
	case DetailCPU:
		rightHdr = "CPU"
	case DetailGPU:
		rightHdr = "GPU"
	case DetailMem:
		rightHdr = "内存"
	case DetailNet:
		if st.NetHasSpeed {
			leftHdr = "进程 (ETW)"
			rightHdr = "上行 / 下行"
		} else {
			leftHdr = "进程 (连接)"
			rightHdr = "连接数"
		}
	}
	if st.Primed && hasScroll {
		leftHdr = fmt.Sprintf("%s · %d-%d/%d 滚轮", leftHdr, startIdx+1, endIdx, totalRows)
	} else if st.Primed && totalRows > 0 {
		leftHdr = fmt.Sprintf("%s · %d 项", leftHdr, totalRows)
	}
	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, hdrFont, leftHdr,
		lay.colHdrRC, dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, th.MutedARGB)
	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, hdrFont, rightHdr,
		lay.colHdrRC, dtRight|dtVCenter|dtSingleLn, th.MutedARGB)

	// 5. Scrollable process rows (12 visible, up to Top 50 fetched, unified slim bottom progress bars)
	barH := int32(math.Round(2.0 * scale))
	if barH < 2 {
		barH = 2
	}
	trackCol := withAlpha(th.TrackBgARGB, 0x16)
	if isLight {
		trackCol = 0x121F242D
	}
	barFillAlpha := uint8(0xB8)
	if isLight {
		barFillAlpha = 0xC8
	}

	if !st.Primed {
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, "正在采集进程数据...",
			lay.listRC, dtCenter|dtVCenter|dtSingleLn, th.MutedARGB)
	} else if totalRows == 0 {
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, "当前暂无明显活动进程",
			lay.listRC, dtCenter|dtVCenter|dtSingleLn, th.MutedARGB)
	} else {
		valW := s(66)
		if st.Kind == DetailNet {
			valW = s(96)
		}
		textInsetX := s(6)
		scrollReserve := int32(0)
		if hasScroll {
			scrollReserve = s(6)
		}

		if st.Kind == DetailNet {
			var maxScore float64 = 1
			for _, e := range st.NetEntries {
				var sc float64
				if st.NetHasSpeed {
					sc = float64(e.UpBps + e.DownBps)
				} else {
					sc = float64(e.TCPConns + e.UDPConns)
				}
				if sc > maxScore {
					maxScore = sc
				}
			}
			for visIdx := 0; visIdx < endIdx-startIdx; visIdx++ {
				e := st.NetEntries[startIdx+visIdx]
				rowRC := lay.procRowRect(visIdx)
				rowRC.Right -= scrollReserve
				pillRC := Rect{Left: rowRC.Left, Top: rowRC.Top, Right: rowRC.Right, Bottom: rowRC.Bottom - s(1)}
				if visIdx == st.HoverProcRow {
					drawRoundedPill(canvasPx, int(w), int(h), pillRC, 5.0*scale, th.HoverBgARGB, 0)
				}

				barBot := pillRC.Bottom - s(1)
				barTop := barBot - barH
				textBot := barTop - s(1)
				nameRight := rowRC.Right - textInsetX - valW - s(4)
				nameCol := th.LabelARGB
				if visIdx == st.HoverProcRow {
					nameCol = th.ValueDefaultARGB
				}
				drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, FormatProcDisplayName(e.Name, e.Count),
					Rect{Left: rowRC.Left + textInsetX, Top: rowRC.Top, Right: nameRight, Bottom: textBot},
					dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, nameCol)

				var valStr string
				valCol := th.ValueDefaultARGB
				barCol := th.AccentARGB
				var frac float64
				if st.NetHasSpeed {
					valStr = formatNetProcSpeed(e.UpBps, e.DownBps)
					frac = float64(e.UpBps+e.DownBps) / maxScore
					if e.UpBps == 0 && e.DownBps == 0 {
						valCol = th.MutedARGB
						barCol = th.MutedARGB
					} else if e.DownBps >= e.UpBps {
						valCol = th.DownloadARGB
						barCol = th.DownloadARGB
					} else {
						valCol = th.UploadARGB
						barCol = th.UploadARGB
					}
				} else {
					valStr = formatConnSummary(e.TCPConns, e.UDPConns)
					valCol = th.LabelARGB
					frac = float64(e.TCPConns+e.UDPConns) / maxScore
				}
				drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, valFont, valStr,
					Rect{Left: nameRight, Top: rowRC.Top, Right: rowRC.Right - textInsetX, Bottom: textBot},
					dtRight|dtVCenter|dtSingleLn, valCol)

				barRC := Rect{Left: rowRC.Left + textInsetX, Top: barTop, Right: rowRC.Right - textInsetX, Bottom: barBot}
				drawProgressBar(canvasPx, int(w), int(h), barRC, frac, trackCol, withAlpha(barCol, barFillAlpha))
			}
		} else {
			// Compute sensible relative scale floor across the full list so bars remain consistent while scrolling.
			var denom float64 = 1
			switch st.Kind {
			case DetailCPU:
				denom = 25.0
				for _, e := range st.Entries {
					if e.CPUPct > denom {
						denom = e.CPUPct
					}
				}
				if denom > 100.0 {
					denom = 100.0
				}
			case DetailGPU:
				denom = 25.0
				for _, e := range st.Entries {
					if float64(e.GPUPct) > denom {
						denom = float64(e.GPUPct)
					}
				}
				if denom > 100.0 {
					denom = 100.0
				}
			case DetailMem:
				var maxM uint64 = 1
				for _, e := range st.Entries {
					if e.MemBytes > maxM {
						maxM = e.MemBytes
					}
				}
				denom = float64(maxM)
			}

			for visIdx := 0; visIdx < endIdx-startIdx; visIdx++ {
				e := st.Entries[startIdx+visIdx]
				rowRC := lay.procRowRect(visIdx)
				rowRC.Right -= scrollReserve
				pillRC := Rect{Left: rowRC.Left, Top: rowRC.Top, Right: rowRC.Right, Bottom: rowRC.Bottom - s(1)}
				if visIdx == st.HoverProcRow {
					drawRoundedPill(canvasPx, int(w), int(h), pillRC, 5.0*scale, th.HoverBgARGB, 0)
				}

				var valStr string
				var valCol uint32
				var frac float64
				switch st.Kind {
				case DetailCPU:
					valStr = fmt.Sprintf("%.1f%%", e.CPUPct)
					valCol = th.PercentColor(int(math.Round(e.CPUPct)))
					frac = e.CPUPct / denom
				case DetailGPU:
					valStr = fmt.Sprintf("%d%%", e.GPUPct)
					valCol = th.PercentColor(e.GPUPct)
					frac = float64(e.GPUPct) / denom
				case DetailMem:
					valStr = FormatProcMem(e.MemBytes)
					valCol = th.MemColor(e.MemBytes)
					frac = float64(e.MemBytes) / denom
				}

				barBot := pillRC.Bottom - s(1)
				barTop := barBot - barH
				textBot := barTop - s(1)
				nameRight := rowRC.Right - textInsetX - valW - s(4)
				nameCol := th.LabelARGB
				if visIdx == st.HoverProcRow {
					nameCol = th.ValueDefaultARGB
				}
				drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, FormatProcDisplayName(e.Name, e.Count),
					Rect{Left: rowRC.Left + textInsetX, Top: rowRC.Top, Right: nameRight, Bottom: textBot},
					dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, nameCol)
				drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, valFont, valStr,
					Rect{Left: nameRight, Top: rowRC.Top, Right: rowRC.Right - textInsetX, Bottom: textBot},
					dtRight|dtVCenter|dtSingleLn, valCol)

				barRC := Rect{Left: rowRC.Left + textInsetX, Top: barTop, Right: rowRC.Right - textInsetX, Bottom: barBot}
				drawProgressBar(canvasPx, int(w), int(h), barRC, frac, trackCol, withAlpha(valCol, barFillAlpha))
			}
		}

		// Sleek 3px rounded scrollbar when list exceeds visible rows.
		if hasScroll {
			sbW := s(3)
			if sbW < 2 {
				sbW = 2
			}
			sbTrack := Rect{
				Left:   lay.listRC.Right - sbW,
				Top:    lay.listRC.Top + s(1),
				Right:  lay.listRC.Right,
				Bottom: lay.listRC.Bottom - s(2),
			}
			trackH := sbTrack.Bottom - sbTrack.Top
			if trackH > 6 {
				drawRoundedPill(canvasPx, int(w), int(h), sbTrack, float64(sbW)*0.5, withAlpha(th.TrackBgARGB, 0x1A), 0)
				thumbH := int32(math.Round(float64(trackH) * float64(popupVisibleRows) / float64(totalRows)))
				minThumb := s(16)
				if thumbH < minThumb {
					thumbH = minThumb
				}
				if thumbH > trackH {
					thumbH = trackH
				}
				maxOff := totalRows - popupVisibleRows
				thumbTop := sbTrack.Top
				if maxOff > 0 {
					thumbTop += int32(math.Round(float64(trackH-thumbH) * float64(startIdx) / float64(maxOff)))
				}
				sbThumb := Rect{Left: sbTrack.Left, Top: thumbTop, Right: sbTrack.Right, Bottom: thumbTop + thumbH}
				drawRoundedPill(canvasPx, int(w), int(h), sbThumb, float64(sbW)*0.5, withAlpha(th.MutedARGB, 0x8C), 0)
			}
		}
	}

	// 6. Footer bar
	drawHLine(canvasPx, int(w), int(h), int(lay.padX), int(w-lay.padX), lay.footerDivY, th.DividerARGB)

	if st.Kind != DetailNet {
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, "同名进程已合并 · 右键可定位文件",
			lay.footerRC, dtCenter|dtVCenter|dtSingleLn, th.MutedARGB)
	} else {
		// Left: Elevate button or ETW status badge
		if !st.Elevated {
			btnFill := withAlpha(th.AccentARGB, 0x22)
			btnBorder := withAlpha(th.AccentARGB, 0x58)
			if st.HoverFooter == popupFooterElevate {
				btnFill = withAlpha(th.AccentARGB, 0x38)
				btnBorder = withAlpha(th.AccentARGB, 0x90)
			}
			drawRoundedPill(canvasPx, int(w), int(h), lay.elevateRC, 6.0*scale, btnFill, btnBorder)
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, "开启单进程网速(管理员)",
				lay.elevateRC, dtCenter|dtVCenter|dtSingleLn, th.AccentARGB)
		} else {
			dotSz := s(6)
			dRC := Rect{
				Left:   lay.elevateRC.Left + s(6),
				Top:    (lay.elevateRC.Top+lay.elevateRC.Bottom)/2 - dotSz/2,
				Right:  lay.elevateRC.Left + s(6) + dotSz,
				Bottom: (lay.elevateRC.Top+lay.elevateRC.Bottom)/2 + dotSz/2,
			}
			drawRoundedPill(canvasPx, int(w), int(h), dRC, float64(dotSz)*0.5, th.GreenARGB, 0)
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, "ETW 实时网速已启用",
				Rect{Left: dRC.Right + s(6), Top: lay.elevateRC.Top, Right: lay.elevateRC.Right, Bottom: lay.elevateRC.Bottom},
				dtLeft|dtVCenter|dtSingleLn, th.LabelARGB)
		}

		// Right: Optional manual shortcut to Resource Monitor
		resFill := segFill
		if st.HoverFooter == popupFooterResMon {
			resFill = th.HoverBgARGB
		}
		drawRoundedPill(canvasPx, int(w), int(h), lay.resMonBtnRC, 6.0*scale, resFill, th.DividerARGB)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, "资源监视器",
			lay.resMonBtnRC, dtCenter|dtVCenter|dtSingleLn, th.LabelARGB)
	}
}

func renderPopup(hwnd uintptr, w, h int32, dpi uint32, scalePercent int, st PopupRenderState, opacity uint8) error {
	var surf layeredSurface
	defer surf.Destroy()
	var fonts popupFontSet
	defer fonts.Destroy()
	return renderPopupCached(&surf, &fonts, hwnd, w, h, dpi, scalePercent, st, opacity)
}

func renderPopupCached(surf *layeredSurface, fonts *popupFontSet, hwnd uintptr, w, h int32, dpi uint32, scalePercent int, st PopupRenderState, opacity uint8) error {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	if err := surf.ensure(screenDC, w, h); err != nil {
		return err
	}

	th := GetTheme(st.ThemeID)
	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	bgPx := surf.glassBackground(w, h, 12.0*scale, math.Max(1.0, 1.0*scale), th)
	renderPopupPixelsCached(surf.canvasPx, surf.maskPx, w, h, dpi, scalePercent, st, surf.maskDC, bgPx, fonts)

	srcPt := point{X: 0, Y: 0}
	sz := sizeStruct{CX: w, CY: h}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		BlendFlags:          0,
		SourceConstantAlpha: opacity,
		AlphaFormat:         acSrcAlpha,
	}
	r1, _, lastErr := procUpdateLayeredWindow.Call(
		hwnd,
		screenDC,
		0,
		uintptr(unsafe.Pointer(&sz)),
		surf.canvasDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
	if r1 == 0 {
		return fmt.Errorf("popup UpdateLayeredWindow failed: %v", lastErr)
	}
	return nil
}
