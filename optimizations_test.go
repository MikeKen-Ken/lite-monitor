package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestCachedRenderMatchesUncachedMainCard(t *testing.T) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatalf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	var surf layeredSurface
	defer surf.Destroy()
	var fonts mainFontSet
	defer fonts.Destroy()

	frames := []struct {
		dpi   uint32
		sp    int
		fp    int
		theme string
		hover int
		act   int
		m     Metrics
	}{
		{144, 100, 100, ThemeObsidian, 0, -1, Metrics{CPU: 100, GPU: 99, Mem: 98, UpBps: 999 * 1024 * 1024, DownBps: 888 * 1024 * 1024}},
		// Shrinking text width tests dirty-rect clearing leaves zero ghost pixels.
		{144, 100, 100, ThemeObsidian, -1, 2, Metrics{CPU: 1, GPU: 0, Mem: 5, UpBps: 0, DownBps: 12}},
		// Theme change invalidates cached glass background cleanly.
		{144, 100, 100, ThemeLight, 3, 3, Metrics{CPU: 42, GPU: -1, Mem: 67, UpBps: 120 * 1024, DownBps: 4200 * 1024}},
		// Scale/DPI resize recreates surface and font cache cleanly.
		{96, 80, 120, ThemeMidnight, 1, 0, Metrics{CPU: 73, GPU: 88, Mem: 52, UpBps: 2048, DownBps: 512}},
	}

	for idx, tc := range frames {
		w, h := scaledSize(tc.dpi, tc.sp, tc.fp)
		if err := surf.ensure(screenDC, w, h); err != nil {
			t.Fatalf("frame %d surf.ensure: %v", idx, err)
		}
		scale := effectiveScale(tc.dpi, tc.sp)
		th := GetTheme(tc.theme)
		bgPx := surf.glassBackground(w, h, 9.0*scale, math.Max(1.0, 1.0*scale), th)
		renderMainCardPixelsCached(surf.canvasPx, surf.maskPx, w, h, tc.dpi, tc.sp, tc.fp, th, tc.m, tc.hover, tc.act, surf.maskDC, bgPx, &fonts)

		// Compare pixel-for-pixel against a completely fresh uncached DIB render.
		var refSurf layeredSurface
		if err := refSurf.ensure(screenDC, w, h); err != nil {
			t.Fatalf("frame %d refSurf.ensure: %v", idx, err)
		}
		renderMainCardPixels(refSurf.canvasPx, refSurf.maskPx, w, h, tc.dpi, tc.sp, tc.fp, th, tc.m, tc.hover, tc.act, refSurf.maskDC)
		if !bytes.Equal(surf.canvasPx, refSurf.canvasPx) {
			refSurf.Destroy()
			t.Fatalf("frame %d (theme=%s dpi=%d) cached main card pixels differ from uncached reference", idx, tc.theme, tc.dpi)
		}
		refSurf.Destroy()
	}
}

