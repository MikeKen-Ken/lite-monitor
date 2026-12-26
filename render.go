package main

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"
)

const (
	baseWidth  = 118
	baseHeight = 128

	biRGB       = 0
	dibRGBCols  = 0
	acSrcOver   = 0
	acSrcAlpha  = 1
	ulwAlpha    = 2
	dtSingleLn  = 0x00000020
	dtVCenter   = 0x00000004
	dtLeft      = 0x00000000
	dtRight     = 0x00000002
	dtCenter    = 0x00000001
	dtNoPrefix  = 0x00000800
	fwRegular   = 400
	fwMedium    = 500
	fwSemiBold  = 600
	fwBold      = 700
	defaultChar = 1
	outTTPrecis = 4
	clipDefault = 0
	aaQuality   = 4 // ANTIALIASED_QUALITY (no ClearType subpixel holes on layered windows)
	ffDontCare  = 0
	transparent = 1
)

type bitmapInfoHeader struct {
	BiSize          uint32
	BiWidth         int32
	BiHeight        int32
	BiPlanes        uint16
	BiBitCount      uint16
	BiCompression   uint32
	BiSizeImage     uint32
	BiXPelsPerMeter int32
	BiYPelsPerMeter int32
	BiClrUsed       uint32
	BiClrImportant  uint32
}

type bitmapInfo struct {
	BmiHeader bitmapInfoHeader
	BmiColors [1]uint32
}

type blendFunction struct {
	BlendOp             byte
	BlendFlags          byte
	SourceConstantAlpha byte
	AlphaFormat         byte
}

type point struct {
	X int32
	Y int32
}

type sizeStruct struct {
	CX int32
	CY int32
}

var (
	modGdi32  = syscall.NewLazyDLL("gdi32.dll")
	modUser32 = syscall.NewLazyDLL("user32.dll")

	procCreateCompatibleDC = modGdi32.NewProc("CreateCompatibleDC")
	procDeleteDC           = modGdi32.NewProc("DeleteDC")
	procCreateDIBSection   = modGdi32.NewProc("CreateDIBSection")
	procSelectObject       = modGdi32.NewProc("SelectObject")
	procDeleteObject       = modGdi32.NewProc("DeleteObject")
	procCreateFontW        = modGdi32.NewProc("CreateFontW")
	procSetBkMode          = modGdi32.NewProc("SetBkMode")
	procSetTextColor       = modGdi32.NewProc("SetTextColor")

	procGetDC               = modUser32.NewProc("GetDC")
	procReleaseDC           = modUser32.NewProc("ReleaseDC")
	procDrawTextW           = modUser32.NewProc("DrawTextW")
	procUpdateLayeredWindow = modUser32.NewProc("UpdateLayeredWindow")
)

func effectiveScale(dpi uint32, scalePercent int) float64 {
	if dpi == 0 {
		dpi = 96
	}
	return (float64(dpi) / 96.0) * (float64(NormalizeScalePercent(scalePercent)) / 100.0)
}

// effectiveFontScale keeps text crisp when the card shrinks (sub-linear curve)
// and applies the user's independent font_scale_percent multiplier.
func effectiveFontScale(dpi uint32, scalePercent, fontScalePercent int) float64 {
	if dpi == 0 {
		dpi = 96
	}
	sp := float64(NormalizeScalePercent(scalePercent)) / 100.0
	fp := float64(NormalizeFontScalePercent(fontScalePercent)) / 100.0
	return (float64(dpi) / 96.0) * math.Pow(sp, 0.55) * fp
}

func scaledSize(dpi uint32, scalePercent, fontScalePercent int) (int32, int32) {
	scale := effectiveScale(dpi, scalePercent)
	f := float64(NormalizeFontScalePercent(fontScalePercent)) / 100.0
	wMul := 1.0
	hMul := 1.0
	if f > 1.0 {
		wMul = 1.0 + (f-1.0)*0.58
		hMul = 1.0 + (f-1.0)*0.36
	}
	// Keep minimal breathing room when card is shrunk below 85% so labels never collide with speeds.
	sp := float64(NormalizeScalePercent(scalePercent)) / 100.0
	if sp < 0.85 {
		wMul *= 1.0 + (0.85-sp)*0.85
		hMul *= 1.0 + (0.85-sp)*0.35
	}
	return int32(math.Round(baseWidth * scale * wMul)), int32(math.Round(baseHeight * scale * hMul))
}

func roundedRectSDF(px, py, hw, hh, r float64) float64 {
	if r < 0 {
		r = 0
	}
	maxR := math.Min(hw, hh)
	if r > maxR {
		r = maxR
	}
	qx := math.Abs(px) - (hw - r)
	qy := math.Abs(py) - (hh - r)
	ox := math.Max(qx, 0)
	oy := math.Max(qy, 0)
	return math.Hypot(ox, oy) + math.Min(math.Max(qx, qy), 0) - r
}

