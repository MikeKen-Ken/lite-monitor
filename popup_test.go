package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestPopupHitTestsAndPlacement(t *testing.T) {
	dpi := uint32(96)
	scalePct := 100
	w, h := popupScaledSize(dpi, scalePct, 100)
	if w != popupBaseWidth || h != popupBaseHeight {
		t.Fatalf("popupScaledSize(96, 100) = (%d,%d), want (%d,%d)", w, h, popupBaseWidth, popupBaseHeight)
	}

	lay := computePopupLayout(w, h, dpi, scalePct)

	// Close button
	cx := (lay.closeRC.Left + lay.closeRC.Right) / 2
	cy := (lay.closeRC.Top + lay.closeRC.Bottom) / 2
	if !PopupCloseHitTest(cx, cy, w, h, dpi, scalePct) {
		t.Fatalf("expected close button hit at (%d,%d)", cx, cy)
	}
	if PopupCloseHitTest(10, 10, w, h, dpi, scalePct) {
		t.Fatalf("unexpected close button hit at (10,10)")
	}

	// All 4 tabs
	for i, want := range popupTabOrder {
		rc := lay.tabRCs[i]
		tx := (rc.Left + rc.Right) / 2
		ty := (rc.Top + rc.Bottom) / 2
		if got := PopupTabHitTest(tx, ty, w, h, dpi, scalePct); got != want {
			t.Fatalf("tab %d hit = %v, want %v", i, got, want)
		}
		if i > 0 && rc.Left < lay.tabRCs[i-1].Right {
			t.Fatalf("tab %d overlaps tab %d", i, i-1)
		}
	}
	if got := PopupTabHitTest(w/2, 0, w, h, dpi, scalePct); got != DetailNone {
		t.Fatalf("outside tab hit = %v, want DetailNone", got)
	}

	// Process rows
	for i := 0; i < popupVisibleRows; i++ {
		rc := lay.procRowRect(i)
		rx := (rc.Left + rc.Right) / 2
		ry := (rc.Top + rc.Bottom) / 2
		if got := PopupProcRowHitTest(rx, ry, w, h, dpi, scalePct, popupVisibleRows); got != i {
			t.Fatalf("proc row %d hit = %d, want %d", i, got, i)
		}
	}
	if got := clampScrollOffset(-3, 20, popupVisibleRows); got != 0 {
		t.Fatalf("clampScrollOffset(-3) = %d, want 0", got)
	}
	if got := clampScrollOffset(50, 20, popupVisibleRows); got != 20-popupVisibleRows {
		t.Fatalf("clampScrollOffset(50) = %d, want %d", got, 20-popupVisibleRows)
	}
	if got := clampScrollOffset(5, 8, popupVisibleRows); got != 0 {
		t.Fatalf("clampScrollOffset(5, 8) = %d, want 0", got)
	}
	if got := PopupProcRowHitTest(w/2, lay.listRC.Top+5, w, h, dpi, scalePct, 0); got != -1 {
		t.Fatalf("empty list proc row hit = %d, want -1", got)
	}

	// Footer buttons
	ex := (lay.elevateRC.Left + lay.elevateRC.Right) / 2
	ey := (lay.elevateRC.Top + lay.elevateRC.Bottom) / 2
	if got := PopupFooterHitTest(ex, ey, w, h, dpi, scalePct, DetailCPU, false); got != popupFooterNone {
		t.Fatalf("CPU footer hit = %d, want none", got)
	}
	if got := PopupFooterHitTest(ex, ey, w, h, dpi, scalePct, DetailNet, false); got != popupFooterElevate {
		t.Fatalf("Net non-elevated elevate hit = %d, want %d", got, popupFooterElevate)
	}
	if got := PopupFooterHitTest(ex, ey, w, h, dpi, scalePct, DetailNet, true); got != popupFooterNone {
		t.Fatalf("Net elevated elevate hit = %d, want none", got)
	}
	rx := (lay.resMonBtnRC.Left + lay.resMonBtnRC.Right) / 2
	ry := (lay.resMonBtnRC.Top + lay.resMonBtnRC.Bottom) / 2
	if got := PopupFooterHitTest(rx, ry, w, h, dpi, scalePct, DetailNet, false); got != popupFooterResMon {
		t.Fatalf("Net resmon hit = %d, want %d", got, popupFooterResMon)
	}
	if got := PopupFooterHitTest(rx, ry, w, h, dpi, scalePct, DetailNet, true); got != popupFooterResMon {
		t.Fatalf("Net elevated resmon hit = %d, want %d", got, popupFooterResMon)
	}

	// Main card hit-test alignment with MainCardRowRect
	mw, mh := scaledSize(dpi, scalePct, 100)
	for row := 0; row < 5; row++ {
		rc := MainCardRowRect(row, mw, mh, dpi, scalePct)
		mx := (rc.Left + rc.Right) / 2
		my := (rc.Top + rc.Bottom) / 2
		if got := HitTestRow(my, mh, dpi, scalePct); got != row {
			t.Fatalf("HitTestRow(%d) = %d, want %d", my, got, row)
		}
		if got := HitTestRowXY(mx, my, mw, mh, dpi, scalePct); got != row {
			t.Fatalf("HitTestRowXY(%d,%d) = %d, want %d", mx, my, got, row)
		}
	}
	r2 := MainCardRowRect(2, mw, mh, dpi, scalePct)
	r3 := MainCardRowRect(3, mw, mh, dpi, scalePct)
	gapY := (r2.Bottom + r3.Top) / 2
	if got := HitTestRowXY(mw/2, gapY, mw, mh, dpi, scalePct); got != -1 {
		t.Fatalf("HitTestRowXY in divider gap = %d, want -1", got)
	}

	// PopupPlacement prefers left side, falls back to right when near left edge.
	work := Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080}
	px, _ := PopupPlacement(Rect{Left: 1750, Top: 300, Right: 1898, Bottom: 462}, w, h, work, 8)
	if px != 1750-w-8 {
		t.Fatalf("right-edge popup X = %d, want %d", px, 1750-w-8)
	}
	px, _ = PopupPlacement(Rect{Left: 10, Top: 300, Right: 158, Bottom: 462}, w, h, work, 8)
	if px != 158+8 {
		t.Fatalf("left-edge fallback popup X = %d, want %d", px, 158+8)
	}
}

