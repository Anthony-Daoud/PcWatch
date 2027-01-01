package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"pcwatch/internal/link"
)

// The pipe lets people signed in at this PC look at PCWatch. It isn't reachable over the
// network, and there is no request that changes anything.
const pipeAccess = "D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)"

func (w *Watcher) servePipe(ctx context.Context) {
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		logf("pipe: %v", err)
		return
	}
	defer windows.CloseHandle(stop)
	unhook := context.AfterFunc(ctx, func() { windows.SetEvent(stop) })
	defer unhook()
	sd, err := windows.SecurityDescriptorFromString(pipeAccess)
	if err != nil {
		logf("pipe: %v", err)
		return
	}
	sa := windows.SecurityAttributes{SecurityDescriptor: sd}
	sa.Length = 24
	name, _ := windows.UTF16PtrFromString(link.PipeName)
	var live liveReader
	defer live.stop()
	first := uint32(windows.FILE_FLAG_FIRST_PIPE_INSTANCE) // refuse to join a pipe someone else made
	for ctx.Err() == nil {
		p, err := windows.CreateNamedPipe(name, windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED|first,
			windows.PIPE_TYPE_BYTE|windows.PIPE_REJECT_REMOTE_CLIENTS, 1, 1<<16, 1<<12, 0, &sa)
		if err != nil {
			logf("pipe: %v", err)
			select {
			case <-ctx.Done():
			case <-time.After(time.Minute):
			}
			continue
		}
		for ctx.Err() == nil {
			_, err := pipeIO(p, stop, 10*time.Second, func(o *windows.Overlapped) error { return windows.ConnectNamedPipe(p, o) })
			if errors.Is(err, errPipeTime) {
				live.stop() // nobody is looking: let go of the graphics driver
				continue
			}
			if err == nil || err == windows.ERROR_PIPE_CONNECTED {
				w.answer(p, stop, &live)
			} else if ctx.Err() == nil {
				time.Sleep(100 * time.Millisecond)
			}
			windows.DisconnectNamedPipe(p)
		}
		windows.CloseHandle(p)
	}
}

var errPipeTime = errors.New("timed out")

// pipeIO runs one overlapped operation, and gives up when it takes too long or PCWatch stops.
func pipeIO(p, stop windows.Handle, limit time.Duration, start func(*windows.Overlapped) error) (uint32, error) {
	ev, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return 0, err
	}
	defer windows.CloseHandle(ev)
	o := &windows.Overlapped{HEvent: ev}
	if err := start(o); err != nil && err != windows.ERROR_IO_PENDING {
		return 0, err
	}
	r, _ := windows.WaitForMultipleObjects([]windows.Handle{ev, stop}, false, uint32(limit/time.Millisecond))
	if r != windows.WAIT_OBJECT_0 {
		windows.CancelIoEx(p, o)
	}
	var n uint32
	err = windows.GetOverlappedResult(p, o, &n, true) // also waits until the cancel is complete
	if err == windows.ERROR_OPERATION_ABORTED {
		err = errPipeTime
	}
	return n, err
}

func (w *Watcher) answer(p, stop windows.Handle, live *liveReader) {
	var req []byte
	buf := make([]byte, 1024)
	for !bytes.ContainsRune(req, '\n') {
		n, err := pipeIO(p, stop, 2*time.Second, func(o *windows.Overlapped) error { return windows.ReadFile(p, buf, nil, o) })
		if err != nil || n == 0 || len(req) > 4096 {
			return
		}
		req = append(req, buf[:n]...)
	}
	var r link.Request
	var ans struct {
		Error string `json:"error,omitempty"`
		Data  any    `json:"data,omitempty"`
	}
	err := json.Unmarshal(req, &r)
	if err == nil {
		ans.Data, err = w.look(r, live)
	}
	if err != nil {
		ans.Error, ans.Data = err.Error(), nil
	}
	out, err := json.Marshal(ans)
	if err != nil {
		return
	}
	for len(out) > 0 {
		chunk := out[:min(len(out), 1<<16)]
		n, err := pipeIO(p, stop, 5*time.Second, func(o *windows.Overlapped) error { return windows.WriteFile(p, chunk, nil, o) })
		if err != nil || n == 0 {
			return
		}
		out = out[n:]
	}
	// Wait for the window to close its end, so nothing is cut off. FlushFileBuffers could wait forever.
	pipeIO(p, stop, 5*time.Second, func(o *windows.Overlapped) error { return windows.ReadFile(p, buf, nil, o) })
}

func (w *Watcher) sessionDir() string { return filepath.Join(filepath.Dir(w.statePath), "sessions") }

