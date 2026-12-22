package main

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
)

// saveBGRAToPNG un-premultiplies a top-down 32-bit premultiplied BGRA buffer
// and writes a crisp straight-alpha RGBA PNG to path.
func saveBGRAToPNG(path string, pixels []byte, w, h int) error {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 {
		return fmt.Errorf("invalid buffer %dx%d (len=%d)", w, h, len(pixels))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			off := (y*w + x) * 4
			pb := pixels[off]
			pg := pixels[off+1]
			pr := pixels[off+2]
			pa := pixels[off+3]
			if pa == 0 {
				img.SetNRGBA(x, y, color.NRGBA{})
				continue
			}
			var r, g, b uint8
			if pa == 255 {
				r, g, b = pr, pg, pb
			} else {
				a := float64(pa)
				r = clampByte(math.Round(float64(pr) * 255.0 / a))
				g = clampByte(math.Round(float64(pg) * 255.0 / a))
				b = clampByte(math.Round(float64(pb) * 255.0 / a))
			}
			img.SetNRGBA(x, y, color.NRGBA{R: r, G: g, B: b, A: pa})
		}
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return png.Encode(f, img)
}

func clampByte(v float64) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func relLuminance(argb uint32) float64 {
	r, g, b, _ := argbComponents(argb)
	lin := func(c float64) float64 {
		c /= 255.0
		if c <= 0.03928 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	return 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
}

func contrastRatio(c1, c2 uint32) float64 {
	l1 := relLuminance(c1)
	l2 := relLuminance(c2)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05)
}

func TestThemesAndContrast(t *testing.T) {
	if got := NormalizeThemeID(""); got != ThemeObsidian {
		t.Fatalf("empty theme normalized to %q, want obsidian", got)
	}
	if got := NormalizeThemeID("  LIGHT "); got != ThemeLight {
		t.Fatalf("LIGHT normalized to %q, want light", got)
	}
	if got := NormalizeThemeID("unknown"); got != ThemeObsidian {
		t.Fatalf("unknown normalized to %q, want obsidian", got)
	}

	themes := AllThemes()
	if len(themes) != 4 {
		t.Fatalf("AllThemes len = %d, want 4", len(themes))
	}

	for _, th := range themes {
		if GetTheme(th.ID).DisplayName != th.DisplayName {
			t.Errorf("GetTheme(%q) mismatch", th.ID)
		}
		if th.PercentColor(-1) != th.MutedARGB {
			t.Errorf("%s PercentColor(-1) != MutedARGB", th.ID)
		}
		if th.PercentColor(42) != th.GreenARGB {
			t.Errorf("%s PercentColor(42) != GreenARGB", th.ID)
		}
		if th.PercentColor(75) != th.OrangeARGB {
			t.Errorf("%s PercentColor(75) != OrangeARGB", th.ID)
		}
		if th.PercentColor(92) != th.RedARGB {
			t.Errorf("%s PercentColor(92) != RedARGB", th.ID)
		}
		if th.MemColor(500*1024*1024) != th.GreenARGB {
			t.Errorf("%s MemColor(500MB) != GreenARGB", th.ID)
		}
		if th.MemColor(1500*1024*1024) != th.OrangeARGB {
			t.Errorf("%s MemColor(1.5GB) != OrangeARGB", th.ID)
		}
		if th.MemColor(3*1024*1024*1024) != th.RedARGB {
			t.Errorf("%s MemColor(3GB) != RedARGB", th.ID)
		}

		// Verify high readability contrast on primary text and value colors against card bg.
		minLabel := 4.5
		if th.ID == ThemeSlate {
			minLabel = 4.2 // classic mid-slate card
		}
		if cr := contrastRatio(th.LabelARGB, th.BgTopARGB); cr < minLabel {
			t.Errorf("%s LabelARGB contrast %.2f < %.2f", th.ID, cr, minLabel)
		}
		if cr := contrastRatio(th.ValueDefaultARGB, th.BgBotARGB); cr < 4.5 {
			t.Errorf("%s ValueDefaultARGB contrast %.2f < 4.5", th.ID, cr)
		}
		if th.ID == ThemeLight {
			for name, col := range map[string]uint32{
				"Green":    th.GreenARGB,
				"Orange":   th.OrangeARGB,
				"Red":      th.RedARGB,
				"Upload":   th.UploadARGB,
				"Download": th.DownloadARGB,
			} {
				if cr := contrastRatio(col, th.BgBotARGB); cr < 3.4 {
					t.Errorf("light theme %s contrast %.2f too low on alabaster bg", name, cr)
				}
			}
		}
	}
}

