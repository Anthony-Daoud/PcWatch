package main

import (
	"strings"
	"testing"
	"time"
)

func TestHeat(t *testing.T) {
	h := heatTracker{}
	got := ""
	for _, c := range []int{60, 84, 85, 90, 80, 76, 75, 60} {
		if m := h.check("GPU", c, 85); m != "" {
			got += m + ";"
		}
	}
	if got != "🌡 GPU is hot: 85°C (limit 85°C);❄️ GPU cooled down to 75°C;" {
		t.Error(got)
	}
	if h.check("GPU", 120, 0) != "" {
		t.Error("0 must turn it off")
	}
}

func TestDownloads(t *testing.T) {
	var d downloadTracker
	t0 := time.Now()
	big := func(n int64) fileInfo { return fileInfo{n, t0} }
	open := map[string]bool{}
	step := func(f map[string]fileInfo) string {
		return strings.Join(d.update([]string{""}, f, 100, func(p string) bool { return open[p] }), ",")
	}
	if r := step(map[string]fileInfo{"old.iso": big(500)}); r != "" {
		t.Fatal("files that were already there:", r)
	}
	// Chrome: grows as .crdownload, then gets its real name.
	step(map[string]fileInfo{"old.iso": big(500), "a.zip.crdownload": big(150)})
	step(map[string]fileInfo{"old.iso": big(500), "a.zip.crdownload": big(150)})
	if r := step(map[string]fileInfo{"old.iso": big(500), "a.zip": big(150)}); r != "" {
		t.Fatal("must wait one more look", r)
	}
	if r := step(map[string]fileInfo{"old.iso": big(500), "a.zip": big(150)}); r != "a.zip" {
		t.Fatal("chrome:", r)
	}
	if r := step(map[string]fileInfo{"old.iso": big(500), "a.zip": big(150)}); r != "" {
		t.Fatal("reported twice", r)
	}
	// Renaming it is not a download.
	step(map[string]fileInfo{"old.iso": big(500), "b.zip": big(150)})
	if r := step(map[string]fileInfo{"old.iso": big(500), "b.zip": big(150)}); r != "" {
		t.Fatal("rename:", r)
	}
	// Reserved at full size, but still being written, or next to its .part file.
	open["c.iso"] = true
	f := map[string]fileInfo{"c.iso": big(900), "e.bin": big(900), "e.bin.part": big(5), "small.txt": big(5)}
	step(f)
	if r := step(f); r != "" {
		t.Fatal("unfinished:", r)
	}
	open["c.iso"] = false
	delete(f, "e.bin.part")
	if r := step(f); r != "c.iso,e.bin" {
		t.Fatal(r)
	}
}