func TestCachedRenderMatchesUncachedPopup(t *testing.T) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		t.Fatalf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	var surf layeredSurface
	defer surf.Destroy()
	var fonts popupFontSet
	defer fonts.Destroy()

	gb := uint64(1024 * 1024 * 1024)
	hist := HistorySnapshot{
		CPU:     []int{10, 20, 30, 40, 50, 45, 35, 25},
		GPU:     []int{5, 15, 35, 65, 80, 75, 60, 55},
		Mem:     []int{60, 61, 62, 62, 63, 63, 64, 64},
		UpBps:   []uint64{1024, 2048, 4096, 8192},
		DownBps: []uint64{4096, 16384, 32768, 65536},
	}
	metrics := Metrics{
		CPU: 48, GPU: 72, Mem: 64,
		MemUsedBytes: 20 * gb, MemTotalBytes: 32 * gb,
		GPUTempC: 61, GPUVramUsed: 4 * gb, GPUVramTotal: 16 * gb, GPUName: "RTX 5060 Ti",
		UpBps: 8192, DownBps: 65536,
	}
	entries := []ProcEntry{
		{Name: "chrome", Count: 12, CPUPct: 14.5, GPUPct: 24, MemBytes: 3 * gb},
		{Name: "Code", Count: 6, CPUPct: 5.2, GPUPct: 8, MemBytes: 1 * gb},
	}
	netEntries := []NetProcEntry{
		{Name: "chrome", Count: 12, TCPConns: 24, UDPConns: 4, UpBps: 4096, DownBps: 32768, HasSpeed: true},
	}

	states := []PopupRenderState{
		{ThemeID: ThemeObsidian, FontScalePercent: 100, Kind: DetailCPU, Metrics: metrics, History: hist, Entries: entries, Primed: true, HoverProcRow: 0},
		{ThemeID: ThemeObsidian, FontScalePercent: 100, Kind: DetailGPU, Metrics: metrics, History: hist, Entries: entries, Primed: true, HoverTab: DetailNet},
		{ThemeID: ThemeObsidian, FontScalePercent: 100, Kind: DetailNet, Metrics: metrics, History: hist, NetEntries: netEntries, NetHasSpeed: true, Elevated: true, Primed: true},
		{ThemeID: ThemeLight, FontScalePercent: 120, Kind: DetailMem, Metrics: metrics, History: hist, Entries: entries, Primed: true, HoverClose: true},
	}

	dpi := uint32(144)
	for idx, st := range states {
		w, h := popupScaledSize(dpi, 100, st.FontScalePercent)
		if err := surf.ensure(screenDC, w, h); err != nil {
			t.Fatalf("state %d surf.ensure: %v", idx, err)
		}
		th := GetTheme(st.ThemeID)
		scale := effectiveScale(dpi, 100)
		bgPx := surf.glassBackground(w, h, 12.0*scale, math.Max(1.0, 1.0*scale), th)
		renderPopupPixelsCached(surf.canvasPx, surf.maskPx, w, h, dpi, 100, st, surf.maskDC, bgPx, &fonts)

		var refSurf layeredSurface
		if err := refSurf.ensure(screenDC, w, h); err != nil {
			t.Fatalf("state %d refSurf.ensure: %v", idx, err)
		}
		renderPopupPixels(refSurf.canvasPx, refSurf.maskPx, w, h, dpi, 100, st, refSurf.maskDC)
		if !bytes.Equal(surf.canvasPx, refSurf.canvasPx) {
			refSurf.Destroy()
			t.Fatalf("state %d (kind=%v theme=%s) cached popup pixels differ from uncached reference", idx, st.Kind, st.ThemeID)
		}
		refSurf.Destroy()
	}
}

func TestMainRenderKeyDeduplication(t *testing.T) {
	m1 := Metrics{CPU: 20, GPU: 30, Mem: 50, UpBps: 1050, DownBps: 2050}
	m2 := Metrics{CPU: 20, GPU: 30, Mem: 50, UpBps: 1400, DownBps: 2400} // still formats as "1KB/s" and "2KB/s"
	m3 := Metrics{CPU: 21, GPU: 30, Mem: 50, UpBps: 1400, DownBps: 2400}

	k1 := makeMainRenderKey(118, 128, 96, 100, 100, ThemeObsidian, 230, -1, -1, m1)
	k2 := makeMainRenderKey(118, 128, 96, 100, 100, ThemeObsidian, 230, -1, -1, m2)
	k3 := makeMainRenderKey(118, 128, 96, 100, 100, ThemeObsidian, 230, -1, -1, m3)
	kHover := makeMainRenderKey(118, 128, 96, 100, 100, ThemeObsidian, 230, 1, -1, m1)

	if k1 != k2 {
		t.Fatalf("identical formatted display metrics should match: %+v vs %+v", k1, k2)
	}
	if k1 == k3 {
		t.Fatalf("CPU change must invalidate render key")
	}
	if k1 == kHover {
		t.Fatalf("hover row change must invalidate render key")
	}
}

