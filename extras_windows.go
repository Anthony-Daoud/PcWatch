package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

func (w *Watcher) watchHeat(ctx context.Context) {
	hot := heatTracker{}
	noGPU := false
	every(ctx, 2*time.Minute, func() {
		cfg := w.config()
		tell := func(name string, temp, limit int) {
			if m := hot.check(name, temp, limit); m != "" {
				w.notify(m)
			}
		}
		if cfg.SSDHot > 0 {
			for _, d := range openDisks() {
				if t, ok := d.temperature(); ok {
					tell(fmt.Sprintf("%s (disk %d)", d.model(), d.n), t, cfg.SSDHot)
				}
				windows.CloseHandle(d.h)
			}
		}
		if cfg.GPUHot > 0 && !noGPU {
			out, err := runSys("nvidia-smi.exe", "--query-gpu=index,temperature.gpu,name", "--format=csv,noheader,nounits")
			if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
				noGPU = true // no NVIDIA driver: don't look again
			}
			for _, line := range strings.Split(out, "\n") {
				f := strings.SplitN(line, ",", 3)
				if len(f) != 3 {
					continue
				}
				if t, err := strconv.Atoi(strings.TrimSpace(f[1])); err == nil {
					tell(strings.TrimSpace(f[2])+" (GPU "+strings.TrimSpace(f[0])+")", t, cfg.GPUHot)
				}
			}
		}
	})
}

// ---- downloads ----

const downloadsID = "{374DE290-123F-4565-9164-39C4925E467B}"

