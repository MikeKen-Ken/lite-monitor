package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func acceptPrimaryMonitor(w, h, taskbarH int32, dpi uint32) MonitorSnapshot {
	return MonitorSnapshot{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: w, Bottom: h},
		Work:       Rect{Left: 0, Top: 0, Right: w, Bottom: h - taskbarH},
		DPI:        dpi,
		Primary:    true,
	}
}

func acceptNegativeSecondaryMonitor(w, h, taskbarH int32, dpi uint32) MonitorSnapshot {
	return MonitorSnapshot{
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     Rect{Left: -w, Top: 0, Right: 0, Bottom: h},
		Work:       Rect{Left: -w, Top: 0, Right: 0, Bottom: h - taskbarH},
		DPI:        dpi,
		Primary:    false,
	}
}

// AC1: Win+L lock screen collapse -> transient single-monitor shrink -> unlock -> trailing settle tick
// restores exact original edge-anchored and free-floating coordinates with zero config mutation.
func TestAcceptanceLockScreenCollapseRestoreNoConfigMutation(t *testing.T) {
	const w, h int32 = 118, 128
	const snapDist int32 = 16
	full := []MonitorSnapshot{acceptPrimaryMonitor(1920, 1080, 40, 96)}
	collapsed := []MonitorSnapshot{acceptPrimaryMonitor(1024, 768, 40, 96)}
	shrunk := []MonitorSnapshot{acceptPrimaryMonitor(800, 600, 40, 96)}

	cases := []struct {
		name      string
		startX    int32
		startY    int32
		wantEdgeX string
		wantEdgeY string
	}{
		{
			name:      "right_edge_anchored",
			startX:    1920 - w,
			startY:    420,
			wantEdgeX: "right",
			wantEdgeY: "none",
		},
		{
			name:      "left_bottom_corner_anchored",
			startX:    6,
			startY:    1040 - h - 4,
			wantEdgeX: "left",
			wantEdgeY: "bottom",
		},
		{
			name:      "free_floating_interior",
			startX:    640,
			startY:    320,
			wantEdgeX: "none",
			wantEdgeY: "none",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cfgPath := filepath.Join(t.TempDir(), "config.json")
			cfg := DefaultConfig()

			sess := NewPlacementSession(WindowAnchor{})
			commit := sess.CommitDrag(tc.startX, tc.startY, w, h, full, true, snapDist)
			if !commit.ShouldApply || !commit.ShouldPersist {
				t.Fatalf("CommitDrag action = %+v, want ShouldApply & ShouldPersist", commit)
			}
			cfg.SetAnchor(sess.Anchor)
			if err := SaveConfigTo(cfgPath, cfg); err != nil {
				t.Fatalf("SaveConfigTo: %v", err)
			}

			if sess.Anchor.EdgeX != tc.wantEdgeX || sess.Anchor.EdgeY != tc.wantEdgeY {
				t.Fatalf("captured edges = (%q,%q), want (%q,%q)", sess.Anchor.EdgeX, sess.Anchor.EdgeY, tc.wantEdgeX, tc.wantEdgeY)
			}
			origX, origY := sess.Anchor.X, sess.Anchor.Y
			origAnchor := sess.Anchor
			origCfg := cfg

			// Win+L lock + multiple transient display shrink events (including empty topology).
			if act := sess.OnLock(); act.ShouldApply || act.ShouldPersist {
				t.Fatalf("OnLock must not apply or persist: %+v", act)
			}
			for _, topo := range [][]MonitorSnapshot{collapsed, shrunk, nil} {
				act := sess.OnDisplayOrWorkAreaChange(w, h, topo, true, snapDist)
				if act.ShouldApply || act.ShouldPersist || !sess.SettlePending {
					t.Fatalf("transient lock topology %v action = %+v, SettlePending=%v", topo, act, sess.SettlePending)
				}
				if sess.Anchor != origAnchor {
					t.Fatalf("sess.Anchor mutated during lock: got %+v want %+v", sess.Anchor, origAnchor)
				}
			}

			// Unlock -> immediate restore + trailing settle timer request.
			unlockAct := sess.OnUnlock(w, h, full, true, snapDist)
			if !unlockAct.ShouldApply || !unlockAct.ShouldSettle || !unlockAct.ShouldAssertTopmost || unlockAct.ShouldPersist {
				t.Fatalf("OnUnlock action = %+v", unlockAct)
			}
			if unlockAct.X != origX || unlockAct.Y != origY {
				t.Fatalf("OnUnlock pos = (%d,%d), want (%d,%d)", unlockAct.X, unlockAct.Y, origX, origY)
			}

			// Post-unlock transient jitter before final settle tick.
			jitterAct := sess.OnDisplayOrWorkAreaChange(w, h, collapsed, true, snapDist)
			if !jitterAct.ShouldSettle || jitterAct.ShouldPersist {
				t.Fatalf("post-unlock jitter action = %+v", jitterAct)
			}
			settleAct := sess.OnSettleTick(w, h, full, true, snapDist)
			if !settleAct.ShouldApply || settleAct.ShouldSettle || settleAct.ShouldPersist || !settleAct.ShouldAssertTopmost {
				t.Fatalf("OnSettleTick action = %+v", settleAct)
			}
			if settleAct.X != origX || settleAct.Y != origY {
				t.Fatalf("OnSettleTick pos = (%d,%d), want (%d,%d)", settleAct.X, settleAct.Y, origX, origY)
			}

			// Zero config or anchor mutation.
			if sess.Anchor != origAnchor {
				t.Fatalf("Anchor mutated after unlock/settle: got %+v want %+v", sess.Anchor, origAnchor)
			}
			reloaded, err := LoadConfigFrom(cfgPath)
			if err != nil {
				t.Fatalf("LoadConfigFrom: %v", err)
			}
			if reloaded != origCfg || reloaded.X != origCfg.X || reloaded.Y != origCfg.Y {
				t.Fatalf("Config mutated on disk: got %+v want %+v", reloaded, origCfg)
			}
		})
	}
}

