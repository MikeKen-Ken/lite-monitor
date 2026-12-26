package main

import (
	"fmt"
	"syscall"
	"time"
	"unsafe"
)

const (
	wmTrayCallback = 0x8000 + 10 // WM_APP + 10

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfSeparator = 0x00000800
	mfPopup     = 0x00000010
	mfChecked   = 0x00000008

	tpmRightButton = 0x0002
	tpmBottomAlign = 0x0020
	tpmReturnCmd   = 0x0100
	tpmNonotify    = 0x0080

	cmdAlwaysOnTop      = 1001
	cmdLocked           = 1002
	cmdClickThrough     = 1003
	cmdSnapToEdge       = 1004
	cmdHideOnFullscreen = 1005
	cmdOpacity100       = 1010
	cmdOpacity90    = 1011
	cmdOpacity80    = 1012
	cmdOpacity65    = 1013
	cmdOpacity50    = 1014
	cmdScale70       = 1029
	cmdScale80       = 1030
	cmdScale90       = 1031
	cmdScale100      = 1032
	cmdScale115      = 1033
	cmdScale130      = 1034
	cmdScale150      = 1035
	cmdFontScale85   = 1050
	cmdFontScale100  = 1051
	cmdFontScale110  = 1052
	cmdFontScale120  = 1053
	cmdFontScale135  = 1054
	cmdThemeObsidian = 1040
	cmdThemeSlate    = 1041
	cmdThemeMidnight = 1042
	cmdThemeLight    = 1043
	cmdPoll500       = 1060
	cmdPoll1000      = 1061
	cmdPoll2000      = 1062
	cmdPoll5000      = 1063
	cmdTaskMgr       = 1020
	cmdResetPos     = 1021
	cmdAutoStart    = 1022
	cmdCheckUpdate  = 1023
	cmdExit         = 1099
)

type notifyIconDataW struct {
	CbSize           uint32
	HWnd             uintptr
	UID              uint32
	UFlags           uint32
	UCallbackMessage uint32
	HIcon            uintptr
	SzTip            [128]uint16
	DwState          uint32
	DwStateMask      uint32
	SzInfo           [256]uint16
	UVersion         uint32
	SzInfoTitle      [64]uint16
	DwInfoFlags      uint32
	GuidItem         [16]byte
	HBalloonIcon     uintptr
}

type iconInfo struct {
	FIcon    int32
	XHotspot uint32
	YHotspot uint32
	HbmMask  uintptr
	HbmColor uintptr
}

var (
	modShell32 = syscall.NewLazyDLL("shell32.dll")

	procShellNotifyIconW   = modShell32.NewProc("Shell_NotifyIconW")
	procCreateIconIndirect = modUser32.NewProc("CreateIconIndirect")
	procDestroyIcon        = modUser32.NewProc("DestroyIcon")
	procCreateBitmap       = modGdi32.NewProc("CreateBitmap")
	procCreatePopupMenu    = modUser32.NewProc("CreatePopupMenu")
	procDestroyMenu        = modUser32.NewProc("DestroyMenu")
	procAppendMenuW        = modUser32.NewProc("AppendMenuW")
	procTrackPopupMenuEx   = modUser32.NewProc("TrackPopupMenuEx")
	procGetCursorPos       = modUser32.NewProc("GetCursorPos")
	procSetForegroundWin   = modUser32.NewProc("SetForegroundWindow")
	procPostMessageW       = modUser32.NewProc("PostMessageW")
)

type TrayManager struct {
	hwnd           uintptr
	hIcon          uintptr
	added          bool
	lastTip        string
	lastAddAttempt time.Time
}

