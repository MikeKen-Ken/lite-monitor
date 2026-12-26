package main

import (
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestRegressionConfigConcurrentSaveAndLoad(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	base := DefaultConfig()
	base.SetAnchor(WindowAnchor{
		HasPos:        true,
		X:             1794,
		Y:             456,
		EdgeX:         "right",
		EdgeY:         "none",
		OffsetX:       8,
		RelX:          1.0,
		RelY:          0.5,
		MonitorDevice: `\\.\DISPLAY1`,
		MonitorWork:   Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040},
	})
	if err := SaveConfigTo(p, base); err != nil {
		t.Fatalf("initial SaveConfigTo: %v", err)
	}

	const writers = 32
	const readers = 16
	const iters = 50
	var wg sync.WaitGroup
	for w := 0; w < writers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				cfg := base
				cfg.X = int32(100 + id*100 + i)
				cfg.Y = int32(200 + i)
				if err := SaveConfigTo(p, cfg); err != nil {
					t.Errorf("writer %d iter %d SaveConfigTo failed: %v", id, i, err)
					return
				}
			}
		}(w)
	}
	for r := 0; r < readers; r++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				cfg, err := LoadConfigFrom(p)
				if err != nil {
					t.Errorf("reader %d iter %d LoadConfigFrom failed: %v", id, i, err)
					return
				}
				if !cfg.HasPos || cfg.AnchorMonitor != `\\.\DISPLAY1` {
					t.Errorf("reader %d iter %d unexpected config: %+v", id, i, cfg)
					return
				}
			}
		}(r)
	}
	wg.Wait()

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile after stress: %v", err)
	}
	var decoded Config
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("corrupted JSON after concurrent save/load: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if e.Name() != "config.json" {
			t.Fatalf("leftover temp file found: %s", e.Name())
		}
	}
}

