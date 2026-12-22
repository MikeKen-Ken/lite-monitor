package main

import (
	"fmt"
	"math"
	"syscall"
	"unsafe"
)

const (
	baseWidth  = 138
	baseHeight = 146

	biRGB       = 0
	dibRGBCols  = 0
	acSrcOver   = 0
	acSrcAlpha  = 1
	ulwAlpha    = 2
	dtSingleLn  = 0x00000020
	dtVCenter   = 0x00000004
	dtLeft      = 0x00000000
	dtRight     = 0x00000002
	dtNoPrefix  = 0x00000800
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

	procGetDC                = modUser32.NewProc("GetDC")
	procReleaseDC            = modUser32.NewProc("ReleaseDC")
	procDrawTextW            = modUser32.NewProc("DrawTextW")
	procUpdateLayeredWindow  = modUser32.NewProc("UpdateLayeredWindow")
)

func effectiveScale(dpi uint32, scalePercent int) float64 {
	if dpi == 0 {
		dpi = 96
	}
	return (float64(dpi) / 96.0) * (float64(NormalizeScalePercent(scalePercent)) / 100.0)
}

func scaledSize(dpi uint32, scalePercent int) (int32, int32) {
	scale := effectiveScale(dpi, scalePercent)
	return int32(math.Round(baseWidth * scale)), int32(math.Round(baseHeight * scale))
}

