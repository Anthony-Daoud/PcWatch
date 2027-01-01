package main

import (
	"fmt"
	"math"
	"path/filepath"
	"reflect"
	"strings"
	"time"

	"pcwatch/internal/link"
)

var pages = []string{"Now", "Games", "Drives", "Alerts", "Settings"}

const (
	pNow = iota
	pGames
	pDrives
	pAlerts
	pSettings
)

const side = 170.0

type hit struct {
	x, y, w, h float64
	f          func()
	label      string
}

func (r hit) has(x, y float64) bool { return x >= r.x && x < r.x+r.w && y >= r.y && y < r.y+r.h }

type live struct {
	at time.Time
	n  link.Now
}

type app struct {
	w         *window
	ask       func(link.Request, any) error
	page      int
	mx, my    float64
	hits      []hit
	clipTop   float64 // nothing above this can be clicked
	plots     []hit   // chart areas, which follow the mouse
	lastHover int
	scroll    [5]float64
	height    float64 // of the page, for scrolling
	view      float64
	message   string
	busy      bool

	now      *link.Now
	err      string
	hist     []live
	games    []link.Game
	gameRow  float64
	sel      string // game
	sess     int    // index in the game's sessions; -1 shows all of them
	data     *link.Session
	reads    []link.Reading
	hidden   map[string]bool
	viewing  int // which pair of charts
	drives   *link.Drives
	alerts   []link.Alert
	saved    *link.Settings
	edit     link.Settings
	kick     chan struct{}
	confirm  bool
	wiz      *wizard // open while setting up a bot
	gamesErr string
}

func newApp(ask func(link.Request, any) error) *app {
	return &app{ask: ask, mx: -1, my: -1, lastHover: -1, hidden: map[string]bool{}, kick: make(chan struct{}, 1)}
}

// poll asks the service for what the open page shows, and nothing while minimized.
func (a *app) poll() {
	last := map[int]time.Time{}
	page := -1
	for {
		if a.w.visible() {
			var n link.Now
			err := a.ask(link.Request{Get: "now"}, &n)
			ch := make(chan int, 1)
			a.w.do(func() {
				if a.err = ""; err != nil {
					a.err, a.now = err.Error(), nil
				} else {
					a.now = &n
					a.hist = append(a.hist, live{time.Now(), n})
					if len(a.hist) > 150 {
						a.hist = a.hist[len(a.hist)-150:]
					}
				}
				ch <- a.page
			})
			p := <-ch
			if err == nil && (p != page || time.Since(last[p]) > 20*time.Second) {
				page, last[p] = p, time.Now()
				a.fetch(p)
			}
		}
		select {
		case <-time.After(2 * time.Second):
		case <-a.kick:
		}
	}
}

func (a *app) wake() {
	select {
	case a.kick <- struct{}{}:
	default:
	}
}

func (a *app) fetch(p int) {
	switch p {
	case pGames:
		var g []link.Game
		if a.ask(link.Request{Get: "games"}, &g) == nil {
			a.w.do(func() {
				a.games = g
				if a.sel == "" && len(g) > 0 {
					a.pick(g[0].Title)
				} else {
					a.load()
				}
			})
		}
	case pDrives:
		var d link.Drives
		if a.ask(link.Request{Get: "drives"}, &d) == nil {
			a.w.do(func() { a.drives = &d })
		}
	case pAlerts:
		var l []link.Alert
		if a.ask(link.Request{Get: "alerts"}, &l) == nil {
			a.w.do(func() { a.alerts = l })
		}
	case pSettings:
		var s link.Settings
		if a.ask(link.Request{Get: "settings"}, &s) == nil {
			a.w.do(func() {
				if a.saved == nil || !a.dirty() {
					a.edit = s
				}
				c := s
				a.saved = &c
			})
		}
	}
}

func (a *app) dirty() bool { return a.saved != nil && !reflect.DeepEqual(*a.saved, a.edit) }

func (a *app) game() *link.Game {
	for i := range a.games {
		if a.games[i].Title == a.sel {
			return &a.games[i]
		}
	}
	return nil
}

func (a *app) pick(title string) {
	a.sel, a.sess, a.data, a.reads = title, 0, nil, nil
	a.load()
}

// load gets the readings of the chosen session.
func (a *app) load() {
	g := a.game()
	if g == nil || a.sess < 0 || a.sess >= len(g.Sessions) {
		return
	}
	id := g.Sessions[a.sess].ID
	go func() {
		var s link.Session
		if a.ask(link.Request{Get: "session", ID: id}, &s) != nil {
			return
		}
		r := link.Decode(s.Raw)
		a.w.do(func() {
			if g := a.game(); g != nil && a.sess >= 0 && a.sess < len(g.Sessions) && g.Sessions[a.sess].ID == id {
				a.data, a.reads = &s, r
			}
		})
	}()
}

func (a *app) step(d int) {
	if g := a.game(); g != nil && a.sess >= 0 && a.sess+d >= 0 && a.sess+d < len(g.Sessions) {
		a.sess += d
		a.data, a.reads = nil, nil
		a.load()
	}
}

// ---- input ----

func (a *app) on(x, y, w, h float64, f func()) bool {
	if y < a.clipTop { // scrolled under the header
		y, h = a.clipTop, h-(a.clipTop-y)
	}
	a.hits = append(a.hits, hit{x, y, w, h, f, ""})
	return hit{x, y, w, h, nil, ""}.has(a.mx, a.my)
}

