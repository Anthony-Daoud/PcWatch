package main

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"pcwatch/internal/link"
)

func TestUpdateOnlyAcceptsOurSignature(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	key := base64.StdEncoding.EncodeToString(pub)
	exe := []byte("MZ new version")
	sign := func(k ed25519.PrivateKey, version string, file []byte) []byte {
		h := sha256.Sum256(file)
		s := link.Signature{Version: version, SHA256: hex.EncodeToString(h[:])}
		s.Sig = base64.StdEncoding.EncodeToString(ed25519.Sign(k, link.SignedText(s.Version, s.SHA256)))
		b, _ := json.Marshal(s)
		return b
	}
	good := sign(priv, "1.3.0", exe)
	if err := checkUpdate(key, "1.3.0", "1.2.0", exe, good); err != nil {
		t.Fatal(err)
	}
	relabeled := []byte(strings.Replace(string(sign(priv, "1.1.0", exe)), "1.1.0", "1.3.0", 1))
	for name, err := range map[string]error{
		"changed file":         checkUpdate(key, "1.3.0", "1.2.0", []byte("MZ evil"), good),
		"another key":          checkUpdate(key, "1.3.0", "1.2.0", exe, sign(other, "1.3.0", exe)),
		"old version":          checkUpdate(key, "1.1.0", "1.2.0", exe, sign(priv, "1.1.0", exe)),
		"old one, new tag":     checkUpdate(key, "1.3.0", "1.2.0", exe, sign(priv, "1.1.0", exe)),
		"relabeled signature":  checkUpdate(key, "1.3.0", "1.2.0", exe, relabeled),
		"same version":         checkUpdate(key, "1.2.0", "1.2.0", exe, sign(priv, "1.2.0", exe)),
		"no key in this build": checkUpdate("", "1.3.0", "1.2.0", exe, good),
		"no signature":         checkUpdate(key, "1.3.0", "1.2.0", exe, nil),
		"empty signature":      checkUpdate(key, "1.3.0", "1.2.0", exe, []byte("{}")),
	} {
		if err == nil {
			t.Error("accepted:", name)
		}
	}
}

func TestNewestRelease(t *testing.T) {
	asset := func(v, n string) string {
		return `{"name":"` + n + `","browser_download_url":"https://github.com/Anthony-Daoud/PcWatch/releases/download/` + v + `/` + n + `"}`
	}
	r, err := newestRelease([]byte(`[
		{"tag_name":"v9.0.0","prerelease":true,"assets":[` + asset("v9.0.0", "a.exe") + `,` + asset("v9.0.0", "a.exe.sig") + `]},
		{"tag_name":"v8.0.0","assets":[` + asset("v8.0.0", "a.exe") + `]},
		{"tag_name":"v7.0.0","assets":[{"name":"a.exe","browser_download_url":"https://evil.example/a.exe"},{"name":"a.exe.sig","browser_download_url":"https://evil.example/s"}]},
		{"tag_name":"v1.9.0","assets":[` + asset("v1.9.0", "a.exe") + `,` + asset("v1.9.0", "a.exe.sig") + `]},
		{"tag_name":"v1.10.0","assets":[` + asset("v1.10.0", "a.exe") + `,` + asset("v1.10.0", "a.exe.sig") + `]}]`))
	if err != nil || r.Version != "1.10.0" || !strings.HasSuffix(r.Sig, ".sig") {
		t.Error(r, err)
	}
	if r, err := newestRelease([]byte(`[]`)); err != nil || r.Version != "" {
		t.Error(r, err)
	}
}

func TestDriverVersion(t *testing.T) {
	for in, want := range map[string]string{"32.0.15.6636": "566.36", "31.0.15.3179": "531.79", "32.0.16.1047": "610.47", "27.21.14.5671": "456.71", "10.0.1": "", "": "", "a.b.c.d": ""} {
		if got := driverVersion(in); got != want {
			t.Errorf("%s: %s", in, got)
		}
	}
}

