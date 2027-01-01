package main

import (
	"math"
	"strings"
	"testing"
	"time"
)

func TestFrameMeter(t *testing.T) {
	var m frameMeter
	feed := func(s stream, n int, gap int64) {
		for i := 0; i < n; i++ {
			m.add(s, 1000+int64(i)*gap)
		}
	}
	game := stream{pid: 7, id: 1}
	feed(game, 601, 166667)                         // 60 FPS
	feed(stream{pid: 7, kernel: true}, 1200, 83333) // the same frames and more, seen by the kernel
	feed(stream{pid: 7, id: 2}, 50, 166667)         // a small overlay window
	feed(stream{pid: 9, id: 1}, 900, 69444)         // another program
	if fps, low := m.take([]uint32{7}); math.Abs(fps-60) > 0.1 || math.Abs(low-60) > 0.1 {
		t.Error(fps, low)
	}
	if fps, _ := m.take([]uint32{8}); fps != 0 {
		t.Error("unknown program has FPS", fps)
	}
	m.clear()
	feed(stream{pid: 7, kernel: true}, 601, 100000) // Vulkan: only the kernel sees it
	if fps, _ := m.take([]uint32{7}); math.Abs(fps-100) > 0.1 {
		t.Error(fps)
	}
	m.clear()
	now := int64(0)
	for i := 0; i < 1000; i++ { // 100 FPS with 2 of 100 frames taking 50 ms
		now += 100000
		if i%50 == 0 {
			now += 400000
		}
		m.add(game, now)
	}
	if fps, low := m.take([]uint32{7}); fps < 90 || fps > 95 || math.Abs(low-20) > 0.1 {
		t.Error("stutter must show in the 1% low:", fps, low)
	}
	m.reset()
	m.add(game, now+3e7) // a loading screen
	for i := int64(1); i < 50; i++ {
		m.add(game, now+3e7+i*100000)
	}
	if fps, _ := m.take([]uint32{7}); math.Abs(fps-100) > 0.1 {
		t.Error("loading counted as slow frames:", fps)
	}
	m.reset()
	m.reset()
	if len(m.list) != 0 {
		t.Error("closed windows stay")
	}
	for i := uint64(0); i < 500; i++ {
		m.add(stream{pid: 1, id: i}, 1)
	}
	if len(m.list) > maxStreams {
		t.Error(len(m.list))
	}
}

func TestPowerAndFPSText(t *testing.T) {
	b := perfBook{}
	s := sample{cpu: 40, ramUsed: 10, ramTotal: 16, hasGPU: true, gpu: 90, temp: 60, vramUsed: 6, vramTotal: 8, fps: 72, low: 51, gpuWatts: 140, cpuWatts: 48, milliVolts: 1025}
	b.add([]string{"G"}, s, time.Now())
	s.fps, s.low = 0, 0 // a loading screen has no FPS, and must not count as zero
	b.add([]string{"G"}, s, time.Now())
	got := b.report("g")
	for _, want := range []string{"FPS: avg 72, 1% low 51", "GPU power: avg 140 W, peak 140 W, 1025 mV", "CPU power: avg 48 W, peak 48 W"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	b = perfBook{}
	b.add([]string{"G"}, sample{cpu: 40}, time.Now())
	if got := b.report("g"); strings.Contains(got, "FPS") || strings.Contains(got, "power") {
		t.Error("unknown values shown:", got)
	}
}
