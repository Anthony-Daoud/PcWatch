package main

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

const (
	sessionLength = 30 * time.Minute // counted from the password, not from the last command
	promptTTL     = 2 * time.Minute
	maxWrong      = 5
	lockoutLength = 15 * time.Minute
	hashRounds    = 600_000
)

func checkPasswordRules(pw string) error {
	switch {
	case len([]rune(pw)) < 8:
		return errors.New("use at least 8 characters")
	case strings.HasPrefix(pw, "/"):
		return errors.New("it can't start with /, because that marks a command")
	case strings.TrimSpace(pw) != pw:
		return errors.New("it can't start or end with a space")
	}
	return nil
}

// hashPassword returns "pbkdf2-sha256$rounds$salt$key". The password itself is never stored.
func hashPassword(pw string, rounds int) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, rounds, 32)
	if err != nil {
		return "", err
	}
	e := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", rounds, e.EncodeToString(salt), e.EncodeToString(key)), nil
}

func passwordMatches(hash, pw string) bool {
	f := strings.Split(hash, "$")
	if len(f) != 4 || f[0] != "pbkdf2-sha256" {
		return false
	}
	rounds, err := strconv.Atoi(f[1])
	salt, err1 := base64.RawStdEncoding.DecodeString(f[2])
	want, err2 := base64.RawStdEncoding.DecodeString(f[3])
	if err != nil || err1 != nil || err2 != nil || rounds < 1 || len(want) != 32 {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, pw, salt, rounds, len(want))
	return err == nil && subtle.ConstantTimeCompare(got, want) == 1
}

// gate is the password lock in front of every command. It lives in memory only,
// so a restart of the PC or the service always locks it again.
type gate struct {
	hash        func() string // current hash from the settings
	openedAt    time.Time
	openedWith  string // changing the password ends the session
	wrong       int
	lockedUntil time.Time
	askedAt     time.Time
	waiting     string // command to run once the password is right
}

func (g *gate) open(now time.Time) bool {
	age := now.Sub(g.openedAt)
	h := g.hash()
	return h != "" && !g.openedAt.IsZero() && g.openedWith == h && age >= 0 && age < sessionLength
}

func (g *gate) close() { g.openedAt, g.waiting, g.askedAt = time.Time{}, "", time.Time{} }

// ask is the reply to a command while locked.
func (g *gate) ask(cmd string, now time.Time) string {
	if g.hash() == "" {
		return "🔑 Commands are off until you set a password: run pcwatch.exe on the PC and choose 6."
	}
	if now.Before(g.lockedUntil) {
		return "⛔ Too many wrong passwords. Try again in " + humanDur(g.lockedUntil.Sub(now)) + "."
	}
	g.waiting, g.askedAt = cmd, now
	return "🔑 Send your password. It unlocks commands for 30 minutes."
}

// try checks a password. When it's right, it returns the command that was waiting.
func (g *gate) try(pw string, now time.Time) (reply, cmd string) {
	h := g.hash()
	switch {
	case h == "":
		return g.ask("", now), ""
	case now.Before(g.lockedUntil):
		return g.ask("", now), "" // not even checked
	case !passwordMatches(h, pw):
		g.wrong++
		if g.wrong >= maxWrong {
			g.wrong, g.lockedUntil = 0, now.Add(lockoutLength)
			g.close()
			return "⛔ 5 wrong passwords. Commands are blocked for 15 min.", ""
		}
		g.askedAt = now
		return fmt.Sprintf("❌ Wrong password. %d tries left.", maxWrong-g.wrong), ""
	}
	cmd = g.waiting
	g.close()
	g.wrong, g.openedAt, g.openedWith = 0, now, h
	return "🔓 Unlocked until " + now.Add(sessionLength).Local().Format("15:04") + ". Send /logout to lock it sooner.", cmd
}
