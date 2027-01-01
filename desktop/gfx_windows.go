package main

import (
	"math"
	"unsafe"

	"golang.org/x/sys/windows"
)

var gdip = windows.NewLazySystemDLL("gdiplus.dll")

var gdipProcs = map[string]*windows.LazyProc{}

// gp keeps addresses in its arguments valid until GDI+ is done with them.
//
//go:uintptrescapes
func gp(name string, a ...uintptr) uintptr {
	p := gdipProcs[name]
	if p == nil {
		p = gdip.NewProc(name)
		gdipProcs[name] = p
	}
	r, _, _ := p.Call(a...)
	return r
}

func f32(v float64) uintptr { return uintptr(math.Float32bits(float32(v))) }

type rectF struct{ X, Y, W, H float32 }
type pointF struct{ X, Y float32 }

type fontKey struct {
	size float64
	bold bool
}

// canvas draws with GDI+, in units that don't depend on the screen scaling.
type canvas struct {
	g      uintptr
	family uintptr
	fonts  map[fontKey]uintptr
	fmts   [3]uintptr // left, center, right
	wrap   uintptr
	brush  map[color]uintptr
}

func newCanvas() *canvas {
	in := struct {
		Version  uint32
		_        uint32
		Callback uintptr
		A, B     int32
	}{Version: 1}
	var tok uintptr
	gp("GdiplusStartup", uintptr(unsafe.Pointer(&tok)), uintptr(unsafe.Pointer(&in)), 0)
	c := &canvas{fonts: map[fontKey]uintptr{}, brush: map[color]uintptr{}}
	name, _ := windows.UTF16PtrFromString("Segoe UI")
	if gp("GdipCreateFontFamilyFromName", uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&c.family))) != 0 {
		gp("GdipGetGenericFontFamilySansSerif", uintptr(unsafe.Pointer(&c.family)))
	}
	mk := func(align, flags uintptr) (f uintptr) {
		var base uintptr
		gp("GdipStringFormatGetGenericTypographic", uintptr(unsafe.Pointer(&base)))
		gp("GdipCloneStringFormat", base, uintptr(unsafe.Pointer(&f)))
		gp("GdipSetStringFormatAlign", f, align)
		gp("GdipSetStringFormatFlags", f, flags)
		gp("GdipSetStringFormatTrimming", f, 3) // cut long text with …
		return f
	}
	const noWrap = 0x1000
	for i := range c.fmts {
		c.fmts[i] = mk(uintptr(i), noWrap)
		gp("GdipSetStringFormatLineAlign", c.fmts[i], 1)
	}
	c.wrap = mk(0, 0)
	return c
}

func (c *canvas) begin(dc windows.Handle, scale float64) {
	gp("GdipCreateFromHDC", uintptr(dc), uintptr(unsafe.Pointer(&c.g)))
	gp("GdipSetSmoothingMode", c.g, 4)     // antialias
	gp("GdipSetTextRenderingHint", c.g, 5) // ClearType
	gp("GdipScaleWorldTransform", c.g, f32(scale), f32(scale), 0)
}

func (c *canvas) end() { gp("GdipDeleteGraphics", c.g); c.g = 0 }

func (c *canvas) fill(col color) uintptr {
	b := c.brush[col]
	if b == 0 {
		gp("GdipCreateSolidFill", uintptr(col), uintptr(unsafe.Pointer(&b)))
		c.brush[col] = b
	}
	return b
}

func (c *canvas) rect(x, y, w, h float64, col color) {
	gp("GdipFillRectangle", c.g, c.fill(col), f32(x), f32(y), f32(w), f32(h))
}