func createTrayIcon() (uintptr, error) {
	const size = 32
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return 0, fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	memDC, hColor, px, err := createDIB(screenDC, size, size)
	if err != nil {
		return 0, err
	}
	defer procDeleteObject.Call(hColor)
	defer procDeleteDC.Call(memDC)

	// Rounded slate square with 3 green/orange/green metric bars.
	drawCardBackground(px, size, size, 7.0, 2.0, 0xFF5D6269, 0xFF393D42)
	drawBar := func(x0, y0, x1, y1 int, col uint32) {
		r, g, b, a := argbComponents(col)
		for y := y0; y < y1; y++ {
			for x := x0; x < x1; x++ {
				off := (y*size + x) * 4
				premulOver(px[off:off+4], r, g, b, a)
			}
		}
	}
	drawBar(6, 17, 11, 25, 0xFF6CE89E)
	drawBar(13, 10, 19, 25, 0xFFF7BC73)
	drawBar(21, 7, 26, 25, 0xFF6CE89E)

	maskBits := make([]byte, (size/8)*size)
	hMask, _, _ := procCreateBitmap.Call(size, size, 1, 1, uintptr(unsafe.Pointer(&maskBits[0])))
	if hMask == 0 {
		return 0, fmt.Errorf("CreateBitmap failed")
	}
	defer procDeleteObject.Call(hMask)

	ii := iconInfo{
		FIcon:    1,
		HbmMask:  hMask,
		HbmColor: hColor,
	}
	hIcon, _, _ := procCreateIconIndirect.Call(uintptr(unsafe.Pointer(&ii)))
	if hIcon == 0 {
		return 0, fmt.Errorf("CreateIconIndirect failed")
	}
	return hIcon, nil
}

func NewTrayManager(hwnd uintptr) *TrayManager {
	hIcon, _ := createTrayIcon()
	return &TrayManager{
		hwnd:  hwnd,
		hIcon: hIcon,
	}
}

func (t *TrayManager) Add(tip string) {
	if t == nil {
		return
	}
	t.lastAddAttempt = time.Now()
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = 1
	nid.UFlags = nifMessage | nifIcon | nifTip
	nid.UCallbackMessage = wmTrayCallback
	nid.HIcon = t.hIcon
	if tipUTF16, err := syscall.UTF16FromString(tip); err == nil {
		copy(nid.SzTip[:len(nid.SzTip)-1], tipUTF16)
	}
	r1, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	t.added = (r1 != 0)
	if t.added {
		t.lastTip = tip
	} else {
		t.lastTip = ""
	}
}

func (t *TrayManager) UpdateTip(tip string) {
	if t == nil {
		return
	}
	if !t.added {
		if t.lastAddAttempt.IsZero() || time.Since(t.lastAddAttempt) >= 10*time.Second {
			t.Add(tip)
		}
		return
	}
	if tip == t.lastTip {
		return
	}
	var nid notifyIconDataW
	nid.CbSize = uint32(unsafe.Sizeof(nid))
	nid.HWnd = t.hwnd
	nid.UID = 1
	nid.UFlags = nifTip
	if tipUTF16, err := syscall.UTF16FromString(tip); err == nil {
		copy(nid.SzTip[:len(nid.SzTip)-1], tipUTF16)
	}
	r1, _, _ := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
	if r1 != 0 {
		t.lastTip = tip
	}
}

func (t *TrayManager) Remove() {
	if t == nil {
		return
	}
	if t.added {
		var nid notifyIconDataW
		nid.CbSize = uint32(unsafe.Sizeof(nid))
		nid.HWnd = t.hwnd
		nid.UID = 1
		_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
		t.added = false
		t.lastTip = ""
	}
	if t.hIcon != 0 {
		_, _, _ = procDestroyIcon.Call(t.hIcon)
		t.hIcon = 0
	}
}

func appendMenuItem(menu uintptr, flags uint32, id uintptr, text string) bool {
	if flags == mfSeparator {
		r1, _, _ := procAppendMenuW.Call(menu, mfSeparator, 0, 0)
		return r1 != 0
	}
	p, err := syscall.UTF16PtrFromString(text)
	if err != nil {
		return false
	}
	r1, _, _ := procAppendMenuW.Call(menu, uintptr(flags), id, uintptr(unsafe.Pointer(p)))
	return r1 != 0
}

