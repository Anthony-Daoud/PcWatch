package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func fill(n int, s sample) *gamePerf {
	b := perfBook{}
	for i := 0; i < n; i++ {
		b.add([]string{"G"}, s, time.Now())
	}
	return b["G"]
}

func TestPerfText(t *testing.T) {
	b := perfBook{}
	t0 := time.Now()
	s := sample{cpu: 40, ramUsed: 10, ramTotal: 16, hasGPU: true, gpu: 90, temp: 60, vramUsed: 6, vramTotal: 8}
	for i := 0; i < 60; i++ {
		b.add([]string{"No Man's Sky"}, s, t0)
		b.add([]string{"No Man's Sky"}, sample{cpu: 60, ramUsed: 12, ramTotal: 16, hasGPU: true, gpu: 98, temp: 70, vramUsed: 7, vramTotal: 8}, t0)
	}
	b.add([]string{"Hades"}, s, t0.Add(-time.Hour))
	j, _ := json.Marshal(b) // must survive a restart
	b = perfBook{}
	json.Unmarshal(j, &b)
	want := "📈 No Man's Sky (measured for 1 h 00 min)\nGPU: avg 94%, peak 98%\nGPU temp: avg 65°C, peak 70°C\n" +
		"VRAM: avg 6.5 GB, peak 7.0 of 8.0 GB\nCPU: avg 50%, peak 60%\nRAM: avg 11.0 GB, peak 12.0 of 16.0 GB\nLikely limit: GPU (busy almost all the time)"
	if got := b.report("no man's sky"); got != want {
		t.Errorf("got:\n%s", got)
	}
	if got := b.report(""); !strings.HasPrefix(got, want) || !strings.Contains(got, "Other games: Hades") {
		t.Errorf("last played first: %s", got)
	}
	if got := b.report("had"); !strings.Contains(got, "Hades (measured") || !strings.Contains(got, "play a bit longer") {
		t.Error(got)
	}
	if got := b.report("doom"); !strings.Contains(got, "No stats for") || !strings.Contains(got, "Hades") {
		t.Error(got)
	}
	if got := (perfBook{}).report(""); !strings.Contains(got, "No game stats yet") {
		t.Error(got)
	}
}

func TestLikelyLimit(t *testing.T) {
	for want, s := range map[string]sample{
		"VRAM (almost full at its peak) and GPU": {cpu: 30, ramUsed: 8, ramTotal: 16, hasGPU: true, gpu: 97, vramUsed: 7.8, vramTotal: 8},
		"RAM (almost full at its peak)":          {cpu: 30, ramUsed: 15.5, ramTotal: 16, hasGPU: true, gpu: 80, vramUsed: 4, vramTotal: 8},
		"CPU (busy":                              {cpu: 95, ramUsed: 8, ramTotal: 16, hasGPU: true, gpu: 50, vramUsed: 4, vramTotal: 8},
		"not the GPU":                            {cpu: 30, ramUsed: 8, ramTotal: 16, hasGPU: true, gpu: 50, vramUsed: 4, vramTotal: 8},
		"nothing clear":                          {cpu: 30, ramUsed: 8, ramTotal: 16, hasGPU: true, gpu: 80, vramUsed: 4, vramTotal: 8},
		"unknown without NVIDIA":                 {cpu: 30, ramUsed: 8, ramTotal: 16},
	} {
		if got := fill(perfMinimum, s).limit(); !strings.HasPrefix(got, want) {
			t.Errorf("got %q want %q", got, want)
		}
	}
	if got := fill(5, sample{cpu: 30, ramTotal: 16}).text("G"); strings.Contains(got, "GPU:") {
		t.Error("no GPU readings must not show as 0%:", got)
	}
}

func TestPerfStaysSmall(t *testing.T) {
	b := perfBook{}
	t0 := time.Now()
	for i := 0; i < 1000; i++ {
		b.add([]string{fmt.Sprintf("Game %d", i)}, sample{cpu: 1}, t0.Add(time.Duration(i)*time.Second))
	}
	if len(b) != perfMaxGames || b["Game 999"] == nil || b["Game 0"] != nil {
		t.Error(len(b))
	}
}

func TestPerfCommand(t *testing.T) {
	r := newRig(t)
	asked := ""
	r.b.act.Perf = func(g string) string { asked = g; return "PERF" }
	r.want(r.say("/perf Elden Ring"), "Send your password")
	r.want(r.say(goodPW), "PERF")
	if asked != "Elden Ring" {
		t.Error(asked)
	}
}
