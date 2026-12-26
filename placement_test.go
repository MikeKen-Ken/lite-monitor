package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func testPrimaryMonitor(w, h, taskbarH int32, dpi uint32) MonitorSnapshot {
	return MonitorSnapshot{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: w, Bottom: h},
		Work:       Rect{Left: 0, Top: 0, Right: w, Bottom: h - taskbarH},
		DPI:        dpi,
		Primary:    true,
	}
}

func TestIsValidWindowRect(t *testing.T) {
	valid := Rect{Left: 100, Top: 200, Right: 218, Bottom: 328}
	if !IsValidWindowRect(valid, false) {
		t.Fatalf("expected valid rect to pass")
	}
	if IsValidWindowRect(valid, true) {
		t.Fatalf("expected iconic window to be rejected")
	}
	sentinel := Rect{Left: -32000, Top: -32000, Right: -31882, Bottom: -31872}
	if IsValidWindowRect(sentinel, false) {
		t.Fatalf("expected -32000 sentinel rect to be rejected")
	}
	negMonitor := Rect{Left: -1920, Top: 100, Right: -1802, Bottom: 228}
	if !IsValidWindowRect(negMonitor, false) {
		t.Fatalf("expected negative-coordinate secondary monitor rect to be valid")
	}
	empty := Rect{Left: 100, Top: 100, Right: 100, Bottom: 200}
	if IsValidWindowRect(empty, false) {
		t.Fatalf("expected zero-width rect to be rejected")
	}
}

func TestLockCollapseAndUnlockRestore(t *testing.T) {
	const w, h int32 = 118, 128
	full := []MonitorSnapshot{testPrimaryMonitor(1920, 1080, 40, 96)}
	collapsed := []MonitorSnapshot{testPrimaryMonitor(1024, 768, 40, 96)}

	// Docked to right edge of 1920x1040 work area.
	anchor := CaptureAnchor(1920-w, 400, w, h, full, true, 16)
	if anchor.EdgeX != "right" || anchor.OffsetX != 0 || anchor.MonitorDevice != `\\.\DISPLAY1` {
		t.Fatalf("unexpected captured anchor: %+v", anchor)
	}
	origX, origY := anchor.X, anchor.Y

	sess := NewPlacementSession(anchor)
	if act := sess.OnLock(); act.ShouldApply || act.ShouldPersist {
		t.Fatalf("OnLock should not apply or persist: %+v", act)
	}

	// Simulate transient collapsed display during Win+L.
	if act := sess.OnDisplayOrWorkAreaChange(w, h, collapsed, true, 16); act.ShouldApply || !sess.SettlePending {
		t.Fatalf("expected OnDisplayOrWorkAreaChange while locked to defer: %+v", act)
	}
	if sess.Anchor != anchor {
		t.Fatalf("anchor mutated during lock collapse: got %+v want %+v", sess.Anchor, anchor)
	}

	// Unlock when display might still be settling or already restored.
	act := sess.OnUnlock(w, h, full, true, 16)
	if !act.ShouldApply || !act.ShouldSettle || !act.ShouldAssertTopmost || act.ShouldPersist {
		t.Fatalf("unexpected OnUnlock action: %+v", act)
	}
	if act.X != origX || act.Y != origY {
		t.Fatalf("unlock pos = (%d,%d), want (%d,%d)", act.X, act.Y, origX, origY)
	}

	settle := sess.OnSettleTick(w, h, full, true, 16)
	if !settle.ShouldApply || settle.ShouldSettle || !settle.ShouldAssertTopmost || settle.ShouldPersist {
		t.Fatalf("unexpected OnSettleTick action: %+v", settle)
	}
	if settle.X != origX || settle.Y != origY {
		t.Fatalf("settle pos = (%d,%d), want (%d,%d)", settle.X, settle.Y, origX, origY)
	}
}

