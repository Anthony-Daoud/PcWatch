package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMatchGame(t *testing.T) {
	c := Config{GameFolders: []string{`D:\Games\`}, Games: []string{`E:\Stuff\Hades`, `C:\x\GameLauncher.exe`}, IgnoreExes: []string{"tool.exe"}, UseGameBar: true}
	bar := map[string]bool{norm(`C:\Other\Doom.exe`): true}
	for exe, want := range map[string]string{
		`D:\Games\Elden Ring\Game\eldenring.exe`: "Elden Ring",
		`d:\games\Elden Ring\start.exe`:          "Elden Ring",
		`D:\Games\solo.exe`:                      "solo",
		`E:\Stuff\Hades\x64\Hades.exe`:           "Hades",
		`C:\x\GameLauncher.exe`:                  "GameLauncher",
		`C:\Other\DOOM.exe`:                      "DOOM",
		`D:\Games\Foo\UnityCrashHandler64.exe`:   "",
		`D:\Games\Foo\tool.exe`:                  "",
		`D:\GamesBackup\Foo\foo.exe`:             "",
		`C:\Windows\explorer.exe`:                "",
	} {
		_, got, _ := matchGame(exe, c, bar)
		if got != want {
			t.Errorf("%s: got %q want %q", exe, got, want)
		}
	}
	a, _, _ := matchGame(`D:\Games\Elden Ring\Game\eldenring.exe`, c, nil)
	b, _, _ := matchGame(`d:\games\elden ring\start.exe`, c, nil)
	if a != b {
		t.Error("two processes of one game must share a key")
	}
}

func TestTracker(t *testing.T) {
	var g gameTracker
	m := func(e string) (string, string, bool) { return e, e, true }
	t0 := time.Now()
	if r := g.update([]proc{{"old", t0.Add(-time.Hour)}}, m, t0); len(r) != 0 {
		t.Fatal("already-open games must not be announced", r)
	}
	if r := g.update([]proc{{"old", t0}, {"new", t0}}, m, t0); len(r) != 1 || !strings.Contains(r[0], "Opened: new") {
		t.Fatal(r)
	}
	g.update([]proc{{"new", t0}}, m, t0)
	g.update([]proc{{"new", t0}}, m, t0)
	r := g.update([]proc{{"new", t0}}, m, t0.Add(5*time.Minute))
	if len(r) != 1 || !strings.Contains(r[0], "Closed: old (open for 1 h 05 min)") {
		t.Fatal(r)
	}
	g.update(nil, m, t0) // one missed poll
	if r := g.update([]proc{{"new", t0}}, m, t0); len(r) != 0 {
		t.Fatal("quick relaunch must be silent", r)
	}
}

func TestDisk(t *testing.T) {
	const gb = 1 << 30
	for _, c := range []struct {
		prev      int
		free, tot uint64
		want      int
	}{{0, 100, 1000, 0}, {0, 19, 1000, 1}, {1, 21, 1000, 1}, {1, 23, 1000, 0}, {1, 4, 1000, 2}, {0, 15, 100, 0}, {0, 9, 100, 1}} {
		if got := diskLevel(c.prev, c.free*gb, c.tot*gb, 20, 5); got != c.want {
			t.Errorf("%+v got %d", c, got)
		}
	}
}

func ev(provider string, id string, data string) string {
	return `<Event xmlns='http://schemas.microsoft.com/win/2004/08/events/event'><System><Provider Name='` + provider +
		`'/><EventID Qualifiers='0'>` + id + `</EventID><Level>2</Level><TimeCreated SystemTime='2026-12-29T08:00:00.1234567Z'/></System><EventData>` + data + `</EventData></Event>`
}

func TestEvents(t *testing.T) {
	for _, c := range []struct{ xml, want string }{
		{ev("Microsoft-Windows-Kernel-Power", "41", `<Data Name='BugcheckCode'>278</Data>`), "code 0x116"},
		{ev("Microsoft-Windows-Kernel-Power", "41", `<Data Name='BugcheckCode'>0</Data>`), "unexpected"},
		{ev("Display", "4101", `<Data>nvlddmkm</Data><Data></Data>`), "recovered (nvlddmkm)"},
		{ev("nvlddmkm", "153", `<Data>\Device\Video3</Data><Data>Resetting TDR</Data>`), "event 153"},
		{ev("Application Error", "1000", `<Data>game.exe</Data><Data>1</Data><Data>2</Data><Data>nvwgf2umx.dll</Data><Data>1</Data><Data>2</Data><Data>c0000005</Data>`), "game.exe (module nvwgf2umx.dll, code 0xc0000005)"},
		{ev("Windows Error Reporting", "1001", `<Data></Data><Data>0</Data><Data>LiveKernelEvent</Data><Data>Not available</Data><Data>0</Data><Data>141</Data>`), "GPU hang"},
	} {
		e, err := parseEvent(c.xml)
		if err != nil || e.time().IsZero() {
			t.Fatal(err)
		}
		if m, _ := describeEvent(e, time.Now()); !strings.Contains(m, c.want) {
			t.Errorf("got %q want %q", m, c.want)
		}
	}
	e, _ := parseEvent(ev("User32", "1074", `<Data Name='param5'>restart</Data>`))
	if !strings.Contains(shutdownText(e), "restarting") {
		t.Error("restart")
	}
}

func TestOutboxRetriesAndHidesToken(t *testing.T) {
	var got []string
	fail := true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail {
			w.WriteHeader(500)
			w.Write([]byte(`{"ok":false,"description":"x"}`))
			return
		}
		var b struct{ Text string }
		json.NewDecoder(r.Body).Decode(&b)
		got = append(got, b.Text)
		w.Write([]byte(`{"ok":true,"result":{}}`))
	}))
	tg := newTelegram(Config{BotToken: "SECRET", ChatID: 1, APIBase: srv.URL})
	o := newOutbox(tg, []string{"a"}, func([]string) {})
	o.Add("b")
	if o.drain(context.Background()) == nil || len(o.snapshot()) != 2 {
		t.Fatal("failed messages must be kept")
	}
	fail = false
	if err := o.drain(context.Background()); err != nil || strings.Join(got, "") != "ab" {
		t.Fatal(err, got)
	}
	srv.Close()
	if err := tg.Send(context.Background(), "x"); err == nil || strings.Contains(err.Error(), "SECRET") {
		t.Fatal("token leak or no error:", err)
	}
}