func TestPerLUIDNetworkRatesNoSpikeOnNICPlugOrUnplug(t *testing.T) {
	s := &Sampler{}
	t0 := time.Now()
	const luidEth uint64 = 1001
	const luidWifi uint64 = 2002

	// Prime Ethernet baseline.
	if up, down := s.computeNetworkRatesByNIC(map[uint64][2]uint64{
		luidEth: {10_000, 5_000},
	}, t0); up != 0 || down != 0 {
		t.Fatalf("prime returned (%d,%d), want (0,0)", up, down)
	}

	// Normal 1s tick on Ethernet: +2000 down, +1000 up.
	t1 := t0.Add(1 * time.Second)
	if up, down := s.computeNetworkRatesByNIC(map[uint64][2]uint64{
		luidEth: {12_000, 6_000},
	}, t1); up != 1000 || down != 2000 {
		t.Fatalf("t1 rate = (%d,%d), want (1000,2000)", up, down)
	}

	// Wi-Fi reconnects carrying 50 GB historical counters while Ethernet adds +500 up / +1000 down.
	t2 := t1.Add(1 * time.Second)
	if up, down := s.computeNetworkRatesByNIC(map[uint64][2]uint64{
		luidEth:  {13_000, 6_500},
		luidWifi: {50_000_000_000, 20_000_000_000},
	}, t2); up != 500 || down != 1000 {
		t.Fatalf("NIC plug-in caused spike: got (%d,%d), want (500,1000)", up, down)
	}

	// Next tick: both NICs contribute accurately.
	t3 := t2.Add(1 * time.Second)
	if up, down := s.computeNetworkRatesByNIC(map[uint64][2]uint64{
		luidEth:  {14_000, 7_000},
		luidWifi: {50_000_002_000, 20_000_001_000},
	}, t3); up != 1500 || down != 3000 {
		t.Fatalf("dual-NIC tick = (%d,%d), want (1500,3000)", up, down)
	}

	// Wi-Fi disconnects while Ethernet continues (+200 up, +400 down): must NOT lose Ethernet delta.
	t4 := t3.Add(1 * time.Second)
	if up, down := s.computeNetworkRatesByNIC(map[uint64][2]uint64{
		luidEth: {14_400, 7_200},
	}, t4); up != 200 || down != 400 {
		t.Fatalf("NIC unplug dropped remaining NIC traffic: got (%d,%d), want (200,400)", up, down)
	}
}

func TestAggregatePDHGPUEngines(t *testing.T) {
	instances := []pdhGPUInstance{
		{Name: "pid_100_luid_0x0_0x1_phys_0_eng_0_engtype_3D", Value: 25.4},
		{Name: "pid_200_luid_0x0_0x1_phys_0_eng_0_engtype_3D", Value: 34.8}, // same 3D engine -> sum 60.2
		{Name: "pid_300_luid_0x0_0x1_phys_0_eng_1_engtype_Copy", Value: 40.0},
		{Name: "pid_400_luid_0x0_0x1_phys_0_eng_2_engtype_VideoDecode", Value: 50.0},
		{Name: "pid_500_luid_0x0_0x1_phys_0_eng_3_engtype_3D", Value: math.NaN()},
		{Name: "pid_600_luid_0x0_0x1_phys_0_eng_3_engtype_3D", Value: -5.0},
	}
	if got := aggregatePDHGPUEngines(instances); got != 60 {
		t.Fatalf("aggregatePDHGPUEngines = %d, want 60 (max across engines, not sum 150)", got)
	}

	clamped := []pdhGPUInstance{
		{Name: "pid_1_luid_0x0_0x1_phys_0_eng_0_engtype_3D", Value: 70},
		{Name: "pid_2_luid_0x0_0x1_phys_0_eng_0_engtype_3D", Value: 60},
	}
	if got := aggregatePDHGPUEngines(clamped); got != 100 {
		t.Fatalf("clamped engine sum = %d, want 100", got)
	}
}

