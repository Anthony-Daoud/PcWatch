package main

import (
	"math"
	"testing"
	"time"
)

func TestTicks(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02 15:04", s, time.Local); return v }
	got := ""
	for _, k := range timeTicks(at("2026-12-30 21:10"), at("2026-12-31 01:05"), 8) {
		got += k.label + "|"
	}
	if got != "30 Dec, 21:30|22:00|22:30|23:00|23:30|31 Dec, 00:00|00:30|01:00|" {
		t.Error(got)
	}
	for _, d := range []time.Duration{time.Second, time.Minute, time.Hour, 50 * time.Hour} {
		if n := len(timeTicks(at("2026-12-30 21:10"), at("2026-12-30 21:10").Add(d), 8)); n > 9 {
			t.Error(d, n)
		}
	}
}

func TestScaleAndNearest(t *testing.T) {
	c := chart{unit: "°C", series: []series{{v: []float64{38, math.NaN(), 74}}}}
	if c.scale(); c.lo != 30 || c.hi != 80 {
		t.Error(c.lo, c.hi)
	}
	c = chart{unit: "°C"}
	if c.scale(); c.hi <= c.lo {
		t.Error("empty chart")
	}
	xs := []float64{10, 20, 30}
	for x, want := range map[float64]int{-5: 0, 14: 0, 16: 1, 26: 2, 99: 2} {
		if nearest(xs, x) != want {
			t.Error(x, nearest(xs, x))
		}
	}
	if nearest(nil, 1) != -1 {
		t.Error("empty")
	}
}
