package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

const (
	mbOK              = 0x00000000
	mbYesNo           = 0x00000004
	mbIconWarning     = 0x00000030
	mbIconQuestion    = 0x00000020
	mbIconInformation = 0x00000040
	mbSetForeground   = 0x00010000
	mbTopmost         = 0x00040000
	idYes             = 6
)

var procMessageBoxW = modUser32.NewProc("MessageBoxW")

type UpdateManifest struct {
	TagName        string `json:"tagName"`
	VersionName    string `json:"versionName"`
	Title          string `json:"title"`
	ReleaseNotes   string `json:"releaseNotes"`
	HTMLURL        string `json:"htmlUrl"`
	PublishedAt    string `json:"publishedAt"`
	AssetName      string `json:"assetName"`
	DownloadURL    string `json:"downloadUrl"`
	SizeBytes      int64  `json:"sizeBytes"`
	ExpectedSha256 string `json:"expectedSha256"`
}

func parseSemVer(v string) (core []int, pre string) {
	s := strings.TrimSpace(v)
	s = strings.TrimPrefix(s, "v")
	s = strings.TrimPrefix(s, "V")
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		s = s[:idx]
	}
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		pre = s[idx+1:]
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	core = make([]int, len(parts))
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err == nil {
			core[i] = n
		}
	}
	return core, pre
}

// CompareSemVer compares two semantic version strings (supporting optional leading 'v').
// Returns 1 if a > b, -1 if a < b, and 0 if equal.
func CompareSemVer(a, b string) int {
	ca, pa := parseSemVer(a)
	cb, pb := parseSemVer(b)
	maxLen := len(ca)
	if len(cb) > maxLen {
		maxLen = len(cb)
	}
	for i := 0; i < maxLen; i++ {
		var va, vb int
		if i < len(ca) {
			va = ca[i]
		}
		if i < len(cb) {
			vb = cb[i]
		}
		if va > vb {
			return 1
		}
		if va < vb {
			return -1
		}
	}
	if pa == pb {
		return 0
	}
	if pa == "" {
		return 1 // stable > prerelease
	}
	if pb == "" {
		return -1
	}
	return strings.Compare(pa, pb)
}

func newHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

// CheckForUpdate checks GitHub Releases using static CDN channels without calling api.github.com:
//  1. Primary: <repoBaseURL>/releases/latest/download/update.json
//  2. Fallback: 302 Location redirect from <repoBaseURL>/releases/latest
func CheckForUpdate(ctx context.Context, client *http.Client, currentVersion, repoBaseURL string) (UpdateManifest, bool, error) {
	if client == nil {
		client = newHTTPClient(15 * time.Second)
	}
	base := strings.TrimRight(repoBaseURL, "/")

	// Primary channel: static update.json asset.
	manifestURL := base + "/releases/latest/download/update.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, manifestURL, nil)
	if err != nil {
		return UpdateManifest{}, false, err
	}
	req.Header.Set("User-Agent", "LiteMonitor/"+currentVersion)

	resp, err := client.Do(req)
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var m UpdateManifest
			decErr := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&m)
			if decErr != nil {
				return UpdateManifest{}, false, fmt.Errorf("解析 update.json 失败: %w", decErr)
			}
			ver := m.VersionName
			if ver == "" {
				ver = strings.TrimPrefix(m.TagName, "v")
			}
			if m.HTMLURL == "" && m.TagName != "" {
				m.HTMLURL = base + "/releases/tag/" + m.TagName
			}
			return m, CompareSemVer(ver, currentVersion) > 0, nil
		}
		_, _ = io.Copy(io.Discard, resp.Body)
	}

	// Fallback channel: parse HTTP 302 Location from /releases/latest.
	noRedirect := *client
	noRedirect.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		return http.ErrUseLastResponse
	}
	latestURL := base + "/releases/latest"
	req2, err2 := http.NewRequestWithContext(ctx, http.MethodGet, latestURL, nil)
	if err2 != nil {
		return UpdateManifest{}, false, err2
	}
	req2.Header.Set("User-Agent", "LiteMonitor/"+currentVersion)

	resp2, err2 := noRedirect.Do(req2)
	if err2 != nil {
		if err != nil {
			return UpdateManifest{}, false, fmt.Errorf("检查更新失败: %w", err)
		}
		return UpdateManifest{}, false, fmt.Errorf("检查更新失败: %w", err2)
	}
	defer resp2.Body.Close()
	_, _ = io.Copy(io.Discard, resp2.Body)

	if resp2.StatusCode < 300 || resp2.StatusCode >= 400 {
		return UpdateManifest{}, false, fmt.Errorf("未获取到最新版本（HTTP %d）", resp2.StatusCode)
	}
	loc := resp2.Header.Get("Location")
	marker := "/releases/tag/"
	idx := strings.Index(loc, marker)
	if idx < 0 {
		return UpdateManifest{}, false, fmt.Errorf("重定向地址不含版本标签: %s", loc)
	}
	tag := strings.TrimSpace(loc[idx+len(marker):])
	if q := strings.IndexAny(tag, "?#/"); q >= 0 {
		tag = tag[:q]
	}
	if tag == "" {
		return UpdateManifest{}, false, errors.New("解析到的版本标签为空")
	}

	ver := strings.TrimPrefix(strings.TrimPrefix(tag, "v"), "V")
	assetName := fmt.Sprintf("LiteMonitor-%s-windows-amd64.exe", tag)
	downloadURL := fmt.Sprintf("%s/releases/download/%s/%s", base, tag, assetName)
	hasUpdate := CompareSemVer(ver, currentVersion) > 0
	expectedSha := ""
	if hasUpdate {
		expectedSha = fetchFallbackSha256(ctx, client, downloadURL+".sha256", currentVersion)
	}
	m := UpdateManifest{
		TagName:        tag,
		VersionName:    ver,
		Title:          "LiteMonitor " + tag,
		HTMLURL:        fmt.Sprintf("%s/releases/tag/%s", base, tag),
		AssetName:      assetName,
		DownloadURL:    downloadURL,
		ExpectedSha256: expectedSha,
	}
	return m, hasUpdate, nil
}

