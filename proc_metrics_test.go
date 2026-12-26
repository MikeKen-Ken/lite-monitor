package main

import (
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"
)

func TestNvmlProcUtilStructSize(t *testing.T) {
	if got := unsafe.Sizeof(nvmlProcessUtilizationSample{}); got != 32 {
		t.Fatalf("nvmlProcessUtilizationSample size = %d, want 32", got)
	}
}

func TestAggregateProcesses(t *testing.T) {
	raw := []ProcEntry{
		{Name: "chrome.exe", Count: 1, CPUPct: 2.5, GPUPct: 3, MemBytes: 200 * 1024 * 1024, SamplePID: 101},
		{Name: "Chrome.exe", Count: 1, CPUPct: 4.5, GPUPct: 5, MemBytes: 300 * 1024 * 1024, SamplePID: 102},
		{Name: "idle_app.exe", Count: 1, CPUPct: 0.0, GPUPct: 0, MemBytes: 50 * 1024 * 1024, SamplePID: 103},
		{Name: "code.exe", Count: 1, CPUPct: 12.0, GPUPct: 0, MemBytes: 400 * 1024 * 1024, SamplePID: 104},
	}

	cpuTop := AggregateProcesses(raw, DetailCPU, 2)
	if len(cpuTop) != 2 {
		t.Fatalf("cpuTop len = %d, want 2", len(cpuTop))
	}
	if cpuTop[0].Name != "code" || cpuTop[0].CPUPct != 12.0 || cpuTop[0].SamplePID != 104 {
		t.Fatalf("unexpected cpuTop[0]: %+v", cpuTop[0])
	}
	if cpuTop[1].Name != "chrome" || cpuTop[1].Count != 2 || cpuTop[1].CPUPct != 7.0 || cpuTop[1].SamplePID != 101 {
		t.Fatalf("unexpected cpuTop[1]: %+v", cpuTop[1])
	}

	gpuTop := AggregateProcesses(raw, DetailGPU, 8)
	if len(gpuTop) != 1 || gpuTop[0].Name != "chrome" || gpuTop[0].GPUPct != 8 {
		t.Fatalf("unexpected gpuTop: %+v", gpuTop)
	}

	memTop := AggregateProcesses(raw, DetailMem, 8)
	if len(memTop) != 3 || memTop[0].Name != "chrome" || memTop[0].MemBytes != 500*1024*1024 {
		t.Fatalf("unexpected memTop: %+v", memTop)
	}
}

func TestFormatProcMemAndName(t *testing.T) {
	if got := FormatProcMem(512 * 1024); got != "512 KB" {
		t.Errorf("FormatProcMem(512KB) = %q", got)
	}
	if got := FormatProcMem(240 * 1024 * 1024); got != "240 MB" {
		t.Errorf("FormatProcMem(240MB) = %q", got)
	}
	if got := FormatProcMem(1536 * 1024 * 1024); got != "1.50 GB" {
		t.Errorf("FormatProcMem(1.5GB) = %q", got)
	}
	if got := FormatProcDisplayName("Antigravity", 8); got != "Antigravity (8)" {
		t.Errorf("FormatProcDisplayName = %q", got)
	}
}

func TestHitTestRowAndPopupPlacement(t *testing.T) {
	w, h := scaledSize(96, 100, 100)
	_ = w
	if r := HitTestRow(20, h, 96, 100); r != 0 {
		t.Errorf("row 0 got %d", r)
	}
	if r := HitTestRow(h/2, h, 96, 100); r != 2 {
		t.Errorf("row 2 got %d", r)
	}
	if r := HitTestRow(h-16, h, 96, 100); r != 4 {
		t.Errorf("row 4 got %d", r)
	}

	work := Rect{Left: 48, Top: 0, Right: 1920, Bottom: 1080}
	// Main docked right -> popup opens on left.
	px, py := PopupPlacement(Rect{Left: 1782, Top: 400, Right: 1920, Bottom: 546}, 252, 248, work, 8)
	if px != 1782-252-8 || py != 400 {
		t.Fatalf("left placement = (%d,%d), want (%d,400)", px, py, 1782-252-8)
	}
	// Main docked left near taskbar -> popup opens on right.
	px, py = PopupPlacement(Rect{Left: 48, Top: 900, Right: 186, Bottom: 1046}, 252, 248, work, 8)
	if px != 186+8 || py != 1080-248 {
		t.Fatalf("right placement = (%d,%d), want (194,%d)", px, py, 1080-248)
	}
}