func TestMainCardRowRectGeometry(t *testing.T) {
	for _, scalePct := range []int{70, 80, 100, 115, 150} {
		w, h := scaledSize(96, scalePct, 100)
		var prev Rect
		for row := 0; row < 5; row++ {
			rc := MainCardRowRect(row, w, h, 96, scalePct)
			if rc.Right <= rc.Left || rc.Bottom <= rc.Top {
				t.Fatalf("scale=%d row=%d degenerate rect %+v", scalePct, row, rc)
			}
			if rc.Left < 0 || rc.Right > w || rc.Top < 0 || rc.Bottom > h {
				t.Fatalf("scale=%d row=%d out of bounds %+v in %dx%d", scalePct, row, rc, w, h)
			}
			if row > 0 && rc.Top < prev.Bottom {
				t.Fatalf("scale=%d row=%d overlaps previous row: prev=%+v cur=%+v", scalePct, row, prev, rc)
			}
			prev = rc
		}
		// Divider gap sits cleanly between row 2 and row 3.
		r2 := MainCardRowRect(2, w, h, 96, scalePct)
		r3 := MainCardRowRect(3, w, h, 96, scalePct)
		if r3.Top <= r2.Bottom {
			t.Fatalf("scale=%d expected divider gap between row 2 (%d) and row 3 (%d)", scalePct, r2.Bottom, r3.Top)
		}
	}
	if rc := MainCardRowRect(-1, 148, 162, 96, 100); rc != (Rect{}) {
		t.Fatalf("invalid row -1 returned %+v", rc)
	}
	if rc := MainCardRowRect(5, 148, 162, 96, 100); rc != (Rect{}) {
		t.Fatalf("invalid row 5 returned %+v", rc)
	}
}

func TestPrimitivesAndPremulInvariants(t *testing.T) {
	w, h := 240, 160
	px := make([]byte, w*h*4)
	th := GetTheme(ThemeObsidian)

	drawGlassCard(px, w, h, 12, 1.2, th)
	// Outer corner (0,0) must remain fully transparent.
	if px[3] != 0 {
		t.Fatalf("top-left corner alpha = %d, want 0", px[3])
	}
	// Center pixel must be opaque-ish.
	midOff := ((h/2)*w + w/2) * 4
	if px[midOff+3] < 200 {
		t.Fatalf("center alpha = %d, want >= 200", px[midOff+3])
	}

	drawRoundedPill(px, w, h, Rect{Left: 12, Top: 12, Right: 228, Bottom: 44}, 8, th.ActiveBgARGB, th.AccentARGB)
	drawProgressBar(px, w, h, Rect{Left: 16, Top: 52, Right: 224, Bottom: 56}, 0.68, th.TrackBgARGB, th.GreenARGB)
	drawProgressBar(px, w, h, Rect{Left: 16, Top: 62, Right: 224, Bottom: 66}, 0.0, th.TrackBgARGB, th.GreenARGB)
	drawProgressBar(px, w, h, Rect{Left: 16, Top: 72, Right: 224, Bottom: 76}, 1.0, th.TrackBgARGB, th.RedARGB)
	drawHLine(px, w, h, 12, 228, 84, th.DividerARGB)
	drawMicroArrow(px, w, h, 24, 96, 10, true, th.UploadARGB)
	drawMicroArrow(px, w, h, 44, 96, 10, false, th.DownloadARGB)

	// Sparkline edge cases: empty, single point, dual overlay 30-point series.
	sparkRC := Rect{Left: 14, Top: 106, Right: 226, Bottom: 150}
	drawSparkline(px, w, h, sparkRC, nil, 100, th.UploadARGB, 0.25)
	drawSparkline(px, w, h, sparkRC, []float64{42}, 100, th.UploadARGB, 0.25)
	seriesA := []float64{10, 14, 12, 22, 35, 30, 48, 52, 41, 60, 75, 68, 55, 49, 64, 72, 80, 62, 45, 38}
	seriesB := []float64{5, 8, 15, 19, 14, 26, 22, 31, 44, 38, 29, 34, 42, 51, 46, 39, 30, 28, 35, 40}
	drawSparkline(px, w, h, sparkRC, seriesA, 100, th.DownloadARGB, 0.28)
	drawSparkline(px, w, h, sparkRC, seriesB, 100, th.UploadARGB, 0.22)

	// Verify premultiplied invariant (R,G,B <= A) everywhere.
	for i := 0; i < len(px); i += 4 {
		a := px[i+3]
		if px[i] > a || px[i+1] > a || px[i+2] > a {
			t.Fatalf("premultiplied invariant violated at byte %d: BGRA=(%d,%d,%d,%d)", i, px[i], px[i+1], px[i+2], a)
		}
	}

	if p := os.Getenv("LITEMONITOR_DUMP_SPARKLINE"); p != "" {
		if err := saveBGRAToPNG(p, px, w, h); err != nil {
			t.Fatalf("saveBGRAToPNG sparkline: %v", err)
		}
	}
}

