package link

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// early are the test versions from before 1.0. They count as older than it, so their numbers
// can't be used again: after 1.x comes 3.0.
var early = map[string]bool{"2.0.0": true, "2.1.0": true, "2.2.0": true}

// Newer says whether PCWatch version a is newer than b.
func Newer(a, b string) bool {
	a, b = strings.TrimPrefix(a, "v"), strings.TrimPrefix(b, "v")
	if early[a] != early[b] {
		return early[b]
	}
	return CompareVersions(a, b) > 0
}

// CompareVersions returns -1, 0 or 1. A leading v is ignored; anything odd counts as 0.
func CompareVersions(a, b string) int {
	x, y := strings.Split(strings.TrimPrefix(a, "v"), "."), strings.Split(strings.TrimPrefix(b, "v"), ".")
	for i := 0; i < max(len(x), len(y)); i++ {
		n, m := 0, 0
		if i < len(x) {
			n, _ = strconv.Atoi(x[i])
		}
		if i < len(y) {
			m, _ = strconv.Atoi(y[i])
		}
		if n != m {
			if n < m {
				return -1
			}
			return 1
		}
	}
	return 0
}

// ---- handing a new setup to the part with administrator rights ----

// Setup is what the window collected. The password is already hashed.
type Setup struct {
	BotToken    string   `json:"bot_token"`
	ChatID      int64    `json:"chat_id"`
	Password    string   `json:"password_hash,omitempty"`
	GameFolders []string `json:"game_folders,omitempty"`
}

var tokenPattern = regexp.MustCompile(`^[0-9]{5,15}:[A-Za-z0-9_-]{30,64}$`)

func GoodToken(t string) bool { return tokenPattern.MatchString(t) }

func (s Setup) Check() error {
	if !GoodToken(s.BotToken) || s.ChatID <= 0 {
		return errors.New("the bot token or account is not valid")
	}
	return (Settings{DownloadMinMB: 1, GameFolders: s.GameFolders}).Check()
}

// WriteSetup saves it to a temporary file, and returns the checksum that goes on the command
// line. Windows shows that line when it asks for approval, so nothing can swap the file after.
func WriteSetup(s Setup) (path, sum string, err error) {
	b, err := json.Marshal(s)
	if err != nil {
		return "", "", err
	}
	f, err := os.CreateTemp("", "pcwatch-setup-*.json") // only this user and administrators can read it
	if err != nil {
		return "", "", err
	}
	_, err = f.Write(b)
	if err = errors.Join(err, f.Close()); err != nil {
		os.Remove(f.Name())
		return "", "", err
	}
	h := sha256.Sum256(b)
	return f.Name(), hex.EncodeToString(h[:]), nil
}

// ReadSetup reads the file once, checks it, and deletes it.
func ReadSetup(path, sum string) (s Setup, err error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return s, errors.New("the setup file is gone")
	}
	os.Remove(path)
	if h := sha256.Sum256(b); hex.EncodeToString(h[:]) != sum {
		return s, errors.New("the setup file was changed by another program")
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, err
	}
	return s, s.Check()
}

// ---- the few Telegram calls setup needs ----

var TelegramBase = "https://api.telegram.org"

type Person struct {
	ID   int64
	Name string
}

func telegram(ctx context.Context, token, method string, params map[string]any, out any) error {
	b, _ := json.Marshal(params)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, TelegramBase+"/bot"+token+"/"+method, bytes.NewReader(b))
	if err != nil {
		return errors.New("that isn't a bot token")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error // its text holds the token
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("can't reach Telegram (%w)", err)
	}
	defer resp.Body.Close()
	var r struct {
		OK     bool            `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(&r); err != nil {
		return errors.New("Telegram gave an unreadable answer")
	}
	switch {
	case resp.StatusCode == 401 || resp.StatusCode == 404:
		return errors.New("Telegram doesn't know this token. Copy it again from @BotFather")
	case resp.StatusCode == 409:
		return errors.New("another program already uses this bot. Create a separate bot for PCWatch")
	case !r.OK:
		return fmt.Errorf("Telegram refused (error %d)", resp.StatusCode)
	}
	return json.Unmarshal(r.Result, out)
}

// BotName checks a token and returns the bot's user name.
func BotName(ctx context.Context, token string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var me struct {
		Username string `json:"username"`
	}
	err := telegram(ctx, token, "getMe", nil, &me)
	return me.Username, err
}

// WaitForMessage returns the next person who writes to the bot in a private chat.
func WaitForMessage(ctx context.Context, token string, offset *int) (Person, error) {
	for {
		var ups []struct {
			ID      int `json:"update_id"`
			Message struct {
				Chat struct {
					ID        int64  `json:"id"`
					Type      string `json:"type"`
					FirstName string `json:"first_name"`
					Username  string `json:"username"`
				} `json:"chat"`
			} `json:"message"`
		}
		if err := telegram(ctx, token, "getUpdates", map[string]any{"offset": *offset, "timeout": 8}, &ups); err != nil {
			return Person{}, err
		}
		for _, u := range ups {
			*offset = u.ID + 1
			if c := u.Message.Chat; c.Type == "private" {
				p := Person{ID: c.ID, Name: c.FirstName}
				if c.Username != "" {
					p.Name += " (@" + c.Username + ")"
				}
				return p, nil
			}
		}
	}
}

// Signature is the content of a release's .sig file.
type Signature struct {
	Version string `json:"version"`
	SHA256  string `json:"sha256"`
	Sig     string `json:"sig"`
}

// SignedText is what gets signed: the purpose, the version and the file's checksum.
func SignedText(version, sum string) []byte {
	return []byte("pcwatch-update\n" + version + "\n" + sum)
}