func TestDisplayOffNeverDeadlocksUnlockOrResume(t *testing.T) {
	const w, h int32 = 118, 128
	full := []MonitorSnapshot{testPrimaryMonitor(1920, 1080, 40, 96)}
	anchor := DefaultAnchor(w, h, full)
	sess := NewPlacementSession(anchor)

	// Monitor goes Off, then machine locks & suspends, then wakes/unlocks even if DisplayOn event was missed.
	if act := sess.OnDisplayPower(false, w, h, full, true, 16); act.ShouldApply {
		t.Fatalf("display off should not apply: %+v", act)
	}
	if !sess.DisplayOff {
		t.Fatalf("expected DisplayOff=true")
	}
	sess.OnLock()
	sess.OnSuspend()

	// Resume while still locked -> clears Suspended/DisplayOff, defers until unlock.
	resAct := sess.OnResume(w, h, full, true, 16)
	if resAct.ShouldApply {
		t.Fatalf("resume while still locked should wait for unlock: %+v", resAct)
	}
	if sess.Suspended || sess.DisplayOff {
		t.Fatalf("expected Suspended and DisplayOff cleared on resume")
	}

	// Unlock restores placement cleanly even if OnDisplayPower(true) never fired.
	unAct := sess.OnUnlock(w, h, full, true, 16)
	if !unAct.ShouldApply || unAct.X != anchor.X || unAct.Y != anchor.Y {
		t.Fatalf("unlock failed after DisplayOff: %+v", unAct)
	}
	if sess.Locked || sess.Suspended || sess.DisplayOff {
		t.Fatalf("expected all transient lock/power flags cleared after unlock")
	}

	// Also verify OnSettleTick is unblocked once unlocked.
	tick := sess.OnSettleTick(w, h, full, true, 16)
	if !tick.ShouldApply || tick.X != anchor.X || tick.Y != anchor.Y {
		t.Fatalf("settle tick blocked or shifted: %+v", tick)
	}
}

func TestMultiMonitorNegativeCoordsAndUnplugReplug(t *testing.T) {
	const w, h int32 = 118, 128
	primary := testPrimaryMonitor(1920, 1080, 40, 96)
	leftNeg := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     Rect{Left: -1920, Top: 0, Right: 0, Bottom: 1080},
		Work:       Rect{Left: -1920, Top: 0, Right: 0, Bottom: 1040},
		DPI:        96,
		Primary:    false,
	}
	dual := []MonitorSnapshot{primary, leftNeg}
	single := []MonitorSnapshot{primary}

	// User drags window onto negative-coordinate secondary monitor, snapped to its left edge.
	sess := NewPlacementSession(WindowAnchor{})
	dragAct := sess.CommitDrag(-1912, 300, w, h, dual, true, 16)
	if !dragAct.ShouldApply || !dragAct.ShouldPersist || dragAct.X != -1920 || dragAct.Y != 300 {
		t.Fatalf("drag on negative monitor = %+v", dragAct)
	}
	if sess.Anchor.MonitorDevice != `\\.\DISPLAY2` || sess.Anchor.EdgeX != "left" {
		t.Fatalf("unexpected secondary anchor: %+v", sess.Anchor)
	}

	// Secondary monitor is unplugged -> falls back non-destructively to primary left edge.
	unplugAct := sess.OnDisplayOrWorkAreaChange(w, h, single, true, 16)
	if !unplugAct.ShouldApply || unplugAct.ShouldPersist || unplugAct.ExactMonitor {
		t.Fatalf("unexpected unplug action: %+v", unplugAct)
	}
	if unplugAct.X != 0 || unplugAct.Y != 300 {
		t.Fatalf("fallback on primary = (%d,%d), want (0,300)", unplugAct.X, unplugAct.Y)
	}
	if sess.Anchor.MonitorDevice != `\\.\DISPLAY2` {
		t.Fatalf("anchor MonitorDevice must be preserved on disconnect, got %q", sess.Anchor.MonitorDevice)
	}

	// Secondary monitor replugged -> exact restoration back to DISPLAY2 (-1920, 300).
	replugAct := sess.OnDisplayOrWorkAreaChange(w, h, dual, true, 16)
	if !replugAct.ShouldApply || !replugAct.ExactMonitor || replugAct.X != -1920 || replugAct.Y != 300 {
		t.Fatalf("replug restore = %+v, want (-1920,300)", replugAct)
	}
}

