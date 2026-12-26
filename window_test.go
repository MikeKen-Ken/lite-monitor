package main

import (
	"testing"
	"unsafe"
)

func TestWin32StructLayoutsAndGUID(t *testing.T) {
	if got := unsafe.Sizeof(monitorInfoExW{}); got != 104 {
		t.Fatalf("unsafe.Sizeof(monitorInfoExW{}) = %d, want 104", got)
	}
	if got := unsafe.Sizeof(powerBroadcastSetting{}); got != 24 {
		t.Fatalf("unsafe.Sizeof(powerBroadcastSetting{}) = %d, want 24", got)
	}
	wantGUID := [16]byte{
		0x56, 0x95, 0xE6, 0x6F,
		0x4A, 0x70,
		0xA0, 0x47,
		0x8F, 0x24,
		0xC2, 0x8D, 0x93, 0x6F, 0xDA, 0x47,
	}
	if guidConsoleDisplayState != wantGUID {
		t.Fatalf("guidConsoleDisplayState = %x, want %x", guidConsoleDisplayState, wantGUID)
	}
}

func TestParseConsoleDisplayPowerSetting(t *testing.T) {
	if on, ok := parseConsoleDisplayPowerSetting(0); ok || on {
		t.Fatalf("nil lParam: got (%v, %v), want (false, false)", on, ok)
	}

	cases := []struct {
		name   string
		guid   [16]byte
		length uint32
		state  byte
		wantOn bool
		wantOK bool
	}{
		{
			name:   "display off (0)",
			guid:   guidConsoleDisplayState,
			length: 4,
			state:  0,
			wantOn: false,
			wantOK: true,
		},
		{
			name:   "display on (1)",
			guid:   guidConsoleDisplayState,
			length: 4,
			state:  1,
			wantOn: true,
			wantOK: true,
		},
		{
			name:   "display dimmed (2) must not mark off",
			guid:   guidConsoleDisplayState,
			length: 4,
			state:  2,
			wantOn: true,
			wantOK: true,
		},
		{
			name:   "single byte DataLength=1",
			guid:   guidConsoleDisplayState,
			length: 1,
			state:  2,
			wantOn: true,
			wantOK: true,
		},
		{
			name:   "zero DataLength rejected",
			guid:   guidConsoleDisplayState,
			length: 0,
			state:  1,
			wantOn: false,
			wantOK: false,
		},
		{
			name:   "unrelated GUID rejected",
			guid:   [16]byte{0x01, 0x02, 0x03},
			length: 4,
			state:  0,
			wantOn: false,
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			pbs := powerBroadcastSetting{
				PowerSetting: tc.guid,
				DataLength:   tc.length,
			}
			pbs.Data[0] = tc.state
			on, ok := parseConsoleDisplayPowerSetting(uintptr(unsafe.Pointer(&pbs)))
			if on != tc.wantOn || ok != tc.wantOK {
				t.Fatalf("got (%v, %v), want (%v, %v)", on, ok, tc.wantOn, tc.wantOK)
			}
		})
	}
}

