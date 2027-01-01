package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"pcwatch/internal/link"
	"strings"
	"sync"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

type Watcher struct {
	cfgPath, statePath string

	mu       sync.Mutex
	cfg      Config
	state    State
	cfgMTime time.Time

	prevAlive    time.Time
	out          *Outbox
	tg           *Telegram
	shutdownSeen time.Time
	planned      time.Time // when a shutdown requested over Telegram is due
	plannedKind  string
	tracker      gameTracker
	liveFPS      map[string]float64
	liveAt       time.Time
	alerts       []link.Alert
	reloadMu     sync.Mutex
	pollKick     context.CancelFunc
	cancel       context.CancelFunc
	wg           sync.WaitGroup
}

func newWatcher(cfgPath, statePath string) (*Watcher, error) {
	cfg, err := loadConfig(cfgPath)
	if err != nil {
		return nil, err
	}
	w := &Watcher{cfgPath: cfgPath, statePath: statePath, cfg: cfg, state: loadState(statePath)}
	if fi, err := os.Stat(cfgPath); err == nil {
		w.cfgMTime = fi.ModTime()
	}
	w.prevAlive = w.state.LastAlive
	w.state.forBot(cfg.BotToken)
	if b, err := os.ReadFile(w.alertsPath()); err == nil {
		_ = json.Unmarshal(b, &w.alerts)
	}
	w.tg = newTelegram(cfg)
	w.out = newOutbox(w.tg, w.state.Pending, func(p []string) {
		w.updateState(func(s *State) { s.Pending = p })
	})
	return w, nil
}

func (w *Watcher) config() Config {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.cfg
}

func (w *Watcher) updateState(f func(*State)) {
	w.mu.Lock()
	defer w.mu.Unlock()
	f(&w.state)
	if err := writeJSON(w.statePath, w.state); err != nil {
		logf("saving state: %v", err)
	}
}

func (w *Watcher) stamp(text string, at time.Time) string {
	return fmt.Sprintf("[%s] %s\n%s", w.config().PCName, text, at.Local().Format("02 Jan 15:04:05"))
}

func (w *Watcher) notify(t alertType, text string) { w.notifyAt(t, text, time.Now()) }
func (w *Watcher) notifyAt(t alertType, text string, at time.Time) {
	wanted := w.config().wanted(t)
	if wanted {
		logf("notify: %s", text)
	} else {
		logf("switched off: %s", text)
	}
	w.mu.Lock()
	muted := time.Now().Before(w.state.MutedUntil)
	if muted && wanted {
		w.state.Hidden++
	}
	w.alerts = addAlert(w.alerts, toAlert(text, at))
	if err := writeJSON(w.alertsPath(), w.alerts); err != nil {
		logf("saving alerts: %v", err)
	}
	w.mu.Unlock()
	if muted || !wanted {
		return
	}
	w.out.Add(w.stamp(text, at))
}

func (w *Watcher) alertsPath() string { return filepath.Join(filepath.Dir(w.statePath), "alerts.json") }

func (w *Watcher) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	// Left by /update, whose installer may still be finishing.
	time.AfterFunc(2*time.Minute, func() { os.Remove(filepath.Join(filepath.Dir(w.statePath), "update.exe")) })
	if was := w.state.Version; was != link.Version {
		w.updateState(func(s *State) { s.Version = link.Version })
		if was != "" {
			w.out.Add(w.stamp("✅ PCWatch is now version "+link.Version, time.Now())) // not an alert, so no switch
		}
	}
	// Only a recent boot counts as "PC on", not a restart of the service.
	if up := windows.DurationSinceBoot(); up < 10*time.Minute {
		boot := time.Now().Add(-up)
		if d := boot.Sub(w.state.LastBoot).Abs(); d > time.Minute { // this boot isn't announced yet
			w.updateState(func(s *State) { s.LastBoot = boot })
			w.notifyAt(aPower, "🟢 PC is on", boot)
		}
	}
	for _, f := range []func(context.Context){w.out.Run, w.watchGames, w.watchDisks, w.watchEvents, w.heartbeat, w.watchCommands,
		w.watchHeat, w.watchDownloads, w.watchHealth, w.servePipe, w.watchDriver} {
		w.wg.Add(1)
		go func() { defer w.wg.Done(); f(ctx) }()
	}
}

