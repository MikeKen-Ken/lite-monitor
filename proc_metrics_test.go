package main

import (
	"os"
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
		{Name: "chrome.exe", Count: 1, CPUPct: 2.5, GPUPct: 3, MemBytes: 200 * 1024 * 1024},
		{Name: "Chrome.exe", Count: 1, CPUPct: 4.5, GPUPct: 5, MemBytes: 300 * 1024 * 1024},
		{Name: "idle_app.exe", Count: 1, CPUPct: 0.0, GPUPct: 0, MemBytes: 50 * 1024 * 1024},
		{Name: "code.exe", Count: 1, CPUPct: 12.0, GPUPct: 0, MemBytes: 400 * 1024 * 1024},
	}

	cpuTop := AggregateProcesses(raw, DetailCPU, 2)
	if len(cpuTop) != 2 {
		t.Fatalf("cpuTop len = %d, want 2", len(cpuTop))
	}
	if cpuTop[0].Name != "code" || cpuTop[0].CPUPct != 12.0 {
		t.Fatalf("unexpected cpuTop[0]: %+v", cpuTop[0])
	}
	if cpuTop[1].Name != "chrome" || cpuTop[1].Count != 2 || cpuTop[1].CPUPct != 7.0 {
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
	w, h := scaledSize(96, 100)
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