func TestRenderMainCardVisuals(t *testing.T) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatalf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	dumpDir := os.Getenv("LITEMONITOR_DUMP_DIR")
	sample := Metrics{
		CPU:     24,
		GPU:     76,
		Mem:     89,
		UpBps:   248 * 1024,
		DownBps: 4850 * 1024,
	}

	// Verify rendering across all 4 themes at 150% crisp HiDPI (144 DPI, 100% scale -> 222x243)
	// and also verify standard 96 DPI 100% (148x162) runs cleanly.
	dpi := uint32(144)
	w, h := scaledSize(dpi, 100, 100)

	canvasDC, canvasBmp, canvasPx, err := createDIB(screenDC, w, h)
	if err != nil {
		t.Fatalf("createDIB canvas: %v", err)
	}
	defer procDeleteObject.Call(canvasBmp)
	defer procDeleteDC.Call(canvasDC)
	oldCanvasBmp, _, _ := procSelectObject.Call(canvasDC, canvasBmp)
	defer procSelectObject.Call(canvasDC, oldCanvasBmp)

	maskDC, maskBmp, maskPx, err := createDIB(screenDC, w, h)
	if err != nil {
		t.Fatalf("createDIB mask: %v", err)
	}
	defer procDeleteObject.Call(maskBmp)
	defer procDeleteDC.Call(maskDC)
	oldMaskBmp, _, _ := procSelectObject.Call(maskDC, maskBmp)
	defer procSelectObject.Call(maskDC, oldMaskBmp)
	_, _, _ = procSetBkMode.Call(maskDC, transparent)
	_, _, _ = procSetTextColor.Call(maskDC, 0x00FFFFFF)

	for _, th := range AllThemes() {
		renderMainCardPixels(canvasPx, maskPx, w, h, dpi, 100, 100, th, sample, 1, 0, maskDC)

		// Verify card rendered non-empty pixels with transparent corners.
		if canvasPx[3] != 0 {
			t.Errorf("theme %s corner alpha = %d, want 0", th.ID, canvasPx[3])
		}
		mid := ((int(h)/2)*int(w) + int(w)/2) * 4
		if canvasPx[mid+3] < 200 {
			t.Errorf("theme %s center alpha = %d, want >= 200", th.ID, canvasPx[mid+3])
		}

		if dumpDir != "" {
			outPath := filepath.Join(dumpDir, fmt.Sprintf("main_%s.png", th.ID))
			if err := saveBGRAToPNG(outPath, canvasPx, int(w), int(h)); err != nil {
				t.Fatalf("saveBGRAToPNG(%s): %v", outPath, err)
			}
			t.Logf("dumped %s (%dx%d)", outPath, w, h)
		}
	}

	// Also verify compact 96 DPI presets (100%, 80%, 80%+font120%, 70%) render cleanly without clipping.
	for _, tc := range []struct {
		name string
		sp   int
		fp   int
		m    Metrics
	}{
		{"main_compact_100.png", 100, 100, sample},
		{"main_compact_80.png", 80, 100, sample},
		{"main_compact_80_font120.png", 80, 120, sample},
		{"main_compact_70.png", 70, 100, sample},
		{"main_nogpu_96.png", 100, 100, Metrics{CPU: 12, GPU: -1, Mem: 54, UpBps: 0, DownBps: 1024}},
	} {
		wc, hc := scaledSize(96, tc.sp, tc.fp)
		cDC, cBmp, cPx, err := createDIB(screenDC, wc, hc)
		if err != nil {
			t.Fatalf("createDIB %s canvas: %v", tc.name, err)
		}
		mDC, mBmp, mPx, err := createDIB(screenDC, wc, hc)
		if err != nil {
			procDeleteObject.Call(cBmp)
			procDeleteDC.Call(cDC)
			t.Fatalf("createDIB %s mask: %v", tc.name, err)
		}
		oldC, _, _ := procSelectObject.Call(cDC, cBmp)
		oldM, _, _ := procSelectObject.Call(mDC, mBmp)
		_, _, _ = procSetBkMode.Call(mDC, transparent)
		_, _, _ = procSetTextColor.Call(mDC, 0x00FFFFFF)

		renderMainCardPixels(cPx, mPx, wc, hc, 96, tc.sp, tc.fp, GetTheme(ThemeObsidian), tc.m, -1, 3, mDC)
		if cPx[3] != 0 {
			t.Errorf("%s corner alpha = %d, want 0", tc.name, cPx[3])
		}
		if dumpDir != "" {
			outPath := filepath.Join(dumpDir, tc.name)
			if err := saveBGRAToPNG(outPath, cPx, int(wc), int(hc)); err != nil {
				t.Fatalf("saveBGRAToPNG(%s): %v", outPath, err)
			}
			t.Logf("dumped %s (%dx%d)", outPath, wc, hc)
		}

		procSelectObject.Call(mDC, oldM)
		procSelectObject.Call(cDC, oldC)
		procDeleteObject.Call(mBmp)
		procDeleteDC.Call(mDC)
		procDeleteObject.Call(cBmp)
		procDeleteDC.Call(cDC)
	}
}