func TestProcSamplerLive(t *testing.T) {
	s := NewSampler()
	defer s.Close()
	ps := NewProcSampler(s)

	memTop, primed := ps.SampleTop(DetailMem, 8)
	if !primed || len(memTop) == 0 {
		t.Fatalf("DetailMem expected non-empty processes, primed=%v len=%d", primed, len(memTop))
	}
	t.Logf("Mem top1=%s (%d) %s", memTop[0].Name, memTop[0].Count, FormatProcMem(memTop[0].MemBytes))

	if _, p := ps.SampleTop(DetailCPU, 8); p {
		t.Fatalf("expected first DetailCPU call to return primed=false")
	}
	time.Sleep(350 * time.Millisecond)
	cpuTop, primed := ps.SampleTop(DetailCPU, 8)
	if !primed {
		t.Fatalf("expected second DetailCPU call to be primed")
	}
	t.Logf("CPU count=%d", len(cpuTop))
	if len(cpuTop) > 0 {
		t.Logf("CPU top1=%s (%d) %.1f%%", cpuTop[0].Name, cpuTop[0].Count, cpuTop[0].CPUPct)
	}

	gpuTop, primed := ps.SampleTop(DetailGPU, 8)
	if !primed {
		t.Fatalf("expected DetailGPU primed=true")
	}
	t.Logf("GPU source=%s count=%d", s.GPUSource, len(gpuTop))
	if os.Getenv("CI") == "" && s.GPUSource == "nvml" && len(gpuTop) > 0 {
		t.Logf("GPU top1=%s (%d) %d%%", gpuTop[0].Name, gpuTop[0].Count, gpuTop[0].GPUPct)
	}
}

func TestETWStructSizes(t *testing.T) {
	if got := unsafe.Sizeof(eventTraceProperties{}); got != 120 {
		t.Fatalf("eventTraceProperties size = %d, want 120", got)
	}
	if got := unsafe.Sizeof(etwEventTrace{}); got != 88 {
		t.Fatalf("etwEventTrace size = %d, want 88", got)
	}
	if got := unsafe.Sizeof(etwTraceLogfileHeader{}); got != 280 {
		t.Fatalf("etwTraceLogfileHeader size = %d, want 280", got)
	}
	if got := unsafe.Sizeof(eventTraceLogfileW{}); got != 448 {
		t.Fatalf("eventTraceLogfileW size = %d, want 448", got)
	}
	if got := unsafe.Sizeof(etwEventRecord{}); got != 112 {
		t.Fatalf("etwEventRecord size = %d, want 112", got)
	}
}

func TestDetailNetTitle(t *testing.T) {
	if got := DetailNet.Title(8); got != "网络活动 Top 8" {
		t.Fatalf("DetailNet.Title(8) = %q, want %q", got, "网络活动 Top 8")
	}
}

func TestAggregateNetProcesses(t *testing.T) {
	items := []NetProcEntry{
		{Name: "chrome.exe", Count: 1, TCPConns: 3, UDPConns: 1, UpBps: 100, DownBps: 500, SamplePID: 201},
		{Name: "Chrome.exe", Count: 1, TCPConns: 2, UDPConns: 2, UpBps: 200, DownBps: 300, SamplePID: 202},
		{Name: "curl.exe", Count: 1, TCPConns: 1, UDPConns: 0, UpBps: 1000, DownBps: 5000, SamplePID: 203},
		{Name: "idle.exe", Count: 1, TCPConns: 0, UDPConns: 0, UpBps: 0, DownBps: 0, SamplePID: 204},
		{Name: "dns.exe", Count: 1, TCPConns: 0, UDPConns: 6, UpBps: 0, DownBps: 0, SamplePID: 205},
	}

	// Connection-count mode: chrome weight = 5*2+3 = 13, dns = 6, curl = 2; idle filtered out.
	connTop := AggregateNetProcesses(items, false, 2)
	if len(connTop) != 2 {
		t.Fatalf("connTop len = %d, want 2", len(connTop))
	}
	if connTop[0].Name != "chrome" || connTop[0].Count != 2 || connTop[0].TCPConns != 5 || connTop[0].UDPConns != 3 || connTop[0].SamplePID != 201 || connTop[0].HasSpeed {
		t.Fatalf("unexpected connTop[0]: %+v", connTop[0])
	}
	if connTop[1].Name != "dns" || connTop[1].UDPConns != 6 {
		t.Fatalf("unexpected connTop[1]: %+v", connTop[1])
	}

	// Speed mode: curl (6000) > chrome (1100) > dns (0 B/s, 6 UDP); idle filtered out.
	speedTop := AggregateNetProcesses(items, true, 8)
	if len(speedTop) != 3 {
		t.Fatalf("speedTop len = %d, want 3", len(speedTop))
	}
	if speedTop[0].Name != "curl" || speedTop[0].DownBps != 5000 || !speedTop[0].HasSpeed {
		t.Fatalf("unexpected speedTop[0]: %+v", speedTop[0])
	}
	if speedTop[1].Name != "chrome" || speedTop[1].UpBps != 300 || speedTop[1].DownBps != 800 {
		t.Fatalf("unexpected speedTop[1]: %+v", speedTop[1])
	}
	if speedTop[2].Name != "dns" {
		t.Fatalf("unexpected speedTop[2]: %+v", speedTop[2])
	}
}

