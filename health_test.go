package main

import (
	"encoding/binary"
	"strings"
	"testing"
	"time"
)

func nvmePage(f func(b []byte)) []byte {
	b := make([]byte, 512)
	binary.LittleEndian.PutUint16(b[1:], 273+41)
	b[3], b[4], b[5] = 100, 10, 3
	binary.LittleEndian.PutUint64(b[48:], 10_000_000) // units of 512,000 bytes
	binary.LittleEndian.PutUint64(b[128:], 3120)
	if f != nil {
		f(b)
	}
	return b
}

func ataTable(attrs map[byte][2]uint32) []byte {
	b := make([]byte, 512)
	i := 2
	for id, v := range attrs {
		b[i], b[i+3] = id, byte(v[0])
		binary.LittleEndian.PutUint32(b[i+5:], v[1])
		i += 12
	}
	var sum byte
	for _, c := range b {
		sum += c
	}
	b[511] = -sum
	return b
}

func TestNVMeHealth(t *testing.T) {
	h, ok := parseNVMe(nvmePage(nil))
	if want := "💽 X\n🟢 Good\nLife left: 97%\nErrors: 0\nTemperature: 41°C\nWritten: 5.1 TB\nPowered on: 3120 hours"; !ok || h.text("X") != want {
		t.Error(h.text("X"))
	}
	for want, f := range map[string]func(b []byte){
		"🔴 Failing: spare":      func(b []byte) { b[0] = 1 },
		"🔴 Failing: it is now":  func(b []byte) { b[0] = 8 },
		"🔴 Failing: it reports": func(b []byte) { b[0] = 5 },
		"🔴 Nearly worn":         func(b []byte) { b[5] = 130 },
		"🟠 Getting worn":        func(b []byte) { b[5] = 80 },
		"🟠 Has recorded":        func(b []byte) { b[160] = 2 },
		"🟢 Good":                func(b []byte) { b[0] = 2 }, // only warm
	} {
		if h, _ := parseNVMe(nvmePage(f)); !strings.HasPrefix(h.verdict(), want) {
			t.Errorf("got %q want %q", h.verdict(), want)
		}
	}
	if _, ok := parseNVMe(make([]byte, 512)); ok {
		t.Error("an empty page is not a healthy drive")
	}
	if _, ok := parseNVMe(nil); ok {
		t.Error("short page")
	}
}

func TestSATAHealth(t *testing.T) {
	k := ataTable(map[byte][2]uint32{231: {94, 94}, 9: {100, 5000}, 194: {30, 30 | 45<<16}, 241: {100, 10240}, 187: {100, 0}, 233: {100, 7}})
	h, ok := parseATA("KINGSTON SA400S37960G", false, k)
	if !ok || h.life != 94 || h.hours != 5000 || h.temp != 30 || h.errors != 0 || h.written < 10.9 || h.written > 11.1 || h.verdict() != "🟢 Good" {
		t.Errorf("%+v", h)
	}
	if h, _ := parseATA("Unknown SSD", false, k); h.life != -1 || h.written != -1 {
		t.Errorf("meanings must not be guessed for other brands: %+v", h)
	}
	k[100]++ // damaged
	if _, ok := parseATA("KINGSTON", false, k); ok {
		t.Error("bad checksum accepted")
	}
	if h, ok := parseATA("KINGSTON", true, k); !ok || !strings.Contains(h.verdict(), "predicts its own failure") {
		t.Error("the failure warning must survive an unreadable table")
	}
	if _, ok := parseATA("Virtual Disk", false, make([]byte, 512)); ok {
		t.Error("an empty table is not a healthy drive")
	}
	h, _ = parseATA("WDC HDD", false, ataTable(map[byte][2]uint32{5: {100, 3}, 197: {100, 2}}))
	if h.errors != 5 {
		t.Error(h.errors)
	}
}

func TestHealthNewsOnlyOnce(t *testing.T) {
	m := &healthMemory{}
	say := func(life int, errs int64, fail string) string {
		h := unknownHealth()
		h.life, h.errors, h.failing = life, errs, fail
		return strings.Join(m.news("S", h, time.Now()), "|")
	}
	for i, c := range []struct {
		life       int
		errs       int64
		fail, want string
	}{
		{97, 0, "", ""}, {21, 0, "", ""}, {20, 0, "", "20% of its life"}, {19, 0, "", ""}, {9, 0, "", "9% of its life"}, {9, 0, "", ""},
		{9, 4, "", "new errors: 4 (4 in total)"}, {9, 4, "", ""}, {-1, -1, "", ""}, {9, 5, "", "new errors: 1 (5 in total)"},
		{4, 5, "bad", "is failing: bad"}, {4, 5, "bad", ""},
	} {
		if got := say(c.life, c.errs, c.fail); (c.want == "") != (got == "") || !strings.Contains(got, c.want) {
			t.Errorf("step %d: got %q want %q", i, got, c.want)
		}
	}
}