func clamp01(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

func lerp(a, b, t float64) float64 {
	return a + (b-a)*t
}

func distToSegment(px, py, x0, y0, x1, y1 float64) float64 {
	dx := x1 - x0
	dy := y1 - y0
	lenSq := dx*dx + dy*dy
	if lenSq <= 1e-12 {
		return math.Hypot(px-x0, py-y0)
	}
	t := ((px-x0)*dx + (py-y0)*dy) / lenSq
	if t < 0 {
		t = 0
	} else if t > 1 {
		t = 1
	}
	cx := x0 + t*dx
	cy := y0 + t*dy
	return math.Hypot(px-cx, py-cy)
}

// premulOver composites a straight-alpha ARGB source over a premultiplied BGRA destination pixel.
func premulOver(dst []byte, sr, sg, sb, sa float64) {
	if sa <= 0 {
		return
	}
	if sa > 1 {
		sa = 1
	}
	inv := 1.0 - sa
	b := sb*sa + float64(dst[0])*inv
	g := sg*sa + float64(dst[1])*inv
	r := sr*sa + float64(dst[2])*inv
	a := sa*255.0 + float64(dst[3])*inv
	if b > 255 {
		b = 255
	}
	if g > 255 {
		g = 255
	}
	if r > 255 {
		r = 255
	}
	if a > 255 {
		a = 255
	}
	dst[0] = byte(b + 0.5)
	dst[1] = byte(g + 0.5)
	dst[2] = byte(r + 0.5)
	dst[3] = byte(a + 0.5)
}

func argbComponents(c uint32) (r, g, b, a float64) {
	a = float64((c>>24)&0xFF) / 255.0
	r = float64((c >> 16) & 0xFF)
	g = float64((c >> 8) & 0xFF)
	b = float64(c & 0xFF)
	return
}

// drawGlassCard renders an anti-aliased rounded glass card with vertical gradient,
// crisp outer border, and a 1px top inner specular highlight clipped inside the rounded corners.
func drawGlassCard(pixels []byte, w, h int, radius, borderW float64, th Theme) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 {
		return
	}
	tr, tg, tb, ta := argbComponents(th.BgTopARGB)
	br, bg, bb, ba := argbComponents(th.BgBotARGB)
	er, eg, eb, ea := argbComponents(th.BorderARGB)
	hr, hg, hb, ha := argbComponents(th.InnerHighlightARGB)

	cx := float64(w) * 0.5
	cy := float64(h) * 0.5
	hw := cx - 0.5
	hh := cy - 0.5
	if borderW < 0 {
		borderW = 0
	}
	innerHW := math.Max(0, hw-borderW)
	innerHH := math.Max(0, hh-borderW)
	innerR := math.Max(0, radius-borderW)
	sheenThick := math.Max(1.0, borderW*0.95)

	invH := 1.0
	if h > 1 {
		invH = 1.0 / float64(h-1)
	}

	for y := 0; y < h; y++ {
		t := float64(y) * invH
		fr := lerp(tr, br, t)
		fg := lerp(tg, bg, t)
		fb := lerp(tb, bb, t)
		fa := lerp(ta, ba, t)

		py := (float64(y) + 0.5) - cy
		rowOff := y * w * 4
		for x := 0; x < w; x++ {
			px := (float64(x) + 0.5) - cx
			d := roundedRectSDF(px, py, hw, hh, radius)

			outerCov := clamp01(0.5 - d)
			off := rowOff + x*4
			if outerCov <= 0 {
				pixels[off] = 0
				pixels[off+1] = 0
				pixels[off+2] = 0
				pixels[off+3] = 0
				continue
			}

			innerCov := clamp01(0.5 - (d + borderW))

			dst := pixels[off : off+4]
			dst[0], dst[1], dst[2], dst[3] = 0, 0, 0, 0
			premulOver(dst, fr, fg, fb, fa*outerCov)

			// Delicate 1px top inner specular highlight clipped inside rounded corners.
			if ha > 0 && innerCov > 0 && py < 0 {
				dShift := roundedRectSDF(px, py-sheenThick, innerHW, innerHH, innerR)
				sheenCov := innerCov * clamp01(0.5+dShift)
				if sheenCov > 0 {
					// Gently taper highlight toward the vertical mid-section.
					vertFade := clamp01((-py) / math.Max(1.0, hh*0.35))
					premulOver(dst, hr, hg, hb, ha*sheenCov*vertFade)
				}
			}

			borderCov := outerCov - innerCov
			if borderCov > 0 && ea > 0 {
				premulOver(dst, er, eg, eb, ea*borderCov)
			}
		}
	}
}

// drawCardBackground renders an anti-aliased rounded rectangle with a crisp border
// directly onto a top-down 32-bit premultiplied BGRA pixel buffer.
func drawCardBackground(pixels []byte, w, h int, radius, borderW float64, fillARGB, borderARGB uint32) {
	drawGlassCard(pixels, w, h, radius, borderW, Theme{
		BgTopARGB:  fillARGB,
		BgBotARGB:  fillARGB,
		BorderARGB: borderARGB,
	})
}

// drawRoundedPill draws an anti-aliased rounded pill inside rc over pixels.
func drawRoundedPill(pixels []byte, w, h int, rc Rect, radius float64, fillARGB, borderARGB uint32) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 {
		return
	}
	rw := float64(rc.Right - rc.Left)
	rh := float64(rc.Bottom - rc.Top)
	if rw <= 0 || rh <= 0 {
		return
	}

	fr, fg, fb, fa := argbComponents(fillARGB)
	br, bg, bb, ba := argbComponents(borderARGB)
	if fa <= 0 && ba <= 0 {
		return
	}

	cx := float64(rc.Left) + rw*0.5
	cy := float64(rc.Top) + rh*0.5
	hw := rw * 0.5
	hh := rh * 0.5
	if radius > math.Min(hw, hh) {
		radius = math.Min(hw, hh)
	}
	if radius < 0 {
		radius = 0
	}

	x0 := int(rc.Left) - 1
	y0 := int(rc.Top) - 1
	x1 := int(rc.Right) + 1
	y1 := int(rc.Bottom) + 1
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}

	const borderW = 1.0
	for y := y0; y < y1; y++ {
		py := (float64(y) + 0.5) - cy
		rowOff := y * w * 4
		for x := x0; x < x1; x++ {
			px := (float64(x) + 0.5) - cx
			d := roundedRectSDF(px, py, hw, hh, radius)
			outerCov := clamp01(0.5 - d)
			if outerCov <= 0 {
				continue
			}
			off := rowOff + x*4
			dst := pixels[off : off+4]
			if fa > 0 {
				premulOver(dst, fr, fg, fb, fa*outerCov)
			}
			if ba > 0 {
				innerCov := clamp01(0.5 - (d + borderW))
				borderCov := outerCov - innerCov
				if borderCov > 0 {
					premulOver(dst, br, bg, bb, ba*borderCov)
				}
			}
		}
	}
}

