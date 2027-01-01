package main

import (
	"strings"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

// cpuPower reads the processor's own energy counter, which newer versions of Windows pass on
// without an extra driver. On many PCs it doesn't exist; then the value stays unknown.
type cpuPower struct {
	tried  bool
	query  uintptr
	metric uintptr
}

var (
	pdh        = windows.NewLazySystemDLL("pdh.dll")
	pdhOpen    = pdh.NewProc("PdhOpenQueryW")
	pdhAdd     = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollect = pdh.NewProc("PdhCollectQueryData")
	pdhArray   = pdh.NewProc("PdhGetFormattedCounterArrayW")
	pdhClose   = pdh.NewProc("PdhCloseQuery")
)

// watts returns the average since the last call, or 0.
func (p *cpuPower) watts() float64 {
	if !p.tried {
		p.tried = true
		if r, _, _ := pdhOpen.Call(0, 0, uintptr(unsafe.Pointer(&p.query))); r != 0 {
			p.query = 0
			return 0
		}
		path, _ := windows.UTF16PtrFromString(`\Energy Meter(*)\Power`)
		if r, _, _ := pdhAdd.Call(p.query, uintptr(unsafe.Pointer(path)), 0, uintptr(unsafe.Pointer(&p.metric))); r != 0 {
			pdhClose.Call(p.query)
			p.query = 0
			return 0
		}
		pdhCollect.Call(p.query) // the first look only sets the starting point
		return 0
	}
	if p.query == 0 {
		return 0
	}
	if r, _, _ := pdhCollect.Call(p.query); r != 0 {
		return 0
	}
	type item struct {
		Name   *uint16
		Status uint32
		_      uint32
		Value  float64
	}
	buf := make([]item, 256)
	size, n := uint32(len(buf))*uint32(unsafe.Sizeof(item{})), uint32(0)
	if r, _, _ := pdhArray.Call(p.metric, 0x200, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return 0
	}
	total := 0.0
	for _, i := range buf[:min(int(n), len(buf))] {
		if i.Status <= 1 && strings.HasSuffix(strings.ToUpper(windows.UTF16PtrToString(i.Name)), "_PKG") { // whole processors, not their parts
			total += i.Value / 1000
		}
	}
	return sane(total, 0.5, 1500)
}

func (p *cpuPower) close() {
	if p.query != 0 {
		pdhClose.Call(p.query)
	}
	*p = cpuPower{}
}

// gpuVolts reads the core voltage through NVIDIA's NVAPI. NVIDIA doesn't document this call, but
// overclocking tools have used it for years. Any surprise in the answer counts as unknown.
type gpuVolts struct {
	tried bool
	dll   windows.Handle
	get   uintptr
	card  uintptr
}

func (g *gpuVolts) milliVolts() float64 {
	if !g.tried {
		g.tried = true
		h, err := windows.LoadLibraryEx("nvapi64.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32)
		if err != nil {
			return 0
		}
		g.dll = h
		find, err := windows.GetProcAddress(h, "nvapi_QueryInterface")
		if err != nil {
			return 0
		}
		ask := func(id uintptr) uintptr { r, _, _ := syscall.SyscallN(find, id); return r }
		start, list, volts := ask(0x0150E828), ask(0xE5AC921F), ask(0x465F9BCF) // Initialize, EnumPhysicalGPUs, voltage
		if start == 0 || list == 0 || volts == 0 {
			return 0
		}
		if r, _, _ := syscall.SyscallN(start); r != 0 {
			return 0
		}
		var cards [64]uintptr
		var n uint32
		if r, _, _ := syscall.SyscallN(list, uintptr(unsafe.Pointer(&cards[0])), uintptr(unsafe.Pointer(&n))); r != 0 || n == 0 {
			return 0
		}
		g.get, g.card = volts, cards[0]
	}
	if g.get == 0 {
		return 0
	}
	var v struct {
		Version, Flags uint32
		_              [8]uint32
		MicroVolts     uint32
		_              [8]uint32
	}
	v.Version = uint32(unsafe.Sizeof(v)) | 1<<16
	if r, _, _ := syscall.SyscallN(g.get, g.card, uintptr(unsafe.Pointer(&v))); r != 0 {
		return 0
	}
	return sane(float64(v.MicroVolts)/1000, 300, 1600)
}

func (g *gpuVolts) close() {
	if g.dll != 0 {
		windows.FreeLibrary(g.dll)
	}
	*g = gpuVolts{}
}

func sane(v, lo, hi float64) float64 {
	if v >= lo && v <= hi {
		return v
	}
	return 0
}