func (a *app) moved() bool {
	for _, p := range a.plots {
		if p.has(a.mx, a.my) {
			a.lastHover = -2
			return true
		}
	}
	now := -1
	for i, r := range a.hits {
		if r.has(a.mx, a.my) {
			now = i
		}
	}
	changed := now != a.lastHover
	a.lastHover = now
	return changed
}

func (a *app) click(x, y float64) {
	for i := len(a.hits) - 1; i >= 0; i-- {
		if a.hits[i].has(x, y) {
			a.hits[i].f()
			return
		}
	}
}

func (a *app) scrollBy(d float64) {
	if a.wiz != nil {
		return
	}
	if a.page == pGames && a.mx < side+210 {
		a.gameRow = max(0, a.gameRow+d)
		return
	}
	a.scroll[a.page] = min(max(a.scroll[a.page]+d, 0), max(a.height-a.view, 0))
}

func (a *app) open(p int) { a.page, a.message, a.confirm = p, "", false; a.wake() }

func (a *app) key(k int) {
	switch {
	case a.wiz != nil:
	case k >= '1' && k <= '5':
		a.open(k - '1')
	case k == 0x25 && a.page == pGames: // left: the session before
		a.step(1)
	case k == 0x27 && a.page == pGames:
		a.step(-1)
	}
}

// ---- drawing ----

func (a *app) draw(c *canvas, w, h float64) {
	a.hits, a.plots, a.clipTop = a.hits[:0], a.plots[:0], 0
	c.rect(0, 0, w, h, cPage)
	if a.wiz != nil {
		a.drawWizard(c, w, h)
		return
	}
	c.rect(0, 0, side, h, cCard)
	c.text("PCWatch", 20, 18, side-30, 28, 19, true, cInk, left)
	for i, p := range pages {
		y := 70 + float64(i)*42
		over := a.on(10, y, side-20, 36, func() { a.open(i) })
		if i == a.page {
			c.round(10, y, side-20, 36, 6, cHover)
			c.round(10, y+9, 3, 18, 1.5, cAccent)
		} else if over {
			c.round(10, y, side-20, 36, 6, 0xff202020)
		}
		col := cInk2
		if i == a.page || over {
			col = cInk
		}
		c.text(p, 26, y, side-40, 36, 14, i == a.page, col, left)
	}
	status, col := "Connecting...", cInk2
	if a.now != nil {
		status, col = "Service is running", cGood
	} else if a.err != "" {
		status, col = "Service not found", cBad
	}
	c.dot(24, h-24, 4, col)
	c.text(status, 36, h-36, side-40, 24, 12, false, cInk2, left)

	x, y, pw := side+24, 20.0, w-side-48
	c.text(pages[a.page], x, y, 300, 32, 22, true, cInk, left)
	y += 46
	y = a.banner(c, x, y, pw)
	if a.page == pSettings && a.dirty() && !a.busy { // above the scrolling part, so it is always in view
		c.round(x, y, pw, 48, 8, 0xff1d2c3f)
		c.text("Not saved yet. Windows will ask for your approval.", x+16, y, pw-240, 48, 13, false, cInk, left)
		a.button(c, "Save", x+pw-116, y+9, 100, true, a.save)
		a.button(c, "Undo", x+pw-206, y+9, 80, false, func() { a.edit = *a.saved })
		y += 62
	}
	a.view = h - y
	c.clip(side, y, w-side, h-y)
	top := y
	a.clipTop = top
	s := min(a.scroll[a.page], max(a.height-a.view, 0))
	if a.page == pGames {
		s = 0
	}
	switch a.page {
	case pNow:
		y = a.drawNow(c, x, y-s, pw)
	case pGames:
		y = a.drawGames(c, x, y, pw, h-y-16)
	case pDrives:
		y = a.drawDrives(c, x, y-s, pw)
	case pAlerts:
		y = a.drawAlerts(c, x, y-s, pw)
	case pSettings:
		y = a.drawSettings(c, x, y-s, pw)
	}
	a.height = y + s - top + 20
	if a.page != pGames && a.height > a.view+1 {
		bar := a.view * a.view / a.height
		c.round(w-8, top+s/a.height*a.view, 4, bar, 2, cAxis)
	}
	c.unclip()
}

// banner offers to install or update the service.
func (a *app) banner(c *canvas, x, y, w float64) float64 {
	text, button := "", ""
	switch {
	case a.message != "":
		text = a.message
	case a.now != nil && link.Newer(a.now.Version, link.Version):
		text = "PCWatch was updated. Close this window and open it again."
	case a.now != nil && a.now.Version != link.Version && hasService():
		text, button = "The PCWatch service is older than this window.", "Update"
	case a.now == nil && a.err != "":
		text, button = "The PCWatch service isn't running, or it's an older version.", "Install or update"
	case !installed():
		text, button = "Keep this window: install it and put PCWatch on your desktop.", "Install"
	}
	if text == "" {
		return y
	}
	if a.busy {
		button = ""
	}
	if !hasService() && button != "" {
		button = ""
	}
	c.round(x, y, w, 48, 8, cHover)
	c.text(text, x+16, y, w-200, 48, 13, false, cInk, left)
	if button != "" {
		a.button(c, button, x+w-166, y+9, 150, true, a.install)
	}
	return y + 62
}

func (a *app) button(c *canvas, label string, x, y, w float64, main bool, f func()) {
	over := a.on(x, y, w, 30, f)
	a.hits[len(a.hits)-1].label = label
	bg, ink := cHover, cInk
	if main {
		bg, ink = 0xff2370cd, 0xffffffff
		if over {
			bg = 0xff257de0
		}
	} else if over {
		bg = 0xff383838
	}
	c.round(x, y, w, 30, 6, bg)
	c.text(label, x, y, w, 30, 13, main, ink, center)
}