func TestSleepGapGuardCPU(t *testing.T) {
	s := &Sampler{}
	t0 := time.Now()
	_ = s.sampleCPUAt(t0)
	t1 := t0.Add(1 * time.Second)
	_ = s.sampleCPUAt(t1)

	// Force a synthetic non-zero counter delta (prevUser=0, prevKernel=0, prevIdle=0 while
	// live GetSystemTimes returns massive busy ticks) so removing wakeReset makes this fail.
	s.hasPrevCPU = true
	s.prevIdle = 0
	s.prevKernel = 0
	s.prevUser = 0

	// Control check: without a sleep gap, that synthetic delta produces >0% CPU.
	tNoGap := t1.Add(1 * time.Second)
	if nonZero := s.sampleCPUAt(tNoGap); nonZero <= 0 {
		t.Fatalf("control check failed: expected >0%% CPU on synthetic busy delta, got %d", nonZero)
	}

	// Re-arm the exact same synthetic huge delta, then simulate >15s wall-clock sleep jump:
	// wakeReset must discard the spike and return 0 while re-priming baselines.
	s.prevIdle = 0
	s.prevKernel = 0
	s.prevUser = 0
	tWake := tNoGap.Round(0).Add(30 * time.Second)
	if got := s.sampleCPUAt(tWake); got != 0 {
		t.Fatalf("sampleCPUAt after sleep jump = %d, want 0", got)
	}
	if s.prevKernel == 0 && s.prevUser == 0 {
		t.Fatalf("expected wakeReset to re-prime GetSystemTimes baselines")
	}
}

func TestWaitChanWithTimeout(t *testing.T) {
	closed := make(chan struct{})
	close(closed)
	if !waitChanWithTimeout(closed, 50*time.Millisecond) {
		t.Fatalf("expected true for already-closed channel")
	}
	if !waitChanWithTimeout(nil, 50*time.Millisecond) {
		t.Fatalf("expected true for nil channel")
	}

	never := make(chan struct{})
	start := time.Now()
	if waitChanWithTimeout(never, 40*time.Millisecond) {
		t.Fatalf("expected false on timeout")
	}
	if elapsed := time.Since(start); elapsed < 25*time.Millisecond || elapsed > 500*time.Millisecond {
		t.Fatalf("unexpected timeout elapsed: %v", elapsed)
	}
}