// drawProgressBar draws an anti-aliased pill-shaped slim progress bar.
func drawProgressBar(pixels []byte, w, h int, rc Rect, frac float64, trackARGB, fillARGB uint32) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 {
		return
	}
	rw := float64(rc.Right - rc.Left)
	rh := float64(rc.Bottom - rc.Top)
	if rw <= 0 || rh <= 0 {
		return
	}
	radius := rh * 0.5
	drawRoundedPill(pixels, w, h, rc, radius, trackARGB, 0)

	frac = clamp01(frac)
	if frac <= 0 {
		return
	}
	fr, fg, fb, fa := argbComponents(fillARGB)
	if fa <= 0 {
		return
	}

	fillW := frac * rw
	if fillW < math.Min(rw, rh) {
		fillW = math.Min(rw, rh)
	}

	trackCX := float64(rc.Left) + rw*0.5
	trackCY := float64(rc.Top) + rh*0.5
	trackHW := rw * 0.5
	trackHH := rh * 0.5

	fillCX := float64(rc.Left) + fillW*0.5
	fillHW := fillW * 0.5
	fillR := math.Min(radius, fillHW)

	x0 := int(rc.Left) - 1
	y0 := int(rc.Top) - 1
	x1 := int(math.Ceil(float64(rc.Left)+fillW)) + 1
	y1 := int(rc.Bottom) + 1
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}

	for y := y0; y < y1; y++ {
		py := (float64(y) + 0.5) - trackCY
		rowOff := y * w * 4
		for x := x0; x < x1; x++ {
			pxTrack := (float64(x) + 0.5) - trackCX
			trackCov := clamp01(0.5 - roundedRectSDF(pxTrack, py, trackHW, trackHH, radius))
			if trackCov <= 0 {
				continue
			}
			pxFill := (float64(x) + 0.5) - fillCX
			fillCov := clamp01(0.5 - roundedRectSDF(pxFill, py, fillHW, trackHH, fillR))
			cov := trackCov * fillCov
			if cov > 0 {
				off := rowOff + x*4
				premulOver(pixels[off:off+4], fr, fg, fb, fa*cov)
			}
		}
	}
}

// drawSparkline renders an anti-aliased polyline with a soft vertical area gradient fill
// beneath the curve. Safe to call multiple times on the same rc (e.g. Upload + Download).
func drawSparkline(pixels []byte, w, h int, rc Rect, series []float64, maxVal float64, lineARGB uint32, fillAlpha float64) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 || len(series) == 0 {
		return
	}
	rw := float64(rc.Right - rc.Left)
	rh := float64(rc.Bottom - rc.Top)
	if rw < 2 || rh < 2 {
		return
	}

	lr, lg, lb, la := argbComponents(lineARGB)
	if la <= 0 {
		return
	}

	if maxVal <= 0 {
		for _, v := range series {
			if v > maxVal {
				maxVal = v
			}
		}
		if maxVal <= 0 {
			maxVal = 1.0
		}
	}

	// Build screen-space points with subtle inner margins so peaks/baseline/dot never clip.
	padTop := math.Min(2.0, rh*0.12)
	padBot := math.Min(1.5, rh*0.10)
	padRight := math.Min(2.0, rw*0.04)
	plotLeft := float64(rc.Left) + 0.5
	plotRight := float64(rc.Right) - 0.5 - padRight
	plotTop := float64(rc.Top) + padTop
	plotBot := float64(rc.Bottom) - padBot
	if plotRight <= plotLeft {
		plotRight = float64(rc.Right) - 0.5
	}
	if plotBot <= plotTop {
		plotBot = float64(rc.Bottom) - 0.5
	}
	plotW := plotRight - plotLeft
	plotH := plotBot - plotTop

	n := len(series)
	var ptsX, ptsY []float64
	if n == 1 {
		v := clamp01(series[0] / maxVal)
		y := plotBot - v*plotH
		ptsX = []float64{plotLeft, plotRight}
		ptsY = []float64{y, y}
		n = 2
	} else {
		ptsX = make([]float64, n)
		ptsY = make([]float64, n)
		stepX := plotW / float64(n-1)
		for i, raw := range series {
			v := clamp01(raw / maxVal)
			ptsX[i] = plotLeft + float64(i)*stepX
			ptsY[i] = plotBot - v*plotH
		}
	}

	x0 := int(rc.Left)
	y0 := int(rc.Top)
	x1 := int(rc.Right)
	y1 := int(rc.Bottom)
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}

	stepX := plotW / float64(n-1)
	halfStroke := 0.78 // ~1.56px crisp anti-aliased stroke
	if rh >= 56 {
		halfStroke = 0.90
	}
	fillAlpha = clamp01(fillAlpha) * la

	for x := x0; x < x1; x++ {
		px := float64(x) + 0.5
		// Determine curve Y and local segment range for O(1) distance queries.
		var segIdx int
		var curveY float64
		if px <= ptsX[0] {
			segIdx = 0
			curveY = ptsY[0]
		} else if px >= ptsX[n-1] {
			segIdx = n - 2
			curveY = ptsY[n-1]
		} else {
			fIdx := (px - plotLeft) / stepX
			segIdx = int(fIdx)
			if segIdx >= n-1 {
				segIdx = n - 2
			}
			if segIdx < 0 {
				segIdx = 0
			}
			t := fIdx - float64(segIdx)
			curveY = lerp(ptsY[segIdx], ptsY[segIdx+1], t)
		}

		sStart := segIdx - 1
		if sStart < 0 {
			sStart = 0
		}
		sEnd := segIdx + 1
		if sEnd > n-2 {
			sEnd = n - 2
		}

		inSpan := px >= ptsX[0]-0.5 && px <= ptsX[n-1]+0.5
		fillSpanH := math.Max(1.0, float64(rc.Bottom)-curveY)

		for y := y0; y < y1; y++ {
			py := float64(y) + 0.5
			off := (y*w + x) * 4
			dst := pixels[off : off+4]

			// Soft vertical gradient fill below the curve.
			if fillAlpha > 0 && inSpan && py >= curveY-0.5 {
				edgeCov := clamp01(py - curveY + 0.5)
				depthFrac := clamp01((py - curveY) / fillSpanH)
				// Smooth quadratic fade toward baseline.
				grad := (1.0 - depthFrac) * (1.0 - depthFrac*0.35)
				a := fillAlpha * (0.04 + 0.96*grad) * edgeCov
				if a > 0 {
					premulOver(dst, lr, lg, lb, a)
				}
			}

			// Anti-aliased polyline stroke via exact Euclidean segment distance.
			minDist := math.MaxFloat64
			for s := sStart; s <= sEnd; s++ {
				d := distToSegment(px, py, ptsX[s], ptsY[s], ptsX[s+1], ptsY[s+1])
				if d < minDist {
					minDist = d
				}
			}
			strokeCov := clamp01((halfStroke + 0.5) - minDist)
			if strokeCov > 0 {
				premulOver(dst, lr, lg, lb, la*strokeCov)
			}
		}
	}

	// Crisp live terminal indicator dot on the rightmost sample point.
	endX := ptsX[n-1]
	endY := ptsY[n-1]
	dotR := 1.75
	dx0 := int(math.Floor(endX - dotR - 1))
	dx1 := int(math.Ceil(endX + dotR + 1))
	dy0 := int(math.Floor(endY - dotR - 1))
	dy1 := int(math.Ceil(endY + dotR + 1))
	if dx0 < x0 {
		dx0 = x0
	}
	if dy0 < y0 {
		dy0 = y0
	}
	if dx1 > x1 {
		dx1 = x1
	}
	if dy1 > y1 {
		dy1 = y1
	}
	for y := dy0; y < dy1; y++ {
		py := float64(y) + 0.5
		rowOff := y * w * 4
		for x := dx0; x < dx1; x++ {
			px := float64(x) + 0.5
			d := math.Hypot(px-endX, py-endY)
			cov := clamp01((dotR + 0.5) - d)
			if cov > 0 {
				premulOver(pixels[rowOff+x*4:rowOff+x*4+4], lr, lg, lb, la*cov)
			}
		}
	}
}