// AC2: DPMS display off -> dimmed -> display on -> settle cycle,
// and missed-display-on unlock fail-safe recovery.
func TestAcceptanceDPMSDisplayCycleAndMissedDisplayOnRecovery(t *testing.T) {
	const w, h int32 = 118, 128
	const snapDist int32 = 16
	full := []MonitorSnapshot{acceptPrimaryMonitor(1920, 1080, 40, 96)}
	shrunk := []MonitorSnapshot{acceptPrimaryMonitor(1024, 768, 40, 96)}

	anchor := CaptureAnchor(1920-w-8, 300, w, h, full, true, snapDist)
	sess := NewPlacementSession(anchor)

	// Phase A: Display Off -> transient shrink -> Dimmed/On (GUID_CONSOLE_DISPLAY_STATE Data[0] = 2/1 -> on=true) -> settle.
	if act := sess.OnDisplayPower(false, w, h, full, true, snapDist); act.ShouldApply || act.ShouldPersist || !sess.DisplayOff {
		t.Fatalf("OnDisplayPower(false) = %+v, DisplayOff=%v", act, sess.DisplayOff)
	}
	if act := sess.OnDisplayOrWorkAreaChange(w, h, shrunk, true, snapDist); act.ShouldApply || !sess.SettlePending {
		t.Fatalf("display change while DisplayOff should defer: %+v", act)
	}
	if act := sess.OnSettleTick(w, h, full, true, snapDist); act.ShouldApply {
		t.Fatalf("settle tick while DisplayOff must be suppressed: %+v", act)
	}

	// Dimmed (state=2) / On (state=1) both pass on=true.
	dimAct := sess.OnDisplayPower(true, w, h, full, true, snapDist)
	if !dimAct.ShouldApply || !dimAct.ShouldSettle || !dimAct.ShouldAssertTopmost || dimAct.ShouldPersist || sess.DisplayOff {
		t.Fatalf("OnDisplayPower(true/dimmed) = %+v, DisplayOff=%v", dimAct, sess.DisplayOff)
	}
	if dimAct.X != anchor.X || dimAct.Y != anchor.Y {
		t.Fatalf("display on pos = (%d,%d), want (%d,%d)", dimAct.X, dimAct.Y, anchor.X, anchor.Y)
	}

	settleAct := sess.OnSettleTick(w, h, full, true, snapDist)
	if !settleAct.ShouldApply || settleAct.ShouldPersist || settleAct.X != anchor.X || settleAct.Y != anchor.Y {
		t.Fatalf("DPMS settle tick = %+v, want (%d,%d)", settleAct, anchor.X, anchor.Y)
	}

	// Phase B: Missed Display-On event fail-safe (DisplayOff -> Lock -> DisplayChange -> Unlock without DisplayOn).
	sess.OnDisplayPower(false, w, h, full, true, snapDist)
	sess.OnLock()
	sess.OnDisplayOrWorkAreaChange(w, h, shrunk, true, snapDist)

	unlockAct := sess.OnUnlock(w, h, full, true, snapDist)
	if !unlockAct.ShouldApply || !unlockAct.ShouldSettle || !unlockAct.ShouldAssertTopmost || unlockAct.ShouldPersist {
		t.Fatalf("fail-safe unlock action = %+v", unlockAct)
	}
	if sess.Locked || sess.DisplayOff || sess.Suspended {
		t.Fatalf("fail-safe unlock must clear all lock/power flags: locked=%v off=%v susp=%v", sess.Locked, sess.DisplayOff, sess.Suspended)
	}
	if unlockAct.X != anchor.X || unlockAct.Y != anchor.Y {
		t.Fatalf("fail-safe unlock pos = (%d,%d), want (%d,%d)", unlockAct.X, unlockAct.Y, anchor.X, anchor.Y)
	}

	finalTick := sess.OnSettleTick(w, h, full, true, snapDist)
	if !finalTick.ShouldApply || finalTick.X != anchor.X || finalTick.Y != anchor.Y {
		t.Fatalf("fail-safe settle tick = %+v, want (%d,%d)", finalTick, anchor.X, anchor.Y)
	}
}

