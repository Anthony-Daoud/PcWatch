package main

import (
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// FPS comes from Event Tracing for Windows, like in Intel's PresentMon: Windows itself reports
// each finished frame. Nothing is loaded into the game or changed in it.

var (
	advapi32       = windows.NewLazySystemDLL("advapi32.dll")
	startTrace     = advapi32.NewProc("StartTraceW")
	controlTrace   = advapi32.NewProc("ControlTraceW")
	enableTraceEx2 = advapi32.NewProc("EnableTraceEx2")
	openTrace      = advapi32.NewProc("OpenTraceW")
	processTrace   = advapi32.NewProc("ProcessTrace")
	closeTrace     = advapi32.NewProc("CloseTrace")

	guidDXGI    = windows.GUID{Data1: 0xCA11C036, Data2: 0x0102, Data3: 0x4A2D, Data4: [8]byte{0xA6, 0xAD, 0xF0, 0x3C, 0xFE, 0xD5, 0xD3, 0xC9}}
	guidD3D9    = windows.GUID{Data1: 0x783ACA0A, Data2: 0x790E, Data3: 0x4D7F, Data4: [8]byte{0x84, 0x51, 0xAA, 0x85, 0x05, 0x11, 0xC6, 0xB9}}
	guidDxgKrnl = windows.GUID{Data1: 0x802EC45A, Data2: 0x1E99, Data3: 0x4B83, Data4: [8]byte{0x99, 0x20, 0x87, 0xC9, 0x82, 0x77, 0xBA, 0x9D}}
)

// The few events that mean "here is a frame". Asking for only these keeps the trace tiny.
var frameEvents = []struct {
	provider *windows.GUID
	keyword  uint64
	ids      []uint16
}{
	{&guidDXGI, 0, []uint16{42, 55}},          // Present, PresentMultiplaneOverlay
	{&guidD3D9, 0, []uint16{1}},               // Present
	{&guidDxgKrnl, 0x8000000, []uint16{0xB8}}, // Present, for Vulkan and OpenGL
}

const traceName = "PCWatch frames"

type traceProps struct {
	BufSize    uint32 // WNODE_HEADER
	ProviderID uint32
	Historical uint64
	Time       int64
	GUID       windows.GUID
	Clock      uint32
	Flags      uint32

	BufferKB, MinBuffers, MaxBuffers, MaxFile uint32
	Mode, FlushSecs, Enable                   uint32
	Age                                       int32
	Buffers, Free, Lost, Written, LogLost     uint32
	RealLost                                  uint32
	Thread                                    uintptr
	FileOffset, NameOffset                    uint32
	Name                                      [128]uint16
}

type eventRecord struct {
	Size, HeaderType, Flags, Property uint16
	ThreadID, ProcessID               uint32
	Time                              int64
	Provider                          windows.GUID
	ID                                uint16
	Version, Channel, Level, Opcode   uint8
	Task                              uint16
	Keyword                           uint64
	Kernel                            uint64
	Activity                          windows.GUID
	Buffer                            uint32
	ExtCount, DataLen                 uint16
	Ext, Data, Context                uintptr
}

// traceFile is EVENT_TRACE_LOGFILEW: 448 bytes, of which only these fields matter.
type traceFile struct {
	File, Logger uintptr
	_            [12]byte
	Mode         uint32
	_            [392]byte
	Callback     uintptr
	_            [16]byte
}

// fpsTrace runs only while a game is open.
type fpsTrace struct {
	meter   frameMeter
	on      bool
	session uint64
	reader  uint64
	done    sync.WaitGroup
	retry   time.Time
}

var (
	// Windows calls back with no way to tell traces apart, so there is exactly one.
	currentMeter atomic.Pointer[frameMeter]
	onEvent      = sync.OnceValue(func() uintptr {
		return syscall.NewCallback(func(e *eventRecord) uintptr {
			m := currentMeter.Load()
			if m == nil {
				return 0
			}
			s := stream{pid: e.ProcessID}
			switch {
			case e.Provider == guidDxgKrnl && e.ID == 0xB8:
				s.kernel = true
			case e.Provider == guidDXGI && (e.ID == 42 || e.ID == 55), e.Provider == guidD3D9 && e.ID == 1:
			default:
				return 0
			}
			if e.DataLen >= 8 && e.Data != 0 {
				s.id = *(*uint64)(*(*unsafe.Pointer)(unsafe.Pointer(&e.Data))) // the window's swap chain
			}
			m.add(s, e.Time)
			return 0
		})
	})
)

func newProps() *traceProps {
	p := &traceProps{Clock: 1, Flags: 0x20000, BufferKB: 16, MinBuffers: 4, MaxBuffers: 16, Mode: 0x100, FlushSecs: 1}
	p.BufSize = uint32(unsafe.Sizeof(*p))
	p.NameOffset = uint32(unsafe.Offsetof(p.Name))
	return p
}

func stopSession() {
	name, _ := windows.UTF16PtrFromString(traceName)
	controlTrace.Call(0, uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(newProps())), 1)
}

func (f *fpsTrace) start() error {
	if f.on || time.Now().Before(f.retry) {
		return nil
	}
	f.retry = time.Now().Add(10 * time.Minute) // after a failure, don't try every few seconds
	stopSession()                              // one that a crash left behind
	name, _ := windows.UTF16PtrFromString(traceName)
	if r, _, _ := startTrace.Call(uintptr(unsafe.Pointer(&f.session)), uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(newProps()))); r != 0 {
		return syscall.Errno(r)
	}
	enabled := 0
	for _, p := range frameEvents {
		ids := make([]uint16, 2+len(p.ids)) // EVENT_FILTER_EVENT_ID: include, count, numbers
		ids[0], ids[1] = 1, uint16(len(p.ids))
		copy(ids[2:], p.ids)
		filter := &struct {
			Ptr        *uint16
			Size, Type uint32
		}{&ids[0], uint32(len(ids) * 2), 0x80000200}
		params := &struct {
			Version, Property, Control uint32
			Source                     windows.GUID
			_                          uint32
			Filter                     unsafe.Pointer
			Count                      uint32
			_                          uint32
		}{Version: 2, Filter: unsafe.Pointer(filter), Count: 1}
		if r, _, _ := enableTraceEx2.Call(uintptr(f.session), uintptr(unsafe.Pointer(p.provider)), 1, 4, uintptr(p.keyword), 0, 0, uintptr(unsafe.Pointer(params))); r == 0 {
			enabled++
		}
	}
	lf := &traceFile{Logger: uintptr(unsafe.Pointer(name)), Mode: 0x100 | 0x10000000, Callback: onEvent()}
	currentMeter.Store(&f.meter)
	h, _, err := openTrace.Call(uintptr(unsafe.Pointer(lf)))
	runtime.KeepAlive(name)
	if enabled == 0 || h == ^uintptr(0) {
		stopSession()
		currentMeter.Store(nil)
		return errors.Join(errors.New("frames can't be traced"), err)
	}
	f.reader, f.on, f.retry = uint64(h), true, time.Time{}
	f.done.Add(1)
	go func() {
		defer f.done.Done()
		processTrace.Call(uintptr(unsafe.Pointer(&f.reader)), 1, 0, 0) // returns when the session stops
	}()
	return nil
}

func (f *fpsTrace) stop() {
	if !f.on {
		return
	}
	stopSession()
	closeTrace.Call(uintptr(f.reader))
	f.done.Wait()
	currentMeter.Store(nil)
	f.meter.clear()
	f.on = false
}