func TestPopupFormattingHelpers(t *testing.T) {
	if got := formatGBPair(21474836480, 34359738368); got != "20.0 / 32.0 GB" {
		t.Errorf("formatGBPair = %q", got)
	}
	if got := formatGBPair(0, 0); got != "--" {
		t.Errorf("formatGBPair(0,0) = %q", got)
	}
	if got := formatNetProcSpeed(0, 0); got != "空闲" {
		t.Errorf("formatNetProcSpeed(0,0) = %q", got)
	}
	if got := formatNetProcSpeed(120*1024, 45*1024); got != "↑120K ↓45.0K" {
		t.Errorf("formatNetProcSpeed(120K,45K) = %q", got)
	}
	if got := formatConnSummary(12, 2); got != "TCP 12 · UDP 2" {
		t.Errorf("formatConnSummary(12,2) = %q", got)
	}
	if got := formatConnSummary(7, 0); got != "TCP 7" {
		t.Errorf("formatConnSummary(7,0) = %q", got)
	}
	if got := formatConnSummary(0, 3); got != "UDP 3" {
		t.Errorf("formatConnSummary(0,3) = %q", got)
	}
}

func TestRenderPopupVisuals(t *testing.T) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatalf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	dpi := uint32(144)
	w, h := popupScaledSize(dpi, 100, 100)

	canvasDC, canvasBmp, canvasPx, err := createDIB(screenDC, w, h)
	if err != nil {
		t.Fatalf("createDIB canvas: %v", err)
	}
	defer procDeleteObject.Call(canvasBmp)
	defer procDeleteDC.Call(canvasDC)
	oldC, _, _ := procSelectObject.Call(canvasDC, canvasBmp)
	defer procSelectObject.Call(canvasDC, oldC)

	maskDC, maskBmp, maskPx, err := createDIB(screenDC, w, h)
	if err != nil {
		t.Fatalf("createDIB mask: %v", err)
	}
	defer procDeleteObject.Call(maskBmp)
	defer procDeleteDC.Call(maskDC)
	oldM, _, _ := procSelectObject.Call(maskDC, maskBmp)
	defer procSelectObject.Call(maskDC, oldM)
	_, _, _ = procSetBkMode.Call(maskDC, transparent)
	_, _, _ = procSetTextColor.Call(maskDC, 0x00FFFFFF)

	hist := HistorySnapshot{
		CPU:     []int{14, 18, 22, 19, 25, 31, 28, 35, 29, 24, 21, 27, 34, 42, 38, 33, 29, 26, 30, 36, 41, 35, 28, 24, 22, 25, 29, 27, 23, 24},
		GPU:     []int{6, 8, 12, 18, 24, 28, 35, 42, 48, 52, 50, 44, 38, 32, 46, 55, 62, 70, 74, 72, 68, 65, 60, 58, 64, 71, 76, 74, 75, 76},
		Mem:     []int{64, 64, 65, 65, 65, 66, 66, 66, 66, 67, 67, 67, 67, 68, 68, 68, 68, 67, 67, 67, 68, 68, 68, 69, 69, 69, 68, 68, 67, 67},
		UpBps:   []uint64{12e3, 24e3, 18e3, 45e3, 92e3, 150e3, 110e3, 75e3, 60e3, 88e3, 140e3, 210e3, 180e3, 130e3, 95e3, 110e3, 160e3, 205e3, 175e3, 195e3, 220e3, 190e3, 165e3, 180e3, 205e3},
		DownBps: []uint64{30e3, 55e3, 42e3, 180e3, 320e3, 240e3, 120e3, 85e3, 64e3, 45e3, 110e3, 260e3, 410e3, 380e3, 290e3, 210e3, 145e3, 98e3, 72e3, 58e3, 120e3, 195e3, 140e3, 88e3, 51e3},
	}
	gb := uint64(1024 * 1024 * 1024)
	metrics := Metrics{
		CPU:           24,
		GPU:           76,
		Mem:           67,
		MemUsedBytes:  uint64(21.4 * float64(gb)),
		MemTotalBytes: 32 * gb,
		GPUTempC:      54,
		GPUVramUsed:   uint64(3.2 * float64(gb)),
		GPUVramTotal:  16 * gb,
		GPUName:       "RTX 5060 Ti",
		UpBps:         205 * 1024,
		DownBps:       51 * 1024,
	}
	procEntries := []ProcEntry{
		{Name: "chrome", Count: 14, CPUPct: 8.4, GPUPct: 28, MemBytes: uint64(3.12 * float64(gb))},
		{Name: "Antigravity", Count: 8, CPUPct: 5.2, GPUPct: 16, MemBytes: uint64(2.45 * float64(gb))},
		{Name: "Code", Count: 6, CPUPct: 3.1, GPUPct: 12, MemBytes: uint64(1.68 * float64(gb))},
		{Name: "dwm", Count: 1, CPUPct: 2.0, GPUPct: 9, MemBytes: uint64(0.42 * float64(gb))},
		{Name: "go", Count: 2, CPUPct: 1.8, GPUPct: 4, MemBytes: uint64(0.65 * float64(gb))},
		{Name: "explorer", Count: 1, CPUPct: 1.1, GPUPct: 3, MemBytes: uint64(0.31 * float64(gb))},
		{Name: "WeChat", Count: 4, CPUPct: 0.9, GPUPct: 2, MemBytes: uint64(0.89 * float64(gb))},
		{Name: "svchost", Count: 24, CPUPct: 0.6, GPUPct: 1, MemBytes: uint64(1.12 * float64(gb))},
	}
	netConnEntries := []NetProcEntry{
		{Name: "chrome", Count: 14, TCPConns: 28, UDPConns: 6},
		{Name: "Antigravity", Count: 8, TCPConns: 14, UDPConns: 2},
		{Name: "WeChat", Count: 4, TCPConns: 8, UDPConns: 1},
		{Name: "clash-verge", Count: 2, TCPConns: 19, UDPConns: 4},
		{Name: "Code", Count: 6, TCPConns: 6, UDPConns: 0},
		{Name: "svchost", Count: 24, TCPConns: 5, UDPConns: 8},
		{Name: "OneDrive", Count: 1, TCPConns: 3, UDPConns: 0},
		{Name: "steamwebhelper", Count: 5, TCPConns: 2, UDPConns: 1},
	}
	netETWEntries := []NetProcEntry{
		{Name: "chrome", Count: 14, UpBps: 120 * 1024, DownBps: 45 * 1024, HasSpeed: true},
		{Name: "clash-verge", Count: 2, UpBps: 62 * 1024, DownBps: 18 * 1024, HasSpeed: true},
		{Name: "Antigravity", Count: 8, UpBps: 18 * 1024, DownBps: 3 * 1024, HasSpeed: true},
		{Name: "WeChat", Count: 4, UpBps: 4 * 1024, DownBps: 1 * 1024, HasSpeed: true},
		{Name: "Code", Count: 6, UpBps: 0, DownBps: 2 * 1024, HasSpeed: true},
		{Name: "OneDrive", Count: 1, UpBps: 1024, DownBps: 0, HasSpeed: true},
		{Name: "svchost", Count: 24, UpBps: 0, DownBps: 0, HasSpeed: true},
		{Name: "explorer", Count: 1, UpBps: 0, DownBps: 0, HasSpeed: true},
	}

	scrollEntries := append([]ProcEntry(nil), procEntries...)
	scrollEntries = append(scrollEntries,
		ProcEntry{Name: "node", Count: 3, CPUPct: 0.5, GPUPct: 0, MemBytes: uint64(0.45 * float64(gb))},
		ProcEntry{Name: "python", Count: 6, CPUPct: 0.4, GPUPct: 0, MemBytes: uint64(0.55 * float64(gb))},
		ProcEntry{Name: "msedge", Count: 5, CPUPct: 0.3, GPUPct: 0, MemBytes: uint64(0.72 * float64(gb))},
		ProcEntry{Name: "OneDrive", Count: 1, CPUPct: 0.2, GPUPct: 0, MemBytes: uint64(0.18 * float64(gb))},
		ProcEntry{Name: "verge-mihomo", Count: 1, CPUPct: 0.2, GPUPct: 0, MemBytes: uint64(0.14 * float64(gb))},
		ProcEntry{Name: "powershell", Count: 2, CPUPct: 0.1, GPUPct: 0, MemBytes: uint64(0.16 * float64(gb))},
		ProcEntry{Name: "RuntimeBroker", Count: 4, CPUPct: 0.1, GPUPct: 0, MemBytes: uint64(0.09 * float64(gb))},
		ProcEntry{Name: "SearchHost", Count: 1, CPUPct: 0.1, GPUPct: 0, MemBytes: uint64(0.22 * float64(gb))},
	)
	cases := []struct {
		file string
		st   PopupRenderState
	}{
		{
			file: "popup_cpu_scroll.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, Kind: DetailCPU, Metrics: metrics, History: hist,
				Entries: scrollEntries, Primed: true, HoverProcRow: 2, ScrollOffset: 2,
			},
		},
		{
			file: "popup_cpu.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, Kind: DetailCPU, Metrics: metrics, History: hist,
				Entries: procEntries, Primed: true, HoverProcRow: 1,
			},
		},
		{
			file: "popup_gpu.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, Kind: DetailGPU, Metrics: metrics, History: hist,
				Entries: procEntries, Primed: true, HoverTab: DetailMem,
			},
		},
		{
			file: "popup_mem.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, Kind: DetailMem, Metrics: metrics, History: hist,
				Entries: procEntries, Primed: true, HoverProcRow: 0,
			},
		},
		{
			file: "popup_net.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, Kind: DetailNet, Metrics: metrics, History: hist,
				NetEntries: netConnEntries, NetHasSpeed: false, Elevated: false, Primed: true, HoverFooter: popupFooterElevate,
			},
		},
		{
			file: "popup_net_etw.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, Kind: DetailNet, Metrics: metrics, History: hist,
				NetEntries: netETWEntries, NetHasSpeed: true, Elevated: true, Primed: true, HoverProcRow: 0,
			},
		},
		{
			file: "popup_light_cpu.png",
			st: PopupRenderState{
				ThemeID: ThemeLight, Kind: DetailCPU, Metrics: metrics, History: hist,
				Entries: procEntries, Primed: true, HoverProcRow: 1,
			},
		},
		{
			file: "popup_light_net.png",
			st: PopupRenderState{
				ThemeID: ThemeLight, Kind: DetailNet, Metrics: metrics, History: hist,
				NetEntries: netConnEntries, NetHasSpeed: false, Elevated: false, Primed: true,
			},
		},
		{
			file: "popup_cpu_font120.png",
			st: PopupRenderState{
				ThemeID: ThemeObsidian, FontScalePercent: 120, Kind: DetailCPU, Metrics: metrics, History: hist,
				Entries: procEntries, Primed: true, HoverProcRow: 1,
			},
		},
	}

	dumpDir := os.Getenv("LITEMONITOR_DUMP_DIR")
	for _, tc := range cases {
		renderPopupPixels(canvasPx, maskPx, w, h, dpi, 100, tc.st, maskDC)
		if canvasPx[3] != 0 {
			t.Errorf("%s top-left corner alpha = %d, want 0", tc.file, canvasPx[3])
		}
		// Verify premultiplied invariant (R,G,B <= A).
		for i := 0; i < len(canvasPx); i += 4 {
			a := canvasPx[i+3]
			if canvasPx[i] > a || canvasPx[i+1] > a || canvasPx[i+2] > a {
				t.Fatalf("%s premultiplied invariant violated at %d: (%d,%d,%d,%d)", tc.file, i, canvasPx[i], canvasPx[i+1], canvasPx[i+2], a)
			}
		}
		if dumpDir != "" {
			outPath := filepath.Join(dumpDir, tc.file)
			if err := saveBGRAToPNG(outPath, canvasPx, int(w), int(h)); err != nil {
				t.Fatalf("saveBGRAToPNG(%s): %v", outPath, err)
			}
			t.Logf("dumped %s (%dx%d)", outPath, w, h)
		}
	}
	_ = fmt.Sprintf("rendered %d popup snapshots", len(cases))
}

