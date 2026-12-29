package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"
)

type Telegram struct {
	base, token string
	chatID      int64
	client      *http.Client
	poller      *http.Client // longer timeout, for getUpdates
}

func newTelegram(c Config) *Telegram {
	base := c.APIBase
	if base == "" {
		base = defaultAPIBase
	}
	// Keep-alives off: messages are rare, and idle sockets go stale across sleep.
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DisableKeepAlives = true
	return &Telegram{base: base, token: c.BotToken, chatID: c.ChatID,
		client: &http.Client{Timeout: 15 * time.Second, Transport: t},
		poller: &http.Client{Timeout: 70 * time.Second, Transport: t}}
}

type apiError struct {
	Code       int
	Desc       string
	RetryAfter time.Duration
}

func (e *apiError) Error() string { return fmt.Sprintf("telegram: %d %s", e.Code, e.Desc) }

func (t *Telegram) call(ctx context.Context, method string, params, out any) error {
	_, err := t.do(ctx, t.client, method, params, out)
	return err
}

func (t *Telegram) do(ctx context.Context, client *http.Client, method string, params, out any) (http.Header, error) {
	body, err := json.Marshal(params)
	if err != nil {
		return nil, err
	}
	return t.post(ctx, client, method, "application/json", body, out)
}

// SendPhoto uploads one JPEG. It uses the long timeout, for slow connections.
func (t *Telegram) SendPhoto(ctx context.Context, jpg []byte) error {
	var b bytes.Buffer
	m := multipart.NewWriter(&b)
	m.WriteField("chat_id", strconv.FormatInt(t.chatID, 10))
	f, err := m.CreateFormFile("photo", "screen.jpg")
	if err != nil {
		return err
	}
	f.Write(jpg)
	m.Close()
	_, err = t.post(ctx, t.poller, "sendPhoto", m.FormDataContentType(), b.Bytes(), nil)
	return err
}

func (t *Telegram) post(ctx context.Context, client *http.Client, method, contentType string, body []byte, out any) (http.Header, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.base+"/bot"+t.token+"/"+method, bytes.NewReader(body))
	if err != nil {
		return nil, errors.New("telegram: the bot token contains invalid characters")
	}
	req.Header.Set("Content-Type", contentType)
	resp, err := client.Do(req)
	if err != nil {
		// url.Error prints the full URL, which contains the token. Never log it.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, fmt.Errorf("telegram: %w", err)
	}
	defer resp.Body.Close()
	var r struct {
		OK          bool            `json:"ok"`
		Result      json.RawMessage `json:"result"`
		Description string          `json:"description"`
		Parameters  struct {
			RetryAfter int `json:"retry_after"`
		} `json:"parameters"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&r); err != nil {
		return nil, fmt.Errorf("telegram: HTTP %d with an unreadable body", resp.StatusCode)
	}
	if !r.OK {
		return nil, &apiError{resp.StatusCode, r.Description, time.Duration(r.Parameters.RetryAfter) * time.Second}
	}
	if out != nil {
		return resp.Header, json.Unmarshal(r.Result, out)
	}
	return resp.Header, nil
}

func (t *Telegram) Send(ctx context.Context, text string) error {
	if r := []rune(text); len(r) > 4000 { // Telegram's limit is 4096
		text = string(r[:4000]) + "…"
	}
	return t.call(ctx, "sendMessage", map[string]any{"chat_id": t.chatID, "text": text}, nil)
}

const maxPending = 200

// Outbox sends messages in order and keeps them until Telegram accepts them.
type Outbox struct {
	tg     *Telegram
	mu     sync.Mutex
	items  []string
	wake   chan struct{}
	onSave func([]string)
}

func newOutbox(tg *Telegram, pending []string, onSave func([]string)) *Outbox {
	o := &Outbox{tg: tg, items: append([]string(nil), pending...), wake: make(chan struct{}, 1), onSave: onSave}
	o.poke()
	return o
}

func (o *Outbox) poke() {
	select {
	case o.wake <- struct{}{}:
	default:
	}
}

func (o *Outbox) Add(text string) {
	o.mu.Lock()
	o.items = append(o.items, text)
	if len(o.items) > maxPending {
		o.items = append([]string(nil), o.items[len(o.items)-maxPending:]...)
	}
	o.mu.Unlock()
	o.poke()
}

func (o *Outbox) snapshot() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.items...)
}

// drain sends until empty or until the first temporary failure.
func (o *Outbox) drain(ctx context.Context) error {
	for {
		items := o.snapshot()
		if len(items) == 0 {
			return nil
		}
		err := o.tg.Send(ctx, items[0])
		var ae *apiError
		if errors.As(err, &ae) && ae.Code == 400 {
			logf("dropping a message Telegram rejected: %v", err)
			err = nil
		}
		if err != nil {
			return err
		}
		o.mu.Lock()
		if len(o.items) > 0 && o.items[0] == items[0] {
			o.items = o.items[1:]
		}
		o.mu.Unlock()
	}
}

func (o *Outbox) Run(ctx context.Context) {
	backoff := 2 * time.Second
	failing := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-o.wake:
		}
		for {
			err := o.drain(ctx)
			if err == nil {
				if failing {
					logf("telegram is reachable again")
					o.onSave(nil)
				}
				failing, backoff = false, 2*time.Second
				break
			}
			if ctx.Err() != nil {
				return
			}
			if !failing {
				logf("send failed, will keep retrying: %v", err)
			}
			failing = true
			o.onSave(o.snapshot())
			wait := backoff
			var ae *apiError
			if errors.As(err, &ae) && ae.RetryAfter > wait {
				wait = ae.RetryAfter
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			backoff = min(backoff*2, time.Minute)
		}
	}
}
