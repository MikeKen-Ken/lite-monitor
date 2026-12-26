package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmDestroy          = 0x0002
	wmSettingChange    = 0x001A
	wmDisplayChange    = 0x007E
	wmTimer            = 0x0113
	wmLButtonDown      = 0x0201
	wmLButtonUp        = 0x0202
	wmLButtonDblClk    = 0x0203
	wmRButtonUp        = 0x0205
	wmMouseMove        = 0x0200
	wmMouseLeave       = 0x02A3
	wmSetCursor        = 0x0020
	wmCaptureChanged   = 0x0215
	wmPowerBroadcast   = 0x0218
	wmWtsSessionChange = 0x02B1
	wmDPIChanged       = 0x02E0
	wmMetricsUpdated   = 0x8000 + 1 // WM_APP + 1
	wmRequestExit      = 0x8000 + 2 // WM_APP + 2
	wmUpdateCheckDone  = 0x8000 + 3 // WM_APP + 3

	spiSetWorkArea        = 0x002F
	pbtApmSuspend         = 0x0004
	pbtApmResumeSuspend   = 0x0007
	pbtApmResumeAutomatic = 0x0012
	pbtPowerSettingChange = 0x8013
	wtsSessionLock        = 0x0007
	wtsSessionUnlock      = 0x0008

	timerIDSettle            = 1
	settleDelayMs            = 400
	mdtEffectiveDPI          = 0
	monitorinfoPrimary       = 0x00000001
	notifyForThisSession     = 0
	deviceNotifyWindowHandle = 0

	tmeLeave = 0x00000002

	wsPopup          = 0x80000000
	wsExLayered      = 0x00080000
	wsExToolWindow   = 0x00000080
	wsExNoActivate   = 0x08000000
	wsExTopmost      = 0x00000008
	wsExTransparent  = 0x00000020
	csDblClks        = 0x0008
	gwlExStyle       = -20
	swShowNoActivate = 4
	swShowNormal     = 1

	hwndTopmost    = ^uintptr(0) // -1
	hwndNoTopmost  = ^uintptr(1) // -2
	swpNoSize      = 0x0001
	swpNoMove      = 0x0002
	swpNoZOrder    = 0x0004
	swpNoActivate  = 0x0010
	swpFrameChange = 0x0020
	swpShowWindow  = 0x0040

	monitorDefaultToPrimary = 1
	monitorDefaultToNearest = 2
	idcArrow                = 32512
	idcHand                 = 32649
	snapDistancePx          = 16

	qunsNotPresent           = 1
	qunsBusy                 = 2
	qunsRunningD3DFullScreen = 3
	qunsPresentationMode     = 4

	periodicUpdateCheckInterval = 24 * time.Hour
	updateCheckRetryInterval    = 1 * time.Hour
)

type trackMouseEventStruct struct {
	CbSize      uint32
	DwFlags     uint32
	HwndTrack   uintptr
	DwHoverTime uint32
}

type wndClassExW struct {
	CbSize        uint32
	Style         uint32
	LpfnWndProc   uintptr
	CbClsExtra    int32
	CbWndExtra    int32
	HInstance     uintptr
	HIcon         uintptr
	HCursor       uintptr
	HbrBackground uintptr
	LpszMenuName  *uint16
	LpszClassName *uint16
	HIconSm       uintptr
}

type msgStruct struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type monitorInfo struct {
	CbSize    uint32
	RcMonitor Rect
	RcWork    Rect
	DwFlags   uint32
}

type monitorInfoExW struct {
	CbSize    uint32
	RcMonitor Rect
	RcWork    Rect
	DwFlags   uint32
	SzDevice  [32]uint16
}

type powerBroadcastSetting struct {
	PowerSetting [16]byte
	DataLength   uint32
	Data         [4]byte
}

// GUID_CONSOLE_DISPLAY_STATE = {6FE69556-704A-47A0-8F24-C28D936FDA47}
var guidConsoleDisplayState = [16]byte{
	0x56, 0x95, 0xE6, 0x6F,
	0x4A, 0x70,
	0xA0, 0x47,
	0x8F, 0x24,
	0xC2, 0x8D, 0x93, 0x6F, 0xDA, 0x47,
}

var (
	modShcore   = syscall.NewLazyDLL("shcore.dll")
	modWtsapi32 = syscall.NewLazyDLL("wtsapi32.dll")

	procRegisterClassExW              = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW               = modUser32.NewProc("CreateWindowExW")
	procShowWindow                    = modUser32.NewProc("ShowWindow")
	procDestroyWindow                 = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW                = modUser32.NewProc("DefWindowProcW")
	procGetMessageW                   = modUser32.NewProc("GetMessageW")
	procTranslateMessage              = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW              = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage               = modUser32.NewProc("PostQuitMessage")
	procLoadCursorW                   = modUser32.NewProc("LoadCursorW")
	procSetCursor                     = modUser32.NewProc("SetCursor")
	procTrackMouseEvent               = modUser32.NewProc("TrackMouseEvent")
	procSetWindowPos                  = modUser32.NewProc("SetWindowPos")
	procGetWindowRect                 = modUser32.NewProc("GetWindowRect")
	procGetWindowLongPtrW             = modUser32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW             = modUser32.NewProc("SetWindowLongPtrW")
	procSetCapture                    = modUser32.NewProc("SetCapture")
	procReleaseCapture                = modUser32.NewProc("ReleaseCapture")
	procGetDpiForWindow               = modUser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem               = modUser32.NewProc("GetDpiForSystem")
	procGetForegroundWindow           = modUser32.NewProc("GetForegroundWindow")
	procMonitorFromPoint              = modUser32.NewProc("MonitorFromPoint")
	procMonitorFromWindow             = modUser32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW               = modUser32.NewProc("GetMonitorInfoW")
	procEnumDisplayMonitors           = modUser32.NewProc("EnumDisplayMonitors")
	procRegisterPowerSettingNotify    = modUser32.NewProc("RegisterPowerSettingNotification")
	procUnregisterPowerSettingNotify  = modUser32.NewProc("UnregisterPowerSettingNotification")
	procSetTimer                      = modUser32.NewProc("SetTimer")
	procKillTimer                     = modUser32.NewProc("KillTimer")
	procIsIconic                      = modUser32.NewProc("IsIconic")
	procInvalidateRect                = modUser32.NewProc("InvalidateRect")
	procRegisterWindowMessageW        = modUser32.NewProc("RegisterWindowMessageW")
	procSetProcessDpiAwareCtx         = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware            = modUser32.NewProc("SetProcessDPIAware")
	procGetDpiForMonitor              = modShcore.NewProc("GetDpiForMonitor")
	procWTSRegisterSessionNotify      = modWtsapi32.NewProc("WTSRegisterSessionNotification")
	procWTSUnRegisterSessionNotify    = modWtsapi32.NewProc("WTSUnRegisterSessionNotification")
	procGetModuleHandleW              = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW                  = modKernel32.NewProc("CreateMutexW")
	procRtlMoveMemory                 = modKernel32.NewProc("RtlMoveMemory")
	procShellExecuteW                 = modShell32.NewProc("ShellExecuteW")
	procSHQueryUserNotificationState  = modShell32.NewProc("SHQueryUserNotificationState")
)

