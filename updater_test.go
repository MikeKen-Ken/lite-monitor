package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompareSemVer(t *testing.T) {
	cases := []struct {
		a, b string
		want int
	}{
		{"v0.10.0", "0.2.0", 1},
		{"0.2.0", "v0.10.0", -1},
		{"v1.0.0", "1.0.0", 0},
		{"1.0.0", "1.0.0-beta.1", 1},
		{"1.0.0-alpha.1", "1.0.0", -1},
		{"0.2.0", "0.1.9", 1},
	}
	for _, tc := range cases {
		if got := CompareSemVer(tc.a, tc.b); got != tc.want {
			t.Errorf("CompareSemVer(%q, %q) = %d, want %d", tc.a, tc.b, got, tc.want)
		}
	}
}

func TestCheckAndDownloadPrimaryManifest(t *testing.T) {
	payload := []byte("fake-litemonitor-binary-v0.2.0")
	sum := sha256.Sum256(payload)
	wantHash := hex.EncodeToString(sum[:])

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/update.json":
			m := UpdateManifest{
				TagName:        "v0.2.0",
				VersionName:    "0.2.0",
				Title:          "LiteMonitor v0.2.0",
				HTMLURL:        srv.URL + "/releases/tag/v0.2.0",
				AssetName:      "LiteMonitor-v0.2.0-windows-amd64.exe",
				DownloadURL:    srv.URL + "/releases/download/v0.2.0/LiteMonitor-v0.2.0-windows-amd64.exe",
				SizeBytes:      int64(len(payload)),
				ExpectedSha256: wantHash,
			}
			_ = json.NewEncoder(w).Encode(m)
		case "/releases/download/v0.2.0/LiteMonitor-v0.2.0-windows-amd64.exe":
			_, _ = w.Write(payload)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, hasUpdate, err := CheckForUpdate(context.Background(), srv.Client(), "0.1.0", srv.URL)
	if err != nil {
		t.Fatalf("CheckForUpdate error: %v", err)
	}
	if !hasUpdate {
		t.Fatalf("expected hasUpdate=true for %s > 0.1.0", m.VersionName)
	}
	if m.ExpectedSha256 != wantHash {
		t.Fatalf("hash mismatch in manifest: got %s want %s", m.ExpectedSha256, wantHash)
	}

	destDir := t.TempDir()
	path, err := DownloadAndVerify(context.Background(), srv.Client(), m.DownloadURL, m.ExpectedSha256, destDir, m.AssetName)
	if err != nil {
		t.Fatalf("DownloadAndVerify error: %v", err)
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile error: %v", err)
	}
	if string(got) != string(payload) {
		t.Fatalf("downloaded payload mismatch")
	}
}

func TestCheckForUpdateFallback302(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/releases/latest/download/update.json":
			http.NotFound(w, r)
		case "/releases/latest":
			w.Header().Set("Location", srv.URL+"/releases/tag/v0.2.0")
			w.WriteHeader(http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	m, hasUpdate, err := CheckForUpdate(context.Background(), srv.Client(), "0.1.0", srv.URL)
	if err != nil {
		t.Fatalf("fallback CheckForUpdate error: %v", err)
	}
	if !hasUpdate {
		t.Fatalf("expected hasUpdate=true")
	}
	if m.TagName != "v0.2.0" || m.VersionName != "0.2.0" {
		t.Fatalf("unexpected tag/version: %+v", m)
	}
	if !strings.HasSuffix(m.DownloadURL, "/releases/download/v0.2.0/LiteMonitor-v0.2.0-windows-amd64.exe") {
		t.Fatalf("unexpected fallback DownloadURL: %s", m.DownloadURL)
	}
}

func TestDownloadAndVerifySha256Mismatch(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("corrupted-bytes"))
	}))
	defer srv.Close()

	destDir := t.TempDir()
	_, err := DownloadAndVerify(context.Background(), srv.Client(), srv.URL+"/bad.exe", strings.Repeat("0", 64), destDir, "bad.exe")
	if err == nil {
		t.Fatalf("expected SHA-256 mismatch error")
	}
	if !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("unexpected error: %v", err)
	}
	entries, err := os.ReadDir(destDir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Fatalf("expected temp/target files cleaned up, found %v", filepath.Join(destDir, entries[0].Name()))
	}
}

func TestBuildRestartCmdIncludesRelaunch(t *testing.T) {
	cmd := buildRestartCmd(`C:\Program Files\LiteMonitor\LiteMonitor.exe`)
	if cmd == nil {
		t.Fatalf("expected non-nil exec.Cmd")
	}
	if len(cmd.Args) < 2 || cmd.Args[1] != "--relaunch" {
		t.Fatalf("expected --relaunch arg in restart cmd, got %v", cmd.Args)
	}
}
