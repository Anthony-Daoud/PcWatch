package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"pcwatch/internal/link"
)

const (
	keepSessions = 365 * 24 * time.Hour
	keepAlerts   = 300
	sessionGap   = time.Minute // a game that restarts itself stays in one session
)

// recorder saves the readings behind the charts, one small file per game session.
type recorder struct {
	dir  string
	open map[string]*openSession
}

type openSession struct {
	path string
	seen time.Time
}

func (r *recorder) add(titles []string, s sample, temps []link.Temp, driver string, now time.Time) error {
	if r.open == nil {
		r.open = map[string]*openSession{}
	}
	for t, o := range r.open {
		if now.Sub(o.seen) > sessionGap && !contains(titles, t) {
			delete(r.open, t)
		}
	}
	rd := link.Reading{T: now, CPU: link.Percent(s.cpu), GPU: link.Unknown, GPUTemp: link.Unknown, RAM: s.ramUsed, VRAM: s.vramUsed}
	if s.hasGPU {
		rd.GPU, rd.GPUTemp = link.Percent(s.gpu), link.Celsius(s.temp)
	}
	rd.FPS, rd.Low, rd.GPUWatts, rd.CPUWatts, rd.MilliVolts = s.fps, s.low, s.gpuWatts, s.cpuWatts, s.milliVolts
	var names []string
	for i := range rd.Temps {
		rd.Temps[i] = link.Unknown
		if i < len(temps) {
			rd.Temps[i] = link.Celsius(float64(temps[i].C))
			names = append(names, temps[i].Name)
		}
	}
	for _, t := range titles {
		o := r.open[t]
		if o == nil {
			if err := os.MkdirAll(r.dir, 0o700); err != nil {
				return err
			}
			h := fnv.New32a()
			h.Write([]byte(t))
			p, err := link.Create(r.dir, fmt.Sprintf("%d-%08x", now.Unix(), h.Sum32()),
				link.Header{Game: t, Driver: driver, RAMTotal: s.ramTotal, VRAMTotal: s.vramTotal, Temps: names})
			if err != nil {
				return err
			}
			o = &openSession{path: p}
			r.open[t] = o
		}
		o.seen = now
		if err := link.Append(o.path, rd); err != nil {
			delete(r.open, t) // for example after the charts were cleared: start a new file next time
			return err
		}
	}
	return nil
}

func contains(l []string, s string) bool {
	for _, v := range l {
		if v == s {
			return true
		}
	}
	return false
}

// pruneSessions deletes sessions that are over a year old.
func pruneSessions(dir string, now time.Time) {
	files, _ := filepath.Glob(filepath.Join(dir, "*.pcw"))
	for _, f := range files {
		if fi, err := os.Stat(f); err == nil && now.Sub(fi.ModTime()) > keepSessions {
			os.Remove(f)
		}
	}
}

// ---- alert history, for the window and the marks on the charts ----

func toAlert(text string, at time.Time) link.Alert {
	a := link.Alert{At: at, Text: text}
	first, rest, ok := strings.Cut(text, " ")
	if r, _ := utf8.DecodeRuneInString(first); ok && r >= 0x2000 { // the emoji
		a.Text = strings.TrimSpace(rest)
		a.Trouble = strings.Contains("🖥 ❌ 💥 ⚠️ 🌡 🔥 💽 🟠 🚨", first) || strings.Contains(rest, "is failing")
	}
	return a
}

func addAlert(list []link.Alert, a link.Alert) []link.Alert {
	list = append(list, a)
	if n := len(list) - keepAlerts; n > 0 {
		list = append([]link.Alert(nil), list[n:]...)
	}
	return list
}

// games joins play time, stats and saved sessions into one list, last played first.
func gameList(p perfBook, h history, sessions []link.Info, now time.Time) []link.Game {
	by := map[string]*link.Game{}
	get := func(t string) *link.Game {
		if by[t] == nil {
			by[t] = &link.Game{Title: t, Sessions: []link.Info{}}
		}
		return by[t]
	}
	from := day(now.AddDate(0, 0, -29))
	for d, games := range h {
		at, _ := time.ParseInLocation("2006-01-02", d, time.Local)
		for t, secs := range games {
			g := get(t)
			if d >= from {
				g.Hours30 += secs / 3600
			}
			if at.After(g.Last) {
				g.Last = at
			}
		}
	}
	for t, s := range p {
		g := get(t)
		g.Limit = s.limit()
		if s.Last.After(g.Last) {
			g.Last = s.Last
		}
	}
	for _, s := range sessions {
		g := get(s.Game)
		g.Sessions = append(g.Sessions, s)
		if s.End.After(g.Last) {
			g.Last = s.End
		}
	}
	out := make([]link.Game, 0, len(by))
	for _, g := range by {
		out = append(out, *g)
	}
	sortGames(out)
	return out
}

func sortGames(g []link.Game) {
	sort.Slice(g, func(i, j int) bool {
		if !g[i].Last.Equal(g[j].Last) {
			return g[i].Last.After(g[j].Last)
		}
		return g[i].Title < g[j].Title
	})
}

// ---- settings the window may show and change ----

func settingsOf(c Config) (s link.Settings) {
	b, _ := json.Marshal(c)
	_ = json.Unmarshal(b, &s) // same names, and Settings has no field for the secrets
	return s
}

func applySettings(c Config, change []byte) (Config, error) {
	var s link.Settings
	d := json.NewDecoder(bytes.NewReader(change))
	d.DisallowUnknownFields()
	if err := d.Decode(&s); err != nil {
		return c, err
	}
	if err := s.Check(); err != nil {
		return c, err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return c, err
	}
	n := c
	n.GameFolders, n.Games = nil, nil
	if err := json.Unmarshal(b, &n); err != nil {
		return c, err
	}
	return n, nil
}