type mainRenderKey struct {
	w, h             int32
	dpi              uint32
	scalePercent     int
	fontScalePercent int
	theme            string
	opacity          uint8
	hoverRow         int
	activeRow        int
	cpu              int
	gpu              int
	mem              int
	upStr            string
	downStr          string
}

func makeMainRenderKey(w, h int32, dpi uint32, scalePercent, fontScalePercent int, theme string, opacity uint8, hoverRow, activeRow int, m Metrics) mainRenderKey {
	return mainRenderKey{
		w:                w,
		h:                h,
		dpi:              dpi,
		scalePercent:     scalePercent,
		fontScalePercent: fontScalePercent,
		theme:            theme,
		opacity:          opacity,
		hoverRow:         hoverRow,
		activeRow:        activeRow,
		cpu:              m.CPU,
		gpu:              m.GPU,
		mem:              m.Mem,
		upStr:            FormatSpeed(m.UpBps),
		downStr:          FormatSpeed(m.DownBps),
	}
}

func shouldHideForFullscreen(quns uint32, fgIsSelf bool, sameMonitor bool) bool {
	if fgIsSelf {
		return false
	}
	switch quns {
	case qunsBusy, qunsRunningD3DFullScreen, qunsPresentationMode:
		return sameMonitor
	default:
		return false
	}
}

// nextFullscreenHiddenState computes the next hiddenByFullscreen state.
// When feature is disabled it always unhides; when frozen (e.g. context menu open,
// dragging, or session locked/display off) it preserves curHidden to prevent flicker.
func nextFullscreenHiddenState(curHidden, enabled, frozen, fullscreenOnMyMon bool) (nextHidden, changed bool) {
	if !enabled {
		return false, curHidden
	}
	if frozen {
		return curHidden, false
	}
	return fullscreenOnMyMon, fullscreenOnMyMon != curHidden
}

type App struct {
	hwnd              uintptr
	cfg               Config
	session           *PlacementSession
	sampler           *Sampler
	tray              *TrayManager
	popup             *DetailPopup
	dpi               uint32
	winW              int32
	winH              int32
	taskbarCreated    uint32
	powerNotifyHandle uintptr
	wtsRegistered     bool

	surface            layeredSurface
	fonts              mainFontSet
	hasLastRender      bool
	lastRenderKey      mainRenderKey
	hiddenByFullscreen bool
	inMenu             bool

	dragging      bool
	dragMoved     bool
	dragStartPt   point
	dragWinPos    point
	hoverRow      int
	trackingMouse bool
	cursorArrow   uintptr
	cursorHand    uintptr

	mu                     sync.Mutex
	metrics                Metrics
	checkingUpdate         bool
	pendingUpdateTag       string
	pendingUpdateCheckedAt int64
	lastUpdateCheckAt      int64
	lastUpdateAttemptAt    int64

	samplingPaused    atomic.Bool
	wakeReprimeNeeded atomic.Bool
	wakeSampleCh      chan struct{}
	intervalCh        chan time.Duration
	stopCh            chan struct{}
	wg                sync.WaitGroup
}

var activeApp *App

func enableDPIAwareness() {
	// DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 = (DPI_AWARENESS_CONTEXT)-4
	if procSetProcessDpiAwareCtx.Find() == nil {
		r1, _, _ := procSetProcessDpiAwareCtx.Call(^uintptr(3))
		if r1 != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		_, _, _ = procSetProcessDPIAware.Call()
	}
}

func acquireSingleInstance() (uintptr, bool) {
	namePtr, err := syscall.UTF16PtrFromString(`Local\LiteMonitor_SingleInstance`)
	if err != nil {
		return 0, true
	}
	waitRelaunch := false
	for _, arg := range os.Args[1:] {
		if arg == "--relaunch" {
			waitRelaunch = true
			break
		}
	}
	attempts := 1
	if waitRelaunch {
		attempts = 50 // wait up to ~5s for previous non-elevated instance to exit
	}
	for i := 0; i < attempts; i++ {
		h, _, lastErr := procCreateMutexW.Call(0, 0, uintptr(unsafe.Pointer(namePtr)))
		if errno, ok := lastErr.(syscall.Errno); ok && errno == 183 { // ERROR_ALREADY_EXISTS
			if h != 0 {
				_ = syscall.CloseHandle(syscall.Handle(h))
			}
			if i+1 < attempts {
				time.Sleep(100 * time.Millisecond)
				continue
			}
			return 0, false
		}
		return h, true
	}
	return 0, false
}

func getPrimaryWorkArea() Rect {
	var pt point
	hMon, _, _ := procMonitorFromPoint.Call(uintptr(*(*uint64)(unsafe.Pointer(&pt))), monitorDefaultToPrimary)
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	r1, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if r1 == 0 {
		return Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	}
	return mi.RcWork
}

func getWindowWorkArea(hwnd uintptr) Rect {
	hMon, _, _ := procMonitorFromWindow.Call(hwnd, monitorDefaultToPrimary)
	var mi monitorInfo
	mi.CbSize = uint32(unsafe.Sizeof(mi))
	r1, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
	if r1 == 0 {
		return getPrimaryWorkArea()
	}
	return mi.RcWork
}

func getSystemDPI() uint32 {
	if procGetDpiForSystem.Find() == nil {
		d, _, _ := procGetDpiForSystem.Call()
		if d > 0 {
			return uint32(d)
		}
	}
	return 96
}

func getWindowDPI(hwnd uintptr) uint32 {
	if hwnd != 0 && procGetDpiForWindow.Find() == nil {
		d, _, _ := procGetDpiForWindow.Call(hwnd)
		if d > 0 {
			return uint32(d)
		}
	}
	return getSystemDPI()
}

func getMonitorDPI(hMon uintptr) uint32 {
	if hMon != 0 && procGetDpiForMonitor.Find() == nil {
		var dpiX, dpiY uint32
		r1, _, _ := procGetDpiForMonitor.Call(
			hMon,
			mdtEffectiveDPI,
			uintptr(unsafe.Pointer(&dpiX)),
			uintptr(unsafe.Pointer(&dpiY)),
		)
		if r1 == 0 && dpiX > 0 {
			return dpiX
		}
	}
	d := getSystemDPI()
	if d == 0 {
		return 96
	}
	return d
}

var (
	enumMonitorsMu       sync.Mutex
	enumMonitorsAcc      []MonitorSnapshot
	enumMonitorsCallback = syscall.NewCallback(func(hMon, hdcMon, lprcMon, dwData uintptr) uintptr {
		var mi monitorInfoExW
		mi.CbSize = uint32(unsafe.Sizeof(mi))
		r1, _, _ := procGetMonitorInfoW.Call(hMon, uintptr(unsafe.Pointer(&mi)))
		if r1 == 0 {
			return 1
		}
		enumMonitorsAcc = append(enumMonitorsAcc, MonitorSnapshot{
			DeviceName: syscall.UTF16ToString(mi.SzDevice[:]),
			Bounds:     mi.RcMonitor,
			Work:       mi.RcWork,
			DPI:        getMonitorDPI(hMon),
			Primary:    (mi.DwFlags & monitorinfoPrimary) != 0,
		})
		return 1
	})
)

