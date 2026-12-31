package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"strings"
	"time"
)

// driveHealth is what a drive says about itself. Values it doesn't report are -1.
type driveHealth struct {
	life    int     // percent left
	temp    int     // °C
	hours   int64   // powered on
	written float64 // TB
	errors  int64   // data the drive could not read, or bad areas it found
	failing string  // the drive's own warning, or empty
}

func unknownHealth() driveHealth { return driveHealth{-1, -1, -1, -1, -1, ""} }

// low64 reads a 16-byte counter. No real drive fills more than the lower half.
func low64(b []byte) float64 {
	return float64(binary.LittleEndian.Uint64(b)) + float64(binary.LittleEndian.Uint64(b[8:]))*math.Pow(2, 64)
}

// parseNVMe reads the standard SMART / Health log page (02h).
func parseNVMe(b []byte) (driveHealth, bool) {
	h := unknownHealth()
	if len(b) < 512 {
		return h, false
	}
	kelvin := int(binary.LittleEndian.Uint16(b[1:]))
	if kelvin == 0 && b[3] == 0 && b[5] == 0 {
		return h, false // empty answer
	}
	h.life = max(100-int(b[5]), 0) // "percentage used" may pass 100
	if t := kelvin - 273; t > 0 && t < 120 {
		h.temp = t
	}
	h.written = low64(b[48:]) * 512000 / 1e12
	h.hours = int64(min(low64(b[128:]), 1e9))
	h.errors = int64(min(low64(b[160:]), 1e15))
	var w []string
	for bit, text := range map[int]string{0: "spare space is running out", 2: "it has become unreliable", 3: "it is now read-only", 4: "its power-loss protection failed"} {
		if b[0]&(1<<bit) != 0 { // bit 1 is temperature, which has its own alert
			w = append(w, text)
		}
	}
	if len(w) > 1 {
		h.failing = "it reports several serious faults"
	} else if len(w) == 1 {
		h.failing = w[0]
	}
	return h, true
}

// parseATA reads the 512-byte SMART table of a SATA drive. Most attributes have no standard
// meaning, so only those known for the brand are used.
func parseATA(model string, failing bool, b []byte) (driveHealth, bool) {
	h := unknownHealth()
	if failing {
		h.failing = "it predicts its own failure"
	}
	var sum byte
	for _, c := range b {
		sum += c
	}
	if len(b) != 512 || sum != 0 || b[2] == 0 { // the table ends with a checksum
		return h, failing
	}
	m := strings.ToUpper(model)
	lifeID := byte(0)
	switch {
	case strings.HasPrefix(m, "KINGSTON"):
		lifeID = 231
	case strings.HasPrefix(m, "SAMSUNG"):
		lifeID = 177
	case strings.HasPrefix(m, "CT") || strings.HasPrefix(m, "CRUCIAL") || strings.HasPrefix(m, "MICRON"):
		lifeID = 202
	case strings.HasPrefix(m, "INTEL"):
		lifeID = 233
	}
	for i := 2; i+12 <= 362; i += 12 {
		id, value := b[i], int(b[i+3])
		raw := int64(binary.LittleEndian.Uint32(b[i+5:]))
		switch {
		case id == 0:
		case id == lifeID && value <= 100:
			h.life = value
		case id == 9:
			h.hours = raw
		case id == 194 && raw&0xff > 0 && raw&0xff < 120:
			h.temp = int(raw & 0xff)
		case id == 241 && strings.HasPrefix(m, "KINGSTON"): // GiB
			h.written = float64(raw) * (1 << 30) / 1e12
		case id == 5 || id == 187 || id == 197 || id == 198:
			h.errors = max(h.errors, 0) + raw
		}
	}
	return h, true
}

func (h driveHealth) verdict() string {
	switch {
	case h.failing != "":
		return "🔴 Failing: " + h.failing + ". Back up now"
	case h.life >= 0 && h.life <= 10:
		return "🔴 Nearly worn out. Replace it soon"
	case h.errors > 0:
		return "🟠 Has recorded errors. Keep a backup"
	case h.life >= 0 && h.life <= 20:
		return "🟠 Getting worn. Plan a replacement"
	case h.life < 0 && h.errors < 0:
		return "⚪ Doesn't say enough to judge"
	}
	return "🟢 Good"
}

func (h driveHealth) text(model string) string {
	out := "💽 " + model + "\n" + h.verdict()
	add := func(ok bool, format string, v ...any) {
		if ok {
			out += "\n" + fmt.Sprintf(format, v...)
		}
	}
	add(h.life >= 0, "Life left: %d%%", h.life)
	add(h.errors >= 0, "Errors: %d", h.errors)
	add(h.temp >= 0, "Temperature: %d°C", h.temp)
	add(h.written >= 0, "Written: %.1f TB", h.written)
	add(h.hours >= 0, "Powered on: %d hours", h.hours)
	return out
}

// healthMemory is what was already reported for a drive, so each problem is told once.
type healthMemory struct {
	Seen    bool      `json:"seen"`
	Errors  int64     `json:"errors"`
	Life    int       `json:"life"` // lowest limit already reported
	Failing string    `json:"failing"`
	Last    time.Time `json:"last"`
}

// news compares a drive with what was reported before, and returns only what is new.
func (m *healthMemory) news(model string, h driveHealth, now time.Time) (out []string) {
	if !m.Seen {
		m.Seen, m.Life = true, 101
	}
	m.Last = now
	if h.failing != "" && h.failing != m.Failing {
		out = append(out, "🔴 "+model+" is failing: "+h.failing+". Back up your files now.")
	}
	m.Failing = h.failing
	if h.errors > m.Errors {
		out = append(out, fmt.Sprintf("🟠 %s recorded new errors: %d (%d in total). Make sure you have a backup.", model, h.errors-m.Errors, h.errors))
	}
	if h.errors >= 0 {
		m.Errors = h.errors
	}
	for _, limit := range []int{5, 10, 20} {
		if h.life >= 0 && h.life <= limit && m.Life > limit {
			m.Life = limit
			out = append(out, fmt.Sprintf("🟠 %s has %d%% of its life left. Plan a replacement.", model, h.life))
			break
		}
	}
	return out
}