func TestShouldHideForFullscreenAndConfigDefaults(t *testing.T) {
	if !shouldHideForFullscreen(qunsBusy, false, true) {
		t.Fatalf("QUNS_BUSY on same monitor should hide")
	}
	if shouldHideForFullscreen(qunsBusy, false, false) {
		t.Fatalf("QUNS_BUSY on another monitor must NOT hide")
	}
	if shouldHideForFullscreen(qunsBusy, true, true) {
		t.Fatalf("self foreground window must never trigger auto-hide")
	}
	if !shouldHideForFullscreen(qunsRunningD3DFullScreen, false, true) {
		t.Fatalf("D3D fullscreen on same monitor should hide")
	}
	if !shouldHideForFullscreen(qunsPresentationMode, false, true) {
		t.Fatalf("presentation mode on same monitor should hide")
	}
	if shouldHideForFullscreen(qunsNotPresent, false, true) {
		t.Fatalf("QUNS_NOT_PRESENT (lock/away) must not use fullscreen hide path")
	}
	if shouldHideForFullscreen(5, false, true) { // QUNS_ACCEPTS_NOTIFICATIONS
		t.Fatalf("normal desktop state must not hide")
	}

	// State-machine freeze tests: opening tray menu or locking while hidden must NOT unhide!
	if next, changed := nextFullscreenHiddenState(true, true, true, false); !next || changed {
		t.Fatalf("frozen while already hidden must preserve hidden=true without flicker: got (%v,%v)", next, changed)
	}
	if next, changed := nextFullscreenHiddenState(false, true, true, true); next || changed {
		t.Fatalf("frozen while visible must preserve hidden=false: got (%v,%v)", next, changed)
	}
	// Disabling HideOnFullscreen always unhides immediately even if invoked from context menu (frozen=true).
	if next, changed := nextFullscreenHiddenState(true, false, true, true); next || !changed {
		t.Fatalf("disabling HideOnFullscreen while hidden must unhide immediately: got (%v,%v)", next, changed)
	}
	if next, changed := nextFullscreenHiddenState(false, true, false, true); !next || !changed {
		t.Fatalf("entering fullscreen while unfrozen must hide: got (%v,%v)", next, changed)
	}
	if next, changed := nextFullscreenHiddenState(true, true, false, false); next || !changed {
		t.Fatalf("exiting fullscreen while unfrozen must unhide: got (%v,%v)", next, changed)
	}

	// Legacy JSON omitting hide_on_fullscreen defaults to true; explicit false persists as false.
	dir := t.TempDir()
	legacyPath := filepath.Join(dir, "legacy.json")
	if err := os.WriteFile(legacyPath, []byte(`{"opacity":230,"poll_interval_ms":500}`), 0o644); err != nil {
		t.Fatalf("write legacy: %v", err)
	}
	cfg, err := LoadConfigFrom(legacyPath)
	if err != nil {
		t.Fatalf("LoadConfigFrom legacy: %v", err)
	}
	if !cfg.HideOnFullscreen || cfg.PollIntervalMs != 500 {
		t.Fatalf("legacy load = %+v, want HideOnFullscreen=true PollIntervalMs=500", cfg)
	}

	cfg.HideOnFullscreen = false
	cfg.PollIntervalMs = 2000
	if err := SaveConfigTo(legacyPath, cfg); err != nil {
		t.Fatalf("SaveConfigTo: %v", err)
	}
	reloaded, err := LoadConfigFrom(legacyPath)
	if err != nil {
		t.Fatalf("LoadConfigFrom reloaded: %v", err)
	}
	if reloaded.HideOnFullscreen || reloaded.PollIntervalMs != 2000 {
		t.Fatalf("reloaded = %+v, want HideOnFullscreen=false PollIntervalMs=2000", reloaded)
	}

	if NormalizePollIntervalMs(50) != 1000 || NormalizePollIntervalMs(99999) != 1000 || NormalizePollIntervalMs(500) != 500 || NormalizePollIntervalMs(5000) != 5000 {
		t.Fatalf("NormalizePollIntervalMs boundary failure")
	}
}

func TestSyncSamplingPowerState(t *testing.T) {
	app := &App{
		session:      NewPlacementSession(WindowAnchor{}),
		wakeSampleCh: make(chan struct{}, 1),
	}

	app.session.OnLock()
	app.syncSamplingPowerState()
	if !app.samplingPaused.Load() {
		t.Fatalf("expected samplingPaused=true on lock")
	}
	select {
	case <-app.wakeSampleCh:
		t.Fatalf("lock must not signal wakeSampleCh")
	default:
	}

	app.session.OnUnlock(118, 128, nil, true, snapDistancePx)
	app.syncSamplingPowerState()
	if app.samplingPaused.Load() {
		t.Fatalf("expected samplingPaused=false on unlock")
	}
	if !app.wakeReprimeNeeded.Load() {
		t.Fatalf("expected wakeReprimeNeeded=true after unlock")
	}
	select {
	case <-app.wakeSampleCh:
	default:
		t.Fatalf("unlock must signal wakeSampleCh")
	}
}