// drawHLine draws a 1px horizontal line composited with premulOver across [x0, x1) at row y.
func drawHLine(pixels []byte, w, h int, x0, x1, y int, argb uint32) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 || y < 0 || y >= h {
		return
	}
	r, g, b, a := argbComponents(argb)
	if a <= 0 {
		return
	}
	if x0 < 0 {
		x0 = 0
	}
	if x1 > w {
		x1 = w
	}
	rowOff := y * w * 4
	for x := x0; x < x1; x++ {
		off := rowOff + x*4
		premulOver(pixels[off:off+4], r, g, b, a)
	}
}

// drawMicroArrow draws a crisp anti-aliased vector up (↑) or down (↓) arrow centered at (cx, cy).
func drawMicroArrow(pixels []byte, w, h int, cx, cy, size float64, up bool, argb uint32) {
	if w <= 0 || h <= 0 || len(pixels) < w*h*4 || size <= 1 {
		return
	}
	r, g, b, a := argbComponents(argb)
	if a <= 0 {
		return
	}

	halfH := size * 0.44
	wingW := size * 0.34
	wingDrop := size * 0.34
	halfStroke := math.Max(0.62, size*0.085)

	var tipY, tailY, wingY float64
	if up {
		tipY = cy - halfH
		tailY = cy + halfH
		wingY = tipY + wingDrop
	} else {
		tipY = cy + halfH
		tailY = cy - halfH
		wingY = tipY - wingDrop
	}

	x0 := int(math.Floor(cx - wingW - halfStroke - 1))
	x1 := int(math.Ceil(cx + wingW + halfStroke + 1))
	y0 := int(math.Floor(cy - halfH - halfStroke - 1))
	y1 := int(math.Ceil(cy + halfH + halfStroke + 1))
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}

	for y := y0; y < y1; y++ {
		py := float64(y) + 0.5
		rowOff := y * w * 4
		for x := x0; x < x1; x++ {
			px := float64(x) + 0.5
			dStem := distToSegment(px, py, cx, tipY, cx, tailY)
			dLeft := distToSegment(px, py, cx, tipY, cx-wingW, wingY)
			dRight := distToSegment(px, py, cx, tipY, cx+wingW, wingY)
			d := math.Min(dStem, math.Min(dLeft, dRight))
			cov := clamp01((halfStroke + 0.5) - d)
			if cov > 0 {
				off := rowOff + x*4
				premulOver(pixels[off:off+4], r, g, b, a*cov)
			}
		}
	}
}

type mainCardMetricsLayout struct {
	pillLeft  int32
	pillRight int32
	textLeft  int32
	textRight int32
	divY      int
	rows      [5]Rect
}