func TestWeekly(t *testing.T) {
	at := func(s string) time.Time { v, _ := time.ParseInLocation("2006-01-02 15:04", s, time.Local); return v }
	for now, want := range map[string]string{ // 2026-12-27 is a Sunday
		"2026-12-27 19:59": "2026-12-20 20:00", "2026-12-27 20:00": "2026-12-27 20:00",
		"2026-12-29 13:00": "2026-12-27 20:00", "2027-01-02 23:59": "2026-12-27 20:00",
	} {
		if got := lastSummaryTime(at(now)); !got.Equal(at(want)) {
			t.Errorf("%s: %s", now, got)
		}
	}
	now := at("2026-12-27 20:00")
	h, c := history{}, counters{}
	h.add([]string{"Hades"}, 2*time.Hour, now.AddDate(0, 0, -6))
	h.add([]string{"Hades"}, 5*time.Hour, now.AddDate(0, 0, -7)) // last week
	c.add(eventKind("appx.exe"), now)
	c.add(eventKind("appy.exe"), now)
	c.add(eventKind("gpu"), now.AddDate(0, 0, -8))
	c.add(eventKind("bsod"), now)
	const gb = 1 << 30
	r := weekSummary(h, c, map[string]uint64{`C:\`: 100 * gb, `D:\`: 10 * gb}, []drive{{`C:\`, 80 * gb, 500 * gb}, {`D:\`, 15 * gb, 500 * gb}}, now)
	for _, want := range []string{"Hades: 2 h 00 min", "App crashes: 2", "C: 80.0 GB free, 20.0 GB less", "D: 15.0 GB free, 5.0 GB more"} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in:\n%s", want, r)
		}
	}
	if strings.Contains(r, "Graphics") {
		t.Error("old events counted:", r)
	}
}

func TestFindKill(t *testing.T) {
	procs := []target{{1, `C:\Apps\Chrome\chrome.exe`}, {2, `C:\Apps\Chrome\chrome.exe`}, {3, `D:\Games\Elden Ring\eldenring.exe`},
		{4, `C:\Windows\System32\svchost.exe`}, {5, `C:\Program Files\PCWatch\pcwatch.exe`}, {6, `C:\WindowsApps\thing.exe`}}
	title := func(e string) string {
		_, s, _ := matchGame(e, Config{GameFolders: []string{`D:\Games`}}, nil)
		return s
	}
	find := func(q string) ([]target, []string, error) {
		return findKill(q, procs, title, `C:\Program Files\PCWatch\pcwatch.exe`, `C:\Windows`)
	}
	for q, n := range map[string]int{"chrome": 2, "Chrome.EXE": 2, "elden ring": 1, "eldenring": 1, "thing": 1, "nothing": 0} {
		if h, _, err := find(q); len(h) != n || err != nil {
			t.Errorf("%s: %v %v", q, h, err)
		}
	}
	for _, q := range []string{"svchost", "pcwatch", "", "  "} {
		if h, _, err := find(q); err == nil || len(h) != 0 {
			t.Errorf("%q must be refused: %v", q, h)
		}
	}
	if h, near, _ := find("elden"); len(h) != 0 || len(near) != 1 || near[0] != "Elden Ring" {
		t.Error("part of a name must only suggest:", h, near)
	}
}

func TestKillAsksFirst(t *testing.T) {
	r := newRig(t)
	killed := ""
	r.b.act.FindKill = func(q string) ([]target, []string, error) { return []target{{1, q}}, nil, nil }
	r.b.act.Kill = func(q string) (int, int) { killed = q; return 1, 0 }
	r.say("/kill Elden Ring")
	r.want(r.say(goodPW), "Close Elden Ring?")
	if killed != "" {
		t.Fatal("closed without asking")
	}
	r.id++
	r.want(r.poll(press(r.id, 7, "ok:"+r.f.lastID)), "Closed Elden Ring")
	if killed != "Elden Ring" {
		t.Fatal(killed)
	}
}

func TestWrongWindowsPassword(t *testing.T) {
	for typ, want := range map[string]string{"2": "typed at the PC", "3": "from 10.0.0.9"} {
		e, _ := parseEvent(ev("Microsoft-Windows-Security-Auditing", "4625", `<Data Name='TargetUserName'>myS3cret</Data><Data Name='LogonType'>`+typ+`</Data><Data Name='IpAddress'>10.0.0.9</Data>`))
		m, key := describeEvent(e, time.Time{})
		if !strings.Contains(m, want) || strings.Contains(m, "myS3cret") || eventKind(key) != "Wrong password attempts" {
			t.Error(m, key)
		}
	}
}

// Reported from a real PC: after every start, old files were announced as new downloads.
func TestOldDownloadsAfterSignIn(t *testing.T) {
	var d downloadTracker
	const dir = `C:\Users\A\Downloads`
	t0 := time.Now()
	old := map[string]fileInfo{dir + `\driver.exe`: {945, t0}, dir + `\code.exe`: {250, t0}}
	step := func(dirs []string, f map[string]fileInfo) string {
		return strings.Join(d.update(dirs, f, 100, func(string) bool { return false }), ",")
	}
	for round := 0; round < 2; round++ { // first sign-in, then sign-out and in again
		for i := 0; i < 3; i++ {
			step(nil, nil) // nobody signed in, so no folder is known
		}
		for i := 0; i < 4; i++ {
			if r := step([]string{dir}, old); r != "" {
				t.Fatal("old files announced:", r)
			}
		}
	}
	now := map[string]fileInfo{dir + `\new.zip`: {500, t0}}
	for p, f := range old {
		now[p] = f
	}
	step([]string{dir}, now)
	if r := step([]string{dir}, now); r != dir+`\new.zip` {
		t.Fatal("a real download must still be announced:", r)
	}
}

func TestSecondTapKeepsTheResult(t *testing.T) {
	r := newRig(t)
	r.say("/shutdown")
	r.say(goodPW)
	r.id++
	r.want(r.poll(press(r.id, 7, "ok:"+r.f.lastID)), "Shut down in 10 seconds")
	r.id++
	if got := r.poll(press(r.id, 7, "ok:"+r.f.lastID)); got != "" || r.power != 1 {
		t.Fatal("second tap changed something:", got, r.power)
	}
}

func TestRepliesAreRetried(t *testing.T) {
	r := newRig(t)
	r.b.retryWait = time.Millisecond
	r.f.fail = 2
	r.want(r.say("/playtime"), "Send your password")
}
