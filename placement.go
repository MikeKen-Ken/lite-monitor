package main

import "math"

type MonitorSnapshot struct {
	DeviceName string
	Bounds     Rect
	Work       Rect
	DPI        uint32
	Primary    bool
}

type WindowAnchor struct {
	HasPos        bool
	X             int32
	Y             int32
	EdgeX         string  // "none" | "left" | "right"
	EdgeY         string  // "none" | "top" | "bottom"
	OffsetX       int32
	OffsetY       int32
	RelX          float64 // [0.0, 1.0] within [Work.Left, Work.Right-W]
	RelY          float64 // [0.0, 1.0] within [Work.Top, Work.Bottom-H]
	MonitorDevice string
	MonitorWork   Rect
}

type PlacementAction struct {
	ShouldApply         bool
	ShouldSettle        bool
	ShouldPersist       bool
	ShouldAssertTopmost bool
	X                   int32
	Y                   int32
	ExactMonitor        bool
}

type PlacementSession struct {
	Anchor        WindowAnchor
	Locked        bool
	DisplayOff    bool
	Suspended     bool
	SettlePending bool
}

func clampAnchor01(v float64) float64 {
	if math.IsNaN(v) || v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func rectContainsPoint(r Rect, x, y int32) bool {
	return x >= r.Left && x < r.Right && y >= r.Top && y < r.Bottom
}

func rectIntersectionArea(a, b Rect) int64 {
	left := a.Left
	if b.Left > left {
		left = b.Left
	}
	right := a.Right
	if b.Right < right {
		right = b.Right
	}
	if right <= left {
		return 0
	}
	top := a.Top
	if b.Top > top {
		top = b.Top
	}
	bottom := a.Bottom
	if b.Bottom < bottom {
		bottom = b.Bottom
	}
	if bottom <= top {
		return 0
	}
	return int64(right-left) * int64(bottom-top)
}

func primaryMonitor(monitors []MonitorSnapshot) (MonitorSnapshot, bool) {
	if len(monitors) == 0 {
		return MonitorSnapshot{}, false
	}
	for _, m := range monitors {
		if m.Primary {
			return m, true
		}
	}
	return monitors[0], true
}

func findMonitorForRect(rc Rect, monitors []MonitorSnapshot) (MonitorSnapshot, bool) {
	if len(monitors) == 0 {
		return MonitorSnapshot{}, false
	}
	cx := rc.Left + (rc.Right-rc.Left)/2
	cy := rc.Top + (rc.Bottom-rc.Top)/2
	for _, m := range monitors {
		if rectContainsPoint(m.Bounds, cx, cy) {
			return m, true
		}
	}
	var best MonitorSnapshot
	var bestArea int64
	for _, m := range monitors {
		area := rectIntersectionArea(rc, m.Bounds)
		if area > bestArea {
			bestArea = area
			best = m
		}
	}
	if bestArea > 0 {
		return best, true
	}
	return MonitorSnapshot{}, false
}

// IsValidWindowRect rejects minimized windows and Windows off-screen sentinel coordinates (-32000).
func IsValidWindowRect(rc Rect, iconic bool) bool {
	if iconic {
		return false
	}
	if rc.Left <= -30000 || rc.Top <= -30000 || rc.Right <= -30000 || rc.Bottom <= -30000 {
		return false
	}
	if rc.Right <= rc.Left || rc.Bottom <= rc.Top {
		return false
	}
	return true
}

// DefaultAnchor computes the initial default anchor (8px from primary monitor's right edge, vertically centered).
func DefaultAnchor(w, h int32, monitors []MonitorSnapshot) WindowAnchor {
	mon, ok := primaryMonitor(monitors)
	if !ok {
		return WindowAnchor{}
	}
	work := mon.Work
	rawX := work.Right - w - 8
	rawY := work.Top + (work.Bottom-work.Top)/2 - h/2
	x, y := SnapAndClamp(rawX, rawY, w, h, work, false, 0)

	offsetX := work.Right - (x + w)
	if offsetX < 0 {
		offsetX = 0
	}
	relX := 1.0
	if spanX := float64((work.Right - work.Left) - w); spanX > 0 {
		relX = clampAnchor01(float64(x-work.Left) / spanX)
	}
	relY := 0.5
	if spanY := float64((work.Bottom - work.Top) - h); spanY > 0 {
		relY = clampAnchor01(float64(y-work.Top) / spanY)
	}
	return WindowAnchor{
		HasPos:        true,
		X:             x,
		Y:             y,
		EdgeX:         "right",
		EdgeY:         "none",
		OffsetX:       offsetX,
		OffsetY:       0,
		RelX:          relX,
		RelY:          relY,
		MonitorDevice: mon.DeviceName,
		MonitorWork:   work,
	}
}

// CaptureAnchor records a window's position, monitor, edge snapping, and proportional coordinates.
func CaptureAnchor(x, y, w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) WindowAnchor {
	if len(monitors) == 0 {
		return WindowAnchor{
			HasPos: true,
			X:      x,
			Y:      y,
			EdgeX:  "none",
			EdgeY:  "none",
		}
	}
	rc := Rect{Left: x, Top: y, Right: x + w, Bottom: y + h}
	mon, ok := findMonitorForRect(rc, monitors)
	if !ok {
		mon, _ = primaryMonitor(monitors)
	}
	work := mon.Work
	cx, cy := SnapAndClamp(x, y, w, h, work, snap, snapDist)

	var relX float64
	if spanX := float64((work.Right - work.Left) - w); spanX > 0 {
		relX = clampAnchor01(float64(cx-work.Left) / spanX)
	}
	edgeX := "none"
	var offsetX int32
	if snap && snapDist >= 0 {
		distLeft := absInt32(cx - work.Left)
		distRight := absInt32(work.Right - (cx + w))
		if distLeft <= snapDist && distLeft <= distRight {
			edgeX = "left"
			offsetX = cx - work.Left
		} else if distRight <= snapDist {
			edgeX = "right"
			offsetX = work.Right - (cx + w)
		}
	}

	var relY float64
	if spanY := float64((work.Bottom - work.Top) - h); spanY > 0 {
		relY = clampAnchor01(float64(cy-work.Top) / spanY)
	}
	edgeY := "none"
	var offsetY int32
	if snap && snapDist >= 0 {
		distTop := absInt32(cy - work.Top)
		distBottom := absInt32(work.Bottom - (cy + h))
		if distTop <= snapDist && distTop <= distBottom {
			edgeY = "top"
			offsetY = cy - work.Top
		} else if distBottom <= snapDist {
			edgeY = "bottom"
			offsetY = work.Bottom - (cy + h)
		}
	}

	return WindowAnchor{
		HasPos:        true,
		X:             cx,
		Y:             cy,
		EdgeX:         edgeX,
		EdgeY:         edgeY,
		OffsetX:       offsetX,
		OffsetY:       offsetY,
		RelX:          relX,
		RelY:          relY,
		MonitorDevice: mon.DeviceName,
		MonitorWork:   work,
	}
}

// FindTargetMonitor finds the best online monitor matching anchor:
// exact DeviceName -> monitor containing anchor point -> primary monitor.
func FindTargetMonitor(anchor WindowAnchor, monitors []MonitorSnapshot) (MonitorSnapshot, bool) {
	if len(monitors) == 0 {
		return MonitorSnapshot{}, false
	}
	if anchor.MonitorDevice != "" {
		for _, m := range monitors {
			if m.DeviceName == anchor.MonitorDevice {
				return m, true
			}
		}
	}
	if anchor.HasPos {
		for _, m := range monitors {
			if rectContainsPoint(m.Bounds, anchor.X, anchor.Y) {
				return m, true
			}
		}
	}
	return primaryMonitor(monitors)
}

// ResolvePlacement maps anchor onto the current monitors without mutating anchor.
// Returns ok=false when monitors is empty.
func ResolvePlacement(anchor WindowAnchor, w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) (x, y int32, target MonitorSnapshot, exactMonitor bool, ok bool) {
	if len(monitors) == 0 {
		return 0, 0, MonitorSnapshot{}, false, false
	}
	if !anchor.HasPos {
		def := DefaultAnchor(w, h, monitors)
		mon, _ := primaryMonitor(monitors)
		return def.X, def.Y, mon, true, true
	}

	if anchor.MonitorDevice != "" {
		for _, m := range monitors {
			if m.DeviceName == anchor.MonitorDevice {
				target = m
				exactMonitor = true
				break
			}
		}
	}
	if !exactMonitor {
		if anchor.MonitorDevice == "" {
			if m, found := findMonitorForRect(Rect{Left: anchor.X, Top: anchor.Y, Right: anchor.X + w, Bottom: anchor.Y + h}, monitors); found {
				target = m
				exactMonitor = true
			} else {
				target, _ = FindTargetMonitor(anchor, monitors)
			}
		} else {
			target, _ = FindTargetMonitor(anchor, monitors)
		}
	}

	work := target.Work

	// Legacy unmigrated anchor without edge metadata.
	if anchor.MonitorDevice == "" && anchor.EdgeX == "" && anchor.EdgeY == "" {
		rx, ry := SnapAndClamp(anchor.X, anchor.Y, w, h, work, snap, snapDist)
		return rx, ry, target, exactMonitor, true
	}

	var rx int32
	switch anchor.EdgeX {
	case "left":
		rx = work.Left + anchor.OffsetX
	case "right":
		rx = work.Right - w - anchor.OffsetX
	default:
		if exactMonitor && anchor.MonitorWork == work && anchor.X >= work.Left && anchor.X+w <= work.Right {
			rx = anchor.X
		} else if spanX := float64((work.Right - work.Left) - w); spanX > 0 {
			rx = work.Left + int32(math.Round(clampAnchor01(anchor.RelX)*spanX))
		} else {
			rx = work.Left
		}
	}

	var ry int32
	switch anchor.EdgeY {
	case "top":
		ry = work.Top + anchor.OffsetY
	case "bottom":
		ry = work.Bottom - h - anchor.OffsetY
	default:
		if exactMonitor && anchor.MonitorWork == work && anchor.Y >= work.Top && anchor.Y+h <= work.Bottom {
			ry = anchor.Y
		} else if spanY := float64((work.Bottom - work.Top) - h); spanY > 0 {
			ry = work.Top + int32(math.Round(clampAnchor01(anchor.RelY)*spanY))
		} else {
			ry = work.Top
		}
	}

	rx, ry = SnapAndClamp(rx, ry, w, h, work, false, 0)
	return rx, ry, target, exactMonitor, true
}

func NewPlacementSession(anchor WindowAnchor) *PlacementSession {
	return &PlacementSession{Anchor: anchor}
}

func (s *PlacementSession) CommitDrag(x, y, w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	if len(monitors) == 0 {
		return PlacementAction{}
	}
	a := CaptureAnchor(x, y, w, h, monitors, snap, snapDist)
	s.Anchor = a
	s.SettlePending = false
	return PlacementAction{
		ShouldApply:   true,
		ShouldPersist: true,
		X:             a.X,
		Y:             a.Y,
		ExactMonitor:  a.MonitorDevice != "",
	}
}

func (s *PlacementSession) CommitResize(curRect Rect, newW, newH int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	if len(monitors) == 0 {
		return PlacementAction{}
	}
	if !IsValidWindowRect(curRect, false) {
		x, y, _, exact, ok := ResolvePlacement(s.Anchor, newW, newH, monitors, snap, snapDist)
		if !ok {
			return PlacementAction{}
		}
		return PlacementAction{
			ShouldApply:  true,
			X:            x,
			Y:            y,
			ExactMonitor: exact,
		}
	}

	mon, ok := findMonitorForRect(curRect, monitors)
	if !ok {
		mon, _ = FindTargetMonitor(s.Anchor, monitors)
	}
	nx, ny := ResizeAnchor(curRect, newW, newH, mon.Work, snap, snapDist)
	a := CaptureAnchor(nx, ny, newW, newH, monitors, snap, snapDist)
	s.Anchor = a
	s.SettlePending = false
	return PlacementAction{
		ShouldApply:   true,
		ShouldPersist: true,
		X:             a.X,
		Y:             a.Y,
		ExactMonitor:  a.MonitorDevice != "",
	}
}

func (s *PlacementSession) ResetToDefault(w, h int32, monitors []MonitorSnapshot) PlacementAction {
	if len(monitors) == 0 {
		return PlacementAction{}
	}
	a := DefaultAnchor(w, h, monitors)
	s.Anchor = a
	s.SettlePending = false
	return PlacementAction{
		ShouldApply:         true,
		ShouldPersist:       true,
		ShouldAssertTopmost: true,
		X:                   a.X,
		Y:                   a.Y,
		ExactMonitor:        true,
	}
}

func (s *PlacementSession) OnLock() PlacementAction {
	s.Locked = true
	return PlacementAction{}
}

func (s *PlacementSession) OnUnlock(w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	s.Locked = false
	s.DisplayOff = false
	s.Suspended = false
	x, y, _, exact, ok := ResolvePlacement(s.Anchor, w, h, monitors, snap, snapDist)
	s.SettlePending = true
	if !ok {
		return PlacementAction{
			ShouldSettle:        true,
			ShouldAssertTopmost: true,
		}
	}
	return PlacementAction{
		ShouldApply:         true,
		ShouldSettle:        true,
		ShouldAssertTopmost: true,
		X:                   x,
		Y:                   y,
		ExactMonitor:        exact,
	}
}

func (s *PlacementSession) OnSuspend() PlacementAction {
	s.Suspended = true
	return PlacementAction{}
}

func (s *PlacementSession) OnResume(w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	s.Suspended = false
	s.DisplayOff = false
	if s.Locked {
		s.SettlePending = true
		return PlacementAction{}
	}
	x, y, _, exact, ok := ResolvePlacement(s.Anchor, w, h, monitors, snap, snapDist)
	s.SettlePending = true
	if !ok {
		return PlacementAction{
			ShouldSettle:        true,
			ShouldAssertTopmost: true,
		}
	}
	return PlacementAction{
		ShouldApply:         true,
		ShouldSettle:        true,
		ShouldAssertTopmost: true,
		X:                   x,
		Y:                   y,
		ExactMonitor:        exact,
	}
}

func (s *PlacementSession) OnDisplayPower(on bool, w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	if !on {
		s.DisplayOff = true
		return PlacementAction{}
	}
	s.DisplayOff = false
	if s.Locked || s.Suspended {
		s.SettlePending = true
		return PlacementAction{}
	}
	x, y, _, exact, ok := ResolvePlacement(s.Anchor, w, h, monitors, snap, snapDist)
	s.SettlePending = true
	if !ok {
		return PlacementAction{
			ShouldSettle:        true,
			ShouldAssertTopmost: true,
		}
	}
	return PlacementAction{
		ShouldApply:         true,
		ShouldSettle:        true,
		ShouldAssertTopmost: true,
		X:                   x,
		Y:                   y,
		ExactMonitor:        exact,
	}
}

func (s *PlacementSession) OnDisplayOrWorkAreaChange(w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	if s.Locked || s.Suspended || s.DisplayOff {
		s.SettlePending = true
		return PlacementAction{}
	}
	x, y, _, exact, ok := ResolvePlacement(s.Anchor, w, h, monitors, snap, snapDist)
	if !ok {
		s.SettlePending = true
		return PlacementAction{}
	}
	s.SettlePending = true
	return PlacementAction{
		ShouldApply:  true,
		ShouldSettle: true,
		X:            x,
		Y:            y,
		ExactMonitor: exact,
	}
}

func (s *PlacementSession) OnDPIChanged(isDragging bool, newW, newH int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	if isDragging {
		return PlacementAction{}
	}
	if s.Locked || s.Suspended || s.DisplayOff {
		s.SettlePending = true
		return PlacementAction{}
	}
	x, y, _, exact, ok := ResolvePlacement(s.Anchor, newW, newH, monitors, snap, snapDist)
	if !ok {
		s.SettlePending = true
		return PlacementAction{}
	}
	s.SettlePending = true
	return PlacementAction{
		ShouldApply:  true,
		ShouldSettle: true,
		X:            x,
		Y:            y,
		ExactMonitor: exact,
	}
}

func (s *PlacementSession) OnSettleTick(w, h int32, monitors []MonitorSnapshot, snap bool, snapDist int32) PlacementAction {
	if s.Locked || s.Suspended || s.DisplayOff {
		return PlacementAction{}
	}
	s.SettlePending = false
	x, y, _, exact, ok := ResolvePlacement(s.Anchor, w, h, monitors, snap, snapDist)
	if !ok {
		return PlacementAction{}
	}
	return PlacementAction{
		ShouldApply:         true,
		ShouldAssertTopmost: true,
		X:                   x,
		Y:                   y,
		ExactMonitor:        exact,
	}
}
