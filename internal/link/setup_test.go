package link

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const tok = "123456789:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func TestSetupFile(t *testing.T) {
	s := Setup{BotToken: tok, ChatID: 7, Password: "h", GameFolders: []string{`D:\Games`}}
	p, sum, err := WriteSetup(s)
	if err != nil {
		t.Fatal(err)
	}
	got, err := ReadSetup(p, sum)
	if err != nil || got.BotToken != tok || got.ChatID != 7 || got.GameFolders[0] != `D:\Games` {
		t.Fatal(got, err)
	}
	if _, err := os.Stat(p); err == nil {
		t.Error("the file with the token must be deleted")
	}
	p, sum, _ = WriteSetup(s)
	b, _ := os.ReadFile(p)
	os.WriteFile(p, []byte(strings.Replace(string(b), `"chat_id":7`, `"chat_id":8`, 1)), 0o600)
	if _, err := ReadSetup(p, sum); err == nil {
		t.Error("a swapped file was accepted")
	}
	for _, bad := range []Setup{{BotToken: "x", ChatID: 7}, {BotToken: tok, ChatID: -5}, {BotToken: tok}, {BotToken: tok, ChatID: 7, GameFolders: []string{"x"}}} {
		if bad.Check() == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestTelegramSetup(t *testing.T) {
	polls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case !strings.Contains(r.URL.Path, tok):
			w.WriteHeader(401)
			w.Write([]byte(`{"ok":false}`))
		case strings.HasSuffix(r.URL.Path, "getMe"):
			w.Write([]byte(`{"ok":true,"result":{"username":"my_bot"}}`))
		default:
			polls++
			if polls == 1 {
				w.Write([]byte(`{"ok":true,"result":[{"update_id":4,"message":{"chat":{"id":-9,"type":"group"}}}]}`))
				return
			}
			w.Write([]byte(`{"ok":true,"result":[{"update_id":5,"message":{"chat":{"id":7,"type":"private","first_name":"A","username":"b"}}}]}`))
		}
	}))
	defer srv.Close()
	old := TelegramBase
	defer func() { TelegramBase = old }()
	TelegramBase = srv.URL
	if n, err := BotName(context.Background(), tok); n != "my_bot" || err != nil {
		t.Error(n, err)
	}
	if _, err := BotName(context.Background(), "1:x"); err == nil || !strings.Contains(err.Error(), "BotFather") {
		t.Error(err)
	}
	off := 0
	if p, err := WaitForMessage(context.Background(), tok, &off); err != nil || p != (Person{7, "A (@b)"}) || off != 6 {
		t.Error(p, off, err)
	}
	srv.Close()
	if _, err := BotName(context.Background(), tok); err == nil || strings.Contains(err.Error(), "AAAA") {
		t.Error("the token must not show in errors:", err)
	}
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{{"2.2.0", "2.1.9", 1}, {"v2.2", "2.2.0", 0}, {"2.9.0", "2.10.0", -1}, {"", "0.0.1", -1}, {"610.47", "566.36", 1}, {"566.36", "566.4", 1}} {
		if got := CompareVersions(c.a, c.b); got != c.want {
			t.Error(c, got)
		}
	}
}

func TestTestVersionsAreOlder(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.0.0", "2.1.0", true}, {"2.1.0", "1.0.0", false}, {"1.0.1", "1.0.0", true}, {"1.0.0", "1.0.0", false}, {"2.1.0", "2.0.0", true}, {"3.0.0", "1.9.0", true}} {
		if got := Newer(c.a, c.b); got != c.want {
			t.Error(c)
		}
	}
}