func computeMainCardLayout(w, h int32, dpi uint32, scalePercent int) mainCardMetricsLayout {
	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	pillPadX := int32(math.Round(3.5 * scale))
	if pillPadX < 2 {
		pillPadX = 2
	}
	textLeft := int32(math.Round(9.5 * scale))
	if textLeft < 7 {
		textLeft = 7
	}
	textRight := w - int32(math.Round(7.0*scale))
	if textRight > w-5 {
		textRight = w - 5
	}
	padTop := int32(math.Round(5.0 * scale))
	if padTop < 3 {
		padTop = 3
	}
	padBot := int32(math.Round(5.0 * scale))
	if padBot < 3 {
		padBot = 3
	}
	divGap := int32(math.Round(5.0 * scale))
	if divGap < 3 {
		divGap = 3
	}

	usable := float64(h - padTop - padBot - divGap)
	if usable < 5 {
		usable = 5
	}
	// Usage rows (0..2) carry micro progress bars (26u each); network rows (3..4) are 21u each.
	const usageWeight = 26.0 / 120.0
	const netWeight = 21.0 / 120.0
	usageH := usable * usageWeight
	netH := usable * netWeight

	var lay mainCardMetricsLayout
	lay.pillLeft = pillPadX
	lay.pillRight = w - pillPadX
	lay.textLeft = textLeft
	lay.textRight = textRight

	for i := 0; i < 3; i++ {
		yt := padTop + int32(math.Round(float64(i)*usageH))
		yb := padTop + int32(math.Round(float64(i+1)*usageH))
		lay.rows[i] = Rect{Left: lay.pillLeft, Top: yt, Right: lay.pillRight, Bottom: yb}
	}

	usageEnd := lay.rows[2].Bottom
	lay.divY = int(usageEnd) + int(divGap/2)
	netTop := usageEnd + divGap

	for i := 0; i < 2; i++ {
		yt := netTop + int32(math.Round(float64(i)*netH))
		yb := netTop + int32(math.Round(float64(i+1)*netH))
		lay.rows[3+i] = Rect{Left: lay.pillLeft, Top: yt, Right: lay.pillRight, Bottom: yb}
	}
	return lay
}

// MainCardRowRect returns the exact hit-test and hover-pill rectangle for row 0..4
// (0: CPU, 1: GPU, 2: Mem, 3: Upload, 4: Download) inside a main card of size (w, h).
func MainCardRowRect(row int, w, h int32, dpi uint32, scalePercent int) Rect {
	if row < 0 || row > 4 || w <= 0 || h <= 0 {
		return Rect{}
	}
	lay := computeMainCardLayout(w, h, dpi, scalePercent)
	return lay.rows[row]
}

func createDIB(screenDC uintptr, w, h int32) (memDC, hBmp uintptr, pixels []byte, err error) {
	memDC, _, _ = procCreateCompatibleDC.Call(screenDC)
	if memDC == 0 {
		return 0, 0, nil, fmt.Errorf("CreateCompatibleDC failed")
	}
	var bi bitmapInfo
	bi.BmiHeader = bitmapInfoHeader{
		BiSize:        uint32(unsafe.Sizeof(bi.BmiHeader)),
		BiWidth:       w,
		BiHeight:      -h, // top-down
		BiPlanes:      1,
		BiBitCount:    32,
		BiCompression: biRGB,
	}
	var bits unsafe.Pointer
	hBmp, _, _ = procCreateDIBSection.Call(
		memDC,
		uintptr(unsafe.Pointer(&bi)),
		dibRGBCols,
		uintptr(unsafe.Pointer(&bits)),
		0,
		0,
	)
	if hBmp == 0 || bits == nil {
		_, _, _ = procDeleteDC.Call(memDC)
		return 0, 0, nil, fmt.Errorf("CreateDIBSection failed")
	}
	pixels = unsafe.Slice((*byte)(bits), int(w)*int(h)*4)
	return memDC, hBmp, pixels, nil
}

func makeFont(pxHeight int32, weight int32, face string) uintptr {
	facePtr, err := syscall.UTF16PtrFromString(face)
	if err != nil {
		return 0
	}
	h, _, _ := procCreateFontW.Call(
		uintptr(int32(-pxHeight)),
		0, 0, 0,
		uintptr(weight),
		0, 0, 0,
		defaultChar,
		outTTPrecis,
		clipDefault,
		aaQuality,
		ffDontCare,
		uintptr(unsafe.Pointer(facePtr)),
	)
	return h
}

var gammaLUT [256]float64

func init() {
	for i := range gammaLUT {
		gammaLUT[i] = math.Pow(float64(i)/255.0, 0.80)
	}
}

type surfaceBgKey struct {
	w, h        int32
	radiusBits  uint64
	borderBits  uint64
	bgTop       uint32
	bgBot       uint32
	border      uint32
	innerHi     uint32
}

// layeredSurface holds reusable offscreen DIBs, DCs, and a cached static glass card
// background so 1Hz / hover repaints avoid per-frame GDI allocations and full-card SDF math.
type layeredSurface struct {
	w, h      int32
	canvasDC  uintptr
	canvasBmp uintptr
	oldCanvas uintptr
	canvasPx  []byte

	maskDC  uintptr
	maskBmp uintptr
	oldMask uintptr
	maskPx  []byte

	bgValid bool
	bgKey   surfaceBgKey
	bgPx    []byte
}