func roundedRectSDF(px, py, hw, hh, r float64) float64 {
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

// premulOver composites a straight-alpha ARGB source over a premultiplied BGRA destination pixel.
func premulOver(dst []byte, sr, sg, sb, sa float64) {
	if sa <= 0 {
		return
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

// drawCardBackground renders an anti-aliased rounded rectangle with a crisp border
// directly onto a top-down 32-bit premultiplied BGRA pixel buffer.
func drawCardBackground(pixels []byte, w, h int, radius, borderW float64, fillARGB, borderARGB uint32) {
	fr, fg, fb, fa := argbComponents(fillARGB)
	br, bg, bb, ba := argbComponents(borderARGB)

	cx := float64(w) * 0.5
	cy := float64(h) * 0.5
	hw := cx - 0.5
	hh := cy - 0.5

	for y := 0; y < h; y++ {
		py := (float64(y) + 0.5) - cy
		rowOff := y * w * 4
		for x := 0; x < w; x++ {
			px := (float64(x) + 0.5) - cx
			d := roundedRectSDF(px, py, hw, hh, radius)

			// Outer anti-aliased coverage of the entire card.
			outerCov := clamp01(0.5 - d)
			off := rowOff + x*4
			if outerCov <= 0 {
				pixels[off] = 0
				pixels[off+1] = 0
				pixels[off+2] = 0
				pixels[off+3] = 0
				continue
			}

			// Border occupies [-borderW, 0] inside the outer edge.
			innerCov := clamp01(0.5 - (d + borderW))

			// Fill inside, border on rim.
			dst := pixels[off : off+4]
			dst[0], dst[1], dst[2], dst[3] = 0, 0, 0, 0
			premulOver(dst, fr, fg, fb, fa*outerCov)
			borderCov := outerCov - innerCov
			if borderCov > 0 {
				premulOver(dst, br, bg, bb, ba*borderCov)
			}
		}
	}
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

// drawTextLuminance composites white antialiased text drawn on a black scratch DIB
// into dst using luminance as alpha so layered-window alpha stays spotless.
func drawTextLuminance(dst, mask []byte, w, h int, maskDC, font uintptr, text string, rc Rect, flags uint32, colorARGB uint32) {
	clear(mask)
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
			cov := (float64(lum) / 255.0) * sa
			premulOver(dst[off:off+4], sr, sg, sb, cov)
		}
	}
}

type metricRow struct {
	label string
	value string
	color uint32
}

func renderWindow(hwnd uintptr, w, h int32, dpi uint32, scalePercent int, m Metrics, opacity uint8) error {
	screenDC, _, _ := procGetDC.Call(0)
	if screenDC == 0 {
		return fmt.Errorf("GetDC failed")
	}
	defer procReleaseDC.Call(0, screenDC)

	canvasDC, canvasBmp, canvasPx, err := createDIB(screenDC, w, h)
	if err != nil {
		return err
	}
	defer procDeleteObject.Call(canvasBmp)
	defer procDeleteDC.Call(canvasDC)

	oldCanvasBmp, _, _ := procSelectObject.Call(canvasDC, canvasBmp)
	defer procSelectObject.Call(canvasDC, oldCanvasBmp)

	maskDC, maskBmp, maskPx, err := createDIB(screenDC, w, h)
	if err != nil {
		return err
	}
	defer procDeleteObject.Call(maskBmp)
	defer procDeleteDC.Call(maskDC)

	oldMaskBmp, _, _ := procSelectObject.Call(maskDC, maskBmp)
	defer procSelectObject.Call(maskDC, oldMaskBmp)

	_, _, _ = procSetBkMode.Call(maskDC, transparent)
	_, _, _ = procSetTextColor.Call(maskDC, 0x00FFFFFF)

	scale := effectiveScale(dpi, scalePercent)
	if scale <= 0 {
		scale = 1.0
	}

	// Background closely matches the MangoDisk floating widget card.
	drawCardBackground(
		canvasPx,
		int(w),
		int(h),
		8.0*scale,
		1.2*scale,
		0xE874787E,
		0xF044484E,
	)

	labelPx := int32(math.Round(13.0 * scale))
	valuePx := int32(math.Round(13.5 * scale))
	labelFont := makeFont(labelPx, fwSemiBold, "Microsoft YaHei UI")
	if labelFont == 0 {
		labelFont = makeFont(labelPx, fwSemiBold, "Segoe UI")
	}
	defer func() {
		if labelFont != 0 {
			_, _, _ = procDeleteObject.Call(labelFont)
		}
	}()

	valueFont := makeFont(valuePx, fwBold, "Microsoft YaHei UI")
	if valueFont == 0 {
		valueFont = makeFont(valuePx, fwBold, "Segoe UI")
	}
	defer func() {
		if valueFont != 0 {
			_, _, _ = procDeleteObject.Call(valueFont)
		}
	}()

	rows := []metricRow{
		{label: "CPU", value: FormatPercent(m.CPU), color: PercentColorARGB(m.CPU)},
		{label: "GPU", value: FormatPercent(m.GPU), color: PercentColorARGB(m.GPU)},
		{label: "内存", value: FormatPercent(m.Mem), color: PercentColorARGB(m.Mem)},
		{label: "上传", value: FormatSpeed(m.UpBps), color: 0xFFFFFFFF},
		{label: "下载", value: FormatSpeed(m.DownBps), color: 0xFFFFFFFF},
	}

	padX := int32(math.Round(11.0 * scale))
	padY := int32(math.Round(9.0 * scale))
	rowH := float64(h-padY*2) / float64(len(rows))
	labelRight := padX + int32(math.Round(38.0*scale))

	for i, row := range rows {
		yTop := padY + int32(math.Round(float64(i)*rowH))
		yBot := padY + int32(math.Round(float64(i+1)*rowH))
		lrc := Rect{Left: padX, Top: yTop, Right: labelRight, Bottom: yBot}
		vrc := Rect{Left: padX + int32(math.Round(28.0*scale)), Top: yTop, Right: w - padX, Bottom: yBot}

		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, labelFont, row.label, lrc, dtLeft|dtVCenter|dtSingleLn, 0xFFF2F4F7)
		drawTextLuminance(canvasPx, maskPx, int(w), int(h), maskDC, valueFont, row.value, vrc, dtRight|dtVCenter|dtSingleLn, row.color)
	}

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
		canvasDC,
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