// Stop ends the watchers and gives unsent messages up to 6 seconds.
func (w *Watcher) Stop(shuttingDown bool) {
	if shuttingDown && !w.recentShutdown() {
		w.mu.Lock()
		text := "🔴 PC is shutting down"
		if w.isPlanned() {
			text = w.plannedKind
		}
		w.mu.Unlock()
		w.notify(aPower, text)
	}
	w.cancel()
	done := make(chan struct{})
	go func() { w.wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	if err := w.out.drain(ctx); err != nil {
		logf("unsent messages are kept for the next start: %v", err)
	}
	w.updateState(func(s *State) { s.Pending = w.out.snapshot(); s.LastAlive = time.Now() })
}

func (w *Watcher) recentShutdown() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return time.Since(w.shutdownSeen) < 5*time.Minute
}

// Suspend covers sleep, hibernate and Fast Startup shutdowns (which hibernate services).
func (w *Watcher) Suspend() {
	if !w.recentShutdown() {
		w.notify(aSleep, "🌙 PC is going to sleep")
	}
	w.updateState(func(s *State) { s.Pending = w.out.snapshot(); s.LastAlive = time.Now() })
}

func (w *Watcher) Resume() {
	w.mu.Lock()
	wasShutdown := !w.shutdownSeen.IsZero()
	w.shutdownSeen = time.Time{}
	kick := w.pollKick
	w.mu.Unlock()
	if kick != nil {
		kick() // the old connection is dead after sleep
	}
	if wasShutdown {
		w.notify(aPower, "🟢 PC is on")
	} else {
		w.notify(aSleep, "☀️ PC woke up")
	}
}

func every(ctx context.Context, d time.Duration, f func()) {
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		f()
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Watcher) heartbeat(ctx context.Context) {
	every(ctx, time.Minute, func() {
		w.updateState(func(s *State) { s.LastAlive = time.Now() })
		w.reloadConfig()
		w.weekly()
	})
}

// reloadConfig picks up edits. A changed token or chat needs a service restart.
func (w *Watcher) reloadConfig() {
	w.reloadMu.Lock()
	defer w.reloadMu.Unlock()
	fi, err := os.Stat(w.cfgPath)
	if err != nil || fi.ModTime().Equal(w.cfgMTime) {
		return
	}
	w.cfgMTime = fi.ModTime()
	c, err := loadConfig(w.cfgPath)
	if err != nil {
		logf("config not reloaded: %v", err)
		return
	}
	w.mu.Lock()
	w.cfg = c
	w.mu.Unlock()
	logf("config reloaded")
}

// isPlanned needs w.mu held.
func (w *Watcher) isPlanned() bool {
	return !w.planned.IsZero() && time.Now().Before(w.planned.Add(2*time.Minute))
}

// ---- disks ----

func (w *Watcher) watchDisks(ctx context.Context) {
	every(ctx, 5*time.Minute, func() {
		cfg := w.config()
		for _, d := range fixedDrives() {
			root, free, total := d.root, d.free, d.total
			w.mu.Lock()
			prev := w.state.DiskLevel[root]
			w.mu.Unlock()
			lvl := diskLevel(prev, free, total, cfg.LowDiskGB, cfg.CritDiskGB)
			if lvl == prev {
				continue
			}
			w.updateState(func(s *State) { s.DiskLevel[root] = lvl })
			if lvl > prev {
				icon, word := "🟠", "Low storage"
				if lvl == diskCritical {
					icon, word = "🔴", "Storage almost full"
				}
				w.notify(aStorage, fmt.Sprintf("%s %s on %s %.1f GB free of %.0f GB", icon, word, root[:2],
					float64(free)/(1<<30), float64(total)/(1<<30)))
			}
		}
	})
}

// ---- games ----

type cachedProc struct {
	name string
	proc proc
}

func processInfo(pid uint32) (p proc, ok bool) {
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return p, false
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) != nil {
		return p, false
	}
	p.exe = windows.UTF16ToString(buf[:n])
	var c, e, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &e, &k, &u) == nil {
		p.started = time.Unix(0, c.Nanoseconds())
	}
	return p, true
}

// listProcs opens only processes that are new since the last poll, so a poll is cheap.
func listProcs(cache map[uint32]cachedProc) ([]proc, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	alive := map[uint32]bool{}
	var out []proc
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		pid, name := pe.ProcessID, windows.UTF16ToString(pe.ExeFile[:])
		alive[pid] = true
		c, hit := cache[pid]
		if !hit || c.name != name {
			p, _ := processInfo(pid)
			p.pid = pid
			c = cachedProc{name, p}
			cache[pid] = c
		}
		if c.proc.exe != "" {
			out = append(out, c.proc)
		}
	}
	for pid := range cache {
		if !alive[pid] {
			delete(cache, pid)
		}
	}
	return out, nil
}