func TestNvidiaAnswers(t *testing.T) {
	list := `<?xml version="1.0"?><LookupValueSearch><LookupValues>
		<LookupValue ParentID="127"><Name>GeForce RTX 4060</Name><Value>1023</Value></LookupValue>
		<LookupValue ParentID="127"><Name>NVIDIA GeForce RTX 4060 Ti</Name><Value>1022</Value></LookupValue></LookupValues></LookupValueSearch>`
	if id, err := findProduct([]byte(list), "NVIDIA GeForce RTX 4060 Ti"); err != nil || id.Product != "1022" || id.Series != "127" {
		t.Error(id, err)
	}
	if _, err := findProduct([]byte(list), "NVIDIA GeForce RTX 4060 Laptop GPU"); err == nil {
		t.Error("must not guess another card")
	}
	d, err := parseLatest([]byte(`{"Success":"1","IDS":[{"downloadInfo":{"Version":"566.36","ReleaseDateTime":"Thu Dec 05, 2024","DetailsURL":"https%3A%2F%2Fwww.nvidia.com%2Fen-us%2Fdrivers%2Fdetails%2F237153%2F"}}]}`))
	if err != nil || d != (latestDriver{"566.36", "5 Dec 2024", "https://www.nvidia.com/en-us/drivers/details/237153/"}) {
		t.Errorf("%+v %v", d, err)
	}
	d, _ = parseLatest([]byte(`{"IDS":[{"downloadInfo":{"Version":"566.36","DetailsURL":"https://nvidia.com.evil.example/x"}}]}`))
	if d.URL != "" {
		t.Error("foreign link passed on:", d.URL)
	}
	for _, bad := range []string{"", "<html>", "{}", `{"IDS":[]}`, `{"IDS":[{"downloadInfo":{"Version":"soon"}}]}`} {
		if _, err := parseLatest([]byte(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestDriverCompare(t *testing.T) {
	b := driverBook{}
	t0 := time.Now()
	play := func(v string, n int, gpu, temp float64, at time.Time) {
		for i := 0; i < n; i++ {
			b.add(v, "Hades", sample{hasGPU: true, gpu: gpu, temp: temp, fps: gpu + 10, low: gpu - 20}, true, at)
		}
	}
	play("561.09", 360, 85, 68, t0.Add(-time.Hour))
	b.get("561.09", t0.Add(-time.Hour)).Errors = 3
	if got := b.compare("561.09"); !strings.Contains(got, "No older driver") {
		t.Error(got)
	}
	if got := b.compare("566.36"); !strings.Contains(got, "Play a game") {
		t.Error(got)
	}
	play("566.36", 180, 87, 66, t0)
	got := b.compare("566.36")
	if !strings.Contains(got, "Driver errors: 0 in 30 min of play (was 3 in 1 h 00 min)") || !strings.Contains(got, "Hades: 97 FPS, 1% low 67 (was 95, 65), GPU 87%, 66°C (was 85%, 68°C)") {
		t.Error(got)
	}
	for i := 0; i < 9; i++ {
		b.add("60"+string(rune('0'+i))+".00", "x", sample{hasGPU: true}, true, t0.Add(time.Duration(i+1)*time.Hour))
	}
	if len(b) != keepDrivers || b["608.00"] == nil {
		t.Error(b.order())
	}
	b.add("", "x", sample{hasGPU: true}, true, t0)
	if b[""] != nil {
		t.Error("unknown driver stored")
	}
}

func TestNetTest(t *testing.T) {
	var up int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/__down" {
			w.Write(make([]byte, 1<<20))
			return
		}
		n, _ := io.Copy(io.Discard, r.Body)
		up += n
	}))
	defer srv.Close()
	oldB, oldP := speedBase, pingHost
	defer func() { speedBase, pingHost = oldB, oldP }()
	speedBase, pingHost = srv.URL, strings.TrimPrefix(srv.URL, "http://")
	got := netTest(context.Background())
	if strings.Count(got, "Mbit/s") != 2 || !strings.Contains(got, "Ping: ") || strings.Contains(got, "failed") || up == 0 {
		t.Error(got)
	}
	srv.Close()
	if got := netTest(context.Background()); strings.Count(got, "failed (") != 2 || !strings.Contains(got, "no answer") {
		t.Error(got)
	}
}

func TestUpdateCommand(t *testing.T) {
	r := newRig(t)
	started := make(chan bool, 1)
	version, fail := "1.3.0", error(nil)
	r.b.act.FindUpdate = func(context.Context) (string, func(context.Context) error, error) {
		return version, func(context.Context) error { started <- true; return fail }, nil
	}
	r.want(r.say("/update"), "Send your password")
	r.want(r.say(goodPW), "Install version 1.3.0?")
	if len(started) != 0 {
		t.Fatal("installed without asking")
	}
	r.id++
	r.want(r.poll(press(r.id, 7, "ok:"+r.f.lastID)), "Downloading")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("never started")
	}
	version = ""
	r.want(r.say("/update"), "latest version")
	r.b.act.FindUpdate = func(context.Context) (string, func(context.Context) error, error) {
		return "", nil, errors.New("not set up")
	}
	r.want(r.say("/update"), "❌ not set up")
}

// A new bot counts its messages from its own number, so the old position must be forgotten.
func TestNewBotStartsFresh(t *testing.T) {
	s := State{Offset: 500, Pending: []string{"for the old chat"}}
	s.forBot("111:AAA")
	if s.Offset != 500 || len(s.Pending) != 1 {
		t.Error("an update from an older version must keep its position")
	}
	s.forBot("111:BBB") // same bot, token replaced after /revoke
	if s.Offset != 500 {
		t.Error("same bot lost its position")
	}
	s.forBot("222:CCC")
	if s.Offset != 0 || len(s.Pending) != 0 {
		t.Errorf("%+v", s)
	}
}

// Found on a real PC: the answer was lost, because its context ended before it was ready.
func TestSlowCommandsAnswerLater(t *testing.T) {
	r := newRig(t)
	done := make(chan error, 1)
	r.b.act.Driver = func(ctx context.Context) string {
		time.Sleep(200 * time.Millisecond)
		done <- ctx.Err()
		return "DRIVER"
	}
	r.say("/driver")
	r.f.updates = []string{msg(50, 7, 7, 0, goodPW)}
	ctx, cancel := context.WithCancel(context.Background())
	if err := r.b.Poll(ctx); err != nil {
		t.Fatal(err)
	}
	cancel() // what the service does after every look
	if err := <-done; err != nil {
		t.Fatal("cancelled before it was done:", err)
	}
}

func TestReleaseKeyIsUsable(t *testing.T) {
	if b, err := base64.StdEncoding.DecodeString(updateKey); err != nil || len(b) != ed25519.PublicKeySize {
		t.Fatal("updateKey is not a public key:", err)
	}
}