// AC3: Sleep (OnSuspend) -> transient display events -> resume (OnResume) -> settle cycle,
// plus wall-clock sleep gap (> 15s wall clock vs short interval) resetting Sampler/NetSpeedTracker/ProcSampler without spike.
func TestAcceptanceSleepResumeAndWallClockGapReset(t *testing.T) {
	const w, h int32 = 118, 128
	const snapDist int32 = 16
	primary := acceptPrimaryMonitor(1920, 1080, 40, 96)
	secondary := acceptNegativeSecondaryMonitor(1920, 1080, 40, 96)
	dual := []MonitorSnapshot{primary, secondary}
	singleCollapsed := []MonitorSnapshot{acceptPrimaryMonitor(1024, 768, 40, 96)}

	anchor := CaptureAnchor(-1920, 350, w, h, dual, true, snapDist)
	sess := NewPlacementSession(anchor)

	if act := sess.OnSuspend(); act.ShouldApply || act.ShouldPersist || !sess.Suspended {
		t.Fatalf("OnSuspend = %+v, Suspended=%v", act, sess.Suspended)
	}
	if act := sess.OnDisplayOrWorkAreaChange(w, h, singleCollapsed, true, snapDist); act.ShouldApply || !sess.SettlePending {
		t.Fatalf("display change while suspended should defer: %+v", act)
	}
	if act := sess.OnDisplayOrWorkAreaChange(w, h, nil, true, snapDist); act.ShouldApply {
		t.Fatalf("empty monitor event while suspended should defer: %+v", act)
	}

	resAct := sess.OnResume(w, h, dual, true, snapDist)
	if !resAct.ShouldApply || !resAct.ShouldSettle || !resAct.ShouldAssertTopmost || resAct.ShouldPersist || sess.Suspended {
		t.Fatalf("OnResume = %+v, Suspended=%v", resAct, sess.Suspended)
	}
	if resAct.X != -1920 || resAct.Y != 350 {
		t.Fatalf("OnResume pos = (%d,%d), want (-1920,350)", resAct.X, resAct.Y)
	}

	settle := sess.OnSettleTick(w, h, dual, true, snapDist)
	if !settle.ShouldApply || settle.ShouldPersist || settle.X != -1920 || settle.Y != 350 {
		t.Fatalf("post-resume settle = %+v, want (-1920,350)", settle)
	}

	// Wall-clock sleep gap (> 15s wall clock while monotonic reading is stripped/stale) must reset rate trackers without spike.
	t0 := time.Now()
	t1 := t0.Add(1 * time.Second)
	tWake := t1.Round(0).Add(25 * time.Second)
	tPostWake := tWake.Add(1 * time.Second)

	if !isSleepGapOrClockJump(t1, tWake) {
		t.Fatalf("expected isSleepGapOrClockJump=true for >15s wall-clock jump")
	}

	// 1) Sampler system network rates.
	sampler := &Sampler{}
	if up, down := sampler.computeNetworkRates(10_000, 20_000, t0); up != 0 || down != 0 {
		t.Fatalf("expected (0,0) on prime, got (%d,%d)", up, down)
	}
	if up, down := sampler.computeNetworkRates(11_000, 20_500, t1); up != 500 || down != 1000 {
		t.Fatalf("expected (500,1000) before sleep, got (%d,%d)", up, down)
	}
	if up, down := sampler.computeNetworkRates(100_000_000, 50_000_000, tWake); up != 0 || down != 0 {
		t.Fatalf("expected (0,0) on wake reset without spike, got (%d,%d)", up, down)
	}
	if up, down := sampler.computeNetworkRates(100_004_000, 50_002_000, tPostWake); up != 2000 || down != 4000 {
		t.Fatalf("expected (2000,4000) post-wake rate, got (%d,%d)", up, down)
	}

	// 2) NetSpeedTracker per-PID ETW rates.
	tracker := NewNetSpeedTracker()
	tracker.addBytes(42, 1024, true, false)
	if _, ok := tracker.snapshotRatesAt(t0); ok {
		t.Fatalf("expected initial NetSpeedTracker snapshot to prime")
	}
	tracker.addBytes(42, 2048, true, false)
	rates, ok := tracker.snapshotRatesAt(t1)
	if !ok || rates[42][0] != 2048 {
		t.Fatalf("expected pre-sleep ETW rate 2048, got ok=%v rates=%v", ok, rates)
	}
	tracker.addBytes(42, 50_000_000, true, false)
	if r, ok := tracker.snapshotRatesAt(tWake); ok || r != nil {
		t.Fatalf("expected NetSpeedTracker sleep-gap reset (nil,false), got ok=%v r=%v", ok, r)
	}
	tracker.addBytes(42, 4096, true, false)
	rates, ok = tracker.snapshotRatesAt(tPostWake)
	if !ok || rates[42][0] != 4096 {
		t.Fatalf("expected post-wake ETW rate 4096, got ok=%v rates=%v", ok, rates)
	}

	// 3) ProcSampler CPU top.
	ps := NewProcSampler(nil)
	raw0 := map[uint32]rawProcInfo{77: {PID: 77, Name: "app.exe", CreateTime: 10, KernelUser: 1000, MemBytes: 1024}}
	raw1 := map[uint32]rawProcInfo{77: {PID: 77, Name: "app.exe", CreateTime: 10, KernelUser: 2_000_000, MemBytes: 1024}}
	rawWake := map[uint32]rawProcInfo{77: {PID: 77, Name: "app.exe", CreateTime: 10, KernelUser: 900_000_000, MemBytes: 1024}}
	rawPost := map[uint32]rawProcInfo{77: {PID: 77, Name: "app.exe", CreateTime: 10, KernelUser: 902_000_000, MemBytes: 1024}}

	if _, primed := ps.sampleCPUTopAt(raw0, t0, 8); primed {
		t.Fatalf("expected initial sampleCPUTopAt primed=false")
	}
	if entries, primed := ps.sampleCPUTopAt(raw1, t1, 8); !primed || len(entries) == 0 {
		t.Fatalf("expected pre-sleep CPU entries, primed=%v len=%d", primed, len(entries))
	}
	if entries, primed := ps.sampleCPUTopAt(rawWake, tWake, 8); primed || entries != nil {
		t.Fatalf("expected ProcSampler sleep-gap reset, got primed=%v entries=%v", primed, entries)
	}
	if entries, primed := ps.sampleCPUTopAt(rawPost, tPostWake, 8); !primed || len(entries) == 0 {
		t.Fatalf("expected post-wake CPU sampling to recover cleanly, primed=%v len=%d", primed, len(entries))
	}
}