func TestRegressionPlacementBoundaryAndInterleavings(t *testing.T) {
	const w, h int32 = 118, 128
	const snapDist int32 = 16

	m1 := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		Work:       Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040},
		DPI:        96,
		Primary:    true,
	}
	m2 := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     Rect{Left: -3840, Top: 0, Right: 0, Bottom: 2160},
		Work:       Rect{Left: -3840, Top: 0, Right: 0, Bottom: 2080},
		DPI:        192,
		Primary:    false,
	}
	m3Extreme := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY3`,
		Bounds:     Rect{Left: -15360, Top: 0, Right: -11520, Bottom: 2160},
		Work:       Rect{Left: -15360, Top: 0, Right: -11520, Bottom: 2080},
		DPI:        192,
		Primary:    false,
	}

	if !IsValidWindowRect(Rect{Left: -3840, Top: 100, Right: -3600, Bottom: 300}, false) {
		t.Fatalf("-3840 monitor rect must be valid")
	}
	if !IsValidWindowRect(Rect{Left: -15360, Top: 100, Right: -15100, Bottom: 300}, false) {
		t.Fatalf("-15360 monitor rect must be valid")
	}
	if IsValidWindowRect(Rect{Left: -32000, Top: -32000, Right: -31882, Bottom: -31872}, false) {
		t.Fatalf("-32000 sentinel must be rejected")
	}

	tiny := []MonitorSnapshot{{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 80, Bottom: 90},
		Work:       Rect{Left: 0, Top: 0, Right: 80, Bottom: 90},
		DPI:        96,
		Primary:    true,
	}}
	defTiny := DefaultAnchor(w, h, tiny)
	if xTiny, yTiny, _, _, okTiny := ResolvePlacement(defTiny, w, h, tiny, true, snapDist); !okTiny || xTiny != 0 || yTiny != 0 {
		t.Fatalf("ResolvePlacement on tiny screen = (%d,%d) ok=%v, want (0,0) true", xTiny, yTiny, okTiny)
	}

	zeroMon := []MonitorSnapshot{{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 100, Top: 100, Right: 100, Bottom: 100},
		Work:       Rect{Left: 100, Top: 100, Right: 100, Bottom: 100},
		DPI:        96,
		Primary:    true,
	}}
	defZero := DefaultAnchor(w, h, zeroMon)
	if xZero, yZero, _, _, okZero := ResolvePlacement(defZero, w, h, zeroMon, true, snapDist); !okZero || xZero != 100 || yZero != 100 {
		t.Fatalf("zero-area monitor resolve = (%d,%d) ok=%v", xZero, yZero, okZero)
	}

	nanAnchor := WindowAnchor{
		HasPos:        true,
		X:             500,
		Y:             500,
		EdgeX:         "none",
		EdgeY:         "none",
		RelX:          math.NaN(),
		RelY:          math.Inf(1),
		MonitorDevice: `\\.\DISPLAY1`,
		MonitorWork:   Rect{Left: 0, Top: 0, Right: 800, Bottom: 600},
	}
	xNaN, yNaN, _, _, okNaN := ResolvePlacement(nanAnchor, w, h, []MonitorSnapshot{m1}, true, snapDist)
	if !okNaN || xNaN < 0 || xNaN+w > m1.Work.Right || yNaN < 0 || yNaN+h > m1.Work.Bottom {
		t.Fatalf("NaN/Inf anchor resolved out of bounds: (%d,%d)", xNaN, yNaN)
	}

	dual := []MonitorSnapshot{m1, m2, m3Extreme}
	sess := NewPlacementSession(WindowAnchor{})
	dragAct := sess.CommitDrag(-3840, 500, w, h, dual, true, snapDist)
	if dragAct.X != -3840 || dragAct.Y != 500 || sess.Anchor.MonitorDevice != `\\.\DISPLAY2` {
		t.Fatalf("drag on -3840 monitor = %+v anchor=%+v", dragAct, sess.Anchor)
	}

	m1NotPri := m1
	m1NotPri.Primary = false
	m3Pri := m3Extreme
	m3Pri.Primary = true
	shuffled := []MonitorSnapshot{m3Pri, m2, m1NotPri}
	shufAct := sess.OnDisplayOrWorkAreaChange(w, h, shuffled, true, snapDist)
	if !shufAct.ShouldApply || !shufAct.ExactMonitor || shufAct.X != -3840 || shufAct.Y != 500 {
		t.Fatalf("shuffled + primary-changed resolve = %+v, want (-3840,500) ExactMonitor=true", shufAct)
	}

	orig := sess.Anchor
	sess.OnLock()
	sess.OnSuspend()
	sess.OnDisplayPower(false, w, h, nil, true, snapDist)
	if act := sess.OnDisplayOrWorkAreaChange(w, h, tiny, true, snapDist); act.ShouldApply || act.ShouldPersist {
		t.Fatalf("display change while locked+suspended+off must suppress apply: %+v", act)
	}
	if act := sess.OnDisplayPower(true, w, h, shuffled, true, snapDist); act.ShouldApply || sess.DisplayOff {
		t.Fatalf("display on while locked+suspended: act=%+v DisplayOff=%v", act, sess.DisplayOff)
	}
	if act := sess.OnResume(w, h, shuffled, true, snapDist); act.ShouldApply || sess.Suspended {
		t.Fatalf("resume while locked: act=%+v Suspended=%v", act, sess.Suspended)
	}
	if act := sess.OnSettleTick(w, h, shuffled, true, snapDist); act.ShouldApply {
		t.Fatalf("settle tick while locked must be suppressed: %+v", act)
	}
	unAct := sess.OnUnlock(w, h, shuffled, true, snapDist)
	if !unAct.ShouldApply || !unAct.ShouldSettle || !unAct.ShouldAssertTopmost || unAct.X != orig.X || unAct.Y != orig.Y {
		t.Fatalf("unlock after complex interleaving = %+v, want (%d,%d)", unAct, orig.X, orig.Y)
	}
	if sess.Anchor != orig {
		t.Fatalf("Anchor corrupted after interleaving: got %+v want %+v", sess.Anchor, orig)
	}
}

func TestRegressionPopupEdgesTinyScreenAndPrePaint(t *testing.T) {
	negWork := Rect{Left: -3840, Top: 0, Right: 0, Bottom: 2080}
	for _, dpi := range []uint32{96, 144, 192} {
		pw, ph := popupScaledSize(dpi, 100, 100)
		mw, mh := scaledSize(dpi, 100, 100)

		mainTL := Rect{Left: negWork.Left, Top: negWork.Top, Right: negWork.Left + mw, Bottom: negWork.Top + mh}
		px, py := PopupPlacement(mainTL, pw, ph, negWork, popupGapPx)
		if px < negWork.Left || px+pw > negWork.Right || py < negWork.Top || py+ph > negWork.Bottom {
			t.Fatalf("dpi=%d top-left negWork popup (%d,%d,%dx%d) out of %+v", dpi, px, py, pw, ph, negWork)
		}

		mainBR := Rect{Left: negWork.Right - mw, Top: negWork.Bottom - mh, Right: negWork.Right, Bottom: negWork.Bottom}
		px, py = PopupPlacement(mainBR, pw, ph, negWork, popupGapPx)
		if px != mainBR.Left-pw-popupGapPx || py+ph != negWork.Bottom {
			t.Fatalf("dpi=%d bottom-right negWork popup = (%d,%d) bottom=%d", dpi, px, py, py+ph)
		}
	}

	tinyWork := Rect{Left: 0, Top: 0, Right: 240, Bottom: 300}
	pw192, ph192 := popupScaledSize(192, 150, 145)
	if px, py := PopupPlacement(Rect{Left: 100, Top: 100, Right: 200, Bottom: 220}, pw192, ph192, tinyWork, popupGapPx); px != 0 || py != 0 {
		t.Fatalf("tiny work area popup = (%d,%d), want (0,0)", px, py)
	}

	fb := resolvePopupOwnerRect(Rect{Left: -32000, Top: -32000, Right: -31882, Bottom: -31872}, true, true, 1794, 456, 0, 0)
	if fb != (Rect{Left: 1794, Top: 456, Right: 1794 + baseWidth, Bottom: 456 + baseHeight}) {
		t.Fatalf("resolvePopupOwnerRect iconic+zero size = %+v", fb)
	}

	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatalf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)
	pw, ph := popupScaledSize(96, 100, 100)
	canvasDC, canvasBmp, canvasPx, err := createDIB(screenDC, pw, ph)
	if err != nil {
		t.Fatalf("createDIB canvas: %v", err)
	}
	defer procDeleteObject.Call(canvasBmp)
	defer procDeleteDC.Call(canvasDC)
	oldC, _, _ := procSelectObject.Call(canvasDC, canvasBmp)
	defer procSelectObject.Call(canvasDC, oldC)

	maskDC, maskBmp, maskPx, err := createDIB(screenDC, pw, ph)
	if err != nil {
		t.Fatalf("createDIB mask: %v", err)
	}
	defer procDeleteObject.Call(maskBmp)
	defer procDeleteDC.Call(maskDC)
	oldM, _, _ := procSelectObject.Call(maskDC, maskBmp)
	defer procSelectObject.Call(maskDC, oldM)
	_, _, _ = procSetBkMode.Call(maskDC, transparent)
	_, _, _ = procSetTextColor.Call(maskDC, 0x00FFFFFF)

	for _, kind := range popupTabOrder {
		renderPopupPixels(canvasPx, maskPx, pw, ph, 96, 100, PopupRenderState{
			ThemeID: ThemeObsidian,
			Kind:    kind,
			Primed:  false,
		}, maskDC)
	}
}