func enumMonitors() []MonitorSnapshot {
	if procEnumDisplayMonitors.Find() != nil {
		return nil
	}
	enumMonitorsMu.Lock()
	defer enumMonitorsMu.Unlock()
	enumMonitorsAcc = enumMonitorsAcc[:0]
	r1, _, _ := procEnumDisplayMonitors.Call(0, 0, enumMonitorsCallback, 0)
	if r1 == 0 || len(enumMonitorsAcc) == 0 {
		enumMonitorsAcc = nil
		return nil
	}
	out := make([]MonitorSnapshot, len(enumMonitorsAcc))
	copy(out, enumMonitorsAcc)
	enumMonitorsAcc = nil
	return out
}

func isIconic(hwnd uintptr) bool {
	if hwnd == 0 || procIsIconic.Find() != nil {
		return false
	}
	r1, _, _ := procIsIconic.Call(hwnd)
	return r1 != 0
}

func parseConsoleDisplayPowerSetting(lParam uintptr) (on bool, ok bool) {
	if lParam == 0 {
		return false, false
	}
	var hdr struct {
		PowerSetting [16]byte
		DataLength   uint32
	}
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&hdr)), lParam, unsafe.Sizeof(hdr))
	if hdr.PowerSetting != guidConsoleDisplayState || hdr.DataLength < 1 {
		return false, false
	}
	var state byte
	_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&state)), lParam+unsafe.Sizeof(hdr), 1)
	return state != 0, true
}

func resolveStartupPlacement(cfg Config, w, h int32, monitors []MonitorSnapshot, fallbackWork Rect) (initX, initY int32, anchor WindowAnchor, shouldCommit bool) {
	if !cfg.HasPos {
		if len(monitors) > 0 {
			a := DefaultAnchor(w, h, monitors)
			return a.X, a.Y, a, true
		}
		x := fallbackWork.Right - w - 8
		y := fallbackWork.Top + (fallbackWork.Bottom-fallbackWork.Top)/2 - h/2
		x, y = SnapAndClamp(x, y, w, h, fallbackWork, false, 0)
		a := WindowAnchor{
			HasPos:  true,
			X:       x,
			Y:       y,
			EdgeX:   "right",
			EdgeY:   "none",
			OffsetX: fallbackWork.Right - (x + w),
		}
		return x, y, a, true
	}

	if cfg.AnchorMonitor == "" {
		// Legacy config.json migration (§4.1.1).
		if len(monitors) == 0 {
			x, y := SnapAndClamp(cfg.X, cfg.Y, w, h, fallbackWork, cfg.SnapToEdge, snapDistancePx)
			return x, y, cfg.Anchor(), false
		}
		cx := cfg.X + w/2
		cy := cfg.Y + h/2
		for _, m := range monitors {
			if rectContainsPoint(m.Bounds, cx, cy) {
				clampedX, clampedY := SnapAndClamp(cfg.X, cfg.Y, w, h, m.Work, cfg.SnapToEdge, snapDistancePx)
				a := CaptureAnchor(clampedX, clampedY, w, h, monitors, cfg.SnapToEdge, snapDistancePx)
				return a.X, a.Y, a, true
			}
		}
		// Monitor disconnected: clamp display only, do not overwrite cfg.X/Y on disk.
		fb, _ := primaryMonitor(monitors)
		x, y := SnapAndClamp(cfg.X, cfg.Y, w, h, fb.Work, cfg.SnapToEdge, snapDistancePx)
		return x, y, cfg.Anchor(), false
	}

	a := cfg.Anchor()
	if x, y, _, _, ok := ResolvePlacement(a, w, h, monitors, cfg.SnapToEdge, snapDistancePx); ok {
		return x, y, a, false
	}
	x, y := SnapAndClamp(cfg.X, cfg.Y, w, h, fallbackWork, cfg.SnapToEdge, snapDistancePx)
	return x, y, a, false
}

func openTaskManager() {
	op, _ := syscall.UTF16PtrFromString("open")
	exe, _ := syscall.UTF16PtrFromString("taskmgr.exe")
	_, _, _ = procShellExecuteW.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(exe)), 0, 0, swShowNormal)
}

func openResourceMonitor() {
	op, _ := syscall.UTF16PtrFromString("open")
	exe, _ := syscall.UTF16PtrFromString("perfmon.exe")
	args, _ := syscall.UTF16PtrFromString("/res")
	_, _, _ = procShellExecuteW.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(exe)), uintptr(unsafe.Pointer(args)), 0, swShowNormal)
}

func (a *App) applyExStyles() {
	idx := int32(gwlExStyle)
	ex, _, _ := procGetWindowLongPtrW.Call(a.hwnd, uintptr(idx))
	ex |= wsExLayered | wsExToolWindow | wsExNoActivate
	if a.cfg.ClickThrough {
		ex |= wsExTransparent
	} else {
		ex &^= wsExTransparent
	}
	_, _, _ = procSetWindowLongPtrW.Call(a.hwnd, uintptr(idx), ex)

	zOrder := hwndNoTopmost
	if a.cfg.AlwaysOnTop {
		zOrder = hwndTopmost
	}
	_, _, _ = procSetWindowPos.Call(
		a.hwnd,
		zOrder,
		0, 0, 0, 0,
		swpNoMove|swpNoSize|swpNoActivate|swpFrameChange,
	)
}

// applyWindowPos moves/resizes the window without ever mutating cfg or Anchor.
func (a *App) applyWindowPos(x, y, w, h int32, assertTopmost bool) {
	if a.hwnd == 0 {
		return
	}
	flags := uintptr(swpNoActivate)
	zOrder := uintptr(0)
	if assertTopmost && a.cfg.AlwaysOnTop {
		zOrder = hwndTopmost
	} else {
		flags |= swpNoZOrder
	}
	if w <= 0 || h <= 0 {
		flags |= swpNoSize
	}
	_, _, _ = procSetWindowPos.Call(
		a.hwnd,
		zOrder,
		uintptr(x), uintptr(y),
		uintptr(w), uintptr(h),
		flags,
	)
}

func (a *App) commitAnchor(anchor WindowAnchor) {
	if a.session != nil {
		a.session.Anchor = anchor
	}
	a.cfg.SetAnchor(anchor)
	a.applyWindowPos(anchor.X, anchor.Y, a.winW, a.winH, false)
	_ = SaveConfig(a.cfg)
}

func (a *App) armSettleTimer() {
	if a.hwnd != 0 && procSetTimer.Find() == nil {
		_, _, _ = procSetTimer.Call(a.hwnd, timerIDSettle, settleDelayMs, 0)
	}
}

func (a *App) killSettleTimer() {
	if a.hwnd != 0 && procKillTimer.Find() == nil {
		_, _, _ = procKillTimer.Call(a.hwnd, timerIDSettle)
	}
}

