package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type fakeTG struct {
	updates []string
	sent    []string
	deleted int
	fail    int    // answer this many messages with an error
	lastID  string // callback id offered by the last confirmation
}

func (f *fakeTG) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if strings.HasSuffix(r.URL.Path, "/sendPhoto") {
		p, _, err := r.FormFile("photo")
		if err != nil || r.FormValue("chat_id") != "7" {
			w.Write([]byte(`{"ok":false}`))
			return
		}
		b, _ := io.ReadAll(p)
		f.sent = append(f.sent, "photo:"+string(b))
		w.Write([]byte(`{"ok":true,"result":{}}`))
		return
	}
	var b struct {
		Offset int
		Text   string
		Markup struct {
			Rows [][]struct {
				Data string `json:"callback_data"`
			} `json:"inline_keyboard"`
		} `json:"reply_markup"`
	}
	json.NewDecoder(r.Body).Decode(&b)
	res := "true"
	switch {
	case strings.HasSuffix(r.URL.Path, "/getUpdates"):
		res = "[" + strings.Join(f.updates, ",") + "]"
		f.updates = nil
	case strings.HasSuffix(r.URL.Path, "/deleteMessage"):
		f.deleted++
	case b.Text != "" && f.fail > 0:
		f.fail--
		w.WriteHeader(502)
		fmt.Fprint(w, `{"ok":false}`)
		return
	case b.Text != "":
		f.sent = append(f.sent, b.Text)
		if len(b.Markup.Rows) > 0 {
			f.lastID = strings.TrimPrefix(b.Markup.Rows[0][0].Data, "ok:")
		}
	}
	fmt.Fprintf(w, `{"ok":true,"result":%s}`, res)
}

func msg(id int, from, chat int64, age time.Duration, text string) string {
	return fmt.Sprintf(`{"update_id":%d,"message":{"message_id":1,"from":{"id":%d},"chat":{"id":%d},"date":%d,"text":%q}}`,
		id, from, chat, time.Now().Add(-age).Unix(), text)
}

func press(id int, from int64, data string) string {
	return fmt.Sprintf(`{"update_id":%d,"callback_query":{"id":"q","from":{"id":%d},"data":%q,"message":{"message_id":2,"chat":{"id":7}}}}`, id, from, data)
}

func TestBot(t *testing.T) {
	f := &fakeTG{}
	srv := httptest.NewServer(f)
	defer srv.Close()
	var did []string
	saved := 0
	b := newBot(newTelegram(Config{BotToken: "T", ChatID: 7, APIBase: srv.URL}), Actions{
		Status: func() string { return "STATUS" },
		Lock:   func() error { did = append(did, "lock"); return nil },
		Power: func(r bool, d time.Duration) error {
			did = append(did, fmt.Sprintf("power restart=%v %s offset=%d", r, d, saved))
			return nil
		},
		Cancel: func() error { did = append(did, "cancel"); return nil },
	}, func() string { return "h" }, 0, func(n int) { saved = n })
	b.gate.openedAt, b.gate.openedWith = b.now(), "h"
	poll := func(ups ...string) string {
		f.updates, f.sent, did = ups, nil, nil
		if err := b.Poll(context.Background()); err != nil {
			t.Fatal(err)
		}
		return strings.Join(did, ";") + "|" + strings.Join(f.sent, ";")
	}
	if r := poll(msg(1, 7, 7, 0, "/status@my_bot")); r != "|STATUS" {
		t.Error(r)
	}
	if r := poll(msg(2, 8, 8, 0, "/lock"), msg(3, 8, 7, 0, "/lock"), msg(4, 7, -100, 0, "/lock")); r != "|" {
		t.Error("strangers and groups must get nothing:", r)
	}
	if r := poll(msg(5, 7, 7, 2*time.Minute, "/lock")); !strings.HasPrefix(r, "|Ignored /lock") {
		t.Error("old commands must not run:", r)
	}
	if r := poll(msg(5, 7, 7, 0, "/lock")); r != "|" {
		t.Error("an update must not run twice:", r)
	}
	if r := poll(msg(6, 7, 7, 0, "/shutdown 30")); !strings.HasPrefix(r, "|Shut down the PC in 30 min?") {
		t.Error("must ask first:", r)
	}
	id := f.lastID
	if r := poll(press(7, 8, "ok:"+id)); r != "|" {
		t.Error("stranger pressed the button:", r)
	}
	if r := poll(press(8, 7, "ok:"+id)); !strings.HasPrefix(r, "power restart=false 30m0s offset=9|") {
		t.Error("offset must be saved before acting:", r)
	}
	if r := poll(press(9, 7, "ok:"+id)); r != "|" {
		t.Error("a button works once:", r)
	}
	poll(msg(10, 7, 7, 0, "/restart"))
	if r := poll(press(11, 7, "no:"+f.lastID)); r != "|Not doing it." {
		t.Error(r)
	}
	poll(msg(12, 7, 7, 0, "/restart"))
	if r := b.confirm("ok:"+f.lastID, time.Now().Add(2*time.Minute)); !strings.Contains(r, "expired") || len(did) != 0 {
		t.Error("late confirmation ran:", r)
	}
	if r := poll(msg(13, 7, 7, 0, "/shutdown tomorrow")); !strings.HasPrefix(r, "|Use a time") {
		t.Error(r)
	}
	if r := poll(msg(14, 7, 7, 0, "/nope")); !strings.Contains(r, "/load") {
		t.Error(r)
	}
}

