package main

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// ---- temperatures ----

type heatTracker map[string]bool // device -> currently reported as hot

// check reports a device once when it reaches the limit and once when it is 10 degrees below it.
func (h heatTracker) check(name string, temp, limit int) string {
	switch {
	case limit <= 0:
	case !h[name] && temp >= limit:
		h[name] = true
		return fmt.Sprintf("🌡 %s is hot: %d°C (limit %d°C)", name, temp, limit)
	case h[name] && temp <= limit-10:
		delete(h, name)
		return fmt.Sprintf("❄️ %s cooled down to %d°C", name, temp)
	}
	return ""
}

// ---- finished downloads ----

type fileInfo struct {
	size  int64
	mtime time.Time
}

type downloadTracker struct {
	prev map[string]fileInfo
	done map[string]bool
	dirs map[string]bool // folders seen at the last look
}

var partSuffixes = []string{".crdownload", ".part", ".partial", ".download", ".opdownload", ".!ut", ".!qb", ".aria2", ".tmp"}

func isPart(name string) bool {
	n := strings.ToLower(name)
	for _, s := range partSuffixes {
		if strings.HasSuffix(n, s) {
			return true
		}
	}
	return false
}

// dirOf works for Windows paths on any system.
func dirOf(p string) string { return p[:max(strings.LastIndexAny(p, `\/`), 0)] }

// update takes the folders that could be read and their files (path -> info), and returns the paths that just
// finished: big enough, unchanged since the last look, and not open for writing any more.
func (d *downloadTracker) update(dirs []string, now map[string]fileInfo, minSize int64, writable func(string) bool) (finished []string) {
	if d.done == nil {
		d.done = map[string]bool{}
	}
	// A file that disappeared while an identical one appeared was renamed or moved, not downloaded.
	gone := map[fileInfo]bool{}
	for p, f := range d.prev {
		if _, ok := now[p]; !ok {
			if d.done[p] {
				gone[f] = true
			}
			delete(d.done, p)
		}
	}
	current := map[string]bool{}
	for _, dir := range dirs {
		current[dir] = true
	}
	for p, f := range now {
		old, known := d.prev[p]
		switch {
		// A folder that just appeared, for example when its user signs in, is full of old files.
		case !d.dirs[dirOf(p)] || (!known && gone[f]):
			if !isPart(p) {
				d.done[p] = true
			}
		case d.done[p] || isPart(p) || f.size < minSize || !known || old != f:
		case hasPart(now, p) || writable(p):
		default:
			d.done[p] = true
			finished = append(finished, p)
		}
	}
	d.prev, d.dirs = now, current
	sort.Strings(finished)
	return finished
}

func hasPart(files map[string]fileInfo, p string) bool {
	for _, s := range partSuffixes {
		if _, ok := files[p+s]; ok {
			return true
		}
	}
	return false
}

// ---- weekly summary ----

type counters map[string]map[string]int // day -> kind -> events

func (c counters) add(kind string, now time.Time) {
	if kind == "" {
		return
	}
	k := day(now)
	if c[k] == nil {
		c[k] = map[string]int{}
		oldest := day(now.AddDate(0, 0, -historyDays))
		for old := range c {
			if old < oldest {
				delete(c, old)
			}
		}
	}
	c[k][kind]++
}

// eventKind groups the rate-limit keys of describeEvent for the summary.
func eventKind(key string) string {
	switch {
	case strings.HasPrefix(key, "app"):
		return "App crashes"
	case key == "gpu":
		return "Graphics driver errors"
	case key == "power41":
		return "Blue screens or unexpected shutdowns"
	case strings.HasPrefix(key, "login"):
		return "Wrong password attempts"
	case key == "bsod" || key == "":
		return "" // always comes with a power41
	}
	return "Disk or hardware errors"
}

// lastSummaryTime is the latest Sunday 20:00 that has passed.
func lastSummaryTime(now time.Time) time.Time {
	t := time.Date(now.Year(), now.Month(), now.Day(), 20, 0, 0, 0, now.Location())
	t = t.AddDate(0, 0, -int(now.Weekday()))
	if t.After(now) {
		t = t.AddDate(0, 0, -7)
	}
	return t
}

func weekSummary(h history, c counters, before map[string]uint64, drives []drive, now time.Time) string {
	out := "🗓 Your week\n" + h.report(7, now) + "\n"
	from, sum := day(now.AddDate(0, 0, -6)), map[string]int{}
	for d, kinds := range c {
		if d >= from {
			for k, n := range kinds {
				sum[k] += n
			}
		}
	}
	kinds := make([]string, 0, len(sum))
	for k := range sum {
		kinds = append(kinds, k)
	}
	sort.Strings(kinds)
	for _, k := range kinds {
		out += fmt.Sprintf("\n⚠️ %s: %d", k, sum[k])
	}
	if len(kinds) == 0 {
		out += "\n✅ No errors or crashes"
	}
	for _, d := range drives {
		out += fmt.Sprintf("\n💽 %s %s free", d.root[:2], sizeText(d.free))
		if b, ok := before[d.root]; ok && max(b, d.free)-min(b, d.free) >= 100<<20 { // smaller changes are noise
			if d.free < b {
				out += ", " + sizeText(b-d.free) + " less than at the last summary"
			} else {
				out += ", " + sizeText(d.free-b) + " more than at the last summary"
			}
		}
	}
	return out
}

type drive struct {
	root        string
	free, total uint64
}

// ---- /kill ----

type target struct {
	pid uint32
	exe string
}

// findKill picks the processes meant by a program name or a game title. When nothing
// matches exactly, it returns close names instead of guessing.
func findKill(query string, procs []target, title func(exe string) string, self, winDir string) (hits []target, near []string, err error) {
	q := strings.ToLower(trimExe(strings.TrimSpace(query)))
	if q == "" {
		return nil, nil, fmt.Errorf("say what to close, e.g. /kill chrome")
	}
	protected := false
	close := map[string]bool{}
	for _, p := range procs {
		name, t := trimExe(baseName(p.exe)), title(p.exe)
		exact := strings.ToLower(name) == q || (t != "" && strings.ToLower(t) == q)
		if under(p.exe, winDir) || norm(p.exe) == norm(self) {
			protected = protected || exact
			continue // closing parts of Windows can crash the PC
		}
		if exact {
			hits = append(hits, p)
		} else if len(q) >= 3 && (strings.Contains(strings.ToLower(name), q) || strings.Contains(strings.ToLower(t), q)) {
			if t != "" {
				name = t
			}
			close[name] = true
		}
	}
	if len(hits) == 0 && protected {
		return nil, nil, fmt.Errorf("%s is part of Windows or PCWatch, so I won't close it", trimExe(strings.TrimSpace(query)))
	}
	for n := range close {
		near = append(near, n)
	}
	sort.Strings(near)
	return hits, near[:min(len(near), 5)], nil
}
