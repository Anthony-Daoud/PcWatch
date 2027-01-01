package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"pcwatch/internal/link"
)

// nvidiaCard reads the card and driver from the registry, without waking the card.
func nvidiaCard() (name, version string) {
	const class = `SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}`
	for i := 0; i < 20; i++ {
		k, err := registry.OpenKey(registry.LOCAL_MACHINE, fmt.Sprintf(`%s\%04d`, class, i), registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		maker, _, _ := k.GetStringValue("ProviderName")
		n, _, _ := k.GetStringValue("DriverDesc")
		v, _, _ := k.GetStringValue("DriverVersion")
		k.Close()
		if strings.EqualFold(maker, "NVIDIA") && driverVersion(v) != "" {
			return n, driverVersion(v)
		}
	}
	return "", ""
}

func fetch(ctx context.Context, address string, limit int64, wait time.Duration) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "PCWatch/"+link.Version)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s answered with error %d", req.URL.Host, resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if int64(len(b)) > limit {
		return nil, errors.New("the download is too big")
	}
	return b, err
}

// nvidiaLatest asks the same service NVIDIA's own download page uses. It isn't documented, so
// it may stop working one day; then /driver says so and nothing else breaks.
func nvidiaLatest(ctx context.Context, gpu string, known nvidiaID) (latestDriver, nvidiaID, error) {
	if known.GPU != gpu {
		b, err := fetch(ctx, "https://www.nvidia.com/Download/API/lookupValueSearch.aspx?TypeID=3", 4<<20, 30*time.Second)
		if err != nil {
			return latestDriver{}, known, err
		}
		if known, err = findProduct(b, gpu); err != nil {
			return latestDriver{}, nvidiaID{}, err
		}
	}
	system := "57" // Windows 10 64-bit
	if windows.RtlGetVersion().BuildNumber >= 22000 {
		system = "135"
	}
	q := url.Values{"func": {"DriverManualLookup"}, "psfid": {known.Series}, "pfid": {known.Product}, "osID": {system}, "languageCode": {"1033"},
		"beta": {"0"}, "isWHQL": {"1"}, "dltype": {"-1"}, "dch": {"1"}, "upCRD": {"0"}, "qnf": {"0"}, "sort1": {"0"}, "numberOfResults": {"1"}}
	b, err := fetch(ctx, "https://gfwsl.geforce.com/services_toolkit/services/com/nvidia/services/AjaxDriverService.php?"+q.Encode(), 1<<20, 30*time.Second)
	if err != nil {
		return latestDriver{}, known, err
	}
	d, err := parseLatest(b)
	return d, known, err
}

func (w *Watcher) latest(ctx context.Context, gpu string) (latestDriver, error) {
	w.mu.Lock()
	known := w.state.NvidiaID
	w.mu.Unlock()
	d, id, err := nvidiaLatest(ctx, gpu, known)
	w.updateState(func(s *State) { s.NvidiaID = id })
	return d, err
}

func (w *Watcher) driverText(ctx context.Context) string {
	gpu, have := nvidiaCard()
	if gpu == "" {
		return "No NVIDIA driver found on this PC."
	}
	out := "🖥 " + gpu + "\nInstalled: " + have
	if d, err := w.latest(ctx, gpu); err != nil {
		out += "\nLatest: unknown (" + err.Error() + ")"
	} else if link.CompareVersions(d.Version, have) > 0 {
		out += "\nLatest: " + d.Version
		if d.Date != "" {
			out += " from " + d.Date
		}
		if d.URL != "" {
			out += "\n" + d.URL
		}
	} else {
		out += "\nYou have the latest one."
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return out + "\n\n" + w.state.Drivers.compare(have)
}

func (w *Watcher) watchDriver(ctx context.Context) {
	select {
	case <-ctx.Done():
		return
	case <-time.After(2 * time.Minute):
	}
	var asked time.Time
	every(ctx, 10*time.Minute, func() {
		gpu, have := nvidiaCard()
		if gpu == "" {
			return
		}
		w.mu.Lock()
		before := w.state.DriverSeen
		told := w.state.DriverTold
		w.mu.Unlock()
		if before != have {
			w.updateState(func(s *State) { s.DriverSeen = have })
			if before != "" {
				w.notify(aDriver, fmt.Sprintf("🔧 NVIDIA driver changed from %s to %s. After playing, /driver compares them.", before, have))
			}
		}
		if time.Since(asked) < 12*time.Hour {
			return
		}
		d, err := w.latest(ctx, gpu)
		if err != nil {
			logf("checking for a new driver: %v", err)
			asked = time.Now().Add(-11 * time.Hour) // once more in an hour
			return
		}
		asked = time.Now()
		if link.CompareVersions(d.Version, have) > 0 && d.Version != told {
			w.updateState(func(s *State) { s.DriverTold = d.Version })
			w.notify(aDriver, strings.TrimSpace(fmt.Sprintf("🆕 NVIDIA driver %s is out. You have %s. %s", d.Version, have, d.URL)))
		}
	})
}

// ---- /update ----

func (w *Watcher) findUpdate(ctx context.Context) (version string, start func(context.Context) error, err error) {
	if updateKey == "" {
		return "", nil, errors.New("updates from Telegram aren't set up in this version yet. Install new versions with the app")
	}
	b, err := fetch(ctx, releasesURL, 4<<20, 30*time.Second)
	if err != nil {
		return "", nil, err
	}
	r, err := newestRelease(b)
	if err != nil {
		return "", nil, err
	}
	if r.Version == "" || !link.Newer(r.Version, link.Version) {
		return "", nil, nil
	}
	return r.Version, func(ctx context.Context) error {
		sig, err := fetch(ctx, r.Sig, 1<<16, 30*time.Second)
		if err != nil {
			return err
		}
		exe, err := fetch(ctx, r.Exe, maxUpdate, 10*time.Minute)
		if err != nil {
			return err
		}
		if err := checkUpdate(updateKey, r.Version, link.Version, exe, sig); err != nil {
			return err
		}
		return startInstaller(filepath.Dir(w.statePath), exe)
	}, nil
}

// startInstaller runs the checked file. It replaces and restarts this service, so it must outlive it.
func startInstaller(dir string, exe []byte) error {
	p := filepath.Join(dir, "update.exe") // only SYSTEM and administrators can write here
	if err := os.WriteFile(p, exe, 0o700); err != nil {
		return err
	}
	c := exec.Command(p, "install")
	c.Env = append(os.Environ(), "PCWATCH_QUIET=1")
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW | windows.CREATE_NEW_PROCESS_GROUP}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