func TestGetProcessImagePathAndElevated(t *testing.T) {
	if got := GetProcessImagePath(0); got != "" {
		t.Fatalf("GetProcessImagePath(0) = %q, want empty", got)
	}
	p := GetProcessImagePath(uint32(os.Getpid()))
	if p == "" {
		t.Fatalf("GetProcessImagePath(self) returned empty")
	}
	if !strings.HasSuffix(strings.ToLower(p), ".exe") {
		t.Fatalf("expected .exe path, got %q", p)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("image path does not exist: %q (%v)", p, err)
	}
	elevated := IsProcessElevated()
	t.Logf("self path=%q elevated=%v", p, elevated)
}

func TestNetSpeedTrackerNoAdminSafe(t *testing.T) {
	tr := NewNetSpeedTracker()
	if !IsProcessElevated() {
		if tr.Start() {
			tr.Stop()
			t.Fatalf("expected Start() to return false when non-elevated")
		}
		if tr.Active() {
			t.Fatalf("expected Active() == false when non-elevated")
		}
		tr.Stop() // must be safe no-op
	}
}

func TestSampleNetworkTopLive(t *testing.T) {
	entries, hasSpeed := SampleNetworkTop(8, nil)
	if hasSpeed {
		t.Fatalf("expected hasSpeed=false with nil tracker")
	}
	t.Logf("network top count=%d", len(entries))
	for i, e := range entries {
		t.Logf("  #%d %s (%d) tcp=%d udp=%d pid=%d", i+1, e.Name, e.Count, e.TCPConns, e.UDPConns, e.SamplePID)
		if e.SamplePID == 0 {
			t.Fatalf("entry %+v missing SamplePID", e)
		}
		if e.TCPConns+e.UDPConns == 0 {
			t.Fatalf("entry %+v has zero connections", e)
		}
	}
	if len(entries) == 0 && os.Getenv("CI") == "" {
		t.Fatalf("expected at least 1 active network process locally")
	}
}

func TestSleepGapGuardProcCPUAndNetTracker(t *testing.T) {
	t0 := time.Now()
	ps := NewProcSampler(nil)
	raw0 := map[uint32]rawProcInfo{
		100: {PID: 100, Name: "worker.exe", CreateTime: 1, KernelUser: 1000, MemBytes: 1024},
	}
	if _, primed := ps.sampleCPUTopAt(raw0, t0, 8); primed {
		t.Fatalf("expected first sampleCPUTopAt to return primed=false")
	}

	t1 := t0.Add(1 * time.Second)
	raw1 := map[uint32]rawProcInfo{
		100: {PID: 100, Name: "worker.exe", CreateTime: 1, KernelUser: 1000 + 1_000_000, MemBytes: 1024},
	}
	entries, primed := ps.sampleCPUTopAt(raw1, t1, 8)
	if !primed || len(entries) == 0 {
		t.Fatalf("expected valid CPU top after 1s, primed=%v entries=%v", primed, entries)
	}

	// Simulate >15s sleep gap -> must re-prime and return primed=false.
	tWake := t1.Round(0).Add(30 * time.Second)
	raw2 := map[uint32]rawProcInfo{
		100: {PID: 100, Name: "worker.exe", CreateTime: 1, KernelUser: 1000 + 50_000_000, MemBytes: 1024},
	}
	if got, primed := ps.sampleCPUTopAt(raw2, tWake, 8); primed || got != nil {
		t.Fatalf("expected sleep-gap reset on ProcSampler, got primed=%v entries=%v", primed, got)
	}

	// NetSpeedTracker sleep-gap reset.
	tr := NewNetSpeedTracker()
	tr.addBytes(100, 1024, true, false)
	if _, ok := tr.snapshotRatesAt(t0); ok {
		t.Fatalf("expected initial snapshotRatesAt to prime (ok=false)")
	}
	tr.addBytes(100, 2048, true, false)
	rates, ok := tr.snapshotRatesAt(t1)
	if !ok || rates[100][0] != 2048 {
		t.Fatalf("expected 1s ETW rate 2048, got ok=%v rates=%v", ok, rates)
	}
	tr.addBytes(100, 999999, true, false)
	if r, ok := tr.snapshotRatesAt(t1.Round(0).Add(20 * time.Second)); ok || r != nil {
		t.Fatalf("expected ETW sleep-gap reset (nil, false), got ok=%v r=%v", ok, r)
	}
}

func TestDedicatedProcPDHQuery(t *testing.T) {
	s := NewSampler()
	defer s.Close()
	if s.pdhReady && s.procPdhQuery == 0 {
		t.Fatalf("expected dedicated procPdhQuery when PDH GPU is initialized")
	}
	if s.pdhReady && s.procPdhQuery == s.pdhQuery {
		t.Fatalf("procPdhQuery must be separate from pdhQuery")
	}
}