func (a *app) card(c *canvas, x, y, w, h float64) { c.round(x, y, w, h, 8, cCard) }

func meter(c *canvas, x, y, w, share float64, col color) {
	c.round(x, y, w, 6, 3, cGrid)
	c.round(x, y, max(w*min(max(share, 0), 1), 6), 6, 3, col)
}

func (a *app) drawNow(c *canvas, x, y, w float64) float64 {
	n := a.now
	if n == nil {
		c.text("Waiting for the PCWatch service...", x, y, w, 40, 14, false, cInk2, left)
		return y + 40
	}
	line := n.PC + ", on for " + duration(time.Duration(n.UpSecs)*time.Second)
	if len(n.Playing) > 0 {
		line += ". Playing " + strings.Join(n.Playing, ", ")
		if n.FPS > 0 {
			line += fmt.Sprintf(" at %.0f FPS", n.FPS)
		}
	}
	if n.Muted != "" {
		line += ". Alerts paused until " + n.Muted
	}
	c.text(line, x, y, w, 20, 13, false, cInk2, left)
	y += 30
	type tile struct {
		name, value, sub string
		share            float64
		col              color
	}
	cpuSub, gpuSub := "of all cores", fmt.Sprintf("%.0f°C", n.GPUTemp)
	if n.CPUWatts > 0 {
		cpuSub = fmt.Sprintf("%.0f W", n.CPUWatts)
	}
	if n.GPUWatts > 0 {
		gpuSub += fmt.Sprintf(", %.0f W", n.GPUWatts)
	}
	if n.MilliVolts > 0 {
		gpuSub += fmt.Sprintf(", %.0f mV", n.MilliVolts)
	}
	tiles := []tile{{"CPU", fmt.Sprintf("%.0f%%", n.CPU), cpuSub, n.CPU / 100, cCPU},
		{"RAM", fmt.Sprintf("%.0f%%", 100*n.RAMUsed/max(n.RAMTotal, 1)), fmt.Sprintf("%.1f of %.1f GB", n.RAMUsed, n.RAMTotal), n.RAMUsed / max(n.RAMTotal, 1), cRAM}}
	if n.HasGPU {
		tiles = append([]tile{{"GPU", fmt.Sprintf("%.0f%%", n.GPU), gpuSub, n.GPU / 100, cGPU}}, tiles...)
		tiles = append(tiles, tile{"VRAM", fmt.Sprintf("%.0f%%", 100*n.VRAMUsed/max(n.VRAMTotal, 1)), fmt.Sprintf("%.1f of %.1f GB", n.VRAMUsed, n.VRAMTotal), n.VRAMUsed / max(n.VRAMTotal, 1), cVRAM})
	}
	tw := (w - 12*float64(len(tiles)-1)) / float64(len(tiles))
	for i, t := range tiles {
		tx := x + float64(i)*(tw+12)
		a.card(c, tx, y, tw, 112)
		c.text(t.name, tx+16, y+12, tw-32, 18, 13, false, cInk2, left)
		c.text(t.value, tx+16, y+32, tw-32, 36, 28, true, cInk, left)
		c.text(t.sub, tx+16, y+68, tw-32, 18, 12, false, cInk2, left)
		meter(c, tx+16, y+94, tw-32, t.share, t.col)
	}
	y += 124
	ch := chart{title: "Load, last 5 minutes", unit: "%", breaks: 15}
	var gpu, cpu, vram, mem []float64
	for _, l := range a.hist {
		ch.x = append(ch.x, float64(l.at.UnixMilli())/1000)
		cpu = append(cpu, l.n.CPU)
		mem = append(mem, 100*l.n.RAMUsed/max(l.n.RAMTotal, 1))
		if l.n.HasGPU {
			gpu, vram = append(gpu, l.n.GPU), append(vram, 100*l.n.VRAMUsed/max(l.n.VRAMTotal, 1))
		} else {
			gpu, vram = append(gpu, math.NaN()), append(vram, math.NaN())
		}
	}
	if n.HasGPU {
		ch.series = []series{{"GPU", cGPU, gpu}, {"CPU", cCPU, cpu}, {"VRAM", cVRAM, vram}, {"RAM", cRAM, mem}}
	} else {
		ch.series = []series{{"CPU", cCPU, cpu}, {"RAM", cRAM, mem}}
	}
	if len(a.hist) > 0 {
		ch.ticks = timeTicks(a.hist[0].at, a.hist[len(a.hist)-1].at, 6)
	}
	ch.pointTag = func(i int) string { return a.hist[i].at.Format("2 Jan 2006, 15:04:05") }
	ch.scale()
	a.plot(c, &ch, x, y, w, 250)
	y += 262
	half := (w - 12) / 2
	a.card(c, x, y, half, 44+24*float64(max(len(n.Temps), 1)))
	c.text("Drive temperatures", x+16, y+10, half-32, 20, 13, false, cInk2, left)
	for i, t := range n.Temps {
		c.text(t.Name, x+16, y+34+float64(i)*24, half-90, 24, 13, false, cInk, left)
		c.text(fmt.Sprintf("%d°C", t.C), x+16, y+34+float64(i)*24, half-32, 24, 13, true, cInk, right)
	}
	if len(n.Temps) == 0 {
		c.text("Not reported by your drives", x+16, y+34, half-32, 24, 13, false, cInk, left)
	}
	nx := x + half + 12
	a.card(c, nx, y, half, 68+24*float64(max(len(n.Temps)-1, 0)))
	c.text("Network", nx+16, y+10, half-32, 20, 13, false, cInk2, left)
	c.text("Down "+speed(n.Down)+"     Up "+speed(n.Up), nx+16, y+34, half-32, 24, 13, false, cInk, left)
	return y + 44 + 24*float64(max(len(n.Temps), 1))
}

