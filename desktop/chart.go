package main

import (
	"fmt"
	"math"
	"time"
)

type color = uint32 // 0xAARRGGBB

const (
	cPage    color = 0xff0b0b0b
	cCard    color = 0xff191919
	cHover   color = 0xff262626
	cInk     color = 0xffefefef
	cInk2    color = 0xff9c9c9c
	cGrid    color = 0xff303030
	cAxis    color = 0xff474747
	cAccent  color = 0xff338ced
	cGood    color = 0xff0aac23
	cWarn    color = 0xfffbb315
	cBad     color = 0xffdc3c3d
	cGPU     color = 0xff338ced // colors belong to a part, on every chart
	cCPU     color = 0xffe76624
	cVRAM    color = 0xff00a888
	cRAM     color = 0xffd28e05
	cDriveA  color = 0xffe24d8b
	cDriveB  color = 0xff0aac23
	cOverlay color = 0xf0262626
)

type series struct {
	name string
	col  color
	v    []float64 // NaN where unknown
}

type tick struct {
	x     float64
	label string
}

type mark struct {
	x    float64
	text string
}

type chart struct {
	title    string
	unit     string // "%" or "°C"
	lo, hi   float64
	x        []float64
	breaks   float64 // a gap longer than this isn't bridged
	series   []series
	ticks    []tick
	marks    []mark
	dots     bool
	pointTag func(i int) string
	empty    string // shown instead of a chart without data
	// Charts that share a time axis follow the mouse together: these span all of them.
	top, bottom float64
}

// scale picks a round range that holds all values.
func (c *chart) scale() {
	if c.unit == "%" {
		c.lo, c.hi = 0, 100
		return
	}
	lo, hi := math.Inf(1), math.Inf(-1)
	for _, s := range c.series {
		for _, v := range s.v {
			if !math.IsNaN(v) {
				lo, hi = min(lo, v), max(hi, v)
			}
		}
	}
	if lo > hi {
		lo, hi = 20, 80
	}
	if c.unit == "" || c.unit == " W" { // amounts start at zero
		c.lo = 0
		st := niceStep(hi * 1.05)
		c.hi = math.Ceil(hi*1.05/st) * st
		return
	}
	if c.unit == " mV" {
		c.lo, c.hi = math.Floor((lo-10)/50)*50, math.Ceil((hi+10)/50)*50
		return
	}
	c.lo = math.Floor((lo-3)/10) * 10
	c.hi = math.Ceil((hi+3)/10) * 10
	if c.hi-c.lo < 20 {
		c.hi = c.lo + 20
	}
}

func (c *chart) step() float64 {
	if c.unit == "%" {
		return 25
	}
	return niceStep(c.hi - c.lo)
}

// niceStep gives three to six round steps for a range.
func niceStep(d float64) float64 {
	for _, s := range []float64{5, 10, 20, 25, 50, 100, 200, 250, 500, 1000} {
		if d/s <= 5.5 {
			return s
		}
	}
	return math.Ceil(d / 5)
}

func b2f(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

// nearest finds the reading closest to x.
func nearest(xs []float64, x float64) int {
	if len(xs) == 0 {
		return -1
	}
	lo, hi := 0, len(xs)-1
	for lo < hi {
		m := (lo + hi) / 2
		if xs[m] < x {
			lo = m + 1
		} else {
			hi = m
		}
	}
	if lo > 0 && x-xs[lo-1] < xs[lo]-x {
		lo--
	}
	return lo
}

// timeTicks puts at most n labels on round clock times. The first one, and midnight, show the date.
func timeTicks(from, to time.Time, n int) []tick {
	var step time.Duration
	for _, s := range []time.Duration{10 * time.Second, 30 * time.Second, time.Minute, 2 * time.Minute, 5 * time.Minute, 10 * time.Minute, 15 * time.Minute,
		30 * time.Minute, time.Hour, 2 * time.Hour, 3 * time.Hour, 6 * time.Hour, 12 * time.Hour, 24 * time.Hour} {
		if step = s; int(to.Sub(from)/s) <= n {
			break
		}
	}
	y, m, d := from.Date()
	t := time.Date(y, m, d, 0, 0, 0, 0, from.Location())
	t = t.Add(from.Sub(t).Truncate(step))
	var out []tick
	last := ""
	for ; !t.After(to); t = t.Add(step) {
		if t.Before(from) {
			continue
		}
		l := t.Format("15:04")
		if step < time.Minute {
			l = t.Format("15:04:05")
		}
		if d := t.Format("2 Jan"); d != last {
			l, last = d+", "+l, d
		}
		out = append(out, tick{float64(t.Unix()), l})
	}
	return out
}

func duration(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 1:
		return "under a minute"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}
