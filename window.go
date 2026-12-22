package main

import (
	"context"
	"fmt"
	"os"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmDestroy        = 0x0002
	wmDisplayChange  = 0x007E
	wmLButtonDown    = 0x0201
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmMouseMove      = 0x0200
	wmMouseLeave     = 0x02A3
	wmSetCursor      = 0x0020
	wmDPIChanged     = 0x02E0
	wmMetricsUpdated = 0x8000 + 1 // WM_APP + 1
	wmRequestExit    = 0x8000 + 2 // WM_APP + 2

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
	idcArrow                = 32512
	idcHand                 = 32649
	snapDistancePx          = 16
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

var (
	procRegisterClassExW        = modUser32.NewProc("RegisterClassExW")
	procCreateWindowExW         = modUser32.NewProc("CreateWindowExW")
	procShowWindow              = modUser32.NewProc("ShowWindow")
	procDestroyWindow           = modUser32.NewProc("DestroyWindow")
	procDefWindowProcW          = modUser32.NewProc("DefWindowProcW")
	procGetMessageW             = modUser32.NewProc("GetMessageW")
	procTranslateMessage        = modUser32.NewProc("TranslateMessage")
	procDispatchMessageW        = modUser32.NewProc("DispatchMessageW")
	procPostQuitMessage         = modUser32.NewProc("PostQuitMessage")
	procLoadCursorW             = modUser32.NewProc("LoadCursorW")
	procSetCursor               = modUser32.NewProc("SetCursor")
	procTrackMouseEvent         = modUser32.NewProc("TrackMouseEvent")
	procSetWindowPos            = modUser32.NewProc("SetWindowPos")
	procGetWindowRect           = modUser32.NewProc("GetWindowRect")
	procGetWindowLongPtrW       = modUser32.NewProc("GetWindowLongPtrW")
	procSetWindowLongPtrW       = modUser32.NewProc("SetWindowLongPtrW")
	procSetCapture              = modUser32.NewProc("SetCapture")
	procReleaseCapture          = modUser32.NewProc("ReleaseCapture")
	procGetDpiForWindow         = modUser32.NewProc("GetDpiForWindow")
	procGetDpiForSystem         = modUser32.NewProc("GetDpiForSystem")
	procMonitorFromPoint        = modUser32.NewProc("MonitorFromPoint")
	procMonitorFromWindow       = modUser32.NewProc("MonitorFromWindow")
	procGetMonitorInfoW         = modUser32.NewProc("GetMonitorInfoW")
	procRegisterWindowMessageW  = modUser32.NewProc("RegisterWindowMessageW")
	procSetProcessDpiAwareCtx   = modUser32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware      = modUser32.NewProc("SetProcessDPIAware")
	procGetModuleHandleW        = modKernel32.NewProc("GetModuleHandleW")
	procCreateMutexW            = modKernel32.NewProc("CreateMutexW")
	procRtlMoveMemory           = modKernel32.NewProc("RtlMoveMemory")
	procShellExecuteW           = modShell32.NewProc("ShellExecuteW")
)

type App struct {
	hwnd           uintptr
	cfg            Config
	sampler        *Sampler
	tray           *TrayManager
	popup          *DetailPopup
	dpi            uint32
	winW           int32
	winH           int32
	taskbarCreated uint32

	dragging      bool
	dragMoved     bool
	dragStartPt   point
	dragWinPos    point
	hoverRow      int
	trackingMouse bool
	cursorArrow   uintptr
	cursorHand    uintptr

	mu               sync.Mutex
	metrics          Metrics
	checkingUpdate   bool
	pendingUpdateTag string

	stopCh chan struct{}
	wg     sync.WaitGroup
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

func (a *App) defaultPosition() (int32, int32) {
	work := getPrimaryWorkArea()
	x := work.Right - a.winW - 8
	y := work.Top + (work.Bottom-work.Top)/2 - a.winH/2
	return SnapAndClamp(x, y, a.winW, a.winH, work, false, 0)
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

func (a *App) moveWindow(x, y int32) {
	a.cfg.X = x
	a.cfg.Y = y
	a.cfg.HasPos = true
	_, _, _ = procSetWindowPos.Call(
		a.hwnd,
		0,
		uintptr(x), uintptr(y),
		0, 0,
		swpNoSize|swpNoZOrder|swpNoActivate,
	)
}

func (a *App) activeRow() int {
	if a.popup == nil || !a.popup.IsVisible() {
		return -1
	}
	return detailKindToMainRow(a.popup.ActiveKind())
}

func (a *App) repaint() {
	a.mu.Lock()
	m := a.metrics
	a.mu.Unlock()
	_ = renderWindow(a.hwnd, a.winW, a.winH, a.dpi, a.cfg.ScalePercent, a.cfg.FontScalePercent, a.cfg.Theme, m, a.cfg.Opacity, a.hoverRow, a.activeRow())
	if a.tray != nil {
		tip := fmt.Sprintf("LiteMonitor v%s | CPU %s | GPU %s | 内存 %s",
			AppVersion, FormatPercent(m.CPU), FormatPercent(m.GPU), FormatPercent(m.Mem))
		a.mu.Lock()
		pending := a.pendingUpdateTag
		a.mu.Unlock()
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
	_, _, _ = procGetWindowRect.Call(a.hwnd, uintptr(unsafe.Pointer(&rc)))
	work := getWindowWorkArea(a.hwnd)
	newW, newH := scaledSize(a.dpi, a.cfg.ScalePercent, a.cfg.FontScalePercent)
	nx, ny := ResizeAnchor(rc, newW, newH, work, a.cfg.SnapToEdge, snapDistancePx)
	a.winW, a.winH = newW, newH
	a.cfg.X = nx
	a.cfg.Y = ny
	a.cfg.HasPos = true
	_, _, _ = procSetWindowPos.Call(
		a.hwnd,
		0,
		uintptr(nx), uintptr(ny),
		uintptr(newW), uintptr(newH),
		swpNoZOrder|swpNoActivate,
	)
	a.repaint()
	a.repaintPopupIfOpen()
	_ = SaveConfig(a.cfg)
}

func (a *App) applyScale(percent int) {
	a.cfg.ScalePercent = NormalizeScalePercent(percent)
	a.resizeAndSync()
}

func (a *App) applyFontScale(percent int) {
	a.cfg.FontScalePercent = NormalizeFontScalePercent(percent)
	a.resizeAndSync()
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
	case cmdTaskMgr:
		openTaskManager()
	case cmdResetPos:
		x, y := a.defaultPosition()
		a.moveWindow(x, y)
		a.repaintPopupIfOpen()
		_ = SaveConfig(a.cfg)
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

		a.mu.Lock()
		if hasUpdate {
			a.pendingUpdateTag = manifest.TagName
		} else {
			a.pendingUpdateTag = ""
		}
		a.cfg.LastUpdateCheck = time.Now().Unix()
		cfgSnap := a.cfg
		a.mu.Unlock()
		_ = SaveConfig(cfgSnap)
		_, _, _ = procPostMessageW.Call(a.hwnd, wmMetricsUpdated, 0, 0)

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
	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		// Initial immediate sample (primes CPU/net baselines).
		first := a.sampler.Sample()
		a.mu.Lock()
		a.metrics = first
		a.mu.Unlock()
		_, _, _ = procPostMessageW.Call(a.hwnd, wmMetricsUpdated, 0, 0)

		interval := time.Duration(a.cfg.PollIntervalMs) * time.Millisecond
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-a.stopCh:
				return
			case <-ticker.C:
				m := a.sampler.Sample()
				a.mu.Lock()
				a.metrics = m
				a.mu.Unlock()
				_, _, _ = procPostMessageW.Call(a.hwnd, wmMetricsUpdated, 0, 0)
			}
		}
	}()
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
			a.tray.Add("LiteMonitor")
		}
		return 0
	}

	switch msg {
	case wmMetricsUpdated:
		a.repaint()
		return 0

	case wmRequestExit:
		_, _, _ = procDestroyWindow.Call(hwnd)
		return 0

	case wmTrayCallback:
		ev := uint32(lParam & 0xFFFF)
		switch ev {
		case wmRButtonUp:
			cmd := a.tray.ShowMenu(hwnd, a.cfg, a.getPendingUpdateTag())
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
		_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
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
				_, _, _ = procSetWindowPos.Call(
					hwnd, 0,
					uintptr(nx), uintptr(ny), 0, 0,
					swpNoSize|swpNoZOrder|swpNoActivate,
				)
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

	case wmLButtonUp:
		if !a.dragging {
			return 0
		}
		wasDrag := a.dragMoved
		a.dragging = false
		a.dragMoved = false
		_, _, _ = procReleaseCapture.Call()
		if wasDrag {
			var rc Rect
			_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
			work := getWindowWorkArea(hwnd)
			x, y := SnapAndClamp(rc.Left, rc.Top, a.winW, a.winH, work, a.cfg.SnapToEdge, snapDistancePx)
			a.moveWindow(x, y)
			_ = SaveConfig(a.cfg)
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
		cmd := a.tray.ShowMenu(hwnd, a.cfg, a.getPendingUpdateTag())
		if cmd != 0 {
			a.handleCommand(cmd)
		}
		return 0

	case wmDPIChanged:
		newDPI := uint32(wParam & 0xFFFF)
		if newDPI > 0 {
			a.dpi = newDPI
			a.winW, a.winH = scaledSize(newDPI, a.cfg.ScalePercent, a.cfg.FontScalePercent)
		}
		if lParam != 0 {
			var suggested Rect
			_, _, _ = procRtlMoveMemory.Call(uintptr(unsafe.Pointer(&suggested)), lParam, unsafe.Sizeof(suggested))
			_, _, _ = procSetWindowPos.Call(
				hwnd, 0,
				uintptr(suggested.Left), uintptr(suggested.Top),
				uintptr(a.winW), uintptr(a.winH),
				swpNoZOrder|swpNoActivate,
			)
		}
		a.repaint()
		a.repaintPopupIfOpen()
		return 0

	case wmDisplayChange:
		work := getWindowWorkArea(hwnd)
		var rc Rect
		_, _, _ = procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
		x, y := SnapAndClamp(rc.Left, rc.Top, a.winW, a.winH, work, a.cfg.SnapToEdge, snapDistancePx)
		a.moveWindow(x, y)
		a.repaintPopupIfOpen()
		_ = SaveConfig(a.cfg)
		return 0

	case wmDestroy:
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

	var initX, initY int32
	if cfg.HasPos {
		work := getPrimaryWorkArea()
		initX, initY = SnapAndClamp(cfg.X, cfg.Y, winW, winH, work, cfg.SnapToEdge, snapDistancePx)
	} else {
		initX, initY = app.defaultPosition()
	}
	app.cfg.X = initX
	app.cfg.Y = initY
	app.cfg.HasPos = true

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
	app.dpi = getWindowDPI(hwnd)
	app.winW, app.winH = scaledSize(app.dpi, app.cfg.ScalePercent, app.cfg.FontScalePercent)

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
