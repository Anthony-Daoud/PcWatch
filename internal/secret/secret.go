// Package secret checks and hashes the password for Telegram commands.
package secret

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
)

const Rounds = 600_000

// Check refuses weak or confusing passwords.
func Check(pw string) error {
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

// Hash returns "pbkdf2-sha256$rounds$salt$key". The password itself is never stored.
func Hash(pw string, rounds int) (string, error) {
	salt := make([]byte, 16)
	rand.Read(salt)
	key, err := pbkdf2.Key(sha256.New, pw, salt, rounds, 32)
	if err != nil {
		return "", err
	}
	e := base64.RawStdEncoding
	return fmt.Sprintf("pbkdf2-sha256$%d$%s$%s", rounds, e.EncodeToString(salt), e.EncodeToString(key)), nil
}

// Matches compares a password with its hash, in constant time.
func Matches(hash, pw string) bool {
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