func speed(v float64) string {
	if v >= 1<<20 {
		return fmt.Sprintf("%.1f MB/s", v/(1<<20))
	}
	return fmt.Sprintf("%.0f KB/s", v/1024)
}

func (a *app) drawGames(c *canvas, x, y, w, h float64) float64 {
	const lw = 190.0
	a.card(c, x, y, lw, h)
	if len(a.games) == 0 {
		c.para("No games yet. Play one of your games, and it shows up here.", x+14, y+14, lw-28, 80, 13, cInk2)
		return y + h
	}
	rows := float64(len(a.games)) * 48
	a.gameRow = min(a.gameRow, max(rows-h+12, 0))
	c.clip(x, y, lw, h)
	for i, g := range a.games {
		ry := y + 6 + float64(i)*48 - a.gameRow
		if ry > y+h || ry < y-48 {
			continue
		}
		title := g.Title
		over := a.on(x+6, max(ry, y), lw-12, min(ry+44, y+h)-max(ry, y), func() { a.pick(title) })
		if title == a.sel {
			c.round(x+6, ry, lw-12, 44, 6, cHover)
		} else if over {
			c.round(x+6, ry, lw-12, 44, 6, 0xff202020)
		}
		c.text(title, x+16, ry+4, lw-32, 20, 13, title == a.sel, cInk, left)
		c.text(fmt.Sprintf("%.1f h in 30 days", g.Hours30), x+16, ry+22, lw-32, 18, 11, false, cInk2, left)
	}
	c.clip(side, y, w+48, h+16)
	g := a.game()
	if g == nil {
		return y + h
	}
	x, w = x+lw+14, w-lw-14
	c.text(g.Title, x, y, w-260, 26, 17, true, cInk, left)
	if g.Limit != "" {
		c.text("Likely limit: "+g.Limit, x, y+26, w, 20, 12, false, cInk2, left)
	}
	if len(g.Sessions) == 0 {
		c.para("No charts yet. Readings are saved from now on whenever you play this game.", x, y+64, w, 60, 13, cInk2)
		return y + h
	}
	a.tab(c, "One session", x+w-230, y, 112, a.sess >= 0, func() {
		if a.sess < 0 {
			a.sess, a.data, a.reads = 0, nil, nil
			a.load()
		}
	})
	a.tab(c, "All sessions", x+w-114, y, 114, a.sess < 0, func() { a.sess, a.data, a.reads = -1, nil, nil })
	y += 54
	h -= 54
	if a.sess < 0 {
		a.drawTrend(c, g, x, y, w, h)
		return y + h
	}
	a.sess = min(a.sess, len(g.Sessions)-1)
	s := g.Sessions[a.sess]
	day := "Mon 2 Jan, 15:04"
	if s.Start.Local().Year() != time.Now().Year() {
		day = "2 Jan 2006, 15:04"
	}
	when := s.Start.Local().Format(day) + " to " + s.End.Local().Format("15:04") + "  (" + duration(s.End.Sub(s.Start)) + ")"
	a.arrow(c, "‹", x, y, a.sess < len(g.Sessions)-1, func() { a.step(1) })
	a.arrow(c, "›", x+34, y, a.sess > 0, func() { a.step(-1) })
	c.text(when, x+76, y, w-330, 28, 14, false, cInk, left)
	for i, n := range views {
		a.tab(c, n, x+w-246+float64(i)*84, y, 78, a.viewing == i, func() { a.viewing = i })
		a.hits[len(a.hits)-1].label = n
	}
	y += 40
	h -= 40
	if len(a.reads) == 0 {
		c.text("Loading...", x, y, w, 40, 13, false, cInk2, left)
		return y + h
	}
	load, temp := sessionCharts(a.data, a.reads, a.viewing)
	ph := (h - 12) / 2
	load.top, load.bottom = y, y+h
	temp.top, temp.bottom = y, y+h
	a.plot(c, &load, x, y, w, ph)
	a.plot(c, &temp, x, y+ph+12, w, ph)
	return y + h
}

// views are the pairs of charts for one session.
var views = []string{"Load", "FPS", "Power"}

