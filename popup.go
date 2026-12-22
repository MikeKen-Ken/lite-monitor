package main

import (
	"fmt"
	"math"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	popupBaseWidth  = 252
	popupBaseHeight = 248
	popupLimit      = 8
	popupGapPx      = 8

	wmActivate      = 0x0006
	wmKeyDown       = 0x0100
	vkEscape        = 0x1B
	waInactive      = 0
	dtEndEllipsis   = 0x00008000
	swShow          = 5
	swHide          = 0
	wmPopupUpdated  = 0x8000 + 20 // WM_APP + 20
)

var activePopup *DetailPopup

func popupScaledSize(dpi uint32, scalePercent int) (int32, int32) {
	scale := effectiveScale(dpi, scalePercent)
	return int32(math.Round(popupBaseWidth * scale)), int32(math.Round(popupBaseHeight * scale))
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

// HitTestRow maps a client Y coordinate inside the main floating card to row index 0..4.
func HitTestRow(clientY, winH int32, dpi uint32, scalePercent int) int {
	scale := effectiveScale(dpi, scalePercent)
	padY := int32(math.Round(9.0 * scale))
	usable := winH - padY*2
	if usable <= 0 {
		return -1
	}
	if clientY < 0 || clientY > winH {
		return -1
	}
	rel := clientY - padY
	if rel < 0 {
		return 0
	}
	if rel >= usable {
		return 4
	}
	row := int(float64(rel) * 5.0 / float64(usable))
	if row < 0 {
		return 0
	}
	if row > 4 {
		return 4
	}
	return row
}

type DetailPopup struct {
	owner   uintptr
	hwnd    uintptr
	app     *App
	sampler *ProcSampler

	mu      sync.Mutex
	kind    DetailKind
	entries []ProcEntry
	primed  bool
	visible bool
	stopCh  chan struct{}
	wg      sync.WaitGroup
}

func NewDetailPopup(app *App, sampler *Sampler) *DetailPopup {
	d := &DetailPopup{
		owner:   app.hwnd,
		app:     app,
		sampler: NewProcSampler(sampler),
	}
	activePopup = d

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("LiteMonitorDetailPopup")
	winTitle, _ := syscall.UTF16PtrFromString("LiteMonitor Details")
	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		LpfnWndProc:   syscall.NewCallback(popupWndProc),
		HInstance:     hInst,
		HCursor:       cursor,
		LpszClassName: clsName,
	}
	_, _, _ = procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	exStyle := uint32(wsExLayered | wsExToolWindow | wsExTopmost)
	w, h := popupScaledSize(app.dpi, app.cfg.ScalePercent)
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
	d.stopPollingLocked()
	d.kind = kind
	d.entries = nil
	d.primed = false
	d.visible = true
	stopCh := make(chan struct{})
	d.stopCh = stopCh
	d.mu.Unlock()

	if kind == DetailCPU {
		d.sampler.ResetCPU()
	}

	d.repositionAndPaint()
	_, _, _ = procShowWindow.Call(d.hwnd, swShow)
	_, _, _ = procSetForegroundWin.Call(d.hwnd)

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

	if wasVisible {
		_, _, _ = procShowWindow.Call(d.hwnd, swHide)
	}
}