func TestEmptyMonitorsNoRelocation(t *testing.T) {
	const w, h int32 = 118, 128
	full := []MonitorSnapshot{testPrimaryMonitor(1920, 1080, 40, 96)}
	anchor := DefaultAnchor(w, h, full)
	sess := NewPlacementSession(anchor)

	if _, _, _, _, ok := ResolvePlacement(anchor, w, h, nil, true, 16); ok {
		t.Fatalf("expected ResolvePlacement(empty) ok=false")
	}
	if act := sess.OnDisplayOrWorkAreaChange(w, h, nil, true, 16); act.ShouldApply || act.ShouldPersist {
		t.Fatalf("empty monitors should not apply or persist: %+v", act)
	}
	if act := sess.OnSettleTick(w, h, nil, true, 16); act.ShouldApply || act.ShouldPersist {
		t.Fatalf("empty monitors settle should not apply: %+v", act)
	}
	if act := sess.CommitDrag(100, 100, w, h, nil, true, 16); act.ShouldApply || act.ShouldPersist {
		t.Fatalf("empty monitors CommitDrag should be no-op: %+v", act)
	}
	if sess.Anchor != anchor {
		t.Fatalf("anchor modified when monitors empty")
	}
}

func TestResolutionDPITaskbarChanges(t *testing.T) {
	m1080 := []MonitorSnapshot{testPrimaryMonitor(1920, 1080, 40, 96)}
	m1440 := []MonitorSnapshot{testPrimaryMonitor(2560, 1440, 48, 96)}
	m4k := []MonitorSnapshot{testPrimaryMonitor(3840, 2160, 80, 192)}

	// 1. Free-floating proportional mapping across 1080p <-> 1440p <-> 4K and back to 1080p.
	w96, h96 := scaledSize(96, 100, 100)
	freeAnchor := CaptureAnchor(900, 500, w96, h96, m1080, true, 16)
	if freeAnchor.EdgeX != "none" || freeAnchor.EdgeY != "none" {
		t.Fatalf("expected free-floating anchor, got %+v", freeAnchor)
	}

	x1440, y1440, _, exact, ok := ResolvePlacement(freeAnchor, w96, h96, m1440, true, 16)
	if !ok || !exact || x1440 <= 900 || y1440 <= 500 {
		t.Fatalf("expected proportional scale-up on 1440p, got (%d,%d)", x1440, y1440)
	}
	// Back to 1080p restores exact pixel position.
	xBack, yBack, _, _, _ := ResolvePlacement(freeAnchor, w96, h96, m1080, true, 16)
	if xBack != freeAnchor.X || yBack != freeAnchor.Y {
		t.Fatalf("round-trip 1080p = (%d,%d), want (%d,%d)", xBack, yBack, freeAnchor.X, freeAnchor.Y)
	}

	// 2. Right-bottom edge anchored across 1080p <-> 4K (192 DPI) and taskbar changes.
	rbAnchor := CaptureAnchor(1920-w96, 1040-h96, w96, h96, m1080, true, 16)
	if rbAnchor.EdgeX != "right" || rbAnchor.EdgeY != "bottom" {
		t.Fatalf("expected right/bottom anchor, got %+v", rbAnchor)
	}
	w192, h192 := scaledSize(192, 100, 100)
	x4k, y4k, _, _, ok := ResolvePlacement(rbAnchor, w192, h192, m4k, true, 16)
	if !ok || x4k != 3840-w192 || y4k != (2160-80)-h192 {
		t.Fatalf("4K right/bottom docked = (%d,%d), want (%d,%d)", x4k, y4k, 3840-w192, 2080-h192)
	}

	// 3. DPI 96 -> 144 -> 96 non-dragging vs dragging.
	w144, h144 := scaledSize(144, 100, 100)
	sess := NewPlacementSession(DefaultAnchor(w96, h96, m1080))
	if dragDPI := sess.OnDPIChanged(true, w144, h144, m1080, true, 16); dragDPI.ShouldApply || dragDPI.ShouldPersist {
		t.Fatalf("OnDPIChanged during drag should not auto-relocate: %+v", dragDPI)
	}
	dpi144 := sess.OnDPIChanged(false, w144, h144, m1080, true, 16)
	if !dpi144.ShouldApply || dpi144.ShouldPersist || dpi144.X != 1920-w144-8 {
		t.Fatalf("OnDPIChanged 144 DPI = %+v, want X=%d", dpi144, 1920-w144-8)
	}
	dpi96 := sess.OnDPIChanged(false, w96, h96, m1080, true, 16)
	if !dpi96.ShouldApply || dpi96.X != 1920-w96-8 || dpi96.Y != sess.Anchor.Y {
		t.Fatalf("OnDPIChanged back to 96 DPI = %+v, want (%d,%d)", dpi96, 1920-w96-8, sess.Anchor.Y)
	}

	// 4. Taskbar moves from bottom to top or auto-hides.
	topTaskbar := []MonitorSnapshot{{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		Work:       Rect{Left: 0, Top: 48, Right: 1920, Bottom: 1080},
		DPI:        96,
		Primary:    true,
	}}
	tbAct := sess.OnDisplayOrWorkAreaChange(w96, h96, topTaskbar, true, 16)
	if !tbAct.ShouldApply || tbAct.X != 1920-w96-8 || tbAct.Y < 48 {
		t.Fatalf("top taskbar work area change = %+v", tbAct)
	}
}

