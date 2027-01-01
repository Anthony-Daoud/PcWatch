package main

import (
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32 = windows.NewLazySystemDLL("user32.dll")
	gdi32  = windows.NewLazySystemDLL("gdi32.dll")
	dwm    = windows.NewLazySystemDLL("dwmapi.dll")
	kern   = windows.NewLazySystemDLL("kernel32.dll")
)

// call keeps addresses in its arguments valid until Windows is done with them.
//
//go:uintptrescapes
func call(d *windows.LazyDLL, name string, a ...uintptr) uintptr {
	r, _, _ := d.NewProc(name).Call(a...)
	return r
}

var (
	strMu sync.Mutex
	strs  = map[string]*uint16{}
)

// wstr gives a string's address to Windows. The string is kept, because Go doesn't see that an
// address inside a Windows structure still needs it, and would reuse the memory.
func wstr(s string) uintptr {
	strMu.Lock()
	defer strMu.Unlock()
	p := strs[s]
	if p == nil {
		p, _ = windows.UTF16PtrFromString(s)
		strs[s] = p
	}
	return uintptr(unsafe.Pointer(p))
}

// onOpen is only set in test builds.
var onOpen func(*app)

const className = "PCWatchDesktop"

type window struct {
	h      uintptr
	c      *canvas
	a      *app
	scale  float64
	w, hh  int32
	mu     sync.Mutex
	queue  []func()
	inside bool
	edits  map[string]*edit
	brush  uintptr
}

// do runs f on the window's own thread.
func (w *window) do(f func()) {
	w.mu.Lock()
	w.queue = append(w.queue, f)
	w.mu.Unlock()
	call(user32, "PostMessageW", w.h, 0x8001, 0, 0)
}

func (w *window) redraw() { call(user32, "InvalidateRect", w.h, 0, 0) }

func (w *window) visible() bool { return call(user32, "IsIconic", w.h) == 0 }

func openWindow(a *app) {
	runtime.LockOSThread()
	call(user32, "SetProcessDpiAwarenessContext", ^uintptr(3))
	if old := call(user32, "FindWindowW", wstr(className), 0); old != 0 { // already open: show that one
		call(user32, "ShowWindow", old, 9)
		call(user32, "SetForegroundWindow", old)
		return
	}
	w := &window{a: a, scale: 1, c: newCanvas()}
	a.w = w
	inst := call(kern, "GetModuleHandleW", 0)
	wc := struct {
		Size, Style                        uint32
		Proc                               uintptr
		ClsExtra, WndExtra                 int32
		Inst, Icon, Cursor, Bg, Menu, Name uintptr
		IconSm                             uintptr
	}{Proc: syscall.NewCallback(w.proc), Inst: inst, Icon: call(user32, "LoadIconW", inst, 1), Cursor: call(user32, "LoadCursorW", 0, 32512), Name: wstr(className)}
	wc.Size = uint32(unsafe.Sizeof(wc))
	call(user32, "RegisterClassExW", uintptr(unsafe.Pointer(&wc)))
	const overlapped, useDefault = 0x02CF0000, 0x80000000 // with WS_CLIPCHILDREN, so text boxes stay visible
	w.h = call(user32, "CreateWindowExW", 0, wstr(className), wstr("PCWatch"), overlapped, useDefault, useDefault, 1120, 760, 0, 0, inst, 0)
	if w.h == 0 {
		messageBox("The window could not be opened.")
		os.Exit(1)
	}
	dark := int32(1)
	call(dwm, "DwmSetWindowAttribute", w.h, 20, uintptr(unsafe.Pointer(&dark)), 4)
	if d := call(user32, "GetDpiForWindow", w.h); d >= 96 {
		w.scale = float64(d) / 96
		call(user32, "SetWindowPos", w.h, 0, 0, 0, uintptr(1120*w.scale), uintptr(760*w.scale), 0x16)
	}
	call(user32, "ShowWindow", w.h, 1)
	go a.poll()
	if onOpen != nil {
		go onOpen(a)
	}
	var m struct {
		H, Msg, W, L uintptr
		Time         uint32
		X, Y         int32
		_            uint32
	}
	for int32(call(user32, "GetMessageW", uintptr(unsafe.Pointer(&m)), 0, 0, 0)) > 0 {
		if m.Msg == 0x100 && w.editKey(m.H, int(m.W)) {
			continue
		}
		call(user32, "TranslateMessage", uintptr(unsafe.Pointer(&m)))
		call(user32, "DispatchMessageW", uintptr(unsafe.Pointer(&m)))
	}
}