func (s *layeredSurface) ensure(screenDC uintptr, w, h int32) error {
	if w <= 0 || h <= 0 {
		return fmt.Errorf("invalid surface size %dx%d", w, h)
	}
	if s.canvasDC != 0 && s.maskDC != 0 && s.w == w && s.h == h {
		return nil
	}
	s.Destroy()

	canvasDC, canvasBmp, canvasPx, err := createDIB(screenDC, w, h)
	if err != nil {
		return err
	}
	oldCanvas, _, _ := procSelectObject.Call(canvasDC, canvasBmp)

	maskDC, maskBmp, maskPx, err := createDIB(screenDC, w, h)
	if err != nil {
		_, _, _ = procSelectObject.Call(canvasDC, oldCanvas)
		_, _, _ = procDeleteObject.Call(canvasBmp)
		_, _, _ = procDeleteDC.Call(canvasDC)
		return err
	}
	oldMask, _, _ := procSelectObject.Call(maskDC, maskBmp)
	_, _, _ = procSetBkMode.Call(maskDC, transparent)
	_, _, _ = procSetTextColor.Call(maskDC, 0x00FFFFFF)

	s.w = w
	s.h = h
	s.canvasDC = canvasDC
	s.canvasBmp = canvasBmp
	s.oldCanvas = oldCanvas
	s.canvasPx = canvasPx
	s.maskDC = maskDC
	s.maskBmp = maskBmp
	s.oldMask = oldMask
	s.maskPx = maskPx
	s.bgValid = false
	return nil
}

func (s *layeredSurface) glassBackground(w, h int32, radius, borderW float64, th Theme) []byte {
	need := int(w) * int(h) * 4
	if need <= 0 {
		return nil
	}
	key := surfaceBgKey{
		w:          w,
		h:          h,
		radiusBits: math.Float64bits(radius),
		borderBits: math.Float64bits(borderW),
		bgTop:      th.BgTopARGB,
		bgBot:      th.BgBotARGB,
		border:     th.BorderARGB,
		innerHi:    th.InnerHighlightARGB,
	}
	if s.bgValid && s.bgKey == key && len(s.bgPx) == need {
		return s.bgPx
	}
	if cap(s.bgPx) < need {
		s.bgPx = make([]byte, need)
	} else {
		s.bgPx = s.bgPx[:need]
	}
	drawGlassCard(s.bgPx, int(w), int(h), radius, borderW, th)
	s.bgKey = key
	s.bgValid = true
	return s.bgPx
}

func (s *layeredSurface) Destroy() {
	if s == nil {
		return
	}
	if s.maskDC != 0 {
		if s.oldMask != 0 {
			_, _, _ = procSelectObject.Call(s.maskDC, s.oldMask)
			s.oldMask = 0
		}
		if s.maskBmp != 0 {
			_, _, _ = procDeleteObject.Call(s.maskBmp)
			s.maskBmp = 0
		}
		_, _, _ = procDeleteDC.Call(s.maskDC)
		s.maskDC = 0
	}
	if s.canvasDC != 0 {
		if s.oldCanvas != 0 {
			_, _, _ = procSelectObject.Call(s.canvasDC, s.oldCanvas)
			s.oldCanvas = 0
		}
		if s.canvasBmp != 0 {
			_, _, _ = procDeleteObject.Call(s.canvasBmp)
			s.canvasBmp = 0
		}
		_, _, _ = procDeleteDC.Call(s.canvasDC)
		s.canvasDC = 0
	}
	s.w, s.h = 0, 0
	s.canvasPx = nil
	s.maskPx = nil
	s.bgValid = false
	s.bgPx = nil
}

type fontCacheKey struct {
	dpi              uint32
	scalePercent     int
	fontScalePercent int
}

type mainFontSet struct {
	valid     bool
	key       fontCacheKey
	labelFont uintptr
	valueFont uintptr
	speedFont uintptr
}

func (f *mainFontSet) ensure(dpi uint32, scalePercent, fontScalePercent int) {
	key := fontCacheKey{dpi: dpi, scalePercent: scalePercent, fontScalePercent: fontScalePercent}
	if f.valid && f.key == key {
		return
	}
	f.Destroy()
	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	fScale := effectiveFontScale(dpi, scalePercent, fontScalePercent)
	if fScale <= 0 {
		fScale = scale
	}
	labelPx := int32(math.Round(11.8 * fScale))
	if labelPx < 10 {
		labelPx = 10
	}
	valuePx := int32(math.Round(12.2 * fScale))
	if valuePx < 10 {
		valuePx = 10
	}
	speedPx := int32(math.Round(11.5 * fScale))
	if speedPx < 10 {
		speedPx = 10
	}
	f.labelFont = makeFont(labelPx, fwSemiBold, "Microsoft YaHei UI")
	if f.labelFont == 0 {
		f.labelFont = makeFont(labelPx, fwSemiBold, "Segoe UI")
	}
	f.valueFont = makeFont(valuePx, fwBold, "Segoe UI")
	if f.valueFont == 0 {
		f.valueFont = makeFont(valuePx, fwBold, "Microsoft YaHei UI")
	}
	f.speedFont = makeFont(speedPx, fwSemiBold, "Segoe UI")
	if f.speedFont == 0 {
		f.speedFont = makeFont(speedPx, fwSemiBold, "Microsoft YaHei UI")
	}
	f.key = key
	f.valid = true
}

func (f *mainFontSet) Destroy() {
	if f == nil {
		return
	}
	for _, h := range []*uintptr{&f.labelFont, &f.valueFont, &f.speedFont} {
		if *h != 0 {
			_, _, _ = procDeleteObject.Call(*h)
			*h = 0
		}
	}
	f.valid = false
}