// gameBarList reads the .exe paths Windows Game Bar has recognised as games,
// for every signed-in user.
func gameBarList() map[string]bool {
	list := map[string]bool{}
	users, err := registry.USERS.ReadSubKeyNames(-1)
	if err != nil {
		return list
	}
	for _, sid := range users {
		if strings.HasSuffix(sid, "_Classes") {
			continue
		}
		base := sid + `\System\GameConfigStore\Children`
		k, err := registry.OpenKey(registry.USERS, base, registry.ENUMERATE_SUB_KEYS)
		if err != nil {
			continue
		}
		ids, _ := k.ReadSubKeyNames(-1)
		k.Close()
		for _, id := range ids {
			g, err := registry.OpenKey(registry.USERS, base+`\`+id, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			if p, _, err := g.GetStringValue("MatchedExeFullPath"); err == nil && p != "" {
				list[norm(p)] = true
			}
			g.Close()
		}
	}
	return list
}

func (w *Watcher) watchGames(ctx context.Context) {
	cache := map[uint32]cachedProc{}
	last := time.Now()
	var perf sampler
	defer perf.stop()
	var fps fpsTrace
	defer fps.stop()
	rec := recorder{dir: w.sessionDir()}
	pruneSessions(rec.dir, last)
	var temps []link.Temp
	var tempsAt time.Time
	driver := ""
	var bar map[string]bool
	var barAt time.Time
	every(ctx, 5*time.Second, func() {
		cfg := w.config()
		if cfg.UseGameBar && time.Since(barAt) > 30*time.Second {
			bar, barAt = gameBarList(), time.Now()
		}
		procs, err := listProcs(cache)
		if err != nil {
			logf("listing processes: %v", err)
			return
		}
		match := func(exe string) (string, string, bool) { return matchGame(exe, cfg, bar) }
		now := time.Now()
		w.mu.Lock()
		msgs := w.tracker.update(procs, match, now)
		// Counting only short gaps keeps sleep out of the total.
		if gap := now.Sub(last); gap > 0 && gap < 30*time.Second {
			w.state.Playtime.add(w.tracker.titles(), gap, now)
		}
		titles := w.tracker.titles()
		w.mu.Unlock()
		if playing := len(titles) > 0; playing && cfg.MeasureFPS {
			if err := fps.start(); err != nil {
				logf("measuring FPS: %v", err)
			}
		} else {
			fps.stop()
		}
		if s, ok := perf.tick(len(titles) > 0, now.Round(0)); ok {
			pids := map[string][]uint32{}
			for _, p := range procs {
				if _, t, ok := match(p.exe); ok {
					pids[t] = append(pids[t], p.pid)
				}
			}
			if time.Since(tempsAt) > 25*time.Second {
				temps, tempsAt = driveTemps(), time.Now()
				_, driver = nvidiaCard()
			}
			live := map[string]float64{}
			for i, t := range titles {
				g := s
				g.fps, g.low = fps.meter.take(pids[t])
				live[t] = g.fps
				w.mu.Lock()
				w.state.Perf.add([]string{t}, g, now)
				w.state.Drivers.add(driver, t, g, i == 0, now)
				w.mu.Unlock()
				if err := rec.add([]string{t}, g, temps, driver, now); err != nil {
					logf("saving readings: %v", err)
				}
			}
			fps.meter.reset()
			w.mu.Lock()
			w.liveFPS, w.liveAt = live, now
			w.mu.Unlock()
		}
		last = now
		for _, m := range msgs {
			w.notify(aGames, m)
		}
	})
}

// ---- event log ----

var (
	wevtapi        = windows.NewLazySystemDLL("wevtapi.dll")
	evtSubscribe   = wevtapi.NewProc("EvtSubscribe")
	evtNext        = wevtapi.NewProc("EvtNext")
	evtRender      = wevtapi.NewProc("EvtRender")
	evtClose       = wevtapi.NewProc("EvtClose")
	evtNewBookmark = wevtapi.NewProc("EvtCreateBookmark")
	evtSetBookmark = wevtapi.NewProc("EvtUpdateBookmark")
)

const (
	subToFuture      = 1
	subAfterBookmark = 3
	renderXML        = 1
	renderBookmark   = 2
)

func renderEvt(h uintptr, kind uintptr) (string, error) {
	buf := make([]uint16, 8192)
	for {
		var used, props uint32
		r, _, err := evtRender.Call(0, h, kind, uintptr(len(buf)*2), uintptr(unsafe.Pointer(&buf[0])),
			uintptr(unsafe.Pointer(&used)), uintptr(unsafe.Pointer(&props)))
		if r != 0 {
			return windows.UTF16ToString(buf), nil
		}
		if err == windows.ERROR_INSUFFICIENT_BUFFER && int(used) > len(buf)*2 {
			buf = make([]uint16, used/2+1)
			continue
		}
		return "", err
	}
}

func (w *Watcher) watchEvents(ctx context.Context) {
	lim := newLimiter(10 * time.Minute)
	for ctx.Err() == nil {
		if err := w.eventLoop(ctx, lim); err != nil {
			logf("event log watcher: %v (retrying in 1 min)", err)
		}
		select {
		case <-ctx.Done():
		case <-time.After(time.Minute):
		}
	}
}

func (w *Watcher) eventLoop(ctx context.Context, lim *limiter) error {
	if err := evtSubscribe.Find(); err != nil {
		return err
	}
	signal, err := windows.CreateEvent(nil, 1, 1, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(signal)
	query, _ := windows.UTF16PtrFromString(eventQuery)

	w.mu.Lock()
	saved := w.state.Bookmark
	w.mu.Unlock()
	subscribe := func(bm uintptr, flag uintptr) (uintptr, error) {
		r, _, err := evtSubscribe.Call(0, uintptr(signal), 0, uintptr(unsafe.Pointer(query)), bm, 0, 0, flag)
		if r == 0 {
			return 0, fmt.Errorf("EvtSubscribe: %w", err)
		}
		return r, nil
	}
	var bookmark, sub uintptr
	if saved != "" {
		p, _ := windows.UTF16PtrFromString(saved)
		if bookmark, _, _ = evtNewBookmark.Call(uintptr(unsafe.Pointer(p))); bookmark != 0 {
			if sub, err = subscribe(bookmark, subAfterBookmark); err != nil {
				logf("saved position not usable: %v", err)
				evtClose.Call(bookmark)
				bookmark = 0
			}
		}
	}
	if sub == 0 {
		if sub, err = subscribe(0, subToFuture); err != nil {
			return err
		}
	}
	defer evtClose.Call(sub)
	if bookmark == 0 {
		if bookmark, _, err = evtNewBookmark.Call(0); bookmark == 0 {
			return fmt.Errorf("EvtCreateBookmark: %w", err)
		}
	}
	defer evtClose.Call(bookmark)
	logf("event log watcher is running")

	for ctx.Err() == nil {
		r, err := windows.WaitForSingleObject(signal, 1000)
		if err != nil {
			return err
		}
		if r == uint32(windows.WAIT_TIMEOUT) {
			continue
		}
		windows.ResetEvent(signal)
		for {
			var hs [16]uintptr
			var n uint32
			ok, _, err := evtNext.Call(sub, uintptr(len(hs)), uintptr(unsafe.Pointer(&hs[0])), 0, 0, uintptr(unsafe.Pointer(&n)))
			if ok == 0 {
				if err == windows.ERROR_NO_MORE_ITEMS {
					break
				}
				return fmt.Errorf("EvtNext: %w", err)
			}
			for _, h := range hs[:n] {
				if x, err := renderEvt(h, renderXML); err != nil {
					logf("reading event: %v", err)
				} else {
					w.handleEvent(x, lim)
				}
				evtSetBookmark.Call(bookmark, h)
				evtClose.Call(h)
			}
			if x, err := renderEvt(bookmark, renderBookmark); err == nil {
				w.updateState(func(s *State) { s.Bookmark = x })
			}
		}
	}
	return nil
}

func (w *Watcher) handleEvent(xml string, lim *limiter) {
	e, err := parseEvent(xml)
	if err != nil {
		logf("parsing event: %v", err)
		return
	}
	at := e.time()
	if e.System.Provider.Name == "User32" {
		// Logged the moment a shutdown or restart is requested, while the network is still up.
		if time.Since(at) < time.Minute {
			w.mu.Lock()
			planned := w.isPlanned()
			if !planned {
				w.shutdownSeen = time.Now()
			}
			w.mu.Unlock()
			if planned {
				return // asked for over Telegram: reported when it really happens
			}
			w.notifyAt(aPower, shutdownText(e), at)
		}
		return
	}
	msg, key := describeEvent(e, w.prevAlive)
	if msg == "" {
		return
	}
	w.mu.Lock()
	w.state.Counts.add(eventKind(key), time.Now())
	if _, v := nvidiaCard(); key == "gpu" && v != "" {
		w.state.Drivers.get(v, time.Now()).Errors++
	}
	w.mu.Unlock()
	ok, hidden := lim.allow(key, time.Now())
	if !ok {
		return
	}
	if hidden > 0 {
		msg += fmt.Sprintf(" (+%d similar since the last alert)", hidden)
	}
	w.notifyAt(eventAlert(key), msg, at)
}