// sessionCharts turns readings into two charts. Each keeps to one unit.
func sessionCharts(d *link.Session, rs []link.Reading, view int) (load, temp chart) {
	known := func(b uint8) float64 {
		if b == link.Unknown {
			return math.NaN()
		}
		return float64(b)
	}
	share := func(v, total float64) float64 {
		if total <= 0 {
			return math.NaN()
		}
		return min(100*v/total, 100)
	}
	n := len(rs)
	x := make([]float64, n)
	col := func(f func(link.Reading) float64) []float64 {
		v := make([]float64, n)
		for i, r := range rs {
			v[i] = f(r)
		}
		return v
	}
	for i, r := range rs {
		x[i] = float64(r.T.Unix())
	}
	ticks := timeTicks(rs[0].T.Local(), rs[n-1].T.Local(), 7)
	tag := func(i int) string { return rs[i].T.Local().Format("2 Jan 2006, 15:04:05") }
	var marks []mark
	for _, m := range d.Marks {
		marks = append(marks, mark{float64(m.At.Unix()), m.Text})
	}
	load = chart{title: "Load", unit: "%", x: x, breaks: 45, ticks: ticks, pointTag: tag, marks: marks, series: []series{
		{"GPU", cGPU, col(func(r link.Reading) float64 { return known(r.GPU) })},
		{"CPU", cCPU, col(func(r link.Reading) float64 { return known(r.CPU) })},
		{"VRAM", cVRAM, col(func(r link.Reading) float64 { return share(r.VRAM, d.VRAMTotal) })},
		{"RAM", cRAM, col(func(r link.Reading) float64 { return share(r.RAM, d.RAMTotal) })}}}
	temp = chart{title: "Temperature", unit: "°C", x: x, breaks: 45, ticks: ticks, pointTag: tag, marks: marks, series: []series{
		{"GPU", cGPU, col(func(r link.Reading) float64 { return known(r.GPUTemp) })}}}
	for i, name := range d.Temps {
		if i < 2 {
			temp.series = append(temp.series, series{name, []color{cDriveA, cDriveB}[i], col(func(r link.Reading) float64 { return known(r.Temps[i]) })})
		}
	}
	some := func(f func(link.Reading) float64) []float64 {
		return col(func(r link.Reading) float64 {
			if v := f(r); v > 0 {
				return v
			}
			return math.NaN()
		})
	}
	other := func(title, unit, empty string, s ...series) chart {
		return chart{title: title, unit: unit, empty: empty, x: x, breaks: 45, ticks: ticks, pointTag: tag, marks: marks, series: s}
	}
	switch view {
	case 1:
		load, temp = other("Frames per second", "", "No FPS in this session. It's measured from version 1.0 on, when switched on in Settings.",
			series{"Average", cGPU, some(func(r link.Reading) float64 { return r.FPS })},
			series{"1% low", cCPU, some(func(r link.Reading) float64 { return r.Low })}), load
	case 2:
		load = other("Power", " W", "No power readings in this session.",
			series{"GPU", cGPU, some(func(r link.Reading) float64 { return r.GPUWatts })},
			series{"CPU", cCPU, some(func(r link.Reading) float64 { return r.CPUWatts })})
		temp = other("GPU voltage (mV)", " mV", "No voltage readings in this session.",
			series{"GPU", cGPU, some(func(r link.Reading) float64 { return r.MilliVolts })})
	}
	load.series, temp.series = known2(load.series), known2(temp.series)
	load.scale()
	temp.scale()
	return load, temp
}

// known2 leaves out parts that never reported anything.
func known2(in []series) (out []series) {
	for _, s := range in {
		for _, v := range s.v {
			if !math.IsNaN(v) {
				out = append(out, s)
				break
			}
		}
	}
	return out
}

func (a *app) drawTrend(c *canvas, g *link.Game, x, y, w, h float64) {
	n := min(len(g.Sessions), 60)
	xs, avg, peak := make([]float64, n), make([]float64, n), make([]float64, n)
	at := func(i int) link.Info { return g.Sessions[n-1-i] } // oldest first
	nan := func(v float64) float64 {
		if v < 0 {
			return math.NaN()
		}
		return v
	}
	for i := range xs {
		xs[i], avg[i], peak[i] = float64(i), nan(at(i).GPUTemp), nan(at(i).PeakTemp)
	}
	ch := chart{title: "GPU temperature per session", unit: "°C", x: xs, breaks: 1e9, dots: true,
		series:   known2([]series{{"Average", cGPU, avg}, {"Peak", 0xff9dc8f7, peak}}),
		pointTag: func(i int) string { return at(i).Start.Local().Format("Mon 2 Jan 2006, 15:04") }}
	last := ""
	for i := 0; i < n; i += max(1, (n+7)/8) {
		if d := at(i).Start.Local().Format("2 Jan"); d != last {
			ch.ticks, last = append(ch.ticks, tick{float64(i), d}), d
		}
	}
	ch.scale()
	ph := min(h*0.5, 260)
	a.plot(c, &ch, x, y, w, ph)
	y += ph + 12
	h -= ph + 12
	a.card(c, x, y, w, h)
	cols := []struct {
		t  string
		at float64
	}{{"Session", 16}, {"Length", w * 0.27}, {"FPS", w * 0.42}, {"1% low", w * 0.5}, {"GPU", w * 0.6}, {"CPU", w * 0.69}, {"Peak temp", w * 0.77}, {"Driver", w * 0.89}}
	for _, k := range cols {
		c.text(k.t, x+k.at, y+8, w/4, 20, 12, false, cInk2, left)
	}
	num := func(v float64, unit string) string {
		if v < 0 {
			return "-"
		}
		return fmt.Sprintf("%.0f%s", v, unit)
	}
	for i, s := range g.Sessions {
		ry := y + 32 + float64(i)*28
		if ry+28 > y+h {
			break
		}
		if a.on(x+6, ry, w-12, 28, func() { a.sess, a.data, a.reads = i, nil, nil; a.load() }) {
			c.round(x+6, ry, w-12, 28, 6, cHover)
		}
		for j, t := range []string{s.Start.Local().Format("Mon 2 Jan, 15:04"), duration(s.End.Sub(s.Start)), num(s.FPS, ""), num(s.Low, ""), num(s.GPU, "%"), num(s.CPU, "%"), num(s.PeakTemp, "°C"), s.Driver} {
			c.text(t, x+cols[j].at, ry, w/3.2, 28, 13, false, cInk, left)
		}
	}
}

func (a *app) tab(c *canvas, label string, x, y, w float64, on bool, f func()) {
	over := a.on(x, y, w, 28, f)
	bg, ink := cCard, cInk2
	if on {
		bg, ink = cHover, cInk
	} else if over {
		ink = cInk
	}
	c.round(x, y, w, 28, 6, bg)
	c.text(label, x, y, w, 28, 13, on, ink, center)
}