// drawTextLuminance composites white antialiased text drawn on a black scratch DIB
// into dst using luminance as alpha so layered-window alpha stays spotless.
func drawTextLuminance(dst, mask []byte, w, h int, maskDC, font uintptr, text string, rc Rect, flags uint32, colorARGB uint32) {
	if font == 0 || maskDC == 0 || w <= 0 || h <= 0 || len(dst) < w*h*4 || len(mask) < w*h*4 {
		return
	}
	x0, x1 := int(rc.Left), int(rc.Right)
	y0, y1 := int(rc.Top), int(rc.Bottom)
	if x0 < 0 {
		x0 = 0
	}
	if y0 < 0 {
		y0 = 0
	}
	if x1 > w {
		x1 = w
	}
	if y1 > h {
		y1 = h
	}
	if x0 >= x1 || y0 >= y1 {
		return
	}

	// Clear only the dirty bounding rect instead of zeroing the full offscreen buffer.
	rowStartOff := x0 * 4
	rowEndOff := x1 * 4
	for y := y0; y < y1; y++ {
		rowOff := y * w * 4
		clear(mask[rowOff+rowStartOff : rowOff+rowEndOff])
	}
	oldFont, _, _ := procSelectObject.Call(maskDC, font)
	defer procSelectObject.Call(maskDC, oldFont)

	utf16Text, err := syscall.UTF16FromString(text)
	if err != nil || len(utf16Text) <= 1 {
		return
	}
	charLen := len(utf16Text) - 1
	r := rc
	_, _, _ = procDrawTextW.Call(
		maskDC,
		uintptr(unsafe.Pointer(&utf16Text[0])),
		uintptr(charLen),
		uintptr(unsafe.Pointer(&r)),
		uintptr(flags|dtNoPrefix),
	)

	sr, sg, sb, sa := argbComponents(colorARGB)
	for y := y0; y < y1; y++ {
		rowOff := y * w * 4
		for x := x0; x < x1; x++ {
			off := rowOff + x*4
			// White text on black scratch DIB: luminance is the coverage mask.
			lum := mask[off+2]
			if mask[off+1] > lum {
				lum = mask[off+1]
			}
			if mask[off] > lum {
				lum = mask[off]
			}
			if lum == 0 {
				continue
			}
			// Perceptual gamma boost sharpens thin strokes on compact antialiased text.
			cov := gammaLUT[lum] * sa
			premulOver(dst[off:off+4], sr, sg, sb, cov)
		}
	}
}

type usageRowSpec struct {
	label string
	pct   int
}

// renderMainCardPixels renders the complete floating widget card directly into canvasPx
// using maskDC/maskPx for antialiased luminance text compositing.
func renderMainCardPixels(canvasPx, maskPx []byte, w, h int32, dpi uint32, scalePercent, fontScalePercent int, th Theme, m Metrics, hoverRow, activeRow int, maskDC uintptr) {
	renderMainCardPixelsCached(canvasPx, maskPx, w, h, dpi, scalePercent, fontScalePercent, th, m, hoverRow, activeRow, maskDC, nil, nil)
}