// downloadFolders finds the Downloads folder of every signed-in user.
func downloadFolders() (out []string) {
	users, _ := registry.USERS.ReadSubKeyNames(-1)
	for _, sid := range users {
		if strings.HasSuffix(sid, "_Classes") || !(strings.HasPrefix(sid, "S-1-5-21-") || strings.HasPrefix(sid, "S-1-12-1-")) {
			continue
		}
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\ProfileList\`+sid, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		home, _, err := k.GetStringValue("ProfileImagePath")
		k.Close()
		if err != nil {
			continue
		}
		dir := filepath.Join(home, "Downloads")
		if k, err := registry.OpenKey(registry.USERS, sid+`\Software\Microsoft\Windows\CurrentVersion\Explorer\User Shell Folders`, registry.QUERY_VALUE); err == nil {
			if v, _, err := k.GetStringValue(downloadsID); err == nil && v != "" { // moved to another drive
				if strings.HasPrefix(strings.ToUpper(v), "%USERPROFILE%") {
					v = home + v[len("%USERPROFILE%"):]
				}
				dir = v
			}
			k.Close()
		}
		out = append(out, dir)
	}
	return out
}

// listFiles returns the folders it could read, and their files.
func listFiles(dirs []string) (read []string, files map[string]fileInfo) {
	files = map[string]fileInfo{}
	for _, dir := range dirs {
		if !filepath.IsAbs(dir) || strings.HasPrefix(dir, `\\`) {
			continue // local folders only
		}
		dir = filepath.Clean(dir)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		read = append(read, dir)
		for _, e := range entries {
			if !e.Type().IsRegular() {
				continue
			}
			if fi, err := e.Info(); err == nil {
				files[filepath.Join(dir, e.Name())] = fileInfo{fi.Size(), fi.ModTime()}
			}
		}
	}
	return read, files
}

// beingWritten opens the file while refusing to share it with a writer. No data is read.
func beingWritten(path string) bool {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, nil,
		windows.OPEN_EXISTING, windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err == windows.ERROR_SHARING_VIOLATION
	}
	windows.CloseHandle(h)
	return false
}

func (w *Watcher) watchDownloads(ctx context.Context) {
	var t downloadTracker
	every(ctx, 15*time.Second, func() {
		cfg := w.config()
		if !cfg.Downloads {
			t = downloadTracker{}
			return
		}
		dirs, files := listFiles(append(downloadFolders(), cfg.DownloadFolders...))
		for _, p := range t.update(dirs, files, int64(cfg.DownloadMinMB*(1<<20)), beingWritten) {
			w.notify(fmt.Sprintf("⬇️ Download finished: %s (%s)", filepath.Base(p), sizeText(uint64(files[p].size))))
		}
	})
}

// ---- sign-in and unlock ----

var wtsQueryInfo = windows.NewLazySystemDLL("wtsapi32.dll").NewProc("WTSQuerySessionInformationW")

func activeUsers() string {
	var list *windows.WTS_SESSION_INFO
	var n uint32
	if windows.WTSEnumerateSessions(0, 0, 1, &list, &n) != nil {
		return ""
	}
	defer windows.WTSFreeMemory(uintptr(unsafe.Pointer(list)))
	var names []string
	for _, s := range unsafe.Slice(list, n) {
		if s.State != windows.WTSActive {
			continue
		}
		var buf *uint16
		var size uint32
		const userName = 5
		if ok, _, _ := wtsQueryInfo.Call(0, uintptr(s.SessionID), userName, uintptr(unsafe.Pointer(&buf)), uintptr(unsafe.Pointer(&size))); ok == 0 {
			continue
		}
		if u := windows.UTF16PtrToString(buf); u != "" {
			names = append(names, u)
		}
		windows.WTSFreeMemory(uintptr(unsafe.Pointer(buf)))
	}
	return strings.Join(names, ", ")
}

func (w *Watcher) Session(event uint32) {
	if !w.config().Logins {
		return
	}
	text := ""
	switch event {
	case 5: // WTS_SESSION_LOGON
		text = "👤 Someone signed in to the PC"
	case 8: // WTS_SESSION_UNLOCK
		text = "🔓 The PC was unlocked"
	default:
		return
	}
	if u := activeUsers(); u != "" {
		text += ": " + u
	}
	w.notify(text)
}

// ---- weekly summary ----

func (w *Watcher) summary() string {
	drives := fixedDrives()
	w.mu.Lock()
	defer w.mu.Unlock()
	return weekSummary(w.state.Playtime, w.state.Counts, w.state.SummaryFree, drives, time.Now())
}

func (w *Watcher) weekly() {
	if !w.config().Weekly {
		return
	}
	now := time.Now()
	w.mu.Lock()
	last := w.state.LastSummary
	w.mu.Unlock()
	if !last.IsZero() && !last.Before(lastSummaryTime(now)) {
		return
	}
	if !last.IsZero() { // the first run only sets the starting point
		w.notify(w.summary())
	}
	free := map[string]uint64{}
	for _, d := range fixedDrives() {
		free[d.root] = d.free
	}
	w.updateState(func(s *State) { s.LastSummary, s.SummaryFree = now, free })
}

// ---- /kill ----

func (w *Watcher) findKill(query string) ([]target, []string, error) {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, nil, err
	}
	defer windows.CloseHandle(snap)
	var pe windows.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	var procs []target
	for err = windows.Process32First(snap, &pe); err == nil; err = windows.Process32Next(snap, &pe) {
		if p, ok := processInfo(pe.ProcessID); ok {
			procs = append(procs, target{pe.ProcessID, p.exe})
		}
	}
	cfg, bar := w.config(), gameBarList()
	self, _ := os.Executable()
	windir, err := windows.GetWindowsDirectory()
	if err != nil {
		return nil, nil, err
	}
	return findKill(query, procs, func(exe string) string { _, t, _ := matchGame(exe, cfg, bar); return t }, self, windir)
}

// kill looks the program up again, because process numbers get reused.
func (w *Watcher) kill(query string) (closed, failed int) {
	hits, _, _ := w.findKill(query)
	for _, t := range hits {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.PROCESS_QUERY_LIMITED_INFORMATION, false, t.pid)
		if err != nil {
			if !errors.Is(err, windows.ERROR_INVALID_PARAMETER) { // that one means it already ended
				failed++
			}
			continue
		}
		var code uint32
		if windows.TerminateProcess(h, 1) == nil {
			closed++
		} else if windows.GetExitCodeProcess(h, &code) == nil && code == 259 { // still running
			failed++
		}
		windows.CloseHandle(h)
	}
	return closed, failed
}