func (d *DetailPopup) Destroy() {
	if d == nil {
		return
	}
	d.Close()
	d.wg.Wait()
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
		entries, primed := d.sampler.SampleTop(kind, popupLimit)
		d.mu.Lock()
		if !d.visible || d.kind != kind || d.stopCh == nil {
			d.mu.Unlock()
			return
		}
		d.entries = entries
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

func (d *DetailPopup) repositionAndPaint() {
	if d == nil || d.hwnd == 0 || d.app == nil {
		return
	}
	var mainRC Rect
	_, _, _ = procGetWindowRect.Call(d.owner, uintptr(unsafe.Pointer(&mainRC)))
	work := getWindowWorkArea(d.owner)
	w, h := popupScaledSize(d.app.dpi, d.app.cfg.ScalePercent)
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

func (d *DetailPopup) paint(w, h int32) {
	d.mu.Lock()
	kind := d.kind
	entries := append([]ProcEntry(nil), d.entries...)
	primed := d.primed
	d.mu.Unlock()

	if kind == DetailNone {
		return
	}
	_ = renderPopup(d.hwnd, w, h, d.app.dpi, d.app.cfg.ScalePercent, kind, entries, primed, d.app.cfg.Opacity)
}

func pointInWindow(pt point, hwnd uintptr) bool {
	if hwnd == 0 {
		return false
	}
	var rc Rect
	r1, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	if r1 == 0 {
		return false
	}
	return pt.X >= rc.Left && pt.X <= rc.Right && pt.Y >= rc.Top && pt.Y <= rc.Bottom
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
			w, h := popupScaledSize(d.app.dpi, d.app.cfg.ScalePercent)
			d.paint(w, h)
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
			d.Close()
		}
		return 0

	case wmKeyDown:
		if wParam == vkEscape {
			d.Close()
			return 0
		}

	case wmLButtonUp:
		// Clicking top-right close glyph "×" dismisses popup.
		lx := int32(int16(lParam & 0xFFFF))
		ly := int32(int16((lParam >> 16) & 0xFFFF))
		w, _ := popupScaledSize(d.app.dpi, d.app.cfg.ScalePercent)
		scale := effectiveScale(d.app.dpi, d.app.cfg.ScalePercent)
		if lx >= w-int32(math.Round(30*scale)) && ly <= int32(math.Round(30*scale)) {
			d.Close()
			return 0
		}
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func renderPopup(hwnd uintptr, w, h int32, dpi uint32, scalePercent int, kind DetailKind, entries []ProcEntry, primed bool, opacity uint8) error {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	canvasDC, canvasBmp, canvasPx, err := createDIB(screenDC, w, h)
	if err != nil {
		return err
	}
	defer procDeleteObject.Call(canvasBmp)
	defer procDeleteDC.Call(canvasDC)
	oldCanvasBmp, _, _ := procSelectObject.Call(canvasDC, canvasBmp)
	defer procSelectObject.Call(canvasDC, oldCanvasBmp)

	maskDC, maskBmp, maskPx, err := createDIB(screenDC, w, h)
	if err != nil {
		return err
	}
	defer procDeleteObject.Call(maskBmp)
	defer procDeleteDC.Call(maskDC)
	oldMaskBmp, _, _ := procSelectObject.Call(maskDC, maskBmp)
	defer procSelectObject.Call(maskDC, oldMaskBmp)

	_, _, _ = procSetBkMode.Call(maskDC, transparent)
	_, _, _ = procSetTextColor.Call(maskDC, 0x00FFFFFF)

	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}

	drawCardBackground(canvasPx, int(w), int(h), 8.0*scale, 1.2*scale, 0xEE666A70, 0xF440444A)

	titleFont := makeFont(int32(math.Round(13.0*scale)), fwBold, "Microsoft YaHei UI")
	if titleFont == 0 {
		titleFont = makeFont(int32(math.Round(13.0*scale)), fwBold, "Segoe UI")
	}
	defer func() {
		if titleFont != 0 {
			_, _, _ = procDeleteObject.Call(titleFont)
		}
	}()

	rowFont := makeFont(int32(math.Round(12.0*scale)), fwSemiBold, "Microsoft YaHei UI")
	if rowFont == 0 {
		rowFont = makeFont(int32(math.Round(12.0*scale)), fwSemiBold, "Segoe UI")
	}
	defer func() {
		if rowFont != 0 {
			_, _, _ = procDeleteObject.Call(rowFont)
		}
	}()

	valFont := makeFont(int32(math.Round(12.0*scale)), fwBold, "Microsoft YaHei UI")
	if valFont == 0 {
		valFont = makeFont(int32(math.Round(12.0*scale)), fwBold, "Segoe UI")
	}
	defer func() {
		if valFont != 0 {
			_, _, _ = procDeleteObject.Call(valFont)
		}
	}()

	smallFont := makeFont(int32(math.Round(10.5*scale)), fwSemiBold, "Microsoft YaHei UI")
	if smallFont == 0 {
		smallFont = makeFont(int32(math.Round(10.5*scale)), fwSemiBold, "Segoe UI")
	}
	defer func() {
		if smallFont != 0 {
			_, _, _ = procDeleteObject.Call(smallFont)
		}
	}()

	padX := int32(math.Round(12.0 * scale))
	titleTop := int32(math.Round(7.0 * scale))
	titleBot := int32(math.Round(29.0 * scale))

	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, titleFont, kind.Title(popupLimit),
		Rect{Left: padX, Top: titleTop, Right: w - padX - int32(math.Round(18*scale)), Bottom: titleBot},
		dtLeft|dtVCenter|dtSingleLn, 0xFFFFFFFF)
	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, titleFont, "×",
		Rect{Left: w - padX - int32(math.Round(18*scale)), Top: titleTop, Right: w - padX, Bottom: titleBot},
		dtRight|dtVCenter|dtSingleLn, 0xFFD5D9DF)

	// Subtle horizontal divider under header.
	divY := int(titleBot + int32(math.Round(2*scale)))
	if divY > 0 && divY < int(h) {
		for x := int(padX); x < int(w-padX); x++ {
			off := (divY*int(w) + x) * 4
			premulOver(canvasPx[off:off+4], 255, 255, 255, 0.22)
		}
	}

	bodyTop := int32(divY) + int32(math.Round(5*scale))
	footerH := int32(math.Round(22 * scale))
	bodyBot := h - footerH

	if !primed {
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, "正在采集进程数据...",
			Rect{Left: padX, Top: bodyTop, Right: w - padX, Bottom: bodyBot},
			dtLeft|dtVCenter|dtSingleLn, 0xFFE2E6EC)
	} else if len(entries) == 0 {
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, "当前暂无明显占用进程",
			Rect{Left: padX, Top: bodyTop, Right: w - padX, Bottom: bodyBot},
			dtLeft|dtVCenter|dtSingleLn, 0xFFE2E6EC)
	} else {
		rowH := float64(bodyBot-bodyTop) / float64(popupLimit)
		valW := int32(math.Round(66 * scale))
		nameRight := w - padX - valW - int32(math.Round(4*scale))

		for i, e := range entries {
			if i >= popupLimit {
				break
			}
			yt := bodyTop + int32(math.Round(float64(i)*rowH))
			yb := bodyTop + int32(math.Round(float64(i+1)*rowH))
			disp := FormatProcDisplayName(e.Name, e.Count)
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, rowFont, disp,
				Rect{Left: padX, Top: yt, Right: nameRight, Bottom: yb},
				dtLeft|dtVCenter|dtSingleLn|dtEndEllipsis, 0xFFF2F4F7)

			var valStr string
			var col uint32
			switch kind {
			case DetailCPU:
				valStr = fmt.Sprintf("%.1f%%", e.CPUPct)
				col = PercentColorARGB(int(math.Round(e.CPUPct)))
			case DetailGPU:
				valStr = fmt.Sprintf("%d%%", e.GPUPct)
				col = PercentColorARGB(e.GPUPct)
			case DetailMem:
				valStr = FormatProcMem(e.MemBytes)
				col = MemColorARGB(e.MemBytes)
			}
			drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, valFont, valStr,
				Rect{Left: nameRight, Top: yt, Right: w - padX, Bottom: yb},
				dtRight|dtVCenter|dtSingleLn, col)
		}
	}

	drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, smallFont, "同名进程已合并 · 点击外部或 ESC 关闭",
		Rect{Left: padX, Top: bodyBot, Right: w - padX, Bottom: h - int32(math.Round(4*scale))},
		dtLeft|dtVCenter|dtSingleLn, 0xFFD0D5DC)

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
		canvasDC,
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