func TestConfigAnchorRoundTripLegacyAndConcurrentSave(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")

	// 1. Legacy config JSON without Anchor* fields loads cleanly.
	legacyJSON := `{"x":1780,"y":420,"has_pos":true,"opacity":220,"snap_to_edge":true,"always_on_top":true,"poll_interval_ms":1000,"scale_percent":100,"font_scale_percent":100,"theme":"obsidian"}`
	if err := os.WriteFile(p, []byte(legacyJSON), 0o644); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	legacyCfg, err := LoadConfigFrom(p)
	if err != nil {
		t.Fatalf("LoadConfigFrom legacy: %v", err)
	}
	if !legacyCfg.HasPos || legacyCfg.X != 1780 || legacyCfg.Y != 420 || legacyCfg.AnchorMonitor != "" {
		t.Fatalf("unexpected legacy config: %+v", legacyCfg)
	}

	// 2. SetAnchor + SaveConfigTo + LoadConfigFrom round-trip.
	m := []MonitorSnapshot{testPrimaryMonitor(1920, 1080, 40, 96)}
	a := DefaultAnchor(118, 128, m)
	legacyCfg.SetAnchor(a)
	if got := legacyCfg.Anchor(); got != a {
		t.Fatalf("Config.Anchor() mismatch: got %+v want %+v", got, a)
	}
	if err := SaveConfigTo(p, legacyCfg); err != nil {
		t.Fatalf("SaveConfigTo: %v", err)
	}
	reloaded, err := LoadConfigFrom(p)
	if err != nil {
		t.Fatalf("LoadConfigFrom reloaded: %v", err)
	}
	if reloaded != legacyCfg || reloaded.Anchor() != a {
		t.Fatalf("anchor config round-trip mismatch: got %+v want %+v", reloaded, legacyCfg)
	}

	// 3. Concurrent SaveConfigTo must produce valid JSON and leave zero .tmp files behind.
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			c := reloaded
			c.X = int32(100 + idx)
			if err := SaveConfigTo(p, c); err != nil {
				t.Errorf("concurrent SaveConfigTo(%d): %v", idx, err)
			}
		}(i)
	}
	wg.Wait()

	data, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("ReadFile after concurrent saves: %v", err)
	}
	var finalCfg Config
	if err := json.Unmarshal(data, &finalCfg); err != nil {
		t.Fatalf("invalid JSON after concurrent saves: %v", err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	for _, e := range entries {
		if e.Name() != "config.json" {
			t.Fatalf("unexpected leftover temp file: %s", e.Name())
		}
	}
}

func TestCommitResizeResetFindTargetAndSuspendResume(t *testing.T) {
	const w, h int32 = 118, 128
	m1 := testPrimaryMonitor(1920, 1080, 40, 96)
	m2 := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     Rect{Left: 1920, Top: 0, Right: 3840, Bottom: 1080},
		Work:       Rect{Left: 1920, Top: 0, Right: 3840, Bottom: 1040},
		DPI:        96,
	}
	monitors := []MonitorSnapshot{m1, m2}

	// FindTargetMonitor priority: DeviceName -> point -> primary.
	mon, ok := FindTargetMonitor(WindowAnchor{HasPos: true, X: 2500, Y: 300, MonitorDevice: `\\.\DISPLAY2`}, monitors)
	if !ok || mon.DeviceName != `\\.\DISPLAY2` {
		t.Fatalf("FindTargetMonitor exact failed: %+v", mon)
	}
	mon, ok = FindTargetMonitor(WindowAnchor{HasPos: true, X: 2500, Y: 300}, monitors)
	if !ok || mon.DeviceName != `\\.\DISPLAY2` {
		t.Fatalf("FindTargetMonitor point failed: %+v", mon)
	}
	mon, ok = FindTargetMonitor(WindowAnchor{HasPos: true, X: 9999, Y: 9999, MonitorDevice: `\\.\DISPLAY9`}, monitors)
	if !ok || mon.DeviceName != `\\.\DISPLAY1` {
		t.Fatalf("FindTargetMonitor primary fallback failed: %+v", mon)
	}

	// CommitResize keeps right edge docked and persists; invalid rect does not corrupt anchor.
	sess := NewPlacementSession(CaptureAnchor(1920-w, 400, w, h, monitors, true, 16))
	invAct := sess.CommitResize(Rect{Left: -32000, Top: -32000, Right: -31882, Bottom: -31872}, 150, 160, monitors, true, 16)
	if !invAct.ShouldApply || invAct.ShouldPersist {
		t.Fatalf("invalid rect CommitResize should apply fallback without persisting: %+v", invAct)
	}
	resAct := sess.CommitResize(Rect{Left: 1920 - w, Top: 400, Right: 1920, Bottom: 400 + h}, 150, 160, monitors, true, 16)
	if !resAct.ShouldApply || !resAct.ShouldPersist || resAct.X != 1920-150 || resAct.Y != 400 {
		t.Fatalf("CommitResize = %+v, want X=%d Y=400", resAct, 1920-150)
	}

	// Suspend -> DisplayPower(false) -> Dimmed/On(true) while suspended -> Resume restores.
	sess.OnSuspend()
	if act := sess.OnDisplayPower(false, 150, 160, monitors, true, 16); act.ShouldApply {
		t.Fatalf("expected no apply while suspended/off")
	}
	if act := sess.OnDisplayPower(true, 150, 160, monitors, true, 16); act.ShouldApply || sess.DisplayOff {
		t.Fatalf("OnDisplayPower(true) while suspended should clear DisplayOff and defer: %+v", act)
	}
	if act := sess.OnResume(150, 160, monitors, true, 16); !act.ShouldApply || !act.ShouldSettle || !act.ShouldAssertTopmost || act.X != 1920-150 {
		t.Fatalf("OnResume unlocked = %+v", act)
	}

	// ResetToDefault resets anchor to primary monitor default.
	rst := sess.ResetToDefault(w, h, monitors)
	if !rst.ShouldApply || !rst.ShouldPersist || !rst.ShouldAssertTopmost || rst.X != 1920-w-8 {
		t.Fatalf("ResetToDefault = %+v", rst)
	}
}