func messageBox(s string) { call(user32, "MessageBoxW", 0, wstr(s), wstr("PCWatch"), 0x40) }

func (w *window) proc(h, msg, wp, lp uintptr) uintptr {
	xy := func() (float64, float64) { return float64(int16(lp)) / w.scale, float64(int16(lp>>16)) / w.scale }
	switch msg {
	case 0x0010: // WM_CLOSE
		if a := w.a; a.dirty() && !a.busy && call(user32, "MessageBoxW", h, wstr("Your changes in Settings aren't saved. Close anyway?"), wstr("PCWatch"), 0x34) != 6 {
			a.open(pSettings)
			w.redraw()
			return 0
		}
	case 0x0133: // WM_CTLCOLOREDIT
		call(gdi32, "SetTextColor", wp, 0xefefef)
		call(gdi32, "SetBkColor", wp, 0x262626)
		return w.brush
	case 0x0002: // WM_DESTROY
		call(user32, "PostQuitMessage", 0)
		return 0
	case 0x0005: // WM_SIZE
		w.w, w.hh = int32(lp&0xffff), int32(lp>>16&0xffff)
		call(user32, "InvalidateRect", h, 0, 0)
		return 0
	case 0x000F: // WM_PAINT
		w.paint(h)
		return 0
	case 0x0014: // WM_ERASEBKGND: everything is painted in one go
		return 1
	case 0x0024: // WM_GETMINMAXINFO
		p := (*[10]int32)(ptr(lp))
		p[6], p[7] = int32(900*w.scale), int32(600*w.scale)
		return 0
	case 0x02E0: // WM_DPICHANGED
		w.scale = float64(wp&0xffff) / 96
		r := (*[4]int32)(ptr(lp))
		call(user32, "SetWindowPos", h, 0, uintptr(r[0]), uintptr(r[1]), uintptr(r[2]-r[0]), uintptr(r[3]-r[1]), 0x14)
		return 0
	case 0x0200: // WM_MOUSEMOVE
		if !w.inside {
			w.inside = true
			t := struct {
				Size, Flags uint32
				H           uintptr
				Time        uint32
			}{Flags: 2, H: h}
			t.Size = uint32(unsafe.Sizeof(t))
			call(user32, "TrackMouseEvent", uintptr(unsafe.Pointer(&t)))
		}
		w.a.mx, w.a.my = xy()
		if w.a.moved() {
			w.redraw()
		}
		return 0
	case 0x02A3: // WM_MOUSELEAVE
		w.inside = false
		w.a.mx, w.a.my = -1, -1
		w.redraw()
		return 0
	case 0x0201: // WM_LBUTTONDOWN
		w.a.click(xy())
		w.redraw()
		return 0
	case 0x020A: // WM_MOUSEWHEEL
		w.a.scrollBy(-float64(int16(wp>>16)) / 120 * 60)
		w.redraw()
		return 0
	case 0x0100: // WM_KEYDOWN
		w.a.key(int(wp))
		w.redraw()
		return 0
	case 0x8001:
		w.mu.Lock()
		q := w.queue
		w.queue = nil
		w.mu.Unlock()
		for _, f := range q {
			f()
		}
		call(user32, "InvalidateRect", h, 0, 0)
		return 0
	}
	return call(user32, "DefWindowProcW", h, msg, wp, lp)
}

func ptr(v uintptr) unsafe.Pointer { return *(*unsafe.Pointer)(unsafe.Pointer(&v)) }