// AC4: Multi-monitor disconnect (including negative-coordinate secondary monitor) ->
// temporary fallback display without overwriting anchor -> monitor reconnect -> exact restoration.
func TestAcceptanceMultiMonitorDisconnectAndReconnect(t *testing.T) {
	const w, h int32 = 118, 128
	const snapDist int32 = 16
	primary := acceptPrimaryMonitor(1920, 1080, 40, 96)
	negSec := acceptNegativeSecondaryMonitor(1920, 1080, 40, 144)
	dual := []MonitorSnapshot{primary, negSec}
	single := []MonitorSnapshot{primary}

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	cfg := DefaultConfig()

	sess := NewPlacementSession(WindowAnchor{})
	// Place free-floating window on negative-coordinate secondary monitor (-1100, 260).
	drag := sess.CommitDrag(-1100, 260, w, h, dual, true, snapDist)
	if !drag.ShouldApply || !drag.ShouldPersist || drag.X != -1100 || drag.Y != 260 {
		t.Fatalf("CommitDrag on negative monitor = %+v", drag)
	}
	cfg.SetAnchor(sess.Anchor)
	if err := SaveConfigTo(cfgPath, cfg); err != nil {
		t.Fatalf("SaveConfigTo: %v", err)
	}
	origAnchor := sess.Anchor
	origCfg := cfg

	// Secondary monitor disconnects -> fallback onto primary without mutating anchor or disk config.
	fb := sess.OnDisplayOrWorkAreaChange(w, h, single, true, snapDist)
	if !fb.ShouldApply || fb.ShouldPersist || fb.ExactMonitor {
		t.Fatalf("disconnect fallback action = %+v", fb)
	}
	if fb.X < primary.Work.Left || fb.X+w > primary.Work.Right || fb.Y < primary.Work.Top || fb.Y+h > primary.Work.Bottom {
		t.Fatalf("fallback (%d,%d) outside primary work %+v", fb.X, fb.Y, primary.Work)
	}
	if sess.Anchor != origAnchor {
		t.Fatalf("anchor overwritten during disconnect: got %+v want %+v", sess.Anchor, origAnchor)
	}
	onDisk, err := LoadConfigFrom(cfgPath)
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	if onDisk != origCfg || onDisk.AnchorMonitor != `\\.\DISPLAY2` {
		t.Fatalf("disk config overwritten during disconnect: %+v", onDisk)
	}

	// Secondary monitor reconnects -> exact restoration to (-1100, 260) on DISPLAY2.
	rec := sess.OnDisplayOrWorkAreaChange(w, h, dual, true, snapDist)
	if !rec.ShouldApply || rec.ShouldPersist || !rec.ExactMonitor || rec.X != -1100 || rec.Y != 260 {
		t.Fatalf("reconnect action = %+v, want (-1100,260) ExactMonitor=true", rec)
	}
	settle := sess.OnSettleTick(w, h, dual, true, snapDist)
	if !settle.ShouldApply || !settle.ExactMonitor || settle.X != -1100 || settle.Y != 260 {
		t.Fatalf("reconnect settle = %+v, want (-1100,260)", settle)
	}
}