func TestParseDelay(t *testing.T) {
	for s, want := range map[string]time.Duration{"": 0, "30": 30 * time.Minute, "45m": 45 * time.Minute, "10min": 10 * time.Minute, "2h": 2 * time.Hour, "1d": 24 * time.Hour, "1h30m": 90 * time.Minute} {
		if d, err := parseDelay(s, 24*time.Hour); err != nil || d != want {
			t.Errorf("%q: %v %v", s, d, err)
		}
	}
	for _, s := range []string{"-5", "2d", "5s", "x", "99999999999999999999"} {
		if d, err := parseDelay(s, 24*time.Hour); err == nil {
			t.Errorf("%q accepted as %v", s, d)
		}
	}
}

func TestPlaytime(t *testing.T) {
	h := history{}
	now := time.Now()
	h.add([]string{"Old"}, time.Hour, now.AddDate(0, 0, -100))
	h.add([]string{"A"}, time.Hour, now.AddDate(0, 0, -10))
	h.add([]string{"A", "B"}, 90*time.Minute, now)
	h.add([]string{"B"}, time.Hour, now)
	if r := h.report(7, now); !strings.Contains(r, "days: 4 h 00 min\nB: 2 h 30 min\nA: 1 h 30 min") {
		t.Error(r)
	}
	if r := h.report(30, now); !strings.Contains(r, "A: 2 h 30 min") {
		t.Error(r)
	}
	if len(h) != 2 {
		t.Error("old days must be dropped", h)
	}
}

func TestGPU(t *testing.T) {
	if r := gpuText("NVIDIA GeForce RTX 4060 Ti, 37, 61, 2048, 8188, 88.12\r"); r != "GPU: 37%, 61°C, VRAM 2.0/8.0 GB, 88 W (NVIDIA GeForce RTX 4060 Ti)" {
		t.Error(r)
	}
	if r := gpuText("X, 5, 40, 1024, 4096, [N/A]"); r != "GPU: 5%, 40°C, VRAM 1.0/4.0 GB (X)" {
		t.Error(r)
	}
}

func TestScreenshot(t *testing.T) {
	r := newRig(t)
	taken := 0
	r.b.act.Screenshot = func() ([][]byte, error) { taken++; return [][]byte{[]byte("one"), []byte("two")}, nil }
	r.want(r.say("/screenshot"), "Send your password")
	if taken != 0 {
		t.Fatal("captured without a password")
	}
	r.want(r.say(goodPW), "photo:one;photo:two")
	r.b.act.Screenshot = func() ([][]byte, error) { return nil, errors.New("the PC is locked") }
	r.want(r.say("/screenshot@my_bot"), "❌ the PC is locked")
}

func TestSplitShots(t *testing.T) {
	if s, err := splitShots([]byte("\x02\x00\x00\x00ab\x01\x00\x00\x00c")); err != nil || len(s) != 2 || string(s[0]) != "ab" || string(s[1]) != "c" {
		t.Error(s, err)
	}
	for _, bad := range []string{"", "\x01", "\x05\x00\x00\x00ab", "\x00\x00\x00\x00", "\xff\xff\xff\xffa", "\x01\x00\x00\x00a\x01"} {
		if _, err := splitShots([]byte(bad)); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}