func TestAutoStartValueMatchesExe(t *testing.T) {
	cur := `C:\Tools\Lite Monitor\LiteMonitor.exe`
	cases := []struct {
		reg  string
		want bool
	}{
		{`"C:\Tools\Lite Monitor\LiteMonitor.exe"`, true},
		{`"c:\tools\lite monitor\litemonitor.exe" --relaunch`, true},
		{`C:\Tools\LiteMonitor.exe`, false},
		{`"D:\OldPath\LiteMonitor.exe"`, false},
		{``, false},
	}
	for _, tc := range cases {
		if got := autoStartValueMatchesExe(tc.reg, cur); got != tc.want {
			t.Errorf("autoStartValueMatchesExe(%q, %q) = %v, want %v", tc.reg, cur, got, tc.want)
		}
	}
	if !autoStartValueMatchesExe(`C:\LiteMonitor\LiteMonitor.exe --relaunch`, `C:\LiteMonitor\LiteMonitor.exe`) {
		t.Errorf("unquoted exe with trailing arg should match")
	}
}

func TestCheckForUpdateFallback302WithSha256(t *testing.T) {
	payload := []byte("fallback-verified-binary-v0.4.2")
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/update.json":
			http.NotFound(w, r)
		case "/releases/latest":
			w.Header().Set("Location", srv.URL+"/releases/tag/v0.4.2")
			w.WriteHeader(http.StatusFound)
		case "/releases/download/v0.4.2/LiteMonitor-v0.4.2-windows-amd64.exe.sha256":
			_, _ = w.Write([]byte(strings.ToUpper(wantHash) + "  LiteMonitor-v0.4.2-windows-amd64.exe\n"))
		case "/releases/download/v0.4.2/LiteMonitor-v0.4.2-windows-amd64.exe":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, hasUpdate, err := CheckForUpdate(context.Background(), srv.Client(), "0.4.1", srv.URL)
	if err != nil {
		t.Fatalf("CheckForUpdate fallback error: %v", err)
	}
	if !hasUpdate || m.ExpectedSha256 != wantHash {
		t.Fatalf("fallback manifest = %+v, want ExpectedSha256=%s", m, wantHash)
	}
	if _, err := DownloadAndVerify(context.Background(), srv.Client(), m.DownloadURL, m.ExpectedSha256, t.TempDir(), m.AssetName); err != nil {
		t.Fatalf("DownloadAndVerify with fallback sha256 failed: %v", err)
	}
	// When already up to date, fallback must NOT issue an extra .sha256 fetch.
	shaHits := 0
	var srvUpToDate *httptest.Server
	srvUpToDate = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/update.json":
			http.NotFound(w, r)
		case "/releases/latest":
			w.Header().Set("Location", srvUpToDate.URL+"/releases/tag/v0.4.2")
			w.WriteHeader(http.StatusFound)
		case "/releases/download/v0.4.2/LiteMonitor-v0.4.2-windows-amd64.exe.sha256":
			shaHits++
			_, _ = w.Write([]byte(wantHash + "  LiteMonitor-v0.4.2-windows-amd64.exe\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srvUpToDate.Close()
	if _, hasUpd, err := CheckForUpdate(context.Background(), srvUpToDate.Client(), "0.4.2", srvUpToDate.URL); err != nil || hasUpd {
		t.Fatalf("up-to-date fallback check = (%v, %v), want (false, nil)", hasUpd, err)
	}
	if shaHits != 0 {
		t.Fatalf("expected 0 .sha256 fetches when already up to date, got %d", shaHits)
	}
	if parseSha256File("not-a-hash") != "" || parseSha256File(strings.Repeat("g", 64)) != "" {
		t.Fatalf("invalid sha256 strings must be rejected")
	}
}

func BenchmarkRenderMainCardUncached(b *testing.B) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		b.Fatal("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	dpi := uint32(144)
	w, h := scaledSize(dpi, 100, 100)
	th := GetTheme(ThemeObsidian)
	m := Metrics{CPU: 28, GPU: 64, Mem: 71, UpBps: 128 * 1024, DownBps: 4096 * 1024}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var surf layeredSurface
		if err := surf.ensure(screenDC, w, h); err != nil {
			b.Fatal(err)
		}
		renderMainCardPixels(surf.canvasPx, surf.maskPx, w, h, dpi, 100, 100, th, m, 1, 0, surf.maskDC)
		surf.Destroy()
	}
}

func BenchmarkRenderMainCardCached(b *testing.B) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		b.Fatal("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	dpi := uint32(144)
	w, h := scaledSize(dpi, 100, 100)
	th := GetTheme(ThemeObsidian)
	scale := effectiveScale(dpi, 100)
	m := Metrics{CPU: 28, GPU: 64, Mem: 71, UpBps: 128 * 1024, DownBps: 4096 * 1024}

	var surf layeredSurface
	defer surf.Destroy()
	var fonts mainFontSet
	defer fonts.Destroy()
	if err := surf.ensure(screenDC, w, h); err != nil {
		b.Fatal(err)
	}
	bgPx := surf.glassBackground(w, h, 9.0*scale, math.Max(1.0, 1.0*scale), th)
	fonts.ensure(dpi, 100, 100)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		renderMainCardPixelsCached(surf.canvasPx, surf.maskPx, w, h, dpi, 100, 100, th, m, 1, 0, surf.maskDC, bgPx, &fonts)
	}
}

