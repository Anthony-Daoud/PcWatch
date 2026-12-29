package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func (w *Watcher) watchCommands(ctx context.Context) {
	w.mu.Lock()
	offset := w.state.Offset
	w.mu.Unlock()
	bot := newBot(w.tg, Actions{Status: w.statusText, Load: loadText, Top: topPrograms, Games: w.gamesText,
		Playtime: w.playtimeText, Mute: w.mute, Lock: lockPC, Power: w.power, Cancel: w.cancelPower},
		func() string { return w.config().Password }, offset, func(n int) { w.updateState(func(s *State) { s.Offset = n }) })
	failing := false
	backoff := 5 * time.Second
	for ctx.Err() == nil {
		var err error
		if w.config().Commands {
			pctx, cancel := context.WithCancel(ctx)
			w.mu.Lock()
			w.pollKick = cancel
			w.mu.Unlock()
			err = bot.Poll(pctx)
			kicked := pctx.Err() != nil
			cancel()
			if err == nil {
				failing, backoff = false, 5*time.Second
				continue
			}
			if kicked {
				continue
			}
			if !failing {
				logf("waiting for commands failed, will keep retrying: %v", err)
			}
			failing = true
		}
		select {
		case <-ctx.Done():
		case <-time.After(backoff):
		}
		if err != nil {
			backoff = min(backoff*2, time.Minute)
		}
	}
}

func (w *Watcher) mute(d time.Duration) string {
	hidden, was := 0, false
	w.updateState(func(s *State) {
		was = time.Now().Before(s.MutedUntil)
		if d == 0 || !was {
			hidden, s.Hidden = s.Hidden, 0
		}
		s.MutedUntil = time.Time{}
		if d > 0 {
			s.MutedUntil = time.Now().Add(d)
		}
	})
	if d > 0 {
		return "🔕 Alerts paused until " + time.Now().Add(d).Format("02 Jan 15:04") + ". Send /unmute to turn them back on."
	}
	return fmt.Sprintf("🔔 Alerts are on. %d hidden while muted.", hidden)
}

func (w *Watcher) gamesText() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := ""
	for _, t := range w.tracker.titles() {
		for _, s := range w.tracker.open {
			if s.title == t && s.missing == 0 {
				out += "\n" + t + ": " + humanDur(time.Since(s.started))
				break
			}
		}
	}
	if out == "" {
		return "No games are open."
	}
	return "🎮 Open now" + out
}

func (w *Watcher) playtimeText(days int) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state.Playtime.report(days, time.Now())
}

func (w *Watcher) statusText() string {
	out := "🖥 " + w.config().PCName + " is on. Up for " + humanDur(windows.DurationSinceBoot())
	for _, d := range fixedDrives() {
		out += fmt.Sprintf("\n💽 %s %s free of %s", d.root[:2], sizeText(d.free), sizeText(d.total))
	}
	w.mu.Lock()
	if t := w.state.MutedUntil; time.Now().Before(t) {
		out += "\n🔕 Alerts paused until " + t.Local().Format("02 Jan 15:04")
	}
	if w.isPlanned() {
		out += "\n⏻ Shutdown or restart due at " + w.planned.Format("15:04")
	}
	w.mu.Unlock()
	return out + "\n" + w.gamesText()
}

// ---- power ----

func sysDir() string {
	d, err := windows.GetSystemDirectory()
	if err != nil {
		return `C:\Windows\System32`
	}
	return d
}

// runSys runs a program from System32 by full path, with no window.
func runSys(name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, filepath.Join(sysDir(), name), args...)
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
	var out, errOut bytes.Buffer
	c.Stdout, c.Stderr = &out, &errOut
	if err := c.Run(); err != nil {
		if s := strings.TrimSpace(errOut.String()); s != "" {
			return "", errors.New(s)
		}
		return "", err
	}
	return out.String(), nil
}

func (w *Watcher) power(restart bool, delay time.Duration) error {
	flag, kind := "/s", "🔴 PC is shutting down"
	if restart {
		flag, kind = "/r", "🔄 PC is restarting"
	}
	if delay == 0 {
		delay = 10 * time.Second
	}
	w.mu.Lock()
	oldAt, oldKind := w.planned, w.plannedKind
	w.planned, w.plannedKind = time.Now().Add(delay), kind // set first: Windows logs the request at once
	w.mu.Unlock()
	_, err := runSys("shutdown.exe", flag, "/f", "/t", strconv.Itoa(int(delay/time.Second)), "/c", "Requested from Telegram")
	if err != nil {
		w.mu.Lock()
		w.planned, w.plannedKind = oldAt, oldKind
		w.mu.Unlock()
	}
	return err
}

func (w *Watcher) cancelPower() error {
	if _, err := runSys("shutdown.exe", "/a"); err != nil {
		return fmt.Errorf("nothing to cancel (%w)", err)
	}
	w.mu.Lock()
	w.planned, w.shutdownSeen = time.Time{}, time.Time{}
	w.mu.Unlock()
	return nil
}

// lockPC starts the lock command inside the signed-in user's session, because
// a service has no desktop of its own to lock.
func lockPC() error {
	var tok windows.Token
	if err := windows.WTSQueryUserToken(windows.WTSGetActiveConsoleSessionId(), &tok); err != nil {
		if errors.Is(err, windows.ERROR_NO_TOKEN) {
			return errors.New("nobody is signed in on the PC")
		}
		return err
	}
	defer tok.Close()
	exe, _ := windows.UTF16PtrFromString(filepath.Join(sysDir(), "rundll32.exe"))
	cmd, _ := windows.UTF16PtrFromString("rundll32.exe user32.dll,LockWorkStation")
	desk, _ := windows.UTF16PtrFromString(`winsta0\default`)
	si := windows.StartupInfo{Desktop: desk}
	si.Cb = uint32(unsafe.Sizeof(si))
	var pi windows.ProcessInformation
	if err := windows.CreateProcessAsUser(tok, exe, cmd, nil, nil, false, windows.CREATE_NO_WINDOW, nil, nil, &si, &pi); err != nil {
		return err
	}
	windows.CloseHandle(pi.Thread)
	windows.CloseHandle(pi.Process)
	return nil
}