func (c *canvas) round(x, y, w, h, r float64, col color) {
	if w <= 0 || h <= 0 {
		return
	}
	r = min(r, w/2, h/2)
	var p uintptr
	gp("GdipCreatePath", 0, uintptr(unsafe.Pointer(&p)))
	arc := func(ax, ay, start float64) {
		gp("GdipAddPathArc", p, f32(ax), f32(ay), f32(2*r), f32(2*r), f32(start), f32(90))
	}
	arc(x, y, 180)
	arc(x+w-2*r, y, 270)
	arc(x+w-2*r, y+h-2*r, 0)
	arc(x, y+h-2*r, 90)
	gp("GdipClosePathFigure", p)
	gp("GdipFillPath", c.g, c.fill(col), p)
	gp("GdipDeletePath", p)
}

func (c *canvas) dot(x, y, r float64, col color) {
	gp("GdipFillEllipse", c.g, c.fill(col), f32(x-r), f32(y-r), f32(2*r), f32(2*r))
}

func (c *canvas) pen(col color, w float64, dash bool) (p uintptr) {
	gp("GdipCreatePen1", uintptr(col), f32(w), 2, uintptr(unsafe.Pointer(&p)))
	gp("GdipSetPenLineJoin", p, 2)
	if dash {
		gp("GdipSetPenDashStyle", p, 1)
	}
	return p
}

func (c *canvas) line(x1, y1, x2, y2, w float64, col color, dash bool) {
	p := c.pen(col, w, dash)
	gp("GdipDrawLine", c.g, p, f32(x1), f32(y1), f32(x2), f32(y2))
	gp("GdipDeletePen", p)
}

func (c *canvas) poly(pts []pointF, w float64, col color) {
	if len(pts) == 1 {
		c.dot(float64(pts[0].X), float64(pts[0].Y), w, col)
	}
	if len(pts) < 2 {
		return
	}
	p := c.pen(col, w, false)
	gp("GdipDrawLines", c.g, p, uintptr(unsafe.Pointer(&pts[0])), uintptr(len(pts)))
	gp("GdipDeletePen", p)
}

func (c *canvas) font(size float64, bold bool) uintptr {
	k := fontKey{size, bold}
	f := c.fonts[k]
	if f == 0 {
		gp("GdipCreateFont", c.family, f32(size), uintptr(b2f(bold)), 2, uintptr(unsafe.Pointer(&f)))
		c.fonts[k] = f
	}
	return f
}

const (
	left = iota
	center
	right
)

// text draws one line, vertically centered in its box.
func (c *canvas) text(s string, x, y, w, h, size float64, bold bool, col color, align int) {
	c.str(s, x, y, w, h, size, bold, col, c.fmts[align])
}

// para draws wrapped text from the top of its box.
func (c *canvas) para(s string, x, y, w, h, size float64, col color) {
	c.str(s, x, y, w, h, size, false, col, c.wrap)
}

func (c *canvas) str(s string, x, y, w, h, size float64, bold bool, col color, f uintptr) {
	u, err := windows.UTF16FromString(s)
	if err != nil || len(u) < 2 {
		return
	}
	r := rectF{float32(x), float32(y), float32(w), float32(h)}
	gp("GdipDrawString", c.g, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), c.font(size, bold), uintptr(unsafe.Pointer(&r)), f, c.fill(col))
}

func (c *canvas) width(s string, size float64, bold bool) float64 {
	u, err := windows.UTF16FromString(s)
	if err != nil || len(u) < 2 {
		return 0
	}
	in, out := rectF{0, 0, 4000, 100}, rectF{}
	var a, b int32
	gp("GdipMeasureString", c.g, uintptr(unsafe.Pointer(&u[0])), uintptr(len(u)-1), c.font(size, bold), uintptr(unsafe.Pointer(&in)), c.fmts[left],
		uintptr(unsafe.Pointer(&out)), uintptr(unsafe.Pointer(&a)), uintptr(unsafe.Pointer(&b)))
	return float64(out.W)
}

func (c *canvas) clip(x, y, w, h float64) {
	gp("GdipSetClipRect", c.g, f32(x), f32(y), f32(w), f32(h), 0)
}
func (c *canvas) unclip() { gp("GdipResetClip", c.g) }