func (a *app) arrow(c *canvas, s string, x, y float64, on bool, f func()) {
	ink, bg := cInk, cCard
	if !on {
		ink = cAxis
	} else if a.on(x, y, 28, 28, f) {
		bg = cHover
	}
	c.round(x, y, 28, 28, 6, bg)
	c.text(s, x, y-2, 28, 28, 18, true, ink, center)
}

// plot draws one chart with its legend, crosshair and tooltip.
func (a *app) plot(c *canvas, ch *chart, x, y, w, h float64) {
	a.card(c, x, y, w, h)
	c.text(ch.title, x+16, y+10, 260, 20, 14, true, cInk, left)
	lx := x + w - 16
	for i := len(ch.series) - 1; i >= 0 && len(ch.series) > 1; i-- { // click a name to hide its line
		s := ch.series[i]
		key := ch.title + "/" + s.name
		label := s.name
		if len(label) > 26 {
			label = label[:26]
		}
		tw := c.width(label, 12, false) + 6
		lx -= tw
		ink, sw := cInk2, s.col
		if a.hidden[key] {
			ink, sw = cAxis, cAxis
		} else if a.on(lx-18, y+8, tw+20, 24, func() { a.hidden[key] = true }) {
			ink = cInk
		}
		if a.hidden[key] {
			a.on(lx-18, y+8, tw+20, 24, func() { delete(a.hidden, key) })
		}
		c.text(label, lx, y+10, tw+10, 20, 12, false, ink, left)
		c.round(lx-16, y+18, 11, 4, 2, sw)
		lx -= 30
	}
	px, py, pw, ph := x+52, y+42, w-72, h-42-30
	if ph < 30 || pw < 50 {
		return
	}
	if ch.empty != "" && len(ch.series) == 0 {
		c.para(ch.empty, px, py+ph/2-20, pw, 60, 13, cInk2)
		return
	}
	if len(ch.x) < 2 && !ch.dots {
		c.text("Collecting readings...", px, py, pw, ph, 13, false, cInk2, center)
		return
	}
	x0, x1 := ch.x[0], ch.x[len(ch.x)-1]
	if ch.dots {
		x0, x1 = x0-0.5, x1+0.5
	}
	X := func(v float64) float64 { return px + (v-x0)/max(x1-x0, 1e-9)*pw }
	Y := func(v float64) float64 { return py + ph - (v-ch.lo)/(ch.hi-ch.lo)*ph }
	for v := ch.lo; v <= ch.hi+0.1; v += ch.step() {
		col := cGrid
		if v == ch.lo {
			col = cAxis
		}
		c.line(px, Y(v), px+pw, Y(v), 1, col, false)
		unit := ch.unit
		if unit == " mV" {
			unit = "" // it stands in the title
		}
		c.text(fmt.Sprintf("%.0f%s", v, unit), x+6, Y(v)-9, 40, 18, 11, false, cInk2, right)
	}
	end := 0.0
	for _, t := range ch.ticks {
		tw := c.width(t.label, 11, false)
		tx := min(max(X(t.x)-tw/2, px-10), px+pw-tw+4)
		if tx < end+10 && end > 0 {
			continue
		}
		c.text(t.label, tx, py+ph+6, tw+10, 18, 11, false, cInk2, left)
		end = tx + tw
	}
	for _, m := range ch.marks {
		if m.x >= x0-60 && m.x <= x1+120 {
			mx := min(max(X(m.x), px), px+pw)
			c.line(mx, py, mx, py+ph, 1.5, cBad, true)
			c.dot(mx, py, 4, cBad)
		}
	}
	for _, s := range ch.series {
		if a.hidden[ch.title+"/"+s.name] {
			continue
		}
		var pts []pointF
		flush := func() { c.poly(pts, 2, s.col); pts = pts[:0] }
		for i, v := range s.v {
			if math.IsNaN(v) || (i > 0 && ch.x[i]-ch.x[i-1] > ch.breaks) {
				flush()
			}
			if !math.IsNaN(v) {
				pts = append(pts, pointF{float32(X(ch.x[i])), float32(Y(v))})
			}
		}
		flush()
		if ch.dots {
			for i, v := range s.v {
				if !math.IsNaN(v) {
					c.dot(X(ch.x[i]), Y(v), 6, cCard)
					c.dot(X(ch.x[i]), Y(v), 4, s.col)
				}
			}
		}
	}
	area := hit{px, y, pw, h, nil, ""}
	a.plots = append(a.plots, area)
	// Both charts of a session follow the mouse together.
	lo, hi := py, py+ph
	if ch.bottom > 0 {
		lo, hi = ch.top, ch.bottom
	}
	overAny := a.mx >= px && a.mx <= px+pw && a.my >= lo && a.my <= hi
	i := nearest(ch.x, x0+(a.mx-px)/pw*(x1-x0))
	if !overAny || i < 0 {
		return
	}
	hx := X(ch.x[i])
	c.line(hx, py, hx, py+ph, 1, cInk2, false)
	type row struct {
		s   series
		txt string
	}
	var rows []row
	tw := c.width(ch.pointTag(i), 12, true)
	for _, s := range ch.series {
		if a.hidden[ch.title+"/"+s.name] {
			continue
		}
		t := "-"
		if v := s.v[i]; !math.IsNaN(v) {
			t = fmt.Sprintf("%.0f%s", v, ch.unit)
			c.dot(hx, Y(v), 6, cCard)
			c.dot(hx, Y(v), 4, s.col)
		}
		rows = append(rows, row{s, t})
		tw = max(tw, c.width(s.name, 12, false)+c.width(t, 12, true)+36)
	}
	note := ""
	for _, m := range ch.marks {
		if math.Abs(X(m.x)-hx) < 6 {
			note = m.text
			tw = max(tw, min(c.width(note, 12, false), 300))
		}
	}
	bh := 34 + 20*float64(len(rows))
	if note != "" {
		bh += 20
	}
	bx, by := hx+14, py+4
	if bx+tw+24 > x+w-8 {
		bx = hx - 14 - tw - 24
	}
	c.round(bx, by, tw+24, bh, 6, cOverlay)
	c.text(ch.pointTag(i), bx+12, by+6, tw+6, 20, 12, true, cInk, left)
	ry := by + 28
	for _, r := range rows {
		c.round(bx+12, ry+8, 11, 4, 2, r.s.col)
		c.text(r.s.name, bx+30, ry, tw-20, 20, 12, false, cInk2, left)
		c.text(r.txt, bx+12, ry, tw, 20, 12, true, cInk, right)
		ry += 20
	}
	if note != "" {
		c.text(note, bx+12, ry, tw, 20, 12, false, cWarn, left)
	}
}

