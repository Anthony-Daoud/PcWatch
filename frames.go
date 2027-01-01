package main

import (
	"slices"
	"sync"
)

// frameMeter counts the frames that programs hand to Windows. Times are in units of 100 ns.
type frameMeter struct {
	mu   sync.Mutex
	list map[stream]*frames
}

// stream is one window of one program. DirectX reports frames itself; for Vulkan and OpenGL only
// Windows' graphics kernel does, and it also repeats the DirectX ones.
type stream struct {
	pid    uint32
	kernel bool
	id     uint64
}

type frames struct {
	first, last int64
	gaps        []int64
}

const (
	maxStreams = 64
	maxGaps    = 20000 // 10 seconds at 2000 FPS
	longGap    = 2e7   // over 2 seconds without a frame is a loading screen, not a slow frame
)

func (m *frameMeter) add(s stream, t int64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.list == nil {
		m.list = map[stream]*frames{}
	}
	f := m.list[s]
	if f == nil {
		if len(m.list) < maxStreams {
			m.list[s] = &frames{first: t, last: t}
		}
		return
	}
	if gap := t - f.last; gap > 0 && len(f.gaps) < maxGaps {
		if gap < longGap {
			f.gaps = append(f.gaps, gap)
		}
		f.last = t
	}
}

// take returns the average FPS and the 1% low of a game since the last reset. 1% low is the FPS
// that 99 of 100 frames reach, so it shows stutter that an average hides. 0 means unknown.
func (m *frameMeter) take(pids []uint32) (fps, low float64) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *frames
	kernel := true
	for s, f := range m.list {
		if !slices.Contains(pids, s.pid) || len(f.gaps) < 10 {
			continue
		}
		if best == nil || (kernel && !s.kernel) || (kernel == s.kernel && len(f.gaps) > len(best.gaps)) {
			best, kernel = f, s.kernel
		}
	}
	if best == nil {
		return 0, 0
	}
	sorted := slices.Clone(best.gaps)
	slices.Sort(sorted)
	sum := int64(0)
	for _, g := range sorted {
		sum += g
	}
	return 1e7 * float64(len(sorted)) / float64(sum), 1e7 / float64(sorted[(len(sorted)*99+99)/100-1])
}

func (m *frameMeter) reset() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for s, f := range m.list {
		if len(f.gaps) == 0 {
			delete(m.list, s) // closed
			continue
		}
		f.first, f.gaps = f.last, f.gaps[:0]
	}
}

func (m *frameMeter) clear() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.list = nil
}