func (w *Watcher) look(r link.Request, live *liveReader) (any, error) {
	switch r.Get {
	case "now":
		n := live.read()
		n.PC = w.config().PCName
		w.mu.Lock()
		n.Playing = append([]string{}, w.tracker.titles()...)
		if len(n.Playing) > 0 && time.Since(w.liveAt) < 20*time.Second {
			n.FPS = w.liveFPS[n.Playing[0]]
		}
		if t := w.state.MutedUntil; time.Now().Before(t) {
			n.Muted = t.Local().Format("02 Jan 15:04")
		}
		w.mu.Unlock()
		return n, nil
	case "games":
		sessions := link.List(w.sessionDir())
		w.mu.Lock()
		defer w.mu.Unlock()
		return gameList(w.state.Perf, w.state.Playtime, sessions, time.Now()), nil
	case "session":
		s, err := link.Load(w.sessionDir(), r.ID)
		if err != nil {
			return nil, err
		}
		s.Marks = []link.Alert{}
		w.mu.Lock()
		for _, a := range w.alerts {
			if a.Trouble && !a.At.Before(s.Info.Start) && a.At.Before(s.Info.End.Add(2*time.Minute)) {
				s.Marks = append(s.Marks, a)
			}
		}
		w.mu.Unlock()
		return s, nil
	case "alerts":
		w.mu.Lock()
		defer w.mu.Unlock()
		return append([]link.Alert{}, w.alerts...), nil
	case "drives":
		return driveReport(), nil
	case "settings":
		w.reloadConfig()
		return settingsOf(w.config()), nil
	}
	return nil, errors.New("unknown request")
}

func driveReport() (out link.Drives) {
	const gb = 1 << 30
	for _, d := range fixedDrives() {
		out.Drives = append(out.Drives, link.Drive{Name: d.root[:2], Free: float64(d.free) / gb, Total: float64(d.total) / gb})
	}
	for _, d := range openDisks() {
		h, ok := d.health()
		x := link.Health{Name: d.model(), Life: h.life, Temp: h.temp, Hours: h.hours, Written: h.written, Errors: h.errors}
		icon, text, _ := strings.Cut(h.verdict(), " ")
		x.Verdict, x.Level = text, map[string]int{"🟢": 0, "🟠": 1, "🔴": 2}[icon]
		if !ok || icon == "⚪" {
			x.Verdict, x.Level = "Doesn't report its health", 3
		}
		if t, ok := d.temperature(); ok {
			x.Temp = t
		}
		windows.CloseHandle(d.h)
		out.Health = append(out.Health, x)
	}
	return out
}

func driveTemps() (out []link.Temp) {
	for _, d := range openDisks() {
		if t, ok := d.temperature(); ok && len(out) < link.MaxTemps {
			out = append(out, link.Temp{Name: d.model(), C: t})
		}
		windows.CloseHandle(d.h)
	}
	return out
}

// liveReader feeds the "Now" page. It works only while the window asks.
type liveReader struct {
	s        sampler
	at       time.Time
	in, out  uint64
	idle, up uint64
	temps    []link.Temp
	tempsAt  time.Time
}

func (l *liveReader) stop() { l.s.stop(); l.at = time.Time{} }

func (l *liveReader) read() (n link.Now) {
	if gap := time.Since(l.at); l.at.IsZero() || gap > 30*time.Second {
		l.idle, l.up = cpuTimes()
		l.in, l.out = netBytes()
		l.at = time.Now()
		time.Sleep(300 * time.Millisecond)
	}
	idle, total := cpuTimes()
	in, out := netBytes()
	secs := max(time.Since(l.at).Seconds(), 0.05)
	if total > l.up {
		n.CPU = 100 * (1 - float64(diff(idle, l.idle))/float64(total-l.up))
	}
	n.Down, n.Up = float64(diff(in, l.in))/secs, float64(diff(out, l.out))/secs
	l.idle, l.up, l.in, l.out, l.at = idle, total, in, out, time.Now()
	const gb = 1 << 30
	used, all := ram()
	n.RAMUsed, n.RAMTotal = float64(used)/gb, float64(all)/gb
	var s sample
	l.s.readGPU(&s)
	n.HasGPU, n.GPU, n.GPUTemp, n.VRAMUsed, n.VRAMTotal = s.hasGPU, s.gpu, s.temp, s.vramUsed, s.vramTotal
	n.GPUWatts, n.CPUWatts = s.gpuWatts, l.s.cpuPower.watts()
	if s.hasGPU {
		n.MilliVolts = l.s.volts.milliVolts()
	}
	if time.Since(l.tempsAt) > 15*time.Second {
		l.temps, l.tempsAt = driveTemps(), time.Now()
	}
	n.Temps = append([]link.Temp{}, l.temps...)
	n.Version, n.UpSecs = link.Version, int64(windows.DurationSinceBoot().Seconds())
	return n
}