func (a *app) drawDrives(c *canvas, x, y, w float64) float64 {
	if a.drives == nil {
		c.text("Loading...", x, y, w, 40, 13, false, cInk2, left)
		return y + 40
	}
	c.text("Free space", x, y, w, 24, 14, true, cInk, left)
	y += 32
	for _, d := range a.drives.Drives {
		a.card(c, x, y, w, 58)
		c.text(d.Name, x+16, y+8, 60, 24, 15, true, cInk, left)
		c.text(fmt.Sprintf("%.0f GB free of %.0f GB", d.Free, d.Total), x+70, y+8, w-86, 24, 13, false, cInk2, right)
		used := 1 - d.Free/max(d.Total, 1)
		col := cAccent
		if used > 0.97 {
			col = cBad
		} else if used > 0.9 {
			col = cWarn
		}
		meter(c, x+16, y+40, w-32, used, col)
		y += 68
	}
	y += 10
	c.text("Health", x, y, w, 24, 14, true, cInk, left)
	y += 32
	for _, h := range a.drives.Health {
		a.card(c, x, y, w, 96)
		c.text(h.Name, x+16, y+10, w-32, 22, 14, true, cInk, left)
		c.dot(x+22, y+44, 5, []color{cGood, cWarn, cBad, cInk2}[min(max(h.Level, 0), 3)])
		c.text(h.Verdict, x+34, y+33, w-50, 22, 13, false, cInk, left)
		var p []string
		add := func(ok bool, f string, v any) {
			if ok {
				p = append(p, fmt.Sprintf(f, v))
			}
		}
		add(h.Life >= 0, "%d%% life left", h.Life)
		add(h.Temp >= 0, "%d°C", h.Temp)
		add(h.Errors >= 0, "%d errors", h.Errors)
		add(h.Written >= 0, "%.1f TB written", h.Written)
		add(h.Hours >= 0, "%d hours on", h.Hours)
		c.text(strings.Join(p, "     "), x+16, y+62, w-32, 22, 12, false, cInk2, left)
		y += 106
	}
	return y
}

func (a *app) drawAlerts(c *canvas, x, y, w float64) float64 {
	if len(a.alerts) == 0 {
		c.text("No alerts yet. New ones show up here and in Telegram.", x, y, w, 40, 13, false, cInk2, left)
		return y + 40
	}
	day := ""
	for i := len(a.alerts) - 1; i >= 0; i-- {
		l := a.alerts[i]
		if d := l.At.Local().Format("Monday 2 January 2006"); d != day {
			y += 6
			c.text(d, x, y, w, 26, 13, true, cInk2, left)
			y, day = y+30, d
		}
		if y > -60 && y < 3000 {
			a.card(c, x, y, w, 36)
			col := cAxis
			if l.Trouble {
				col = cBad
			}
			c.dot(x+18, y+18, 4, col)
			c.text(l.At.Local().Format("15:04"), x+34, y, 60, 36, 13, false, cInk2, left)
			c.text(strings.ReplaceAll(l.Text, "\n", " "), x+88, y, w-104, 36, 13, false, cInk, left)
		}
		y += 42
	}
	return y
}