func parseSha256File(content string) string {
	fields := strings.Fields(content)
	if len(fields) == 0 {
		return ""
	}
	tok := strings.TrimSpace(fields[0])
	if len(tok) != 64 {
		return ""
	}
	for i := 0; i < len(tok); i++ {
		c := tok[i]
		isHex := (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
		if !isHex {
			return ""
		}
	}
	return strings.ToLower(tok)
}

func fetchFallbackSha256(ctx context.Context, client *http.Client, shaURL, currentVersion string) string {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, shaURL, nil)
	if err != nil {
		return ""
	}
	req.Header.Set("User-Agent", "LiteMonitor/"+currentVersion)
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, resp.Body)
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if err != nil {
		return ""
	}
	return parseSha256File(string(body))
}

// DownloadAndVerify streams downloadURL into a unique .part file in destDir, verifies its
// SHA-256 checksum when expectedSha256 is non-empty, and renames it to filename.
func DownloadAndVerify(ctx context.Context, client *http.Client, downloadURL, expectedSha256, destDir, filename string) (string, error) {
	if client == nil {
		client = newHTTPClient(2 * time.Minute)
	}
	if err := os.MkdirAll(destDir, 0o755); err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, downloadURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "LiteMonitor/"+AppVersion)

	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("下载失败（HTTP %d）", resp.StatusCode)
	}

	tmpFile, err := os.CreateTemp(destDir, "litemonitor-*.part")
	if err != nil {
		return "", err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	if _, err := io.Copy(io.MultiWriter(tmpFile, hasher), resp.Body); err != nil {
		_ = tmpFile.Close()
		return "", err
	}
	if err := tmpFile.Close(); err != nil {
		return "", err
	}

	want := strings.ToLower(strings.TrimSpace(expectedSha256))
	if want != "" {
		got := hex.EncodeToString(hasher.Sum(nil))
		if got != want {
			return "", fmt.Errorf("SHA-256 校验失败：期望 %s，实际 %s", want, got)
		}
	}

	finalPath := filepath.Join(destDir, filename)
	_ = os.Remove(finalPath)
	if err := os.Rename(tmpPath, finalPath); err != nil {
		return "", err
	}
	cleanup = false
	return finalPath, nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func cleanupOldBinary() {
	exe, err := os.Executable()
	if err != nil {
		return
	}
	_ = os.Remove(exe + ".old")
}

func buildRestartCmd(exePath string) *exec.Cmd {
	return exec.Command(exePath, "--relaunch")
}

// ApplyUpdateAndRestart replaces the running executable with newExePath (using the
// Windows rename-while-running trick) and starts the updated binary.
func ApplyUpdateAndRestart(newExePath string) error {
	curExe, err := os.Executable()
	if err != nil {
		return err
	}
	oldExe := curExe + ".old"
	_ = os.Remove(oldExe)

	if err := os.Rename(curExe, oldExe); err != nil {
		return fmt.Errorf("备份旧版本失败: %w", err)
	}
	if err := os.Rename(newExePath, curExe); err != nil {
		if copyErr := copyFile(newExePath, curExe); copyErr != nil {
			_ = os.Rename(oldExe, curExe)
			return fmt.Errorf("写入新版本失败: %w", copyErr)
		}
		_ = os.Remove(newExePath)
	}

	cmd := buildRestartCmd(curExe)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("启动新版本失败: %w", err)
	}
	return nil
}

func openURL(rawURL string) {
	op, _ := syscall.UTF16PtrFromString("open")
	u, _ := syscall.UTF16PtrFromString(rawURL)
	_, _, _ = procShellExecuteW.Call(0, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(u)), 0, 0, swShowNormal)
}

func showMessageBox(hwnd uintptr, title, text string, flags uint32) int32 {
	tPtr, _ := syscall.UTF16PtrFromString(title)
	mPtr, _ := syscall.UTF16PtrFromString(text)
	r1, _, _ := procMessageBoxW.Call(hwnd, uintptr(unsafe.Pointer(mPtr)), uintptr(unsafe.Pointer(tPtr)), uintptr(flags|mbSetForeground|mbTopmost))
	return int32(r1)
}
