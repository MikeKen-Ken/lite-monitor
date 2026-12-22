package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
	"unsafe"
)

func TestMibIfRow2Size(t *testing.T) {
	got := unsafe.Sizeof(mibIfRow2{})
	if got != 1352 {
		t.Fatalf("mibIfRow2 size = %d, want 1352", got)
	}
}

func TestFormatSpeed(t *testing.T) {
	cases := []struct {
		bps  uint64
		want string
	}{
		{0, "0B/s"},
		{512, "512B/s"},
		{1024, "1KB/s"},
		{51 * 1024, "51KB/s"},
		{205 * 1024, "205KB/s"},
		{1024 * 1024, "1.0MB/s"},
		{3 * 1024 * 1024 / 2, "1.5MB/s"},
		{2 * 1024 * 1024 * 1024, "2.00GB/s"},
	}
	for _, tc := range cases {
		if got := FormatSpeed(tc.bps); got != tc.want {
			t.Errorf("FormatSpeed(%d) = %q, want %q", tc.bps, got, tc.want)
		}
	}
}

func TestFormatPercentAndColors(t *testing.T) {
	if got := FormatPercent(-1); got != "--" {
		t.Errorf("FormatPercent(-1) = %q, want --", got)
	}
	if got := FormatPercent(8); got != "8%" {
		t.Errorf("FormatPercent(8) = %q, want 8%%", got)
	}
	if got := PercentColorARGB(8); got != 0xFF6CE89E {
		t.Errorf("green color = %#x, want 0xff6ce89e", got)
	}
	if got := PercentColorARGB(71); got != 0xFFF7BC73 {
		t.Errorf("orange color = %#x, want 0xfff7bc73", got)
	}
	if got := PercentColorARGB(90); got != 0xFFFF6B6B {
		t.Errorf("red color = %#x, want 0xffff6b6b", got)
	}
}

func TestSnapAndClampLeftTaskbar(t *testing.T) {
	work := Rect{Left: 48, Top: 0, Right: 1920, Bottom: 1080}
	w, h := int32(138), int32(146)

	// Snap to left taskbar edge
	x, y := SnapAndClamp(58, 12, w, h, work, true, 16)
	if x != 48 || y != 0 {
		t.Fatalf("snap left/top = (%d,%d), want (48,0)", x, y)
	}
	// Snap to right/bottom edge
	x, y = SnapAndClamp(1920-w-10, 1080-h-10, w, h, work, true, 16)
	if x != 1920-w || y != 1080-h {
		t.Fatalf("snap right/bottom = (%d,%d), want (%d,%d)", x, y, 1920-w, 1080-h)
	}
	// Clamp out-of-bounds
	x, y = SnapAndClamp(-200, 2000, w, h, work, false, 0)
	if x != 48 || y != 1080-h {
		t.Fatalf("clamp = (%d,%d), want (48,%d)", x, y, 1080-h)
	}
}

func TestConfigRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "config.json")
	in := Config{
		X:              1774,
		Y:              467,
		HasPos:         true,
		Opacity:        230,
		Locked:         true,
		ClickThrough:   false,
		SnapToEdge:     true,
		AlwaysOnTop:    true,
		PollIntervalMs: 1000,
		ScalePercent:   115,
	}
	if err := SaveConfigTo(p, in); err != nil {
		t.Fatalf("SaveConfigTo: %v", err)
	}
	out, err := LoadConfigFrom(p)
	if err != nil {
		t.Fatalf("LoadConfigFrom: %v", err)
	}
	if out != in {
		t.Fatalf("round-trip mismatch: got %+v want %+v", out, in)
	}
}

func TestScaleAndResizeAnchor(t *testing.T) {
	if got := NormalizeScalePercent(0); got != 100 {
		t.Fatalf("NormalizeScalePercent(0) = %d, want 100", got)
	}
	if got := NormalizeScalePercent(20); got != 60 {
		t.Fatalf("NormalizeScalePercent(20) = %d, want 60", got)
	}
	if got := NormalizeScalePercent(300); got != 200 {
		t.Fatalf("NormalizeScalePercent(300) = %d, want 200", got)
	}

	w150, h150 := scaledSize(96, 150)
	if w150 != 207 || h150 != 219 {
		t.Fatalf("scaledSize(96, 150) = (%d,%d), want (207,219)", w150, h150)
	}

	work := Rect{Left: 48, Top: 0, Right: 1920, Bottom: 1080}
	// Right-edge anchored window resized from 100% (138x146) to 80% and 130%.
	old := Rect{Left: 1920 - 138, Top: 400, Right: 1920, Bottom: 546}
	w80, h80 := scaledSize(96, 80)
	nx, ny := ResizeAnchor(old, w80, h80, work, true, 16)
	if nx+w80 != 1920 || ny != 400 {
		t.Fatalf("resize 80%% right-anchor = (%d,%d) right=%d, want right=1920 top=400", nx, ny, nx+w80)
	}
	w130, h130 := scaledSize(96, 130)
	nx, ny = ResizeAnchor(old, w130, h130, work, true, 16)
	if nx+w130 != 1920 || ny != 400 {
		t.Fatalf("resize 130%% right-anchor = (%d,%d) right=%d, want right=1920 top=400", nx, ny, nx+w130)
	}
}

func TestSamplerSmokeLive(t *testing.T) {
	s := NewSampler()
	defer s.Close()

	_ = s.Sample()
	time.Sleep(350 * time.Millisecond)
	m := s.Sample()
	t.Logf("gpuSource=%s activeNICs=%d metrics=%+v", s.GPUSource, s.ActiveNICs, m)

	if m.Mem <= 0 || m.Mem > 100 {
		t.Fatalf("unexpected memory usage: %d", m.Mem)
	}
	if m.CPU < 0 || m.CPU > 100 {
		t.Fatalf("unexpected CPU usage: %d", m.CPU)
	}
	if m.GPU < 0 {
		if os.Getenv("CI") != "" {
			t.Logf("GPU unavailable on CI runner (source=%s), skipping strict GPU assertion", s.GPUSource)
		} else {
			t.Fatalf("GPU unavailable (source=%s)", s.GPUSource)
		}
	}
	if s.ActiveNICs < 1 {
		if os.Getenv("CI") != "" {
			t.Logf("No hardware NIC detected on CI runner, skipping strict NIC assertion")
		} else {
			t.Fatalf("expected >= 1 active hardware NIC, got %d", s.ActiveNICs)
		}
	}
}