func (a *app) drawSettings(c *canvas, x, y, w float64) float64 {
	if a.saved == nil {
		c.text("Loading...", x, y, w, 40, 13, false, cInk2, left)
		return y + 40
	}
	e := &a.edit
	head := func(s string) { c.text(s, x, y, w, 24, 14, true, cInk, left); y += 32 }
	head("Telegram commands")
	a.toggles(c, x, &y, w, []toggle{{"Answer commands", "/status, /load, /shutdown and the others", &e.Commands}})
	y += 20
	head("Games")
	a.toggles(c, x, &y, w, []toggle{{"Measure FPS", "only while a game is open", &e.MeasureFPS}})
	y += 20
	alerts := []toggle{
		{"PC on, shutdown and restart", "", &e.Power},
		{"Sleep and wake", "", &e.NotifySleep},
		{"Games opened and closed", "", &e.GameAlerts},
		{"Sign-in and unlock", "", &e.Logins},
		{"Wrong Windows password", "", &e.WrongPassword},
		{"Finished downloads", "", &e.Downloads},
		{"Low storage", "", &e.LowStorage},
		{"GPU or SSD is hot", "", &e.Heat},
		{"Drive is failing or wearing out", "", &e.DriveHealth},
		{"App crashes", "", &e.AppCrashes},
		{"Graphics driver errors", "", &e.GPUErrors},
		{"Blue screens, disk and hardware errors", "", &e.PCErrors},
		{"New NVIDIA driver", "checked twice a day", &e.DriverNews},
		{"Weekly summary", "Sunday at 20:00", &e.Weekly},
	}
	head("Telegram alerts")
	all := func(on bool) func() {
		return func() {
			for _, t := range alerts {
				*t.v = on
			}
		}
	}
	a.button(c, "All on", x+w-164, y-35, 76, false, all(true))
	a.button(c, "All off", x+w-80, y-35, 80, false, all(false))
	a.toggles(c, x, &y, w, alerts)
	y += 8
	c.text("Alerts you switch off still show here on the Alerts page and on the charts.", x, y, w, 20, 12, false, cInk2, left)
	y += 38
	head("Limits")
	steps := []struct {
		name     string
		get      string
		less, up func()
	}{
		{"GPU is hot at", temp(e.GPUHot), func() { e.GPUHot = stepTemp(e.GPUHot, -1) }, func() { e.GPUHot = stepTemp(e.GPUHot, 1) }},
		{"SSD is hot at", temp(e.SSDHot), func() { e.SSDHot = stepTemp(e.SSDHot, -1) }, func() { e.SSDHot = stepTemp(e.SSDHot, 1) }},
		{"Low storage below", fmt.Sprintf("%.0f GB", e.LowDiskGB), func() { e.LowDiskGB = max(e.LowDiskGB-5, 5) }, func() { e.LowDiskGB = min(e.LowDiskGB+5, 500) }},
		{"Report downloads from", fmt.Sprintf("%.0f MB", e.DownloadMinMB), func() { e.DownloadMinMB = max(e.DownloadMinMB-50, 50) }, func() { e.DownloadMinMB = min(e.DownloadMinMB+50, 10000) }},
	}
	a.card(c, x, y, w, float64(len(steps))*44+8)
	y += 4
	for _, s := range steps {
		c.text(s.name, x+16, y, w-220, 44, 13, false, cInk, left)
		a.arrow(c, "−", x+w-170, y+8, true, s.less)
		c.text(s.get, x+w-140, y, 94, 44, 13, true, cInk, center)
		a.arrow(c, "+", x+w-44, y+8, true, s.up)
		y += 44
	}
	y += 20
	head("Game folders")
	list := func(items *[]string) {
		for i, p := range *items {
			a.card(c, x, y, w, 40)
			c.text(p, x+16, y, w-130, 40, 13, false, cInk, left)
			a.button(c, "Remove", x+w-96, y+5, 84, false, func() {
				*items = append(append([]string{}, (*items)[:i]...), (*items)[i+1:]...)
			})
			y += 46
		}
	}
	list(&e.GameFolders)
	list(&e.Games)
	a.button(c, "Add a folder with games", x, y, 200, false, func() {
		if p := pickFolder(a.w.h); p != "" {
			if len(filepath.Clean(p)) < 4 {
				a.message = "Choose a folder, not a whole drive."
			} else {
				e.GameFolders = append(append([]string{}, e.GameFolders...), p)
			}
		}
	})
	y += 52
	head("More")
	a.button(c, "Change Telegram bot", x, y, 170, false, func() { a.wiz, a.message = &wizard{}, "" })
	a.button(c, "Change password", x+180, y, 150, false, a.password)
	label := "Delete saved charts"
	if a.confirm {
		label = "Really delete all charts?"
	}
	a.button(c, label, x+340, y, 190, false, func() {
		if a.confirm {
			a.confirm = false
			a.admin("Charts deleted.", "clear-charts")
			return
		}
		a.confirm = true
	})
	y += 46
	c.text("Window "+link.Version+", service "+a.serviceVersion()+". The bot token is never shown here.", x, y, w, 22, 12, false, cInk2, left)
	return y + 26
}

func (a *app) serviceVersion() string {
	if a.now == nil {
		return "not running"
	}
	return a.now.Version
}

func temp(v int) string {
	if v == 0 {
		return "Off"
	}
	return fmt.Sprintf("%d°C", v)
}

// stepTemp moves between 50 and 100 degrees; below that it is off.
func stepTemp(v, d int) int {
	switch {
	case v == 0 && d > 0:
		return 50
	case v+d < 50:
		return 0
	}
	return min(v+d, 100)
}

type toggle struct {
	name, note string
	v          *bool
}

func (a *app) toggles(c *canvas, x float64, top *float64, w float64, list []toggle) {
	y := *top
	a.card(c, x, y, w, float64(len(list))*40+8)
	y += 4
	for _, t := range list {
		over := a.on(x, y, w, 40, func() { *t.v = !*t.v })
		a.hits[len(a.hits)-1].label = t.name
		if over {
			c.rect(x, y, w, 40, 0xff202020)
		}
		c.text(t.name, x+16, y, w-90, 40, 13, false, cInk, left)
		if t.note != "" {
			c.text(t.note, x+16+c.width(t.name, 13, false)+14, y, w/2, 40, 12, false, cInk2, left)
		}
		bg, kx := cAxis, x+w-50.0
		if *t.v {
			bg, kx = cAccent, x+w-34
		}
		c.round(x+w-52, y+11, 36, 18, 9, bg)
		c.dot(kx+7, y+20, 6.5, 0xffffffff)
		y += 40
	}
	*top = y + 4
}