func (w *window) paint(h uintptr) {
	var ps [80]byte
	dc := call(user32, "BeginPaint", h, uintptr(unsafe.Pointer(&ps)))
	defer call(user32, "EndPaint", h, uintptr(unsafe.Pointer(&ps)))
	if w.w <= 0 || w.hh <= 0 {
		return
	}
	mem := call(gdi32, "CreateCompatibleDC", dc)
	bmp := call(gdi32, "CreateCompatibleBitmap", dc, uintptr(w.w), uintptr(w.hh))
	old := call(gdi32, "SelectObject", mem, bmp)
	w.c.begin(windows.Handle(mem), w.scale)
	for _, e := range w.edits {
		e.used = false
	}
	w.a.draw(w.c, float64(w.w)/w.scale, float64(w.hh)/w.scale)
	for _, e := range w.edits {
		if !e.used && e.shown {
			e.shown = false
			call(user32, "ShowWindow", e.h, 0)
		}
	}
	w.c.end()
	call(gdi32, "BitBlt", dc, 0, 0, uintptr(w.w), uintptr(w.hh), mem, 0, 0, 0x00CC0020)
	call(gdi32, "SelectObject", mem, old)
	call(gdi32, "DeleteObject", bmp)
	call(gdi32, "DeleteDC", mem)
}

// ---- text boxes: real Windows ones, so paste, selection and password dots just work ----

type edit struct {
	h           uintptr
	x, y, w, hh int
	used, shown bool
}

func (w *window) edit(c *canvas, key string, x, y, width float64, secret bool, hint string) {
	c.round(x, y, width, 38, 6, cAxis)
	c.round(x+1, y+1, width-2, 36, 5, cHover)
	e := w.edits[key]
	if e == nil {
		style := uintptr(0x40010080) // child, tab stop, scrolls sideways
		if secret {
			style |= 0x20
		}
		e = &edit{h: call(user32, "CreateWindowExW", 0, wstr("EDIT"), 0, style, 0, 0, 10, 10, w.h, 0, 0, 0)}
		size := -int32(15 * w.scale)
		call(user32, "SendMessageW", e.h, 0x30, call(gdi32, "CreateFontW", uintptr(size), 0, 0, 0, 400, 0, 0, 0, 1, 0, 0, 5, 0, wstr("Segoe UI")), 1)
		call(user32, "SendMessageW", e.h, 0x1501, 1, wstr(hint))
		if w.edits == nil {
			w.edits = map[string]*edit{}
			w.brush = call(gdi32, "CreateSolidBrush", 0x262626)
		}
		w.edits[key] = e
	}
	px := func(v float64) int { return int(v*w.scale + 0.5) }
	n := edit{h: e.h, x: px(x + 12), y: px(y + 9), w: px(width - 24), hh: px(22), used: true, shown: true}
	if n.x != e.x || n.y != e.y || n.w != e.w || n.hh != e.hh || !e.shown {
		first := !e.shown
		*e = n
		call(user32, "SetWindowPos", e.h, 0, uintptr(n.x), uintptr(n.y), uintptr(n.w), uintptr(n.hh), 0x44)
		if first {
			call(user32, "SetFocus", e.h)
		}
	}
	e.used = true
}

func (w *window) text(key string) string {
	e := w.edits[key]
	if e == nil {
		return ""
	}
	buf := make([]uint16, 1024)
	call(user32, "GetWindowTextW", e.h, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return windows.UTF16ToString(buf)
}

// dropEdits removes the text boxes and what was typed in them.
func (w *window) dropEdits() {
	for _, e := range w.edits {
		call(user32, "DestroyWindow", e.h)
	}
	w.edits = nil
	call(user32, "SetFocus", w.h)
}

// editKey lets Enter continue and Tab move on.
func (w *window) editKey(h uintptr, key int) bool {
	for k, e := range w.edits {
		if e.h != h {
			continue
		}
		switch key {
		case 0x0D:
			if w.a.wiz != nil {
				w.a.wiz.next(w.a)
				w.redraw()
			}
			return true
		case 0x09:
			for k2, o := range w.edits {
				if k2 != k && o.shown {
					call(user32, "SetFocus", o.h)
				}
			}
			return true
		}
	}
	return false
}
