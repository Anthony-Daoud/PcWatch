package main

import (
	"encoding/binary"
	"fmt"
	"net"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32       = windows.NewLazySystemDLL("kernel32.dll")
	getSystemTimes = kernel32.NewProc("GetSystemTimes")
	memStatusEx    = kernel32.NewProc("GlobalMemoryStatusEx")
)

func fixedDrives() (out []drive) {
	mask, err := windows.GetLogicalDrives()
	if err != nil {
		logf("listing drives: %v", err)
		return nil
	}
	for i := 0; i < 26; i++ {
		if mask&(1<<i) == 0 {
			continue
		}
		d := drive{root: string(rune('A'+i)) + `:\`}
		p, _ := windows.UTF16PtrFromString(d.root)
		if windows.GetDriveType(p) == windows.DRIVE_FIXED && windows.GetDiskFreeSpaceEx(p, nil, &d.total, &d.free) == nil && d.total > 0 {
			out = append(out, d)
		}
	}
	return out
}

// ---- CPU and RAM ----

func ticks(f windows.Filetime) uint64 { return uint64(f.HighDateTime)<<32 | uint64(f.LowDateTime) }

func cpuTimes() (idle, total uint64) {
	var i, k, u windows.Filetime // kernel time includes idle time
	getSystemTimes.Call(uintptr(unsafe.Pointer(&i)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&u)))
	return ticks(i), ticks(k) + ticks(u)
}

func ram() (used, total uint64) {
	var m struct {
		Length, Load                                uint32
		Total, Avail, PageT, PageA, VirtT, VirtA, X uint64
	}
	m.Length = uint32(unsafe.Sizeof(m))
	memStatusEx.Call(uintptr(unsafe.Pointer(&m)))
	return m.Total - m.Avail, m.Total
}

// ---- physical disks ----

const (
	ioctlDiskPerformance = 0x70020
	ioctlStorageQuery    = 0x2D1400
)

type disk struct {
	h    windows.Handle
	n    int
	a, b diskCounters
}

type diskCounters struct {
	read, written, idle, query uint64
	ok                         bool
}

func (d *disk) counters() (c diskCounters) {
	var buf [88]byte
	var n uint32
	if windows.DeviceIoControl(d.h, ioctlDiskPerformance, nil, 0, &buf[0], uint32(len(buf)), &n, nil) != nil || n < 64 {
		return c
	}
	u := binary.LittleEndian.Uint64
	// DISK_PERFORMANCE: BytesRead 0, BytesWritten 8, IdleTime 32, QueryTime 56
	return diskCounters{u(buf[0:]), u(buf[8:]), u(buf[32:]), u(buf[56:]), true}
}

func (d *disk) query(property uint32) []byte {
	in := make([]byte, 12)
	binary.LittleEndian.PutUint32(in, property)
	out := make([]byte, 1024)
	var n uint32
	if windows.DeviceIoControl(d.h, ioctlStorageQuery, &in[0], uint32(len(in)), &out[0], uint32(len(out)), &n, nil) != nil {
		return nil
	}
	return out[:n]
}

func (d *disk) model() string {
	b := d.query(0) // StorageDeviceProperty; the product name's offset is at 16
	if len(b) >= 20 {
		if o := int(binary.LittleEndian.Uint32(b[16:])); o > 0 && o < len(b) {
			s, _, _ := strings.Cut(string(b[o:]), "\x00")
			if s = strings.TrimSpace(s); s != "" {
				return s
			}
		}
	}
	return fmt.Sprintf("Disk %d", d.n)
}

func (d *disk) temperature() (int, bool) {
	b := d.query(52)                                             // StorageDeviceTemperatureProperty
	if len(b) >= 28 && binary.LittleEndian.Uint16(b[12:]) != 0 { // number of sensors
		if t := int(int16(binary.LittleEndian.Uint16(b[26:]))); t > 0 && t < 120 {
			return t, true
		}
	}
	h, ok := d.health() // some drives only say it there
	return h.temp, ok && h.temp > 0
}

func openDisks() (out []*disk) {
	for i := 0; i < 16; i++ {
		p, _ := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, i))
		// Access 0 is enough to read statistics, and can't touch the data.
		h, err := windows.CreateFile(p, 0, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
		if err == nil {
			out = append(out, &disk{h: h, n: i})
		}
	}
	return out
}

// ---- network ----

func netBytes() (in, out uint64) {
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		if i.Flags&net.FlagUp == 0 || i.Flags&net.FlagLoopback != 0 {
			continue
		}
		row := windows.MibIfRow2{InterfaceIndex: uint32(i.Index)}
		if windows.GetIfEntry2Ex(windows.MibIfEntryNormal, &row) != nil || row.InterfaceAndOperStatusFlags&1 == 0 {
			continue // bit 0 marks real hardware, so VPN traffic isn't counted twice
		}
		in += row.InOctets
		out += row.OutOctets
	}
	return in, out
}

func rate(bytes uint64, secs float64) string {
	v := float64(bytes) / secs
	if v >= 1<<20 {
		return fmt.Sprintf("%.1f MB/s", v/(1<<20))
	}
	return fmt.Sprintf("%.0f KB/s", v/(1<<10))
}

func diff(b, a uint64) uint64 {
	if b < a {
		return 0
	}
	return b - a
}

// ---- replies ----

// loadText measures everything over the same one-second window.
func loadText() string {
	disks := openDisks()
	i0, t0 := cpuTimes()
	in0, out0 := netBytes()
	for _, d := range disks {
		d.a = d.counters()
	}
	var power cpuPower
	defer power.close()
	power.watts()
	start := time.Now()
	time.Sleep(time.Second)
	i1, t1 := cpuTimes()
	in1, out1 := netBytes()
	for _, d := range disks {
		d.b = d.counters()
	}
	secs := time.Since(start).Seconds()

	var l []string
	if t1 > t0 {
		c := fmt.Sprintf("CPU: %.0f%%", 100*(1-float64(diff(i1, i0))/float64(t1-t0)))
		if w := power.watts(); w > 0 {
			c += fmt.Sprintf(", %.0f W", w)
		}
		l = append(l, c)
	}
	if used, total := ram(); total > 0 {
		l = append(l, fmt.Sprintf("RAM: %.0f%%, %s of %s", 100*float64(used)/float64(total), sizeText(used), sizeText(total)))
	}
	if out, err := runSys("nvidia-smi.exe", "--query-gpu=name,utilization.gpu,temperature.gpu,memory.used,memory.total,power.draw",
		"--format=csv,noheader,nounits"); err != nil {
		l = append(l, "GPU: not available (nvidia-smi didn't answer)")
	} else {
		for _, g := range strings.Split(out, "\n") {
			if t := gpuText(g); t != "" {
				l = append(l, t)
			}
		}
	}
	for _, d := range disks {
		s := d.model() + ":"
		if d.a.ok && d.b.ok && d.b.query > d.a.query {
			busy := 100 * (1 - float64(diff(d.b.idle, d.a.idle))/float64(d.b.query-d.a.query))
			s += fmt.Sprintf(" %.0f%% busy, read %s, write %s", min(max(busy, 0), 100),
				rate(diff(d.b.read, d.a.read), secs), rate(diff(d.b.written, d.a.written), secs))
		} else {
			s += " load not available"
		}
		if t, ok := d.temperature(); ok {
			s += fmt.Sprintf(", %d°C", t)
		}
		windows.CloseHandle(d.h)
		l = append(l, s)
	}
	l = append(l, "Network: ↓ "+rate(diff(in1, in0), secs)+", ↑ "+rate(diff(out1, out0), secs))
	return "📊 " + strings.Join(l, "\n")
}

type procTimes struct {
	name     string
	cpu, mem uint64
	created  int64
}

func processTimes() (map[uintptr]procTimes, error) {
	size := uint32(1 << 20)
	for {
		buf := make([]uint64, size/8) // uint64 keeps the records aligned
		var need uint32
		err := windows.NtQuerySystemInformation(windows.SystemProcessInformation, unsafe.Pointer(&buf[0]), size, &need)
		if err == windows.STATUS_INFO_LENGTH_MISMATCH && size < 64<<20 {
			size = max(size*2, (need+64<<10)&^7)
			continue
		}
		if err != nil {
			return nil, err
		}
		out := map[uintptr]procTimes{}
		for off := uintptr(0); ; {
			p := (*windows.SYSTEM_PROCESS_INFORMATION)(unsafe.Add(unsafe.Pointer(&buf[0]), off))
			if p.UniqueProcessID != 0 { // 0 is the idle process
				out[p.UniqueProcessID] = procTimes{p.ImageName.String(), uint64(p.UserTime + p.KernelTime), uint64(p.WorkingSetPrivateSize), p.CreateTime}
			}
			if p.NextEntryOffset == 0 {
				return out, nil
			}
			off += uintptr(p.NextEntryOffset)
		}
	}
}

func topPrograms() string {
	a, err := processTimes()
	if err != nil {
		return "❌ " + err.Error()
	}
	_, t0 := cpuTimes()
	time.Sleep(time.Second)
	b, err := processTimes()
	if err != nil {
		return "❌ " + err.Error()
	}
	_, t1 := cpuTimes()
	sum := map[string]*usage{} // one entry per program, e.g. all chrome.exe together
	for pid, p := range b {
		u := sum[p.name]
		if u == nil {
			u = &usage{name: p.name}
			sum[p.name] = u
		}
		u.memBytes += p.mem
		if q, ok := a[pid]; ok && q.created == p.created && t1 > t0 {
			u.cpu += 100 * float64(diff(p.cpu, q.cpu)) / float64(t1-t0)
		}
	}
	list := make([]usage, 0, len(sum))
	for _, u := range sum {
		list = append(list, *u)
	}
	return topText(list)
}