func (a *App) applyPlacementAction(act PlacementAction) {
	if act.ShouldApply {
		if act.ShouldPersist && a.session != nil {
			a.commitAnchor(a.session.Anchor)
			if act.ShouldAssertTopmost {
				a.applyWindowPos(act.X, act.Y, a.winW, a.winH, true)
			}
		} else {
			a.applyWindowPos(act.X, act.Y, a.winW, a.winH, act.ShouldAssertTopmost)
		}
		a.repaintPopupIfOpen()
	} else if act.ShouldAssertTopmost && a.cfg.AlwaysOnTop {
		a.applyExStyles()
	}
	if act.ShouldSettle {
		a.armSettleTimer()
	}
}

func (a *App) tryCompleteLegacyMigration(monitors []MonitorSnapshot) {
	if !a.cfg.HasPos || a.cfg.AnchorMonitor != "" || len(monitors) == 0 {
		return
	}
	_, _, anchor, shouldCommit := resolveStartupPlacement(a.cfg, a.winW, a.winH, monitors, getPrimaryWorkArea())
	if shouldCommit {
		a.commitAnchor(anchor)
	}
}

func (a *App) syncWindowDPIFromOS() bool {
	if a.hwnd == 0 {
		return false
	}
	curDPI := getWindowDPI(a.hwnd)
	if curDPI == 0 || curDPI == a.dpi {
		return false
	}
	a.dpi = curDPI
	a.winW, a.winH = scaledSize(curDPI, a.cfg.ScalePercent, a.cfg.FontScalePercent)
	return true
}

func (a *App) activeRow() int {
	if a.popup == nil || !a.popup.IsVisible() {
		return -1
	}
	return detailKindToMainRow(a.popup.ActiveKind())
}

func (a *App) invalidateRenderCache() {
	a.hasLastRender = false
}

func (a *App) syncSamplingPowerState() {
	if a.session == nil {
		return
	}
	wantPaused := a.session.Locked || a.session.DisplayOff || a.session.Suspended
	wasPaused := a.samplingPaused.Swap(wantPaused)
	if wantPaused {
		// Close detail popup so its 1Hz process poller and optional ETW session stop while locked/off.
		if a.popup != nil && a.popup.IsVisible() {
			a.popup.Close()
		}
		return
	}
	if wasPaused {
		a.wakeReprimeNeeded.Store(true)
		if a.wakeSampleCh != nil {
			select {
			case a.wakeSampleCh <- struct{}{}:
			default:
			}
		}
	}
}

func (a *App) isFullscreenCheckFrozen() bool {
	if a.dragging || a.inMenu {
		return true
	}
	return a.session != nil && (a.session.Locked || a.session.Suspended || a.session.DisplayOff)
}

func (a *App) detectFullscreenOnMyMonitor() bool {
	if a.hwnd == 0 {
		return false
	}
	if procSHQueryUserNotificationState.Find() != nil {
		return false
	}
	var state uint32
	r1, _, _ := procSHQueryUserNotificationState.Call(uintptr(unsafe.Pointer(&state)))
	if r1 != 0 {
		return false
	}
	if state != qunsBusy && state != qunsRunningD3DFullScreen && state != qunsPresentationMode {
		return false
	}
	var fg uintptr
	if procGetForegroundWindow.Find() == nil {
		fg, _, _ = procGetForegroundWindow.Call()
	}
	fgIsSelf := fg != 0 && (fg == a.hwnd || (a.popup != nil && fg == a.popup.hwnd))
	sameMonitor := true
	if fg != 0 && !fgIsSelf && procMonitorFromWindow.Find() == nil {
		fgMon, _, _ := procMonitorFromWindow.Call(fg, monitorDefaultToNearest)
		myMon, _, _ := procMonitorFromWindow.Call(a.hwnd, monitorDefaultToNearest)
		if fgMon != 0 && myMon != 0 && fgMon != myMon {
			sameMonitor = false
		}
	}
	return shouldHideForFullscreen(state, fgIsSelf, sameMonitor)
}

func (a *App) syncFullscreenVisibility() {
	if a.hwnd == 0 {
		return
	}
	frozen := a.isFullscreenCheckFrozen()
	fsOnMyMon := false
	if a.cfg.HideOnFullscreen && !frozen {
		fsOnMyMon = a.detectFullscreenOnMyMonitor()
	}
	nextHidden, changed := nextFullscreenHiddenState(a.hiddenByFullscreen, a.cfg.HideOnFullscreen, frozen, fsOnMyMon)
	if !changed {
		return
	}
	if nextHidden {
		a.hiddenByFullscreen = true
		if a.popup != nil && a.popup.IsVisible() {
			a.popup.Close()
		}
		_, _, _ = procShowWindow.Call(a.hwnd, swHide)
	} else {
		a.hiddenByFullscreen = false
		a.invalidateRenderCache()
		a.repaint()
		_, _, _ = procShowWindow.Call(a.hwnd, swShowNoActivate)
		a.applyExStyles()
		a.armSettleTimer()
	}
}

func (a *App) repaint() {
	a.mu.Lock()
	m := a.metrics
	pending := a.pendingUpdateTag
	a.mu.Unlock()

	if !a.hiddenByFullscreen {
		activeRow := a.activeRow()
		key := makeMainRenderKey(a.winW, a.winH, a.dpi, a.cfg.ScalePercent, a.cfg.FontScalePercent, a.cfg.Theme, a.cfg.Opacity, a.hoverRow, activeRow, m)
		if !a.hasLastRender || key != a.lastRenderKey {
			if err := renderWindowCached(&a.surface, &a.fonts, a.hwnd, a.winW, a.winH, a.dpi, a.cfg.ScalePercent, a.cfg.FontScalePercent, a.cfg.Theme, m, a.cfg.Opacity, a.hoverRow, activeRow); err == nil {
				a.lastRenderKey = key
				a.hasLastRender = true
			}
		}
	}
	if a.tray != nil {
		tip := fmt.Sprintf("LiteMonitor v%s | CPU %s | GPU %s | 内存 %s",
			AppVersion, FormatPercent(m.CPU), FormatPercent(m.GPU), FormatPercent(m.Mem))
		if pending != "" {
			tip += " | 新版 " + pending
		}
		a.tray.UpdateTip(tip)
	}
}

func (a *App) repaintPopupIfOpen() {
	if a.popup != nil && a.popup.IsVisible() {
		a.popup.repositionAndPaint()
	}
}

func (a *App) applyTheme(themeID string) {
	a.cfg.Theme = NormalizeThemeID(themeID)
	a.repaint()
	a.repaintPopupIfOpen()
	_ = SaveConfig(a.cfg)
}

func (a *App) applyOpacity(opacity uint8) {
	a.cfg.Opacity = opacity
	a.repaint()
	a.repaintPopupIfOpen()
	_ = SaveConfig(a.cfg)
}

