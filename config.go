package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

type Rect struct {
	Left   int32
	Top    int32
	Right  int32
	Bottom int32
}

type Config struct {
	X              int32 `json:"x"`
	Y              int32 `json:"y"`
	HasPos         bool  `json:"has_pos"`
	Opacity        uint8 `json:"opacity"`
	Locked         bool  `json:"locked"`
	ClickThrough   bool  `json:"click_through"`
	SnapToEdge       bool   `json:"snap_to_edge"`
	AlwaysOnTop      bool   `json:"always_on_top"`
	HideOnFullscreen bool   `json:"hide_on_fullscreen"`
	PollIntervalMs   int    `json:"poll_interval_ms"`
	ScalePercent     int    `json:"scale_percent"`
	FontScalePercent int    `json:"font_scale_percent"`
	Theme            string `json:"theme"`
	LastUpdateCheck  int64  `json:"last_update_check,omitempty"`

	AnchorEdgeX       string  `json:"anchor_edge_x,omitempty"` // "", "none", "left", "right"
	AnchorEdgeY       string  `json:"anchor_edge_y,omitempty"` // "", "none", "top", "bottom"
	AnchorOffsetX     int32   `json:"anchor_offset_x,omitempty"`
	AnchorOffsetY     int32   `json:"anchor_offset_y,omitempty"`
	AnchorRelX        float64 `json:"anchor_rel_x,omitempty"`
	AnchorRelY        float64 `json:"anchor_rel_y,omitempty"`
	AnchorMonitor     string  `json:"anchor_monitor,omitempty"`
	AnchorMonitorWork Rect    `json:"anchor_monitor_work,omitempty"`
}

func (c Config) Anchor() WindowAnchor {
	return WindowAnchor{
		HasPos:        c.HasPos,
		X:             c.X,
		Y:             c.Y,
		EdgeX:         c.AnchorEdgeX,
		EdgeY:         c.AnchorEdgeY,
		OffsetX:       c.AnchorOffsetX,
		OffsetY:       c.AnchorOffsetY,
		RelX:          c.AnchorRelX,
		RelY:          c.AnchorRelY,
		MonitorDevice: c.AnchorMonitor,
		MonitorWork:   c.AnchorMonitorWork,
	}
}

func (c *Config) SetAnchor(a WindowAnchor) {
	c.HasPos = a.HasPos
	c.X = a.X
	c.Y = a.Y
	c.AnchorEdgeX = a.EdgeX
	c.AnchorEdgeY = a.EdgeY
	c.AnchorOffsetX = a.OffsetX
	c.AnchorOffsetY = a.OffsetY
	c.AnchorRelX = a.RelX
	c.AnchorRelY = a.RelY
	c.AnchorMonitor = a.MonitorDevice
	c.AnchorMonitorWork = a.MonitorWork
}

func DefaultConfig() Config {
	return Config{
		Opacity:          220,
		SnapToEdge:       true,
		AlwaysOnTop:      true,
		HideOnFullscreen: true,
		PollIntervalMs:   1000,
		ScalePercent:     100,
		FontScalePercent: 100,
		Theme:            "obsidian",
	}
}

func NormalizePollIntervalMs(v int) int {
	if v < 250 || v > 10000 {
		return 1000
	}
	return v
}

func NormalizeScalePercent(v int) int {
	if v <= 0 {
		return 100
	}
	if v < 60 {
		return 60
	}
	if v > 200 {
		return 200
	}
	return v
}

func NormalizeFontScalePercent(v int) int {
	if v <= 0 {
		return 100
	}
	if v < 80 {
		return 80
	}
	if v > 145 {
		return 145
	}
	return v
}

func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "LiteMonitor", "config.json"), nil
}

func LoadConfig() Config {
	p, err := configPath()
	if err != nil {
		return DefaultConfig()
	}
	cfg, err := LoadConfigFrom(p)
	if err != nil {
		return DefaultConfig()
	}
	return cfg
}

func LoadConfigFrom(path string) (Config, error) {
	cfg := DefaultConfig()
	saveConfigMu.RLock()
	data, err := os.ReadFile(path)
	saveConfigMu.RUnlock()
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig(), err
	}
	if cfg.Opacity < 60 {
		cfg.Opacity = 220
	}
	cfg.PollIntervalMs = NormalizePollIntervalMs(cfg.PollIntervalMs)
	cfg.ScalePercent = NormalizeScalePercent(cfg.ScalePercent)
	cfg.FontScalePercent = NormalizeFontScalePercent(cfg.FontScalePercent)
	cfg.Theme = NormalizeThemeID(cfg.Theme)
	return cfg, nil
}

func SaveConfig(cfg Config) error {
	p, err := configPath()
	if err != nil {
		return err
	}
	return SaveConfigTo(p, cfg)
}

var saveConfigMu sync.RWMutex

func SaveConfigTo(path string, cfg Config) error {
	saveConfigMu.Lock()
	defer saveConfigMu.Unlock()

	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmpFile, err := os.CreateTemp(dir, "config.json.*.tmp")
	if err != nil {
		return err
	}
	tmpPath := tmpFile.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(data); err != nil {
		_ = tmpFile.Close()
		return err
	}
	if err := tmpFile.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return err
	}
	cleanup = false
	return nil
}

func absInt32(v int32) int32 {
	if v < 0 {
		return -v
	}
	return v
}

// SnapAndClamp snaps a window rectangle to the nearest edge of work when within
// snapDist pixels (if snap is enabled), then clamps it inside work.
func SnapAndClamp(x, y, w, h int32, work Rect, snap bool, snapDist int32) (int32, int32) {
	if snap && snapDist > 0 {
		if absInt32(x-work.Left) <= snapDist {
			x = work.Left
		} else if absInt32((x+w)-work.Right) <= snapDist {
			x = work.Right - w
		}
		if absInt32(y-work.Top) <= snapDist {
			y = work.Top
		} else if absInt32((y+h)-work.Bottom) <= snapDist {
			y = work.Bottom - h
		}
	}

	if x+w > work.Right {
		x = work.Right - w
	}
	if x < work.Left {
		x = work.Left
	}
	if y+h > work.Bottom {
		y = work.Bottom - h
	}
	if y < work.Top {
		y = work.Top
	}
	return x, y
}

// ResizeAnchor computes the top-left position for a resized window while keeping
// right or bottom edge anchored when currently snapped near work edges.
func ResizeAnchor(oldRect Rect, newW, newH int32, work Rect, snap bool, snapDist int32) (int32, int32) {
	nx := oldRect.Left
	ny := oldRect.Top
	if snapDist >= 0 {
		if absInt32(oldRect.Right-work.Right) <= snapDist {
			nx = oldRect.Right - newW
		}
		if absInt32(oldRect.Bottom-work.Bottom) <= snapDist {
			ny = oldRect.Bottom - newH
		}
	}
	return SnapAndClamp(nx, ny, newW, newH, work, snap, snapDist)
}
