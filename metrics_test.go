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
		ScalePercent:     115,
		FontScalePercent: 120,
		Theme:            "slate",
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

	if got := NormalizeFontScalePercent(0); got != 100 {
		t.Fatalf("NormalizeFontScalePercent(0) = %d, want 100", got)
	}
	if got := NormalizeFontScalePercent(50); got != 80 {
		t.Fatalf("NormalizeFontScalePercent(50) = %d, want 80", got)
	}
	if got := NormalizeFontScalePercent(200); got != 145 {
		t.Fatalf("NormalizeFontScalePercent(200) = %d, want 145", got)
	}

	w100, h100 := scaledSize(96, 100, 100)
	if w100 != baseWidth || h100 != baseHeight {
		t.Fatalf("scaledSize(96, 100, 100) = (%d,%d), want (%d,%d)", w100, h100, baseWidth, baseHeight)
	}
	w150, h150 := scaledSize(96, 150, 100)
	if w150 != 177 || h150 != 192 {
		t.Fatalf("scaledSize(96, 150, 100) = (%d,%d), want (177,192)", w150, h150)
	}
	wBigFont, hBigFont := scaledSize(96, 80, 120)
	w80, h80 := scaledSize(96, 80, 100)
	if wBigFont <= w80 || hBigFont <= h80 {
		t.Fatalf("expected font 120%% to slightly widen/grow compact card: (%d,%d) vs (%d,%d)", wBigFont, hBigFont, w80, h80)
	}

	work := Rect{Left: 48, Top: 0, Right: 1920, Bottom: 1080}
	// Right-edge anchored window resized from 100% to 80% and 130%.
	old := Rect{Left: 1920 - baseWidth, Top: 400, Right: 1920, Bottom: 400 + baseHeight}
	nx, ny := ResizeAnchor(old, w80, h80, work, true, 16)
	if nx+w80 != 1920 || ny != 400 {
		t.Fatalf("resize 80%% right-anchor = (%d,%d) right=%d, want right=1920 top=400", nx, ny, nx+w80)
	}
	w130, h130 := scaledSize(96, 130, 100)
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
	t.Logf("cpuSource=%s gpuSource=%s activeNICs=%d metrics=%+v", s.CPUSource, s.GPUSource, s.ActiveNICs, m)
	if os.Getenv("CI") == "" && s.CPUSource != "pdh-utility" {
		t.Fatalf("expected cpuSource=pdh-utility on Windows 11 host, got %q", s.CPUSource)
	}

	if m.Mem <= 0 || m.Mem > 100 {
		t.Fatalf("unexpected memory usage: %d", m.Mem)
	}
	if m.MemTotalBytes == 0 || m.MemUsedBytes == 0 || m.MemUsedBytes > m.MemTotalBytes {
		t.Fatalf("unexpected memory bytes: used=%d total=%d", m.MemUsedBytes, m.MemTotalBytes)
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
	if s.GPUSource == "nvml" {
		if m.GPUVramTotal == 0 || m.GPUVramUsed > m.GPUVramTotal {
			t.Fatalf("unexpected NVML VRAM values: used=%d total=%d", m.GPUVramUsed, m.GPUVramTotal)
		}
		if m.GPUTempC < 0 || m.GPUTempC > 130 {
			t.Fatalf("unexpected NVML GPU temp: %d", m.GPUTempC)
		}
		if m.GPUName == "" {
			t.Fatalf("expected non-empty NVML GPUName")
		}
		t.Logf("NVML gpu=%q temp=%dC vram=%d/%d MB", m.GPUName, m.GPUTempC, m.GPUVramUsed/(1024*1024), m.GPUVramTotal/(1024*1024))
	}
	hist := s.History()
	if len(hist.CPU) != 2 || len(hist.GPU) != 2 || len(hist.Mem) != 2 || len(hist.UpBps) != 2 || len(hist.DownBps) != 2 {
		t.Fatalf("unexpected history lengths: %+v", hist)
	}
	if s.ActiveNICs < 1 {
		if os.Getenv("CI") != "" {
			t.Logf("No hardware NIC detected on CI runner, skipping strict NIC assertion")
		} else {
			t.Fatalf("expected >= 1 active hardware NIC, got %d", s.ActiveNICs)
		}
	}
}

