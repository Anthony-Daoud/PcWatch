package main

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

const ioctlPredictFailure = 0x2D1100

// health only reads the drive's own report. The handle has no read or write access to its data.
func (d *disk) health() (driveHealth, bool) {
	if b := d.nvmeLog(); b != nil {
		if h, ok := parseNVMe(b); ok {
			return h, true
		}
	}
	var buf [516]byte // STORAGE_PREDICT_FAILURE: a flag, then the SMART table on SATA drives
	var n uint32
	if windows.DeviceIoControl(d.h, ioctlPredictFailure, nil, 0, &buf[0], uint32(len(buf)), &n, nil) != nil || n < 4 {
		return unknownHealth(), false
	}
	return parseATA(d.model(), binary.LittleEndian.Uint32(buf[:]) != 0, buf[4:max(n, 4)])
}

// nvmeLog asks an NVMe drive for its health page through the normal Windows driver.
func (d *disk) nvmeLog() []byte {
	const header, spec = 8, 40
	buf := make([]byte, header+spec+512)
	for i, v := range []uint32{
		50, 0, // StorageDeviceProtocolSpecificProperty, PropertyStandardQuery
		3, 2, 2, 0, // ProtocolTypeNvme, NVMeDataTypeLogPage, page 02h, sub value
		spec, 512, // where the data goes, and its length
	} {
		binary.LittleEndian.PutUint32(buf[i*4:], v)
	}
	var n uint32
	if windows.DeviceIoControl(d.h, ioctlStorageQuery, &buf[0], uint32(len(buf)), &buf[0], uint32(len(buf)), &n, nil) != nil || n < header+spec {
		return nil
	}
	off := header + uint64(binary.LittleEndian.Uint32(buf[header+16:]))
	size := uint64(binary.LittleEndian.Uint32(buf[header+20:]))
	if size < 512 || off+512 > uint64(n) {
		return nil
	}
	return buf[off : off+512]
}

// key tells two drives of the same model apart. It stays on the PC.
func (d *disk) key() string {
	b := d.query(0) // the serial number's offset is at 24
	if len(b) >= 28 {
		if o := int(binary.LittleEndian.Uint32(b[24:])); o > 0 && o < len(b) {
			s, _, _ := strings.Cut(string(b[o:]), "\x00")
			if s = strings.TrimSpace(s); s != "" {
				return d.model() + " " + s
			}
		}
	}
	return fmt.Sprintf("%s #%d", d.model(), d.n)
}

func healthText() string {
	var out []string
	for _, d := range openDisks() {
		if h, ok := d.health(); ok {
			out = append(out, h.text(d.model()))
		} else {
			out = append(out, "💽 "+d.model()+"\n⚪ Doesn't report its health")
		}
		windows.CloseHandle(d.h)
	}
	if len(out) == 0 {
		return "No drives found."
	}
	return strings.Join(out, "\n\n")
}

func (w *Watcher) watchHealth(ctx context.Context) {
	select { // let the PC finish starting first
	case <-ctx.Done():
		return
	case <-time.After(time.Minute):
	}
	every(ctx, 6*time.Hour, func() {
		if !w.config().DriveHealth {
			return
		}
		for _, d := range openDisks() {
			h, ok := d.health()
			key, model := d.key(), d.model()
			windows.CloseHandle(d.h)
			if !ok {
				continue
			}
			var news []string
			w.updateState(func(s *State) {
				m := s.Health[key]
				if m == nil {
					m = &healthMemory{}
					s.Health[key] = m
				}
				news = m.news(model, h, time.Now())
			})
			for _, n := range news {
				w.notify(n)
			}
		}
	})
}