func TestPopupMultiMonitorNegativeAndCrossDPI(t *testing.T) {
	primary := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		Work:       Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040},
		DPI:        96,
		Primary:    true,
	}
	leftNeg := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     Rect{Left: -2560, Top: 0, Right: 0, Bottom: 1440},
		Work:       Rect{Left: -2560, Top: 0, Right: 0, Bottom: 1400},
		DPI:        144,
		Primary:    false,
	}
	monitors := []MonitorSnapshot{primary, leftNeg}

	// Owner card on negative-coordinate secondary monitor (144 DPI).
	w144, h144 := popupScaledSize(144, 100, 100)
	mainRightDocked := Rect{Left: -220, Top: 300, Right: -8, Bottom: 492}
	work := resolvePopupWorkArea(mainRightDocked, monitors, primary.Work)
	if work != leftNeg.Work {
		t.Fatalf("resolvePopupWorkArea = %+v, want %+v", work, leftNeg.Work)
	}
	px, py := PopupPlacement(mainRightDocked, w144, h144, work, popupGapPx)
	if px != mainRightDocked.Left-w144-popupGapPx || py != 300 {
		t.Fatalf("negative monitor right-docked popup = (%d,%d), want (%d,300)", px, py, mainRightDocked.Left-w144-popupGapPx)
	}
	if px < leftNeg.Work.Left || px+w144 > leftNeg.Work.Right {
		t.Fatalf("popup X=%d (w=%d) out of negative monitor work %+v", px, w144, leftNeg.Work)
	}

	// Owner card near left edge of negative-coordinate monitor flips popup to right side.
	mainLeftDocked := Rect{Left: -2552, Top: 300, Right: -2340, Bottom: 492}
	workLeft := resolvePopupWorkArea(mainLeftDocked, monitors, primary.Work)
	if workLeft != leftNeg.Work {
		t.Fatalf("resolvePopupWorkArea(left) = %+v, want %+v", workLeft, leftNeg.Work)
	}
	px, py = PopupPlacement(mainLeftDocked, w144, h144, workLeft, popupGapPx)
	if px != mainLeftDocked.Right+popupGapPx || py != 300 {
		t.Fatalf("negative monitor left-docked popup = (%d,%d), want (%d,300)", px, py, mainLeftDocked.Right+popupGapPx)
	}

	// Invalid/sentinel GetWindowRect falls back safely to owner fallback coords.
	sentinelRC := Rect{Left: -32000, Top: -32000, Right: -31850, Bottom: -31850}
	fb := resolvePopupOwnerRect(sentinelRC, true, false, -300, 200, 148, 162)
	if fb != (Rect{Left: -300, Top: 200, Right: -152, Bottom: 362}) {
		t.Fatalf("sentinel fallback rect = %+v", fb)
	}
	iconicRC := Rect{Left: 100, Top: 100, Right: 248, Bottom: 262}
	fbIconic := resolvePopupOwnerRect(iconicRC, true, true, 1764, 400, 148, 162)
	if fbIconic != (Rect{Left: 1764, Top: 400, Right: 1912, Bottom: 562}) {
		t.Fatalf("iconic fallback rect = %+v", fbIconic)
	}

	// Cross-DPI layout and hit-test consistency across 96 / 144 / 192 DPI.
	for _, dpi := range []uint32{96, 144, 192} {
		pw, ph := popupScaledSize(dpi, 100, 100)
		lay := computePopupLayout(pw, ph, dpi, 100)
		cx := (lay.closeRC.Left + lay.closeRC.Right) / 2
		cy := (lay.closeRC.Top + lay.closeRC.Bottom) / 2
		if !PopupCloseHitTest(cx, cy, pw, ph, dpi, 100) {
			t.Fatalf("dpi=%d close hit failed at (%d,%d)", dpi, cx, cy)
		}
		for i, want := range popupTabOrder {
			rc := lay.tabRCs[i]
			tx := (rc.Left + rc.Right) / 2
			ty := (rc.Top + rc.Bottom) / 2
			if got := PopupTabHitTest(tx, ty, pw, ph, dpi, 100); got != want {
				t.Fatalf("dpi=%d tab %d hit = %v, want %v", dpi, i, got, want)
			}
		}
	}
}
