package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"io"
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	maxShots     = 6
	maxShotBytes = 10 << 20 // Telegram's limit for a photo
)

// startInSession runs a program on the signed-in user's desktop, because a
// service has none of its own. stdout may be 0.
func startInSession(exe, cmdline string, stdout windows.Handle) (windows.Handle, error) {
	var tok windows.Token
	if err := windows.WTSQueryUserToken(windows.WTSGetActiveConsoleSessionId(), &tok); err != nil {
		if errors.Is(err, windows.ERROR_NO_TOKEN) {
			return 0, errors.New("nobody is signed in on the PC")
		}
		return 0, err
	}
	defer tok.Close()
	app, err := windows.UTF16PtrFromString(exe)
	if err != nil {
		return 0, err
	}
	cmd, _ := windows.UTF16PtrFromString(cmdline)
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	if stdout != 0 {
		si.Flags, si.StdOutput = windows.STARTF_USESTDHANDLES, stdout
	}
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, app, cmd, nil, nil, stdout != 0, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		return 0, err
	}
	windows.CloseHandle(pi.Thread)
	return pi.Process, nil
}

// screenshot returns one JPEG per monitor. The pictures come through a pipe and
// are never written to disk.
func screenshot() ([][]byte, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	var r, w windows.Handle
	if err := windows.CreatePipe(&r, &w, nil, 1<<16); err != nil {
		return nil, err
	}
	out := os.NewFile(uintptr(r), "screenshot")
	defer out.Close()
	// Only the write end may be inherited by the helper.
	if err := windows.SetHandleInformation(w, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
		windows.CloseHandle(w)
		return nil, err
	}
	p, err := startInSession(exe, `"`+exe+`" shot`, w)
	windows.CloseHandle(w)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(p)
	stop := time.AfterFunc(15*time.Second, func() { windows.TerminateProcess(p, 1) }) // also ends the read below
	data, err := io.ReadAll(io.LimitReader(out, maxShots*maxShotBytes+64))
	if !stop.Stop() {
		return nil, errors.New("taking the screenshot took too long")
	}
	if err != nil {
		return nil, err
	}
	windows.WaitForSingleObject(p, 5000)
	var code uint32
	if windows.GetExitCodeProcess(p, &code) == nil && code == exitLocked {
		return nil, errors.New("the PC is locked, so there is nothing to capture")
	}
	return splitShots(data)
}

func lockPC() error {
	p, err := startInSession(filepath.Join(sysDir(), "rundll32.exe"), "rundll32.exe user32.dll,LockWorkStation", 0)
	if err == nil {
		windows.CloseHandle(p)
	}
	return err
}

// ---- helper, runs as the signed-in user: "pcwatch.exe shot" ----

const exitLocked = 3

var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	gdi32            = windows.NewLazySystemDLL("gdi32.dll")
	setDpiContext    = user32.NewProc("SetProcessDpiAwarenessContext")
	openInputDesktop = user32.NewProc("OpenInputDesktop")
	enumMonitors     = user32.NewProc("EnumDisplayMonitors")
	getDC            = user32.NewProc("GetDC")
	createDC         = gdi32.NewProc("CreateCompatibleDC")
	createDIBSection = gdi32.NewProc("CreateDIBSection")
	selectObject     = gdi32.NewProc("SelectObject")
	bitBlt           = gdi32.NewProc("BitBlt")
	gdiFlush         = gdi32.NewProc("GdiFlush")
	deleteObject     = gdi32.NewProc("DeleteObject")
	deleteDC         = gdi32.NewProc("DeleteDC")
)

func shotHelper() int {
	const perMonitorV2 = ^uintptr(3) // -4: real pixels, not scaled ones
	setDpiContext.Call(perMonitorV2)
	const desktopReadObjects = 1
	if d, _, _ := openInputDesktop.Call(0, 0, desktopReadObjects); d == 0 {
		return exitLocked // the lock screen is a separate, protected desktop
	}
	var mons []windows.Rect
	enumMonitors.Call(0, 0, syscall.NewCallback(func(_, _ uintptr, r *windows.Rect, _ uintptr) uintptr {
		mons = append(mons, *r)
		return 1
	}), 0)
	for _, m := range mons[:min(len(mons), maxShots)] {
		img, err := capture(m)
		if err != nil {
			return 1
		}
		var b bytes.Buffer
		if jpeg.Encode(&b, img, &jpeg.Options{Quality: 85}) != nil {
			return 1
		}
		if binary.Write(os.Stdout, binary.LittleEndian, uint32(b.Len())) != nil {
			return 1
		}
		if _, err := os.Stdout.Write(b.Bytes()); err != nil {
			return 1
		}
	}
	return 0
}

func capture(m windows.Rect) (image.Image, error) {
	w, h := int(m.Right-m.Left), int(m.Bottom-m.Top)
	if w <= 0 || h <= 0 || w > 16384 || h > 16384 {
		return nil, fmt.Errorf("bad monitor size %dx%d", w, h)
	}
	screen, _, _ := getDC.Call(0)
	mem, _, _ := createDC.Call(screen)
	if screen == 0 || mem == 0 {
		return nil, errors.New("no screen")
	}
	defer deleteDC.Call(mem)
	hdr := struct {
		Size                   uint32
		W, H                   int32
		Planes, Bits           uint16
		Compression, ImageSize uint32
		X, Y                   int32
		Used, Important        uint32
	}{Size: 40, W: int32(w), H: int32(-h), Planes: 1, Bits: 32} // negative height: top row first
	var bits unsafe.Pointer
	bmp, _, err := createDIBSection.Call(mem, uintptr(unsafe.Pointer(&hdr)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil, err
	}
	defer deleteObject.Call(bmp)
	old, _, _ := selectObject.Call(mem, bmp)
	defer selectObject.Call(mem, old)
	const srcCopy, captureBlt = 0x00CC0020, 0x40000000
	if ok, _, err := bitBlt.Call(mem, 0, 0, uintptr(w), uintptr(h), screen, uintptr(m.Left), uintptr(m.Top), srcCopy|captureBlt); ok == 0 {
		return nil, err
	}
	gdiFlush.Call()
	src := unsafe.Slice((*byte)(bits), w*h*4)
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := 0; i < len(src); i += 4 { // BGRX to RGBA
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = src[i+2], src[i+1], src[i], 255
	}
	return img, nil
}