func TestShortenGPUName(t *testing.T) {
	cases := []struct {
		in   string
		want string
	}{
		{"NVIDIA GeForce RTX 5060 Ti", "RTX 5060 Ti"},
		{"NVIDIA RTX A4000", "RTX A4000"},
		{"AMD Radeon RX 7900 XTX", "RX 7900 XTX"},
		{"Intel(R) Arc(TM) A770", "Arc(TM) A770"},
		{"  Custom GPU  ", "Custom GPU"},
	}
	for _, tc := range cases {
		if got := shortenGPUName(tc.in); got != tc.want {
			t.Errorf("shortenGPUName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

func TestHistoryRingBuffer(t *testing.T) {
	s := &Sampler{}
	if h := s.History(); len(h.CPU) != 0 {
		t.Fatalf("expected empty history, got %d", len(h.CPU))
	}

	for i := 0; i < 35; i++ {
		s.recordHistory(Metrics{
			CPU:     i,
			GPU:     i + 1,
			Mem:     i + 2,
			UpBps:   uint64(i * 100),
			DownBps: uint64(i * 200),
		})
	}

	h := s.History()
	if len(h.CPU) != maxHistoryPoints || len(h.GPU) != maxHistoryPoints || len(h.Mem) != maxHistoryPoints || len(h.UpBps) != maxHistoryPoints || len(h.DownBps) != maxHistoryPoints {
		t.Fatalf("expected %d history points, got cpu=%d", maxHistoryPoints, len(h.CPU))
	}
	for i := 0; i < maxHistoryPoints; i++ {
		want := i + 5
		if h.CPU[i] != want {
			t.Fatalf("h.CPU[%d] = %d, want %d", i, h.CPU[i], want)
		}
		if h.GPU[i] != want+1 || h.Mem[i] != want+2 {
			t.Fatalf("unexpected GPU/Mem at %d: gpu=%d mem=%d", i, h.GPU[i], h.Mem[i])
		}
		if h.UpBps[i] != uint64(want*100) || h.DownBps[i] != uint64(want*200) {
			t.Fatalf("unexpected net bps at %d: up=%d down=%d", i, h.UpBps[i], h.DownBps[i])
		}
	}

	// Verify returned slice is a copy.
	h.CPU[0] = 999
	if got := s.History().CPU[0]; got != 5 {
		t.Fatalf("History() returned aliased slice; got %d, want 5", got)
	}
}

func TestSleepGapGuardNetworkRates(t *testing.T) {
	t0 := time.Now()
	s := &Sampler{}

	// Prime baseline.
	if up, down := s.computeNetworkRates(1000, 2000, t0); up != 0 || down != 0 {
		t.Fatalf("expected 0,0 on prime, got %d,%d", up, down)
	}

	// Normal 1s interval: +1000 down, +500 up -> 500 up, 1000 down.
	t1 := t0.Add(1 * time.Second)
	if up, down := s.computeNetworkRates(2000, 2500, t1); up != 500 || down != 1000 {
		t.Fatalf("normal 1s rate = (%d,%d), want (500,1000)", up, down)
	}

	// Simulate sleep gap via wall-clock > 15s (monotonic stripped via Round(0)).
	tWake := t1.Round(0).Add(25 * time.Second)
	if up, down := s.computeNetworkRates(500000, 600000, tWake); up != 0 || down != 0 {
		t.Fatalf("expected sleep-gap reset to return (0,0), got (%d,%d)", up, down)
	}

	// Next normal 1s sample after re-priming computes accurate rate from new baseline.
	t2 := tWake.Add(1 * time.Second)
	if up, down := s.computeNetworkRates(502000, 601000, t2); up != 1000 || down != 2000 {
		t.Fatalf("post-wake rate = (%d,%d), want (1000,2000)", up, down)
	}

	// Negative wall-clock jump also resets safely.
	tBack := t2.Round(0).Add(-5 * time.Second)
	if up, down := s.computeNetworkRates(503000, 602000, tBack); up != 0 || down != 0 {
		t.Fatalf("expected backward clock jump reset (0,0), got (%d,%d)", up, down)
	}
}