func (a *App) resizeAndSync() {
	var rc Rect
	r1, _, _ := procGetWindowRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	if r1 == 0 || !IsValidWindowRect(rc, isIconic(a.hwnd)) {
		rc = Rect{}
	}
	newW, newH := scaledSize(a.dpi, a.cfg.ScalePercent, a.cfg.FontScalePercent)
	a.winW, a.winH = newW, newH
	monitors := enumMonitors()
	if a.session != nil && len(monitors) > 0 {
		act := a.session.CommitResize(rc, newW, newH, monitors, a.cfg.SnapToEdge, snapDistancePx)
		a.applyPlacementAction(act)
	}
	a.repaint()
	a.repaintPopupIfOpen()
}

func (a *App) applyScale(percent int) {
	a.cfg.ScalePercent = NormalizeScalePercent(percent)
	a.resizeAndSync()
}

func (a *App) applyFontScale(percent int) {
	a.cfg.FontScalePercent = NormalizeFontScalePercent(percent)
	a.resizeAndSync()
}

func (a *App) applyPollInterval(ms int) {
	a.cfg.PollIntervalMs = NormalizePollIntervalMs(ms)
	if a.intervalCh != nil {
		d := time.Duration(a.cfg.PollIntervalMs) * time.Millisecond
		select {
		case a.intervalCh <- d:
		default:
			select {
			case <-a.intervalCh:
			default:
			}
			select {
			case a.intervalCh <- d:
			default:
			}
		}
	}
	_ = SaveConfig(a.cfg)
}

func (a *App) showContextMenu(hwnd uintptr) uint32 {
	if a.tray == nil {
		return 0
	}
	a.inMenu = true
	defer func() { a.inMenu = false }()
	return a.tray.ShowMenu(hwnd, a.cfg, a.getPendingUpdateTag())
}

func (a *App) handleCommand(cmd uint32) {
	switch cmd {
	case cmdAlwaysOnTop:
		a.cfg.AlwaysOnTop = !a.cfg.AlwaysOnTop
		a.applyExStyles()
		_ = SaveConfig(a.cfg)
	case cmdLocked:
		a.cfg.Locked = !a.cfg.Locked
		_ = SaveConfig(a.cfg)
	case cmdClickThrough:
		a.cfg.ClickThrough = !a.cfg.ClickThrough
		a.applyExStyles()
		_ = SaveConfig(a.cfg)
	case cmdSnapToEdge:
		a.cfg.SnapToEdge = !a.cfg.SnapToEdge
		_ = SaveConfig(a.cfg)
	case cmdHideOnFullscreen:
		a.cfg.HideOnFullscreen = !a.cfg.HideOnFullscreen
		a.syncFullscreenVisibility()
		_ = SaveConfig(a.cfg)
	case cmdOpacity100:
		a.applyOpacity(255)
	case cmdOpacity90:
		a.applyOpacity(230)
	case cmdOpacity80:
		a.applyOpacity(204)
	case cmdOpacity65:
		a.applyOpacity(166)
	case cmdOpacity50:
		a.applyOpacity(128)
	case cmdScale70:
		a.applyScale(70)
	case cmdScale80:
		a.applyScale(80)
	case cmdScale90:
		a.applyScale(90)
	case cmdScale100:
		a.applyScale(100)
	case cmdScale115:
		a.applyScale(115)
	case cmdScale130:
		a.applyScale(130)
	case cmdScale150:
		a.applyScale(150)
	case cmdFontScale85:
		a.applyFontScale(85)
	case cmdFontScale100:
		a.applyFontScale(100)
	case cmdFontScale110:
		a.applyFontScale(110)
	case cmdFontScale120:
		a.applyFontScale(120)
	case cmdFontScale135:
		a.applyFontScale(135)
	case cmdThemeObsidian:
		a.applyTheme(ThemeObsidian)
	case cmdThemeSlate:
		a.applyTheme(ThemeSlate)
	case cmdThemeMidnight:
		a.applyTheme(ThemeMidnight)
	case cmdThemeLight:
		a.applyTheme(ThemeLight)
	case cmdPoll500:
		a.applyPollInterval(500)
	case cmdPoll1000:
		a.applyPollInterval(1000)
	case cmdPoll2000:
		a.applyPollInterval(2000)
	case cmdPoll5000:
		a.applyPollInterval(5000)
	case cmdTaskMgr:
		openTaskManager()
	case cmdResetPos:
		monitors := enumMonitors()
		if a.session != nil && len(monitors) > 0 {
			act := a.session.ResetToDefault(a.winW, a.winH, monitors)
			a.applyPlacementAction(act)
		}
	case cmdCheckUpdate:
		a.triggerUpdateCheck(false)
	case cmdAutoStart:
		_ = SetAutoStart(!IsAutoStartEnabled())
	case cmdExit:
		_, _, _ = procDestroyWindow.Call(a.hwnd)
	}
}

func (a *App) getPendingUpdateTag() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.pendingUpdateTag
}

