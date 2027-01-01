package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

const (
	perfInterval = 10 * time.Second
	perfMinimum  = 600 // seconds played before naming a likely limit
	perfMaxGames = 200
)

// stat keeps an average and a peak without storing the samples.
type stat struct {
	N    int     `json:"n"`
	Sum  float64 `json:"sum"`
	Peak float64 `json:"peak"`
}

func (s *stat) add(v float64) {
	if s.N == 0 || v > s.Peak {
		s.Peak = v
	}
	s.N++
	s.Sum += v
}

func (s stat) avg() float64 {
	if s.N == 0 {
		return 0
	}
	return s.Sum / float64(s.N)
}

// sample is one look at the PC. Without an NVIDIA card hasGPU is false.
type sample struct {
	cpu                 float64
	ramUsed, ramTotal   float64 // GB
	hasGPU              bool
	gpu, temp           float64
	vramUsed, vramTotal float64 // GB
	fps, low            float64 // these and the next are 0 when unknown
	gpuWatts, cpuWatts  float64
	milliVolts          float64 // graphics core
}

type gamePerf struct {
	Last      time.Time `json:"last"`
	Secs      float64   `json:"secs"`
	CPU       stat      `json:"cpu"`
	RAM       stat      `json:"ram"`
	GPU       stat      `json:"gpu"`
	Temp      stat      `json:"temp"`
	VRAM      stat      `json:"vram"`
	FPS       stat      `json:"fps"`
	Low       stat      `json:"low"`
	GPUWatts  stat      `json:"gpu_watts"`
	CPUWatts  stat      `json:"cpu_watts"`
	Volts     stat      `json:"millivolts"`
	RAMTotal  float64   `json:"ram_total"`
	VRAMTotal float64   `json:"vram_total"`
}

type perfBook map[string]*gamePerf

func (b perfBook) add(titles []string, s sample, now time.Time) {
	for _, t := range titles {
		g := b[t]
		if g == nil {
			if len(b) >= perfMaxGames {
				delete(b, b.names()[len(b)-1]) // the one not played for longest
			}
			g = &gamePerf{}
			b[t] = g
		}
		if g.Secs == 0 {
			g.Secs = float64(g.CPU.N) * 30 // from a version that took a reading every 30 seconds
		}
		g.Last = now
		g.Secs += perfInterval.Seconds()
		g.CPU.add(s.cpu)
		g.RAM.add(s.ramUsed)
		g.RAMTotal = s.ramTotal
		for v, to := range map[*stat]float64{&g.FPS: s.fps, &g.Low: s.low, &g.GPUWatts: s.gpuWatts, &g.CPUWatts: s.cpuWatts, &g.Volts: s.milliVolts} {
			if to > 0 {
				v.add(to)
			}
		}
		if s.hasGPU {
			g.GPU.add(s.gpu)
			g.Temp.add(s.temp)
			g.VRAM.add(s.vramUsed)
			g.VRAMTotal = s.vramTotal
		}
	}
}

// names lists the games, last played first.
func (b perfBook) names() []string {
	out := make([]string, 0, len(b))
	for n := range b {
		out = append(out, n)
	}
	sort.Slice(out, func(i, j int) bool {
		if !b[out[i]].Last.Equal(b[out[j]].Last) {
			return b[out[i]].Last.After(b[out[j]].Last)
		}
		return out[i] < out[j]
	})
	return out
}

// report describes one game: the one asked for, or the last one played.
func (b perfBook) report(query string) string {
	names := b.names()
	if len(names) == 0 {
		return "No game stats yet. They are collected while a game is open, so play for a few minutes first."
	}
	pick, others := "", []string{}
	q := strings.ToLower(strings.TrimSpace(query))
	for _, n := range names {
		if l := strings.ToLower(n); pick == "" && (q == "" || l == q) {
			pick = n
		} else if q == "" || strings.Contains(l, q) {
			others = append(others, n)
		}
	}
	if pick == "" && len(others) == 1 { // part of one name is clear enough
		pick, others = others[0], nil
	}
	if pick == "" {
		if len(others) == 0 {
			others = names
		}
		return "No stats for \"" + query + "\". Games with stats: " + strings.Join(others[:min(len(others), 15)], ", ")
	}
	out := b[pick].text(pick)
	if q == "" && len(others) > 0 {
		out += "\n\nOther games: " + strings.Join(others[:min(len(others), 15)], ", ") + "\nSend /perf and a name to see one."
	}
	return out
}

func (g *gamePerf) text(title string) string {
	pct := func(s stat) string { return fmt.Sprintf("avg %.0f%%, peak %.0f%%", s.avg(), s.Peak) }
	size := func(s stat, total float64) string {
		return fmt.Sprintf("avg %.1f GB, peak %.1f of %.1f GB", s.avg(), s.Peak, total)
	}
	out := fmt.Sprintf("📈 %s (measured for %s)", title, humanDur(time.Duration(g.Secs)*time.Second))
	if g.FPS.N > 0 {
		out += fmt.Sprintf("\nFPS: avg %.0f, 1%% low %.0f", g.FPS.avg(), g.Low.avg())
	}
	if g.GPU.N > 0 {
		out += "\nGPU: " + pct(g.GPU) +
			fmt.Sprintf("\nGPU temp: avg %.0f°C, peak %.0f°C", g.Temp.avg(), g.Temp.Peak) +
			"\nVRAM: " + size(g.VRAM, g.VRAMTotal)
	}
	watts := func(s stat) string { return fmt.Sprintf("avg %.0f W, peak %.0f W", s.avg(), s.Peak) }
	if g.GPUWatts.N > 0 {
		out += "\nGPU power: " + watts(g.GPUWatts)
		if g.Volts.N > 0 {
			out += fmt.Sprintf(", %.0f mV", g.Volts.avg())
		}
	}
	if g.CPUWatts.N > 0 {
		out += "\nCPU power: " + watts(g.CPUWatts)
	}
	out += "\nCPU: " + pct(g.CPU) + "\nRAM: " + size(g.RAM, g.RAMTotal)
	return out + "\nLikely limit: " + g.limit()
}

// limit names the part that probably holds the game back. Whole-CPU load can't show a single
// busy core, so a CPU limit is only ever suggested, never stated.
func (g *gamePerf) limit() string {
	if g.Secs < perfMinimum {
		return "play a bit longer first (needs 10 minutes)"
	}
	var p []string
	if g.VRAMTotal > 0 && g.VRAM.Peak >= 0.95*g.VRAMTotal {
		p = append(p, "VRAM (almost full at its peak)")
	}
	if g.RAMTotal > 0 && g.RAM.Peak >= 0.92*g.RAMTotal {
		p = append(p, "RAM (almost full at its peak)")
	}
	switch {
	case g.GPU.N > 0 && g.GPU.avg() >= 90:
		p = append(p, "GPU (busy almost all the time)")
	case g.CPU.avg() >= 85:
		p = append(p, "CPU (busy almost all the time)")
	case len(p) > 0:
	case g.GPU.N == 0:
		return "unknown without NVIDIA readings"
	case g.GPU.avg() < 70:
		return "not the GPU. Either an FPS cap or V-Sync, or the CPU"
	default:
		return "nothing clear, the PC is well balanced here"
	}
	return strings.Join(p, " and ")
}
