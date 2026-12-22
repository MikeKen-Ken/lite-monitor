package main

import "strings"

const (
	ThemeObsidian = "obsidian"
	ThemeSlate    = "slate"
	ThemeMidnight = "midnight"
	ThemeLight    = "light"
)

// Theme defines the complete ARGB color token palette for LiteMonitor's
// floating card and detail popup.
type Theme struct {
	ID                 string
	DisplayName        string
	BgTopARGB          uint32
	BgBotARGB          uint32
	BorderARGB         uint32
	InnerHighlightARGB uint32
	DividerARGB        uint32
	LabelARGB          uint32
	MutedARGB          uint32
	ValueDefaultARGB   uint32
	HoverBgARGB        uint32
	ActiveBgARGB       uint32
	AccentARGB         uint32
	TrackBgARGB        uint32
	GreenARGB          uint32
	OrangeARGB         uint32
	RedARGB            uint32
	UploadARGB         uint32
	DownloadARGB       uint32
	TabActiveBgARGB    uint32
	TabTextARGB        uint32
	TabActiveTextARGB  uint32
}

var curatedThemes = map[string]Theme{
	ThemeObsidian: {
		ID:                 ThemeObsidian,
		DisplayName:        "深邃玻璃",
		BgTopARGB:          0xEE1E222B,
		BgBotARGB:          0xF414171F,
		BorderARGB:         0x4A9AB0CC,
		InnerHighlightARGB: 0x30FFFFFF,
		DividerARGB:        0x22FFFFFF,
		LabelARGB:          0xFFD4DBE6,
		MutedARGB:          0xFF8C96A8,
		ValueDefaultARGB:   0xFFF5F7FA,
		HoverBgARGB:        0x1BFFFFFF,
		ActiveBgARGB:       0x2A5EA8FF,
		AccentARGB:         0xFF60A5FA,
		TrackBgARGB:        0x24FFFFFF,
		GreenARGB:          0xFF5CE69A,
		OrangeARGB:         0xFFF7B955,
		RedARGB:            0xFFFF6B72,
		UploadARGB:         0xFF63D2FF,
		DownloadARGB:       0xFF6CE89E,
		TabActiveBgARGB:    0x3660A5FA,
		TabTextARGB:        0xFFA2ACC0,
		TabActiveTextARGB:  0xFFFFFFFF,
	},
	ThemeSlate: {
		ID:                 ThemeSlate,
		DisplayName:        "经典灰卡",
		BgTopARGB:          0xEA6A6F77,
		BgBotARGB:          0xF0575C63,
		BorderARGB:         0xC43E434B,
		InnerHighlightARGB: 0x36FFFFFF,
		DividerARGB:        0x2EFFFFFF,
		LabelARGB:          0xFFF2F5F8,
		MutedARGB:          0xFFCBD1DA,
		ValueDefaultARGB:   0xFFFFFFFF,
		HoverBgARGB:        0x22FFFFFF,
		ActiveBgARGB:       0x30FFFFFF,
		AccentARGB:         0xFF7CE8B0,
		TrackBgARGB:        0x3622262C,
		GreenARGB:          0xFF6CE89E,
		OrangeARGB:         0xFFF9C174,
		RedARGB:            0xFFFF7272,
		UploadARGB:         0xFF7CE0FF,
		DownloadARGB:       0xFF6CE89E,
		TabActiveBgARGB:    0x3CFFFFFF,
		TabTextARGB:        0xFFD8DEE6,
		TabActiveTextARGB:  0xFFFFFFFF,
	},
	ThemeMidnight: {
		ID:                 ThemeMidnight,
		DisplayName:        "极夜纯黑",
		BgTopARGB:          0xF4101216,
		BgBotARGB:          0xF8090B0E,
		BorderARGB:         0x4A7E8BA3,
		InnerHighlightARGB: 0x26FFFFFF,
		DividerARGB:        0x1EFFFFFF,
		LabelARGB:          0xFFCCD4E0,
		MutedARGB:          0xFF7D8696,
		ValueDefaultARGB:   0xFFF7F9FC,
		HoverBgARGB:        0x18FFFFFF,
		ActiveBgARGB:       0x2838BDF8,
		AccentARGB:         0xFF38BDF8,
		TrackBgARGB:        0x20FFFFFF,
		GreenARGB:          0xFF4ADE80,
		OrangeARGB:         0xFFFBBF24,
		RedARGB:            0xFFFF5C6C,
		UploadARGB:         0xFF38BDF8,
		DownloadARGB:       0xFF4ADE80,
		TabActiveBgARGB:    0x3438BDF8,
		TabTextARGB:        0xFF94A0B4,
		TabActiveTextARGB:  0xFFFFFFFF,
	},
	ThemeLight: {
		ID:                 ThemeLight,
		DisplayName:        "浅色磨砂",
		BgTopARGB:          0xF2F4F6FA,
		BgBotARGB:          0xF6E8ECF3,
		BorderARGB:         0xB8AEBACB,
		InnerHighlightARGB: 0xB8FFFFFF,
		DividerARGB:        0x221F242D,
		LabelARGB:          0xFF374151,
		MutedARGB:          0xFF647082,
		ValueDefaultARGB:   0xFF1F242D,
		HoverBgARGB:        0x121F242D,
		ActiveBgARGB:       0x1C2563EB,
		AccentARGB:         0xFF2563EB,
		TrackBgARGB:        0x1E1F242D,
		GreenARGB:          0xFF047857,
		OrangeARGB:         0xFFC26402,
		RedARGB:            0xFFDC2626,
		UploadARGB:         0xFF0284C7,
		DownloadARGB:       0xFF047857,
		TabActiveBgARGB:    0xFFFFFFFF,
		TabTextARGB:        0xFF525C6E,
		TabActiveTextARGB:  0xFF111827,
	},
}

var themeOrder = []string{
	ThemeObsidian,
	ThemeSlate,
	ThemeMidnight,
	ThemeLight,
}

// NormalizeThemeID canonicalizes a theme identifier, defaulting to "obsidian".
func NormalizeThemeID(id string) string {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case ThemeObsidian:
		return ThemeObsidian
	case ThemeSlate:
		return ThemeSlate
	case ThemeMidnight:
		return ThemeMidnight
	case ThemeLight:
		return ThemeLight
	default:
		return ThemeObsidian
	}
}

// GetTheme returns the curated Theme for the given id (falling back to obsidian).
func GetTheme(id string) Theme {
	return curatedThemes[NormalizeThemeID(id)]
}

// AllThemes returns all curated themes in display order.
func AllThemes() []Theme {
	out := make([]Theme, 0, len(themeOrder))
	for _, id := range themeOrder {
		out = append(out, curatedThemes[id])
	}
	return out
}

// PercentColor returns the theme-aware ARGB color for a usage percentage.
func (th Theme) PercentColor(v int) uint32 {
	switch {
	case v < 0:
		return th.MutedARGB
	case v < 70:
		return th.GreenARGB
	case v < 85:
		return th.OrangeARGB
	default:
		return th.RedARGB
	}
}

// MemColor returns the theme-aware ARGB color for a process memory footprint.
func (th Theme) MemColor(bytes uint64) uint32 {
	const gb = uint64(1024 * 1024 * 1024)
	switch {
	case bytes >= 2*gb:
		return th.RedARGB
	case bytes >= gb:
		return th.OrangeARGB
	default:
		return th.GreenARGB
	}
}
