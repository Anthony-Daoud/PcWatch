package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"pcwatch/internal/link"
)

func TestRecorder(t *testing.T) {
	r := recorder{dir: filepath.Join(t.TempDir(), "sessions")}
	t0 := time.Unix(1798750000, 0)
	s := sample{cpu: 40, ramUsed: 10, ramTotal: 16, hasGPU: true, gpu: 90, temp: 65, vramUsed: 6, vramTotal: 8}
	temps := []link.Temp{{Name: "SSD A", C: 38}}
	at := func(sec int, titles ...string) {
		if err := r.add(titles, s, temps, "566.36", t0.Add(time.Duration(sec)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	at(0, "A")
	at(10, "A", "B")
	at(20, "B")
	at(40, "A", "B") // A came back within a minute
	at(200, "B")
	at(210, "A", "B") // a new session of A
	l := link.List(r.dir)
	n := map[string]int{}
	for _, i := range l {
		n[i.Game] += i.N * 100
		n[i.Game]++
	}
	if len(l) != 3 || n["A"] != 402 || n["B"] != 501 {
		t.Fatal(n, l)
	}
	x, err := link.Load(r.dir, l[0].ID)
	if err != nil || x.Info.Driver != "566.36" || x.Temps[0] != "SSD A" || x.VRAMTotal != 8 {
		t.Error(x.Header, err)
	}
	os.RemoveAll(r.dir) // charts cleared while playing
	r.add([]string{"A"}, s, temps, "566.36", t0.Add(220*time.Second))
	at(230, "A")
	if len(link.List(r.dir)) != 1 {
		t.Error("must start again after clearing")
	}
	f, _ := filepath.Glob(r.dir + "/*.pcw")
	os.Chtimes(f[0], t0.AddDate(-2, 0, 0), t0.AddDate(-2, 0, 0))
	pruneSessions(r.dir, t0)
	if len(link.List(r.dir)) != 0 {
		t.Error("old sessions stay")
	}
}

func TestAlertHistory(t *testing.T) {
	for text, want := range map[string]link.Alert{
		"🖥 Graphics driver crashed": {Text: "Graphics driver crashed", Trouble: true},
		"⚠️ Unexpected":             {Text: "Unexpected", Trouble: true},
		"🔴 S is failing: x":         {Text: "S is failing: x", Trouble: true},
		"🔴 PC is shutting down":     {Text: "PC is shutting down"},
		"🎮 Opened: Hades":           {Text: "Opened: Hades"},
		"No emoji here":             {Text: "No emoji here"},
	} {
		if got := toAlert(text, time.Time{}); got != want {
			t.Errorf("%q: %+v", text, got)
		}
	}
	var l []link.Alert
	for i := 0; i < 1000; i++ {
		l = addAlert(l, link.Alert{Text: "x"})
	}
	if len(l) != keepAlerts {
		t.Error(len(l))
	}
}

func TestGameList(t *testing.T) {
	now := time.Now()
	h, p := history{}, perfBook{}
	h.add([]string{"Old"}, 2*time.Hour, now.AddDate(0, 0, -40))
	h.add([]string{"New"}, 3*time.Hour, now)
	p.add([]string{"New"}, sample{cpu: 1}, now)
	g := gameList(p, h, []link.Info{{Game: "Charted", End: now.AddDate(0, 0, -1)}}, now)
	if len(g) != 3 || g[0].Title != "New" || g[1].Title != "Charted" || g[2].Title != "Old" || g[0].Hours30 != 3 || g[2].Hours30 != 0 {
		t.Errorf("%+v", g)
	}
}

// The window must never see or change what protects the bot.
func TestSettingsCantTouchSecrets(t *testing.T) {
	c := defaultConfig()
	c.BotToken, c.ChatID, c.Password, c.GameFolders = "TOKEN", 7, "HASH", []string{`D:\Games`}
	s := settingsOf(c)
	j, _ := json.Marshal(s)
	if strings.Contains(string(j), "TOKEN") || strings.Contains(string(j), "HASH") || !strings.Contains(string(j), `D:\\Games`) {
		t.Fatal(string(j))
	}
	s.GPUHot = 90
	s.GameFolders = nil
	good, _ := json.Marshal(s)
	n, err := applySettings(c, good)
	if err != nil || n.GPUHot != 90 || len(n.GameFolders) != 0 || n.BotToken != "TOKEN" || n.Password != "HASH" || n.PCName != c.PCName {
		t.Errorf("%+v %v", n, err)
	}
	evil := `{"bot_token":"X","chat_id":666,"password_hash":"","api_base":"http://evil","gpu_hot_c":85,"ssd_hot_c":70,"download_min_mb":100,"low_disk_gb":20}`
	n, err = applySettings(c, []byte(evil))
	if err == nil || n.BotToken != "TOKEN" || n.ChatID != 7 || n.APIBase != "" {
		t.Errorf("unknown fields must be refused: %+v %v", n, err)
	}
}