func checkedFlag(on bool) uint32 {
	if on {
		return mfString | mfChecked
	}
	return mfString
}

func (t *TrayManager) ShowMenu(hwnd uintptr, cfg Config, pendingUpdateTag string) uint32 {
	menu, _, _ := procCreatePopupMenu.Call()
	if menu == 0 {
		return 0
	}
	defer procDestroyMenu.Call(menu)

	sub, _, _ := procCreatePopupMenu.Call()
	if sub != 0 {
		appendMenuItem(sub, checkedFlag(cfg.Opacity >= 245), cmdOpacity100, "100%（不透明）")
		appendMenuItem(sub, checkedFlag(cfg.Opacity >= 218 && cfg.Opacity < 245), cmdOpacity90, "90%（默认推荐）")
		appendMenuItem(sub, checkedFlag(cfg.Opacity >= 190 && cfg.Opacity < 218), cmdOpacity80, "80%")
		appendMenuItem(sub, checkedFlag(cfg.Opacity >= 150 && cfg.Opacity < 190), cmdOpacity65, "65%")
		appendMenuItem(sub, checkedFlag(cfg.Opacity < 150), cmdOpacity50, "50%")
	}

	scaleSub, _, _ := procCreatePopupMenu.Call()
	if scaleSub != 0 {
		sp := NormalizeScalePercent(cfg.ScalePercent)
		presets := []struct {
			id      uintptr
			percent int
			label   string
		}{
			{cmdScale70, 70, "70%（极小）"},
			{cmdScale80, 80, "80%（紧凑）"},
			{cmdScale90, 90, "90%"},
			{cmdScale100, 100, "100%（默认）"},
			{cmdScale115, 115, "115%"},
			{cmdScale130, 130, "130%"},
			{cmdScale150, 150, "150%（大号）"},
		}
		matched := false
		for _, p := range presets {
			if sp == p.percent {
				matched = true
			}
			appendMenuItem(scaleSub, checkedFlag(sp == p.percent), p.id, p.label)
		}
		if !matched {
			appendMenuItem(scaleSub, mfSeparator, 0, "")
			appendMenuItem(scaleSub, mfString|mfChecked, 0, fmt.Sprintf("当前自定义 (%d%%)", sp))
		}
	}

	fontSub, _, _ := procCreatePopupMenu.Call()
	if fontSub != 0 {
		fp := NormalizeFontScalePercent(cfg.FontScalePercent)
		fontPresets := []struct {
			id      uintptr
			percent int
			label   string
		}{
			{cmdFontScale85, 85, "85%（小）"},
			{cmdFontScale100, 100, "100%（默认）"},
			{cmdFontScale110, 110, "110%（稍大）"},
			{cmdFontScale120, 120, "120%（大）"},
			{cmdFontScale135, 135, "135%（超大）"},
		}
		matchedFont := false
		for _, p := range fontPresets {
			if fp == p.percent {
				matchedFont = true
			}
			appendMenuItem(fontSub, checkedFlag(fp == p.percent), p.id, p.label)
		}
		if !matchedFont {
			appendMenuItem(fontSub, mfSeparator, 0, "")
			appendMenuItem(fontSub, mfString|mfChecked, 0, fmt.Sprintf("当前自定义 (%d%%)", fp))
		}
	}

	themeSub, _, _ := procCreatePopupMenu.Call()
	if themeSub != 0 {
		curTheme := NormalizeThemeID(cfg.Theme)
		appendMenuItem(themeSub, checkedFlag(curTheme == "obsidian"), cmdThemeObsidian, "深邃玻璃（默认）")
		appendMenuItem(themeSub, checkedFlag(curTheme == "slate"), cmdThemeSlate, "经典灰卡")
		appendMenuItem(themeSub, checkedFlag(curTheme == "midnight"), cmdThemeMidnight, "极夜纯黑")
		appendMenuItem(themeSub, checkedFlag(curTheme == "light"), cmdThemeLight, "浅色磨砂")
	}

	pollSub, _, _ := procCreatePopupMenu.Call()
	if pollSub != 0 {
		pm := NormalizePollIntervalMs(cfg.PollIntervalMs)
		pollPresets := []struct {
			id    uintptr
			ms    int
			label string
		}{
			{cmdPoll500, 500, "0.5 秒（高频）"},
			{cmdPoll1000, 1000, "1 秒（默认）"},
			{cmdPoll2000, 2000, "2 秒（省电）"},
			{cmdPoll5000, 5000, "5 秒（极省电）"},
		}
		matchedPoll := false
		for _, p := range pollPresets {
			if pm == p.ms {
				matchedPoll = true
			}
			appendMenuItem(pollSub, checkedFlag(pm == p.ms), p.id, p.label)
		}
		if !matchedPoll {
			appendMenuItem(pollSub, mfSeparator, 0, "")
			appendMenuItem(pollSub, mfString|mfChecked, 0, fmt.Sprintf("当前自定义 (%dms)", pm))
		}
	}

	appendMenuItem(menu, checkedFlag(cfg.AlwaysOnTop), cmdAlwaysOnTop, "总在最前")
	appendMenuItem(menu, checkedFlag(cfg.Locked), cmdLocked, "锁定位置")
	appendMenuItem(menu, checkedFlag(cfg.ClickThrough), cmdClickThrough, "鼠标穿透")
	appendMenuItem(menu, checkedFlag(cfg.SnapToEdge), cmdSnapToEdge, "贴边吸附")
	appendMenuItem(menu, checkedFlag(cfg.HideOnFullscreen), cmdHideOnFullscreen, "全屏自动隐藏")
	if sub != 0 {
		if !appendMenuItem(menu, mfPopup, sub, "透明度") {
			_, _, _ = procDestroyMenu.Call(sub)
		}
	}
	if scaleSub != 0 {
		if !appendMenuItem(menu, mfPopup, scaleSub, "大小") {
			_, _, _ = procDestroyMenu.Call(scaleSub)
		}
	}
	if fontSub != 0 {
		if !appendMenuItem(menu, mfPopup, fontSub, "字体大小") {
			_, _, _ = procDestroyMenu.Call(fontSub)
		}
	}
	if themeSub != 0 {
		if !appendMenuItem(menu, mfPopup, themeSub, "主题") {
			_, _, _ = procDestroyMenu.Call(themeSub)
		}
	}
	if pollSub != 0 {
		if !appendMenuItem(menu, mfPopup, pollSub, "刷新频率") {
			_, _, _ = procDestroyMenu.Call(pollSub)
		}
	}
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, cmdTaskMgr, "打开任务管理器")
	appendMenuItem(menu, mfString, cmdResetPos, "重置位置")
	updateLabel := "检查更新 (v" + AppVersion + ")"
	if pendingUpdateTag != "" {
		updateLabel = "检查更新 (发现新版本 " + pendingUpdateTag + ")"
	}
	appendMenuItem(menu, mfString, cmdCheckUpdate, updateLabel)
	appendMenuItem(menu, checkedFlag(IsAutoStartEnabled()), cmdAutoStart, "开机自启")
	appendMenuItem(menu, mfSeparator, 0, "")
	appendMenuItem(menu, mfString, cmdExit, "退出")

	var pt point
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	_, _, _ = procSetForegroundWin.Call(hwnd)
	cmd, _, _ := procTrackPopupMenuEx.Call(
		menu,
		tpmRightButton|tpmBottomAlign|tpmReturnCmd|tpmNonotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		hwnd,
		0,
	)
	_, _, _ = procPostMessageW.Call(hwnd, 0, 0, 0) // WM_NULL
	return uint32(cmd)
}