func renderMainCardPixelsCached(canvasPx, maskPx []byte, w, h int32, dpi uint32, scalePercent, fontScalePercent int, th Theme, m Metrics, hoverRow, activeRow int, maskDC uintptr, cachedBg []byte, fonts *mainFontSet) {
	need := int(w) * int(h) * 4
	if w <= 0 || h <= 0 || len(canvasPx) < need {
		return
	}
	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	fScale := effectiveFontScale(dpi, scalePercent, fontScalePercent)
	if fScale <= 0 {
		fScale = scale
	}

	if len(cachedBg) == need {
		copy(canvasPx[:need], cachedBg)
	} else {
		drawGlassCard(canvasPx, int(w), int(h), 9.0*scale, math.Max(1.0, 1.0*scale), th)
	}

	var ownFonts mainFontSet
	if fonts == nil {
		ownFonts.ensure(dpi, scalePercent, fontScalePercent)
		defer ownFonts.Destroy()
		fonts = &ownFonts
	} else {
		fonts.ensure(dpi, scalePercent, fontScalePercent)
	}
	labelFont := fonts.labelFont
	valueFont := fonts.valueFont
	speedFont := fonts.speedFont

	lay := computeMainCardLayout(w, h, dpi, scalePercent)
	pillInsetY := int32(math.Round(1.0 * scale))
	if pillInsetY < 1 {
		pillInsetY = 1
	}
	pillRadius := 6.0 * scale
	accentW := int32(math.Round(2.0 * scale))
	if accentW < 2 {
		accentW = 2
	}
	accentInsetX := int32(1)
	accentInsetY := int32(math.Round(5.0 * scale))

	drawRowBackground := func(rowIdx int, rowRC Rect) {
		pillRC := Rect{
			Left:   rowRC.Left,
			Top:    rowRC.Top + pillInsetY,
			Right:  rowRC.Right,
			Bottom: rowRC.Bottom - pillInsetY,
		}
		isActive := rowIdx == activeRow
		isHover := rowIdx == hoverRow
		if isActive {
			borderCol := (th.AccentARGB & 0x00FFFFFF) | 0x34000000
			drawRoundedPill(canvasPx, int(w), int(h), pillRC, pillRadius, th.ActiveBgARGB, borderCol)
			if isHover {
				drawRoundedPill(canvasPx, int(w), int(h), pillRC, pillRadius, th.HoverBgARGB, 0)
			}
			accentRC := Rect{
				Left:   pillRC.Left + accentInsetX,
				Top:    pillRC.Top + accentInsetY,
				Right:  pillRC.Left + accentInsetX + accentW,
				Bottom: pillRC.Bottom - accentInsetY,
			}
			if accentRC.Bottom > accentRC.Top+2 {
				drawRoundedPill(canvasPx, int(w), int(h), accentRC, float64(accentW)*0.5, th.AccentARGB, 0)
			}
		} else if isHover {
			drawRoundedPill(canvasPx, int(w), int(h), pillRC, pillRadius, th.HoverBgARGB, 0)
		}
	}

	barH := int32(math.Round(2.2 * scale))
	if barH < 2 {
		barH = 2
	}
	barBotPad := int32(math.Round(2.5 * scale))
	if barBotPad < 2 {
		barBotPad = 2
	}
	textTopPad := int32(math.Round(1.0 * scale))
	if textTopPad < 1 {
		textTopPad = 1
	}
	textBarGap := int32(math.Round(1.0 * scale))
	if textBarGap < 1 {
		textBarGap = 1
	}

	usageRows := [3]usageRowSpec{
		{label: "CPU", pct: m.CPU},
		{label: "GPU", pct: m.GPU},
		{label: "内存", pct: m.Mem},
	}

	for i, spec := range usageRows {
		rowRC := lay.rows[i]
		drawRowBackground(i, rowRC)

		barBot := rowRC.Bottom - barBotPad
		barTop := barBot - barH
		textTop := rowRC.Top + textTopPad
		textBot := barTop - textBarGap
		if textBot <= textTop {
			textBot = rowRC.Bottom - barH - 1
		}

		labelRight := lay.textLeft + int32(math.Round(36.0*fScale))
		lrc := Rect{Left: lay.textLeft, Top: textTop, Right: labelRight, Bottom: textBot}
		vrc := Rect{Left: labelRight - int32(math.Round(4.0*scale)), Top: textTop, Right: lay.textRight, Bottom: textBot}

		valCol := th.PercentColor(spec.pct)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, labelFont, spec.label, lrc, dtLeft|dtVCenter|dtSingleLn, th.LabelARGB)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, valueFont, FormatPercent(spec.pct), vrc, dtRight|dtVCenter|dtSingleLn, valCol)

		var frac float64
		if spec.pct > 0 {
			frac = float64(spec.pct) / 100.0
		}
		barRC := Rect{Left: lay.textLeft, Top: barTop, Right: lay.textRight, Bottom: barBot}
		drawProgressBar(canvasPx, int(w), int(h), barRC, frac, th.TrackBgARGB, valCol)
	}

	// Subtle hairline divider between usage metrics and network rows.
	drawHLine(canvasPx, int(w), int(h), int(lay.textLeft), int(lay.textRight), lay.divY, th.DividerARGB)

	netSpecs := [2]struct {
		label string
		bps   uint64
		up    bool
		arrow uint32
	}{
		{label: "上传", bps: m.UpBps, up: true, arrow: th.UploadARGB},
		{label: "下载", bps: m.DownBps, up: false, arrow: th.DownloadARGB},
	}

	arrowSize := 7.0 * scale
	arrowCX := float64(lay.textLeft) + 3.5*scale
	netLabelLeft := lay.textLeft + int32(math.Round(9.0*scale))
	netLabelRight := netLabelLeft + int32(math.Round(29.0*fScale))

	for i, spec := range netSpecs {
		rowIdx := 3 + i
		rowRC := lay.rows[rowIdx]
		drawRowBackground(rowIdx, rowRC)

		arrowCY := float64(rowRC.Top+rowRC.Bottom)*0.5 + 0.3*scale
		drawMicroArrow(canvasPx, int(w), int(h), arrowCX, arrowCY, arrowSize, spec.up, spec.arrow)

		lrc := Rect{Left: netLabelLeft, Top: rowRC.Top, Right: netLabelRight, Bottom: rowRC.Bottom}
		speedShiftY := int32(math.Round(0.6 * scale))
		vrc := Rect{Left: netLabelRight - int32(math.Round(2.0*scale)), Top: rowRC.Top - speedShiftY, Right: lay.textRight, Bottom: rowRC.Bottom - speedShiftY}

		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, labelFont, spec.label, lrc, dtLeft|dtVCenter|dtSingleLn, th.LabelARGB)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, speedFont, FormatSpeed(spec.bps), vrc, dtRight|dtVCenter|dtSingleLn, th.ValueDefaultARGB)
	}
}

func renderWindow(hwnd uintptr, w, h int32, dpi uint32, scalePercent, fontScalePercent int, themeID string, m Metrics, opacity uint8, hoverRow, activeRow int) error {
	var surf layeredSurface
	defer surf.Destroy()
	var fonts mainFontSet
	defer fonts.Destroy()
	return renderWindowCached(&surf, &fonts, hwnd, w, h, dpi, scalePercent, fontScalePercent, themeID, m, opacity, hoverRow, activeRow)
}

func renderWindowCached(surf *layeredSurface, fonts *mainFontSet, hwnd uintptr, w, h int32, dpi uint32, scalePercent, fontScalePercent int, themeID string, m Metrics, opacity uint8, hoverRow, activeRow int) error {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	if err := surf.ensure(screenDC, w, h); err != nil {
		return err
	}

	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}
	th := GetTheme(themeID)
	bgPx := surf.glassBackground(w, h, 9.0*scale, math.Max(1.0, 1.0*scale), th)
	renderMainCardPixelsCached(surf.canvasPx, surf.maskPx, w, h, dpi, scalePercent, fontScalePercent, th, m, hoverRow, activeRow, surf.maskDC, bgPx, fonts)

	srcPt := point{X: 0, Y: 0}
	sz := sizeStruct{CX: w, CY: h}
	blend := blendFunction{
		BlendOp:             acSrcOver,
		BlendFlags:          0,
		SourceConstantAlpha: opacity,
		AlphaFormat:         acSrcAlpha,
	}
	r1, _, lastErr := procUpdateLayeredWindow.Call(
		hwnd,
		screenDC,
		0,
		uintptr(unsafe.Pointer(&sz)),
		surf.canvasDC,
		uintptr(unsafe.Pointer(&srcPt)),
		0,
		uintptr(unsafe.Pointer(&blend)),
		ulwAlpha,
	)
	if r1 == 0 {
		return fmt.Errorf("UpdateLayeredWindow failed: %v", lastErr)
	}
	return nil
}