func (a *App) triggerUpdateCheck(silent bool) {
	a.mu.Lock()
	if a.checkingUpdate {
		a.mu.Unlock()
		return
	}
	a.checkingUpdate = true
	a.lastUpdateAttemptAt = time.Now().Unix()
	a.mu.Unlock()

	go func() {
		defer func() {
			a.mu.Lock()
			a.checkingUpdate = false
			a.mu.Unlock()
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		manifest, hasUpdate, err := CheckForUpdate(ctx, nil, AppVersion, GitHubBaseURL)
		if err != nil {
			if !silent {
				ans := showMessageBox(0, "LiteMonitor 检查更新",
					fmt.Sprintf("检查更新失败：%v\n\n是否在浏览器中打开 GitHub Releases 页面？", err),
					mbYesNo|mbIconWarning)
				if ans == idYes {
					openURL(GitHubBaseURL + "/releases")
				}
			}
			return
		}

		nowUnix := time.Now().Unix()
		a.mu.Lock()
		if hasUpdate {
			a.pendingUpdateTag = manifest.TagName
		} else {
			a.pendingUpdateTag = ""
		}
		a.pendingUpdateCheckedAt = nowUnix
		a.lastUpdateCheckAt = nowUnix
		a.mu.Unlock()
		_, _, _ = procPostMessageW.Call(a.hwnd, wmUpdateCheckDone, 0, 0)

		if silent {
			return
		}
		if !hasUpdate {
			showMessageBox(0, "LiteMonitor 检查更新",
				fmt.Sprintf("当前已是最新版本（v%s）。", AppVersion),
				mbOK|mbIconInformation)
			return
		}

		msg := fmt.Sprintf("发现新版本 %s（当前 v%s）。\n\n是否立即下载校验并自动重启更新？", manifest.TagName, AppVersion)
		if showMessageBox(0, "LiteMonitor 发现新版本", msg, mbYesNo|mbIconQuestion) != idYes {
			return
		}

		dlCtx, dlCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer dlCancel()
		assetName := manifest.AssetName
		if assetName == "" {
			assetName = fmt.Sprintf("LiteMonitor-%s-windows-amd64.exe", manifest.TagName)
		}
		newPath, dlErr := DownloadAndVerify(dlCtx, nil, manifest.DownloadURL, manifest.ExpectedSha256, os.TempDir(), assetName)
		if dlErr != nil {
			ans := showMessageBox(0, "LiteMonitor 更新失败",
				fmt.Sprintf("下载或校验失败：%v\n\n是否在浏览器中打开下载页面？", dlErr),
				mbYesNo|mbIconWarning)
			if ans == idYes {
				target := manifest.HTMLURL
				if target == "" {
					target = GitHubBaseURL + "/releases"
				}
				openURL(target)
			}
			return
		}
		if applyErr := ApplyUpdateAndRestart(newPath); applyErr != nil {
			ans := showMessageBox(0, "LiteMonitor 更新失败",
				fmt.Sprintf("替换程序失败：%v\n\n是否在浏览器中打开下载页面？", applyErr),
				mbYesNo|mbIconWarning)
			if ans == idYes {
				target := manifest.HTMLURL
				if target == "" {
					target = GitHubBaseURL + "/releases"
				}
				openURL(target)
			}
			return
		}
		_, _, _ = procPostMessageW.Call(a.hwnd, wmRequestExit, 0, 0)
	}()
}

func (a *App) startSamplerLoop() {
	a.stopCh = make(chan struct{})
	if a.wakeSampleCh == nil {
		a.wakeSampleCh = make(chan struct{}, 1)
	}
	if a.intervalCh == nil {
		a.intervalCh = make(chan time.Duration, 1)
	}
	// Capture PollIntervalMs on the calling UI thread to avoid racing with applyPollInterval.
	initialInterval := time.Duration(NormalizePollIntervalMs(a.cfg.PollIntervalMs)) * time.Millisecond
	a.mu.Lock()
	a.lastUpdateCheckAt = a.cfg.LastUpdateCheck
	a.mu.Unlock()

	a.wg.Add(1)
	go func(interval time.Duration) {
		defer a.wg.Done()
		sampleAndNotify := func() {
			m := a.sampler.Sample()
			a.mu.Lock()
			a.metrics = m
			a.mu.Unlock()
			_, _, _ = procPostMessageW.Call(a.hwnd, wmMetricsUpdated, 0, 0)
		}

		// Initial immediate sample (primes CPU/net baselines).
		sampleAndNotify()

		ticker := time.NewTicker(interval)
		defer ticker.Stop()

		runWakeFollowup := func() bool {
			// Re-prime immediately on unlock/wake, then fetch a quick live sample 350ms later
			// so users on slower poll intervals (e.g. 5s) don't sit on 0%/0B/s after waking.
			sampleAndNotify()
			wakeFollowup := time.NewTimer(350 * time.Millisecond)
			defer wakeFollowup.Stop()
			select {
			case <-a.stopCh:
				return false
			case d := <-a.intervalCh:
				interval = d
				ticker.Reset(interval)
			case <-wakeFollowup.C:
				if !a.samplingPaused.Load() {
					sampleAndNotify()
				}
			}
			return true
		}

		for {
			if a.samplingPaused.Load() {
				ticker.Stop()
				// Sleep cleanly with zero wakeups while locked, suspended, or display is off.
				for a.samplingPaused.Load() {
					select {
					case <-a.stopCh:
						return
					case d := <-a.intervalCh:
						interval = d
					case <-a.wakeSampleCh:
					}
				}
				a.wakeReprimeNeeded.Store(false)
				if !runWakeFollowup() {
					return
				}
				ticker.Reset(interval)
				continue
			}

			select {
			case <-a.stopCh:
				return
			case d := <-a.intervalCh:
				interval = d
				ticker.Reset(interval)
			case <-a.wakeSampleCh:
				if a.samplingPaused.Load() {
					continue
				}
				if a.wakeReprimeNeeded.Swap(false) {
					if !runWakeFollowup() {
						return
					}
					ticker.Reset(interval)
				} else {
					sampleAndNotify()
				}
			case <-ticker.C:
				if a.samplingPaused.Load() {
					continue
				}
				if a.wakeReprimeNeeded.Swap(false) {
					if !runWakeFollowup() {
						return
					}
					continue
				}
				sampleAndNotify()

				// Periodic 24h silent update check for multi-day uptime (1h retry backoff on failure).
				a.mu.Lock()
				lastOK := a.lastUpdateCheckAt
				lastTry := a.lastUpdateAttemptAt
				a.mu.Unlock()
				okDue := lastOK == 0 || time.Since(time.Unix(lastOK, 0)) >= periodicUpdateCheckInterval
				tryDue := lastTry == 0 || time.Since(time.Unix(lastTry, 0)) >= updateCheckRetryInterval
				if okDue && tryDue {
					a.triggerUpdateCheck(true)
				}
			}
		}
	}(initialInterval)
}

func wndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	a := activeApp
	if a == nil {
		r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
		return r
	}

	if a.taskbarCreated != 0 && msg == a.taskbarCreated {
		if a.tray != nil {
			a.tray.added = false
			a.tray.lastTip = ""
			a.tray.Add("LiteMonitor")
		}
		a.applyExStyles()
		if a.session != nil {
			act := a.session.OnDisplayOrWorkAreaChange(a.winW, a.winH, enumMonitors(), a.cfg.SnapToEdge, snapDistancePx)
			a.applyPlacementAction(act)
		}
		a.armSettleTimer()
		return 0
	}

	switch msg {
	case wmMetricsUpdated:
		a.syncFullscreenVisibility()
		a.repaint()
		return 0

	case wmUpdateCheckDone:
		a.mu.Lock()
		checkedAt := a.pendingUpdateCheckedAt
		a.mu.Unlock()
		if checkedAt > 0 {
			a.cfg.LastUpdateCheck = checkedAt
			_ = SaveConfig(a.cfg)
		}
		a.repaint()
		if procInvalidateRect.Find() == nil {
			_, _, _ = procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0

	case wmRequestExit:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0

	case wmTrayCallback:
		ev := uint32(lParam & 0xFFFF)
		switch ev {
		case wmRButtonUp:
			cmd := a.showContextMenu(hwnd)
			if cmd != 0 {
				a.handleCommand(cmd)
			}
		case wmLButtonDblClk:
			openTaskManager()
		}
		return 0

	case wmLButtonDown:
		var pt point
		_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
		var rc Rect
		r1, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		if r1 == 0 || !IsValidWindowRect(rc, isIconic(hwnd)) {
			return 0
		}
		a.dragging = true
		a.dragMoved = false
		a.dragStartPt = pt
		a.dragWinPos = point{X: rc.Left, Y: rc.Top}
		_, _, _ = procSetCapture.Call(hwnd)
		return 0

	case wmMouseMove:
		if !a.trackingMouse {
			tme := trackMouseEventStruct{
				CbSize:    uint32(unsafe.Sizeof(trackMouseEventStruct{})),
				DwFlags:   tmeLeave,
				HwndTrack: hwnd,
			}
			r1, _, _ := procTrackMouseEvent.Call(uintptr(unsafe.Pointer(&tme)))
			if r1 != 0 {
				a.trackingMouse = true
			}
		}
		if a.dragging {
			if a.cfg.Locked {
				return 0
			}
			var pt point
			_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
			dx := pt.X - a.dragStartPt.X
			dy := pt.Y - a.dragStartPt.Y
			if !a.dragMoved && (absInt32(dx) >= 4 || absInt32(dy) >= 4) {
				a.dragMoved = true
				if a.hoverRow != -1 {
					a.hoverRow = -1
					a.repaint()
				}
				if a.popup != nil {
					a.popup.Close()
				}
			}
			if a.dragMoved {
				nx := a.dragWinPos.X + dx
				ny := a.dragWinPos.Y + dy
				a.applyWindowPos(nx, ny, 0, 0, false)
			}
			return 0
		}
		clientX := int32(int16(lParam & 0xFFFF))
		clientY := int32(int16((lParam >> 16) & 0xFFFF))
		newHover := HitTestRowXY(clientX, clientY, a.winW, a.winH, a.dpi, a.cfg.ScalePercent)
		if newHover != a.hoverRow {
			a.hoverRow = newHover
			a.repaint()
		}
		if newHover >= 0 && !a.cfg.ClickThrough {
			_, _, _ = procSetCursor.Call(a.cursorHand)
		} else {
			_, _, _ = procSetCursor.Call(a.cursorArrow)
		}
		return 0

	case wmMouseLeave:
		a.trackingMouse = false
		if a.hoverRow != -1 {
			a.hoverRow = -1
			a.repaint()
		}
		return 0

	case wmSetCursor:
		if (lParam & 0xFFFF) == 1 { // HTCLIENT
			if !a.dragging && a.hoverRow >= 0 && !a.cfg.ClickThrough {
				_, _, _ = procSetCursor.Call(a.cursorHand)
			} else {
				_, _, _ = procSetCursor.Call(a.cursorArrow)
			}
			return 1
		}

	case wmCaptureChanged:
		wasMoved := a.dragging && a.dragMoved
		a.dragging = false
		a.dragMoved = false
		if wasMoved && !a.cfg.Locked && a.session != nil {
			monitors := enumMonitors()
			if x, y, _, _, ok := ResolvePlacement(a.session.Anchor, a.winW, a.winH, monitors, a.cfg.SnapToEdge, snapDistancePx); ok {
				a.applyWindowPos(x, y, a.winW, a.winH, a.cfg.AlwaysOnTop)
			}
		}
		return 0

	case wmLButtonUp:
		if !a.dragging {
			return 0
		}
		wasDrag := a.dragMoved
		a.dragging = false
		a.dragMoved = false
		_, _, _ = procReleaseCapture.Call()
		if wasDrag && !a.cfg.Locked {
			var rc Rect
			r1, _, _ := procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			if r1 != 0 && IsValidWindowRect(rc, isIconic(hwnd)) {
				monitors := enumMonitors()
				if a.session != nil && len(monitors) > 0 {
					act := a.session.CommitDrag(rc.Left, rc.Top, a.winW, a.winH, monitors, a.cfg.SnapToEdge, snapDistancePx)
					a.applyPlacementAction(act)
				}
			}
			return 0
		}
		clientX := int32(int16(lParam & 0xFFFF))
		clientY := int32(int16((lParam >> 16) & 0xFFFF))
		switch HitTestRowXY(clientX, clientY, a.winW, a.winH, a.dpi, a.cfg.ScalePercent) {
		case 0:
			if a.popup != nil {
				a.popup.OpenOrToggle(DetailCPU)
			}
		case 1:
			if a.popup != nil {
				a.popup.OpenOrToggle(DetailGPU)
			}
		case 2:
			if a.popup != nil {
				a.popup.OpenOrToggle(DetailMem)
			}
		case 3, 4:
			if a.popup != nil {
				a.popup.OpenOrToggle(DetailNet)
			}
		}
		return 0

	case wmLButtonDblClk:
		if a.popup != nil {
			a.popup.Close()
		}
		openTaskManager()
		return 0

	case wmRButtonUp:
		cmd := a.showContextMenu(hwnd)
		if cmd != 0 {
			a.handleCommand(cmd)
		}
		return 0

	case wmWtsSessionChange:
		if a.session != nil {
			switch wParam {
			case wtsSessionLock:
				act := a.session.OnLock()
				a.syncSamplingPowerState()
				a.applyPlacementAction(act)
			case wtsSessionUnlock:
				dpiChanged := a.syncWindowDPIFromOS()
				act := a.session.OnUnlock(a.winW, a.winH, enumMonitors(), a.cfg.SnapToEdge, snapDistancePx)
				a.syncSamplingPowerState()
				a.applyPlacementAction(act)
				if dpiChanged {
					a.invalidateRenderCache()
					a.repaint()
				}
			}
		}
		return 0

	case wmPowerBroadcast:
		if a.session != nil {
			switch wParam {
			case pbtApmSuspend:
				act := a.session.OnSuspend()
				a.syncSamplingPowerState()
				a.applyPlacementAction(act)
			case pbtApmResumeAutomatic, pbtApmResumeSuspend:
				dpiChanged := a.syncWindowDPIFromOS()
				act := a.session.OnResume(a.winW, a.winH, enumMonitors(), a.cfg.SnapToEdge, snapDistancePx)
				a.syncSamplingPowerState()
				a.applyPlacementAction(act)
				if dpiChanged {
					a.invalidateRenderCache()
					a.repaint()
				}
			case pbtPowerSettingChange:
				if on, ok := parseConsoleDisplayPowerSetting(lParam); ok {
					dpiChanged := false
					if on {
						dpiChanged = a.syncWindowDPIFromOS()
					}
					act := a.session.OnDisplayPower(on, a.winW, a.winH, enumMonitors(), a.cfg.SnapToEdge, snapDistancePx)
					a.syncSamplingPowerState()
					a.applyPlacementAction(act)
					if dpiChanged {
						a.invalidateRenderCache()
						a.repaint()
					}
				}
			}
		}
		return 1

	case wmSettingChange:
		if wParam == spiSetWorkArea && a.session != nil {
			act := a.session.OnDisplayOrWorkAreaChange(a.winW, a.winH, enumMonitors(), a.cfg.SnapToEdge, snapDistancePx)
			a.applyPlacementAction(act)
		}
		return 0

	case wmDPIChanged:
		newDPI := uint32(wParam & 0xFFFF)
		if newDPI > 0 {
			a.dpi = newDPI
			a.winW, a.winH = scaledSize(newDPI, a.cfg.ScalePercent, a.cfg.FontScalePercent)
		}
		if a.dragging && !a.cfg.Locked {
			if lParam != 0 {
				var suggested Rect
				_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&suggested)), lParam, unsafe.Sizeof(suggested))
				a.applyWindowPos(suggested.Left, suggested.Top, a.winW, a.winH, false)
				a.dragWinPos = point{X: suggested.Left, Y: suggested.Top}
				_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&a.dragStartPt)))
			}
			if a.session != nil {
				_ = a.session.OnDPIChanged(true, a.winW, a.winH, nil, a.cfg.SnapToEdge, snapDistancePx)
			}
		} else if a.session != nil {
			act := a.session.OnDPIChanged(false, a.winW, a.winH, enumMonitors(), a.cfg.SnapToEdge, snapDistancePx)
			a.applyPlacementAction(act)
		}
		a.repaint()
		a.repaintPopupIfOpen()
		return 0

	case wmDisplayChange:
		if a.session != nil {
			monitors := enumMonitors()
			if a.cfg.HasPos && a.cfg.AnchorMonitor == "" && !a.session.Locked && !a.session.Suspended && !a.session.DisplayOff {
				a.tryCompleteLegacyMigration(monitors)
			}
			act := a.session.OnDisplayOrWorkAreaChange(a.winW, a.winH, monitors, a.cfg.SnapToEdge, snapDistancePx)
			a.applyPlacementAction(act)
		}
		return 0

	case wmTimer:
		if wParam == timerIDSettle {
			a.killSettleTimer()
			if !a.dragging && a.session != nil {
				dpiChanged := a.syncWindowDPIFromOS()
				monitors := enumMonitors()
				if a.cfg.HasPos && a.cfg.AnchorMonitor == "" && !a.session.Locked && !a.session.Suspended && !a.session.DisplayOff {
					a.tryCompleteLegacyMigration(monitors)
				}
				act := a.session.OnSettleTick(a.winW, a.winH, monitors, a.cfg.SnapToEdge, snapDistancePx)
				a.applyPlacementAction(act)
				if act.ShouldApply || dpiChanged {
					a.repaint()
				}
			}
		}
		return 0

	case wmDestroy:
		a.killSettleTimer()
		if a.wtsRegistered && procWTSUnRegisterSessionNotify.Find() == nil {
			_, _, _ = procWTSUnRegisterSessionNotify.Call(hwnd)
			a.wtsRegistered = false
		}
		if a.powerNotifyHandle != 0 && procUnregisterPowerSettingNotify.Find() == nil {
			_, _, _ = procUnregisterPowerSettingNotify.Call(a.powerNotifyHandle)
			a.powerNotifyHandle = 0
		}
		if a.popup != nil {
			a.popup.Destroy()
			a.popup = nil
		}
		if a.stopCh != nil {
			close(a.stopCh)
			a.wg.Wait()
			a.stopCh = nil
		}
		if a.tray != nil {
			a.tray.Remove()
		}
		if a.sampler != nil {
			a.sampler.Close()
		}
		a.fonts.Destroy()
		a.surface.Destroy()
		_ = SaveConfig(a.cfg)
		_, _, _ = procPostQuitMessage.Call(0)
		return 0
	}

	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func runApp() error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	cleanupOldBinary()
	enableDPIAwareness()
	_, ok := acquireSingleInstance()
	if !ok {
		return nil
	}

	cfg := LoadConfig()
	sampler := NewSampler()

	dpi := getSystemDPI()
	winW, winH := scaledSize(dpi, cfg.ScalePercent, cfg.FontScalePercent)

	cursor, _, _ := procLoadCursorW.Call(0, idcArrow)
	handCursor, _, _ := procLoadCursorW.Call(0, idcHand)

	app := &App{
		cfg:         cfg,
		sampler:     sampler,
		dpi:         dpi,
		winW:        winW,
		winH:        winH,
		hoverRow:    -1,
		cursorArrow: cursor,
		cursorHand:  handCursor,
	}
	activeApp = app

	tbMsg, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tbID, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(tbMsg)))
	app.taskbarCreated = uint32(tbID)

	hInst, _, _ := procGetModuleHandleW.Call(0)
	clsName, _ := syscall.UTF16PtrFromString("LiteMonitorFloatingWnd")
	winTitle, _ := syscall.UTF16PtrFromString("LiteMonitor")

	wc := wndClassExW{
		CbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		Style:         csDblClks,
		LpfnWndProc:   syscall.NewCallback(wndProc),
		HInstance:     hInst,
		HCursor:       cursor,
		LpszClassName: clsName,
	}
	if atom, _, lastErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		sampler.Close()
		return fmt.Errorf("RegisterClassExW failed: %v", lastErr)
	}

	exStyle := uint32(wsExLayered | wsExToolWindow | wsExNoActivate)
	if cfg.AlwaysOnTop {
		exStyle |= wsExTopmost
	}
	if cfg.ClickThrough {
		exStyle |= wsExTransparent
	}

	monitors := enumMonitors()
	fallbackWork := getPrimaryWorkArea()
	initX, initY, initAnchor, shouldCommit := resolveStartupPlacement(cfg, winW, winH, monitors, fallbackWork)
	app.session = NewPlacementSession(initAnchor)

	hwnd, _, lastErr := procCreateWindowExW.Call(
		uintptr(exStyle),
		uintptr(unsafe.Pointer(clsName)),
		uintptr(unsafe.Pointer(winTitle)),
		wsPopup,
		uintptr(initX), uintptr(initY),
		uintptr(winW), uintptr(winH),
		0, 0, hInst, 0,
	)
	if hwnd == 0 {
		sampler.Close()
		return fmt.Errorf("CreateWindowExW failed: %v", lastErr)
	}
	app.hwnd = hwnd
	actualDPI := getWindowDPI(hwnd)
	app.dpi = actualDPI
	if actualDPI != dpi {
		app.winW, app.winH = scaledSize(actualDPI, app.cfg.ScalePercent, app.cfg.FontScalePercent)
		monitors = enumMonitors()
		rx, ry, rAnchor, rCommit := resolveStartupPlacement(cfg, app.winW, app.winH, monitors, getPrimaryWorkArea())
		app.session.Anchor = rAnchor
		shouldCommit = rCommit
		if !shouldCommit {
			app.applyWindowPos(rx, ry, app.winW, app.winH, false)
		}
	}
	if shouldCommit {
		app.commitAnchor(app.session.Anchor)
	}

	if procWTSRegisterSessionNotify.Find() == nil {
		if r1, _, _ := procWTSRegisterSessionNotify.Call(hwnd, notifyForThisSession); r1 != 0 {
			app.wtsRegistered = true
		}
	}
	if procRegisterPowerSettingNotify.Find() == nil {
		hPower, _, _ := procRegisterPowerSettingNotify.Call(
			hwnd,
			uintptr(unsafe.Pointer(&guidConsoleDisplayState)),
			deviceNotifyWindowHandle,
		)
		app.powerNotifyHandle = hPower
	}

	app.tray = NewTrayManager(hwnd)
	app.tray.Add("LiteMonitor")
	app.popup = NewDetailPopup(app, sampler)

	app.repaint()
	_, _, _ = procShowWindow.Call(hwnd, swShowNoActivate)
	zOrder := hwndNoTopmost
	if cfg.AlwaysOnTop {
		zOrder = hwndTopmost
	}
	_, _, _ = procSetWindowPos.Call(hwnd, zOrder, 0, 0, 0, 0, swpNoMove|swpNoSize|swpNoActivate|swpShowWindow)
	app.startSamplerLoop()
	if cfg.LastUpdateCheck == 0 || time.Since(time.Unix(cfg.LastUpdateCheck, 0)) >= 12*time.Hour {
		app.triggerUpdateCheck(true)
	}

	var msg msgStruct
	for {
		r1, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r1) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
	return nil
}