// AC5: Resolution changes (1080p <-> 4K), DPI scaling changes (96 <-> 144 <-> 192, non-drag & mid-drag),
// taskbar work-area changes (SPI_SETWORKAREA), and legacy config.json migration & persistence safety.
func TestAcceptanceResolutionDPITaskbarAndLegacyMigration(t *testing.T) {
	const snapDist int32 = 16
	m1080 := []MonitorSnapshot{acceptPrimaryMonitor(1920, 1080, 40, 96)}
	m4k := []MonitorSnapshot{acceptPrimaryMonitor(3840, 2160, 80, 192)}

	w96, h96 := scaledSize(96, 100, 100)
	w144, h144 := scaledSize(144, 100, 100)
	w192, h192 := scaledSize(192, 100, 100)

	// 1. Resolution 1080p <-> 4K for default 8px-margin right-docked, flush right-snapped, and free-floating anchors.
	dockAnchor := DefaultAnchor(w96, h96, m1080)
	dockSess := NewPlacementSession(dockAnchor)
	act4k := dockSess.OnDisplayOrWorkAreaChange(w192, h192, m4k, true, snapDist)
	if !act4k.ShouldApply || act4k.ShouldPersist || act4k.X != 3840-w192-8 {
		t.Fatalf("4K docked X = %d, want %d (act=%+v)", act4k.X, 3840-w192-8, act4k)
	}
	actBack := dockSess.OnDisplayOrWorkAreaChange(w96, h96, m1080, true, snapDist)
	if !actBack.ShouldApply || actBack.X != dockAnchor.X || actBack.Y != dockAnchor.Y {
		t.Fatalf("1080p restore = (%d,%d), want (%d,%d)", actBack.X, actBack.Y, dockAnchor.X, dockAnchor.Y)
	}

	flushAnchor := CaptureAnchor(1920-w96-8, 360, w96, h96, m1080, true, snapDist)
	if flushAnchor.EdgeX != "right" || flushAnchor.OffsetX != 0 || flushAnchor.X != 1920-w96 {
		t.Fatalf("flush right-snapped anchor = %+v, want EdgeX=right OffsetX=0 X=%d", flushAnchor, 1920-w96)
	}
	flushSess := NewPlacementSession(flushAnchor)
	flush4k := flushSess.OnDisplayOrWorkAreaChange(w192, h192, m4k, true, snapDist)
	if !flush4k.ShouldApply || flush4k.X != 3840-w192 {
		t.Fatalf("4K flush docked X = %d, want %d", flush4k.X, 3840-w192)
	}
	flushBack := flushSess.OnDisplayOrWorkAreaChange(w96, h96, m1080, true, snapDist)
	if !flushBack.ShouldApply || flushBack.X != 1920-w96 || flushBack.Y != flushAnchor.Y {
		t.Fatalf("1080p flush restore = (%d,%d), want (%d,%d)", flushBack.X, flushBack.Y, 1920-w96, flushAnchor.Y)
	}

	freeAnchor := CaptureAnchor(700, 380, w96, h96, m1080, true, snapDist)
	x4k, y4k, _, exact4k, ok4k := ResolvePlacement(freeAnchor, w192, h192, m4k, true, snapDist)
	if !ok4k || !exact4k || x4k <= 700 || y4k <= 380 {
		t.Fatalf("4K free-floating proportional mapping failed: (%d,%d) exact=%v ok=%v", x4k, y4k, exact4k, ok4k)
	}
	x1080, y1080, _, _, _ := ResolvePlacement(freeAnchor, w96, h96, m1080, true, snapDist)
	if x1080 != freeAnchor.X || y1080 != freeAnchor.Y {
		t.Fatalf("1080p free-floating round-trip = (%d,%d), want (%d,%d)", x1080, y1080, freeAnchor.X, freeAnchor.Y)
	}

	// 2. DPI scaling 96 -> 144 -> 192 -> 96 (non-drag vs mid-drag).
	if midDrag := dockSess.OnDPIChanged(true, w144, h144, m1080, true, snapDist); midDrag.ShouldApply || midDrag.ShouldPersist {
		t.Fatalf("mid-drag DPI change must not auto-relocate or persist: %+v", midDrag)
	}
	for _, step := range []struct {
		dpi   uint32
		w, h  int32
		wantX int32
	}{
		{144, w144, h144, 1920 - w144 - 8},
		{192, w192, h192, 1920 - w192 - 8},
		{96, w96, h96, dockAnchor.X},
	} {
		dpiAct := dockSess.OnDPIChanged(false, step.w, step.h, m1080, true, snapDist)
		if !dpiAct.ShouldApply || !dpiAct.ShouldSettle || dpiAct.ShouldPersist || dpiAct.X != step.wantX {
			t.Fatalf("DPI %d non-drag action = %+v, want X=%d", step.dpi, dpiAct, step.wantX)
		}
	}

	// 3. Taskbar work-area changes (SPI_SETWORKAREA: bottom -> top -> right -> auto-hide -> bottom).
	cornerAnchor := CaptureAnchor(1920-w96, 1040-h96, w96, h96, m1080, true, snapDist)
	cornerSess := NewPlacementSession(cornerAnchor)
	topTaskbar := []MonitorSnapshot{{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		Work:       Rect{Left: 0, Top: 48, Right: 1920, Bottom: 1080},
		DPI:        96,
		Primary:    true,
	}}
	rightTaskbar := []MonitorSnapshot{{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		Work:       Rect{Left: 0, Top: 0, Right: 1860, Bottom: 1080},
		DPI:        96,
		Primary:    true,
	}}
	if act := cornerSess.OnDisplayOrWorkAreaChange(w96, h96, topTaskbar, true, snapDist); !act.ShouldApply || act.X != 1920-w96 || act.Y != 1080-h96 {
		t.Fatalf("top taskbar bottom-right dock = %+v, want (%d,%d)", act, 1920-w96, 1080-h96)
	}
	if act := cornerSess.OnDisplayOrWorkAreaChange(w96, h96, rightTaskbar, true, snapDist); !act.ShouldApply || act.X != 1860-w96 || act.Y != 1080-h96 {
		t.Fatalf("right taskbar bottom-right dock = %+v, want (%d,%d)", act, 1860-w96, 1080-h96)
	}
	if act := cornerSess.OnDisplayOrWorkAreaChange(w96, h96, m1080, true, snapDist); !act.ShouldApply || act.X != cornerAnchor.X || act.Y != cornerAnchor.Y {
		t.Fatalf("restored bottom taskbar = %+v, want (%d,%d)", act, cornerAnchor.X, cornerAnchor.Y)
	}

	// 4. Legacy config.json migration (HasPos=true, empty Anchor*) & offline monitor safety.
	t.Run("legacy_config_migration_and_offline_safety", func(t *testing.T) {
		dir := t.TempDir()
		p := filepath.Join(dir, "config.json")
		// Legacy config placed near right edge of primary monitor.
		legacyJSON := `{"x":1798,"y":420,"has_pos":true,"opacity":220,"snap_to_edge":true,"always_on_top":true,"poll_interval_ms":1000,"scale_percent":100,"font_scale_percent":100,"theme":"obsidian"}`
		if err := os.WriteFile(p, []byte(legacyJSON), 0o644); err != nil {
			t.Fatalf("write legacy json: %v", err)
		}
		cfg, err := LoadConfigFrom(p)
		if err != nil {
			t.Fatalf("LoadConfigFrom: %v", err)
		}
		if !cfg.HasPos || cfg.AnchorMonitor != "" || cfg.AnchorEdgeX != "" {
			t.Fatalf("unexpected pre-migration anchor fields: %+v", cfg)
		}

		// Simulate startup migration when target monitor is online.
		migrated := CaptureAnchor(cfg.X, cfg.Y, w96, h96, m1080, cfg.SnapToEdge, snapDist)
		if migrated.MonitorDevice != `\\.\DISPLAY1` || migrated.EdgeX != "right" || migrated.X != 1920-w96 {
			t.Fatalf("migrated anchor = %+v", migrated)
		}
		cfg.SetAnchor(migrated)
		if err := SaveConfigTo(p, cfg); err != nil {
			t.Fatalf("SaveConfigTo migrated: %v", err)
		}
		reloaded, err := LoadConfigFrom(p)
		if err != nil {
			t.Fatalf("LoadConfigFrom migrated: %v", err)
		}
		if reloaded.Anchor() != migrated {
			t.Fatalf("migrated round-trip mismatch: got %+v want %+v", reloaded.Anchor(), migrated)
		}

		// Offline secondary monitor legacy config: placed on negative secondary monitor (-1850, 250),
		// started while only primary is online -> fallback display does NOT overwrite cfg.X/Y on disk.
		negPath := filepath.Join(dir, "legacy_neg.json")
		negLegacyJSON := `{"x":-1850,"y":250,"has_pos":true,"opacity":220,"snap_to_edge":true,"always_on_top":true,"poll_interval_ms":1000,"scale_percent":100,"font_scale_percent":100,"theme":"obsidian"}`
		if err := os.WriteFile(negPath, []byte(negLegacyJSON), 0o644); err != nil {
			t.Fatalf("write neg legacy json: %v", err)
		}
		negCfg, err := LoadConfigFrom(negPath)
		if err != nil {
			t.Fatalf("LoadConfigFrom neg legacy: %v", err)
		}
		fbX, fbY, _, exact, ok := ResolvePlacement(negCfg.Anchor(), w96, h96, m1080, negCfg.SnapToEdge, snapDist)
		if !ok || exact || fbX < 0 || fbY < 0 {
			t.Fatalf("offline legacy fallback = (%d,%d) exact=%v ok=%v", fbX, fbY, exact, ok)
		}
		// Persisted legacy config must remain untouched on disk until original monitor returns.
		stillNeg, err := LoadConfigFrom(negPath)
		if err != nil {
			t.Fatalf("LoadConfigFrom neg legacy re-read: %v", err)
		}
		if stillNeg.X != -1850 || stillNeg.Y != 250 || stillNeg.AnchorMonitor != "" {
			t.Fatalf("offline legacy config mutated: %+v", stillNeg)
		}

		// Once secondary monitor appears, ResolvePlacement locates DISPLAY2 accurately.
		negSec := acceptNegativeSecondaryMonitor(1920, 1080, 40, 96)
		dual := []MonitorSnapshot{m1080[0], negSec}
		rx, ry, target, exactNow, okNow := ResolvePlacement(stillNeg.Anchor(), w96, h96, dual, stillNeg.SnapToEdge, snapDist)
		if !okNow || !exactNow || target.DeviceName != `\\.\DISPLAY2` || rx != -1850 || ry != 250 {
			t.Fatalf("reappeared neg legacy resolve = (%d,%d) target=%q exact=%v ok=%v", rx, ry, target.DeviceName, exactNow, okNow)
		}
	})
}

// AC6: Self-update relaunch command includes --relaunch so the restarted binary bypasses
// the single-instance mutex wait cleanly.
func TestAcceptanceSelfUpdateRelaunchArg(t *testing.T) {
	paths := []string{
		`C:\LiteMonitor\LiteMonitor.exe`,
		`C:\Program Files\Lite Monitor\LiteMonitor.exe`,
	}
	for _, exePath := range paths {
		cmd := buildRestartCmd(exePath)
		if cmd == nil {
			t.Fatalf("buildRestartCmd(%q) returned nil", exePath)
		}
		if cmd.Path != exePath {
			t.Fatalf("cmd.Path = %q, want %q", cmd.Path, exePath)
		}
		if len(cmd.Args) != 2 || cmd.Args[0] != exePath || cmd.Args[1] != "--relaunch" {
			t.Fatalf("cmd.Args = %v, want [%q --relaunch]", cmd.Args, exePath)
		}
	}
}
