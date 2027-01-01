package main

import (
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// sampler takes one reading every 10 seconds while a game is open, and holds nothing open otherwise.
type sampler struct {
	last        time.Time
	idle, total uint64
	gpu         *nvml
	noGPU       bool
	smi         sample // last answer of nvidia-smi, which is too heavy to ask often
	smiAt       time.Time
	cpuPower    cpuPower
	volts       gpuVolts
}

// tick returns a sample when one is due.
func (s *sampler) tick(playing bool, now time.Time) (out sample, ok bool) {
	if !playing {
		s.stop()
		return out, false
	}
	gap := now.Sub(s.last)
	if !s.last.IsZero() && gap >= 0 && gap < perfInterval-time.Second {
		return out, false
	}
	idle, total := cpuTimes()
	pIdle, pTotal, fresh := s.idle, s.total, s.last.IsZero() || gap < 0 || gap > 2*perfInterval
	s.idle, s.total, s.last = idle, total, now
	watts := s.cpuPower.watts()
	if fresh || total <= pTotal { // game just opened, or the PC slept: only start measuring
		return out, false
	}
	const gb = 1 << 30
	out.cpu = 100 * (1 - float64(diff(idle, pIdle))/float64(total-pTotal))
	used, all := ram()
	out.ramUsed, out.ramTotal = float64(used)/gb, float64(all)/gb
	out.cpuWatts = watts
	s.readGPU(&out)
	if out.hasGPU {
		out.milliVolts = s.volts.milliVolts()
	}
	return out, true
}

func (s *sampler) stop() {
	s.last, s.noGPU = time.Time{}, false
	s.cpuPower.close()
	s.volts.close()
	if s.gpu != nil {
		s.gpu.close()
		s.gpu = nil
	}
}

// readGPU asks the driver directly, and falls back to nvidia-smi.
func (s *sampler) readGPU(out *sample) {
	if s.noGPU {
		return
	}
	if s.gpu == nil {
		s.gpu, _ = openNVML()
	}
	if s.gpu != nil {
		if s.gpu.read(out) {
			return
		}
		s.gpu.close() // for example after a driver crash: connect again next time
		s.gpu = nil
	}
	if time.Since(s.smiAt) < 30*time.Second {
		out.hasGPU, out.gpu, out.temp, out.vramUsed, out.vramTotal = s.smi.hasGPU, s.smi.gpu, s.smi.temp, s.smi.vramUsed, s.smi.vramTotal
		return
	}
	defer func() { s.smi, s.smiAt = *out, time.Now() }()
	text, err := runSys("nvidia-smi.exe", "--query-gpu=utilization.gpu,temperature.gpu,memory.used,memory.total", "--format=csv,noheader,nounits")
	if err != nil {
		s.noGPU = errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound)
		return
	}
	for _, line := range strings.Split(text, "\n") {
		f := strings.Split(line, ",")
		if len(f) != 4 {
			continue
		}
		var v [4]float64
		var bad error
		for i := range f {
			n, err := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
			v[i], bad = n, errors.Join(bad, err)
		}
		if bad == nil && (!out.hasGPU || v[0] > out.gpu) {
			out.hasGPU, out.gpu, out.temp, out.vramUsed, out.vramTotal = true, v[0], v[1], v[2]/1024, v[3]/1024
		}
	}
}

// nvml talks to nvml.dll, which comes with the NVIDIA driver.
type nvml struct {
	dll                                     windows.Handle
	shutdown, count, handle, util, tmp, mem uintptr
	watts                                   uintptr // missing on some cards
}

func openNVML() (*nvml, error) {
	h, err := windows.LoadLibraryEx("nvml.dll", 0, windows.LOAD_LIBRARY_SEARCH_SYSTEM32) // never from another folder
	if err != nil {
		return nil, err
	}
	n := &nvml{dll: h}
	var start uintptr
	for name, p := range map[string]*uintptr{"nvmlInit_v2": &start, "nvmlShutdown": &n.shutdown, "nvmlDeviceGetCount_v2": &n.count,
		"nvmlDeviceGetHandleByIndex_v2": &n.handle, "nvmlDeviceGetUtilizationRates": &n.util,
		"nvmlDeviceGetTemperature": &n.tmp, "nvmlDeviceGetMemoryInfo": &n.mem} {
		if *p, err = windows.GetProcAddress(h, name); err != nil {
			windows.FreeLibrary(h)
			return nil, err
		}
	}
	n.watts, _ = windows.GetProcAddress(h, "nvmlDeviceGetPowerUsage")
	if r, _, _ := syscall.SyscallN(start); r != 0 {
		windows.FreeLibrary(h)
		return nil, errors.New("nvml did not start")
	}
	return n, nil
}

func (n *nvml) close() {
	syscall.SyscallN(n.shutdown)
	windows.FreeLibrary(n.dll)
}

// read uses the busiest card, which is the one running the game.
func (n *nvml) read(out *sample) bool {
	var cards uint32
	if r, _, _ := syscall.SyscallN(n.count, uintptr(unsafe.Pointer(&cards))); r != 0 {
		return false
	}
	for i := uint32(0); i < min(cards, 8); i++ {
		var dev uintptr
		var use struct{ GPU, Memory uint32 }
		var temp uint32
		var mem struct{ Total, Free, Used uint64 }
		if r, _, _ := syscall.SyscallN(n.handle, uintptr(i), uintptr(unsafe.Pointer(&dev))); r != 0 {
			continue
		}
		r1, _, _ := syscall.SyscallN(n.util, dev, uintptr(unsafe.Pointer(&use)))
		r2, _, _ := syscall.SyscallN(n.tmp, dev, 0, uintptr(unsafe.Pointer(&temp)))
		r3, _, _ := syscall.SyscallN(n.mem, dev, uintptr(unsafe.Pointer(&mem)))
		if r1|r2|r3 != 0 {
			continue
		}
		if !out.hasGPU || float64(use.GPU) > out.gpu {
			const gb = 1 << 30
			out.hasGPU, out.gpu, out.temp = true, float64(use.GPU), float64(temp)
			out.vramUsed, out.vramTotal = float64(mem.Used)/gb, float64(mem.Total)/gb
			out.gpuWatts = 0
			var mw uint32
			if n.watts != 0 {
				if r, _, _ := syscall.SyscallN(n.watts, dev, uintptr(unsafe.Pointer(&mw))); r == 0 {
					out.gpuWatts = float64(mw) / 1000
				}
			}
		}
	}
	return out.hasGPU
}
