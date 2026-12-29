package main

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestPasswordHash(t *testing.T) {
	a, _ := hashPassword("correct horse", 1000)
	b, _ := hashPassword("correct horse", 1000)
	if a == b || strings.Contains(a, "correct") {
		t.Fatal("hash must be salted and must not contain the password")
	}
	if !passwordMatches(a, "correct horse") || passwordMatches(a, "Correct horse") || passwordMatches(a, "") {
		t.Fatal("wrong match result")
	}
	for _, bad := range []string{"", "x", "pbkdf2-sha256$0$AA$AA", "pbkdf2-sha256$1000$AA$", "plain$1$a$b", a[:len(a)-4]} {
		if passwordMatches(bad, "") || passwordMatches(bad, "correct horse") {
			t.Errorf("damaged hash %q accepted a password", bad)
		}
	}
	for _, pw := range []string{"short", "/shutdown1", " padded pw", "padded pw "} {
		if checkPasswordRules(pw) == nil {
			t.Errorf("%q should be refused", pw)
		}
	}
	if err := checkPasswordRules("correct horse"); err != nil {
		t.Error(err)
	}
}

type rig struct {
	t     *testing.T
	f     *fakeTG
	b     *Bot
	hash  string
	clock time.Time
	runs  int // how often a protected action ran
	power int
	id    int
}

const goodPW = "correct horse"

func newRig(t *testing.T) *rig {
	r := &rig{t: t, f: &fakeTG{}, clock: time.Now()}
	r.hash, _ = hashPassword(goodPW, 1000)
	srv := httptest.NewServer(r.f)
	t.Cleanup(srv.Close)
	r.b = newBot(newTelegram(Config{BotToken: "T", ChatID: 7, APIBase: srv.URL}), Actions{
		Status: func() string { r.runs++; return "STATUS" },
		Power:  func(bool, time.Duration) error { r.power++; return nil },
	}, func() string { return r.hash }, 0, func(int) {})
	r.b.now = func() time.Time { return r.clock }
	return r
}

func (r *rig) poll(up string) string {
	r.f.updates, r.f.sent = []string{up}, nil
	if err := r.b.Poll(context.Background()); err != nil {
		r.t.Fatal(err)
	}
	return strings.Join(r.f.sent, ";")
}

func (r *rig) say(text string) string { r.id++; return r.poll(msg(r.id, 7, 7, 0, text)) }

func (r *rig) want(got, part string) {
	r.t.Helper()
	if !strings.Contains(got, part) {
		r.t.Fatalf("got %q, want %q", got, part)
	}
}

func TestPasswordIsNeededEvery30Minutes(t *testing.T) {
	r := newRig(t)
	r.want(r.say("/status"), "Send your password")
	if r.runs != 0 {
		t.Fatal("ran without a password")
	}
	r.want(r.say(goodPW), "Unlocked")
	if r.runs != 1 || r.f.deleted != 1 {
		t.Fatal("the waiting command must run once and the password must be deleted", r.runs, r.f.deleted)
	}
	r.clock = r.clock.Add(29 * time.Minute)
	r.want(r.say("/status"), "STATUS")
	// Using it must not extend the 30 minutes.
	r.clock = r.clock.Add(time.Minute)
	r.want(r.say("/status"), "Send your password")
	if r.runs != 2 {
		t.Fatal(r.runs)
	}
}

func TestEveryCommandIsLocked(t *testing.T) {
	r := newRig(t)
	for _, c := range menuCommands {
		r.want(r.say("/"+c[0]), "Send your password")
	}
	r.want(r.say("/unknown"), "Send your password")
}

func TestLockout(t *testing.T) {
	r := newRig(t)
	r.say("/status")
	for i := 4; i > 0; i-- {
		r.want(r.say("wrong password"), "Wrong password")
	}
	r.want(r.say("wrong password"), "blocked for 15 min")
	r.want(r.say("/status"), "Too many wrong passwords")
	r.say(goodPW)
	r.clock = r.clock.Add(14 * time.Minute)
	r.want(r.say("/status"), "Too many wrong passwords")
	if r.runs != 0 {
		t.Fatal("lockout bypassed")
	}
	r.clock = r.clock.Add(time.Minute)
	r.want(r.say("/status"), "Send your password")
	r.want(r.say(goodPW), "Unlocked")
}

func TestNoPasswordMeansNoCommands(t *testing.T) {
	r := newRig(t)
	r.hash = ""
	r.want(r.say("/status"), "Commands are off")
	r.say("")
	r.say("anything")
	if r.runs != 0 {
		t.Fatal("must fail closed")
	}
}

func TestSessionEnds(t *testing.T) {
	r := newRig(t)
	unlock := func() { t.Helper(); r.say("/status"); r.want(r.say(goodPW), "Unlocked") }
	unlock()
	r.want(r.say("/logout"), "locked")
	r.want(r.say("/status"), "Send your password")
	r.b.gate.close()
	unlock()
	r.hash, _ = hashPassword("another password", 1000) // changed on the PC
	r.want(r.say("/status"), "Send your password")
	r.hash, _ = hashPassword(goodPW, 1000)
	r.b.gate.close()
	unlock()
	r.clock = r.clock.Add(-time.Hour) // clock moved back
	r.want(r.say("/status"), "Send your password")
}

func TestConfirmButtonNeedsSession(t *testing.T) {
	r := newRig(t)
	r.say("/shutdown")
	r.want(r.say(goodPW), "Shut down the PC")
	r.say("/logout")
	r.id++
	r.want(r.poll(press(r.id, 7, "ok:"+r.f.lastID)), "Locked")
	if r.power != 0 {
		t.Fatal("shut down while locked")
	}
}

func TestStrangerWithTheRightPassword(t *testing.T) {
	r := newRig(t)
	r.say("/status") // the owner was just asked
	r.id++
	if got := r.poll(msg(r.id, 8, 8, 0, goodPW)); got != "" || r.runs != 0 || r.f.deleted != 0 {
		t.Fatal("a stranger got a reaction:", got)
	}
	r.id++
	if got := r.poll(msg(r.id, 8, 8, 0, "/status")); got != "" || r.runs != 0 {
		t.Fatal("a stranger got a reaction:", got)
	}
}

func TestLatePassword(t *testing.T) {
	r := newRig(t)
	r.say("/status")
	r.clock = r.clock.Add(3 * time.Minute)
	r.want(r.say(goodPW), "took too long")
	if r.f.deleted != 1 || r.runs != 0 {
		t.Fatal("late password must be deleted and not used")
	}
	if got := r.say("just chatting"); got != "" || r.f.deleted != 1 {
		t.Fatal("normal text must be left alone:", got)
	}
}

func TestPasswordIsNeverLogged(t *testing.T) {
	var sb strings.Builder
	old := logOut
	logOut = &sb
	defer func() { logOut = old }()
	r := newRig(t)
	r.say("/status")
	r.say("wrong-secret-1")
	r.say(goodPW)
	if strings.Contains(sb.String(), "secret") || strings.Contains(sb.String(), goodPW) {
		t.Fatal(sb.String())
	}
}