func TestResolveStartupPlacementAndLegacyMigration(t *testing.T) {
	primary := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY1`,
		Bounds:     Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1080},
		Work:       Rect{Left: 0, Top: 0, Right: 1920, Bottom: 1040},
		DPI:        96,
		Primary:    true,
	}
	leftNeg := MonitorSnapshot{
		DeviceName: `\\.\DISPLAY2`,
		Bounds:     Rect{Left: -1920, Top: 0, Right: 0, Bottom: 1080},
		Work:       Rect{Left: -1920, Top: 0, Right: 0, Bottom: 1040},
		DPI:        144,
		Primary:    false,
	}
	monitors := []MonitorSnapshot{primary, leftNeg}
	w, h := int32(148), int32(162)

	t.Run("fresh config without position uses DefaultAnchor", func(t *testing.T) {
		cfg := DefaultConfig()
		x, y, anchor, commit := resolveStartupPlacement(cfg, w, h, monitors, primary.Work)
		if !commit {
			t.Fatalf("expected shouldCommit=true for fresh config")
		}
		if x != 1920-w-8 {
			t.Fatalf("default x = %d, want %d", x, 1920-w-8)
		}
		if anchor.MonitorDevice != `\\.\DISPLAY1` || anchor.EdgeX != "right" || anchor.X != x || anchor.Y != y {
			t.Fatalf("unexpected default anchor: %+v", anchor)
		}
	})

	t.Run("legacy config on negative secondary monitor migrates and captures edge", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.HasPos = true
		cfg.X = -w - 4 // within snapDistancePx (16) of leftNeg.Work.Right (0)
		cfg.Y = 300
		x, y, anchor, commit := resolveStartupPlacement(cfg, w, h, monitors, primary.Work)
		if !commit {
			t.Fatalf("expected shouldCommit=true for online negative secondary monitor")
		}
		if x != -w || y != 300 {
			t.Fatalf("migrated pos = (%d,%d), want (%d,300)", x, y, -w)
		}
		if anchor.MonitorDevice != `\\.\DISPLAY2` || anchor.EdgeX != "right" {
			t.Fatalf("unexpected migrated anchor: %+v", anchor)
		}
	})

	t.Run("legacy config on disconnected monitor preserves original cfg X/Y", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.HasPos = true
		cfg.X = -1500
		cfg.Y = 400
		onlyPrimary := []MonitorSnapshot{primary}
		x, y, anchor, commit := resolveStartupPlacement(cfg, w, h, onlyPrimary, primary.Work)
		if commit {
			t.Fatalf("must not commit/overwrite cfg when legacy monitor is disconnected")
		}
		if x != 0 || y != 400 {
			t.Fatalf("temporary clamped display pos = (%d,%d), want (0,400)", x, y)
		}
		if anchor.X != -1500 || anchor.Y != 400 || anchor.MonitorDevice != "" {
			t.Fatalf("anchor modified while disconnected: %+v", anchor)
		}
	})

	t.Run("migrated config resolves without re-committing", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.SetAnchor(WindowAnchor{
			HasPos:        true,
			X:             -w,
			Y:             200,
			EdgeX:         "right",
			EdgeY:         "none",
			OffsetX:       0,
			RelX:          1.0,
			RelY:          0.25,
			MonitorDevice: `\\.\DISPLAY2`,
			MonitorWork:   leftNeg.Work,
		})
		x, y, _, commit := resolveStartupPlacement(cfg, w, h, monitors, primary.Work)
		if commit {
			t.Fatalf("already-migrated config should not re-commit")
		}
		if x != -w || y != 200 {
			t.Fatalf("resolved pos = (%d,%d), want (%d,200)", x, y, -w)
		}
	})

	t.Run("empty monitors slice falls back safely", func(t *testing.T) {
		cfg := DefaultConfig()
		cfg.HasPos = true
		cfg.X = 2500
		cfg.Y = 2000
		x, y, _, commit := resolveStartupPlacement(cfg, w, h, nil, primary.Work)
		if commit {
			t.Fatalf("empty monitors must not commit legacy position")
		}
		if x != primary.Work.Right-w || y != primary.Work.Bottom-h {
			t.Fatalf("fallback clamped pos = (%d,%d), want (%d,%d)", x, y, primary.Work.Right-w, primary.Work.Bottom-h)
		}
	})
}

func TestEnumMonitorsSanity(t *testing.T) {
	monitors := enumMonitors()
	if len(monitors) == 0 {
		t.Skip("no monitors enumerated in current session")
	}
	for i, m := range monitors {
		if m.Bounds.Right <= m.Bounds.Left || m.Bounds.Bottom <= m.Bounds.Top {
			t.Fatalf("monitor %d invalid bounds: %+v", i, m.Bounds)
		}
		if m.Work.Right <= m.Work.Left || m.Work.Bottom <= m.Work.Top {
			t.Fatalf("monitor %d invalid work: %+v", i, m.Work)
		}
		if m.DPI < 96 {
			t.Fatalf("monitor %d DPI = %d, want >= 96", i, m.DPI)
		}
	}
}