func BenchmarkRenderPopupUncached(b *testing.B) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		b.Fatal("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	dpi := uint32(144)
	w, h := popupScaledSize(dpi, 100, 100)
	st := makeBenchPopupState()

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		var surf layeredSurface
		if err := surf.ensure(screenDC, w, h); err != nil {
			b.Fatal(err)
		}
		renderPopupPixels(surf.canvasPx, surf.maskPx, w, h, dpi, 100, st, surf.maskDC)
		surf.Destroy()
	}
}

func BenchmarkRenderPopupCached(b *testing.B) {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		b.Fatal("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	dpi := uint32(144)
	w, h := popupScaledSize(dpi, 100, 100)
	th := GetTheme(ThemeObsidian)
	scale := effectiveScale(dpi, 100)
	st := makeBenchPopupState()

	var surf layeredSurface
	defer surf.Destroy()
	var fonts popupFontSet
	defer fonts.Destroy()
	if err := surf.ensure(screenDC, w, h); err != nil {
		b.Fatal(err)
	}
	bgPx := surf.glassBackground(w, h, 12.0*scale, math.Max(1.0, 1.0*scale), th)
	fonts.ensure(dpi, 100, 100)

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		renderPopupPixelsCached(surf.canvasPx, surf.maskPx, w, h, dpi, 100, st, surf.maskDC, bgPx, &fonts)
	}
}

func makeBenchPopupState() PopupRenderState {
	gb := uint64(1024 * 1024 * 1024)
	entries := make([]ProcEntry, 12)
	for i := range entries {
		entries[i] = ProcEntry{
			Name:     "chrome",
			Count:    i + 1,
			CPUPct:   float64(20 - i),
			GPUPct:   25 - i,
			MemBytes: uint64(12-i) * 200 * 1024 * 1024,
		}
	}
	return PopupRenderState{
		ThemeID:          ThemeObsidian,
		FontScalePercent: 100,
		Kind:             DetailCPU,
		Metrics: Metrics{
			CPU: 32, GPU: 58, Mem: 67,
			MemUsedBytes: 21 * gb, MemTotalBytes: 32 * gb,
			UpBps: 120 * 1024, DownBps: 2400 * 1024,
		},
		History: HistorySnapshot{
			CPU: []int{12, 18, 24, 30, 28, 35, 42, 38, 33, 29, 31, 32},
		},
		Entries:      entries,
		Primed:       true,
		HoverProcRow: 2,
	}
}
