package main

import (
	"encoding/json"
	"os"
	"path/filepath"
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
	SnapToEdge     bool  `json:"snap_to_edge"`
	AlwaysOnTop     bool  `json:"always_on_top"`
	PollIntervalMs  int    `json:"poll_interval_ms"`
	ScalePercent     int    `json:"scale_percent"`
	FontScalePercent int    `json:"font_scale_percent"`
	Theme            string `json:"theme"`
	LastUpdateCheck  int64  `json:"last_update_check,omitempty"`
}

func DefaultConfig() Config {
	return Config{
		Opacity:          220,
		SnapToEdge:       true,
		AlwaysOnTop:      true,
		PollIntervalMs:   1000,
		ScalePercent:     100,
		FontScalePercent: 100,
		Theme:            "obsidian",
	}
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
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, err
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig(), err
	}
	if cfg.Opacity < 60 {
		cfg.Opacity = 220
	}
	if cfg.PollIntervalMs < 250 || cfg.PollIntervalMs > 10000 {
		cfg.PollIntervalMs = 1000
	}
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

func SaveConfigTo(path string, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(path)
		return os.Rename(tmp, path)
	}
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
