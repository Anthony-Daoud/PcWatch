package main

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"
)

const commandTTL = time.Minute // older commands and unanswered confirmations are ignored

// Actions is what the bot can do to the PC. Tests replace it with fakes.
type Actions struct {
	Status, Load, Top, Games func() string
	Health                   func() string
	Playtime                 func(days int) string
	Mute                     func(d time.Duration) string // 0 turns alerts back on
	Lock                     func() error
	Power                    func(restart bool, delay time.Duration) error
	Cancel                   func() error
	Perf                     func(game string) string
	Summary                  func() string
	FindKill                 func(query string) (hits []target, near []string, err error)
	Kill                     func(query string) (closed, failed int)
	Driver, Net              func(ctx context.Context) string
	FindUpdate               func(ctx context.Context) (version string, start func(context.Context) error, err error)
	Screenshot               func() ([][]byte, error) // one JPEG per monitor
}

type update struct {
	ID      int      `json:"update_id"`
	Message *message `json:"message"`
	Button  *struct {
		ID      string   `json:"id"`
		From    user     `json:"from"`
		Data    string   `json:"data"`
		Message *message `json:"message"`
	} `json:"callback_query"`
}

type user struct {
	ID int64 `json:"id"`
}

type message struct {
	ID   int    `json:"message_id"`
	From user   `json:"from"`
	Date int64  `json:"date"`
	Chat user   `json:"chat"`
	Text string `json:"text"`
}

type confirmation struct {
	run   func() string
	asked time.Time
}

type Bot struct {
	tg         *Telegram
	act        Actions
	offset     int
	saveOffset func(int)
	pending    map[string]confirmation
	answered   map[string]bool // buttons that did their job
	retryWait  time.Duration
	seq        int64
	registered bool
	gate       gate
	now        func() time.Time
}

func newBot(tg *Telegram, act Actions, hash func() string, offset int, saveOffset func(int)) *Bot {
	return &Bot{tg: tg, act: act, offset: offset, saveOffset: saveOffset, pending: map[string]confirmation{}, answered: map[string]bool{},
		retryWait: 2 * time.Second, seq: time.Now().UnixNano(),
		gate: gate{hash: hash},
		// Round drops the monotonic clock, which stops during sleep.
		now: func() time.Time { return time.Now().Round(0) }}
}

var menuCommands = [][2]string{
	{"status", "Uptime, storage and open games"},
	{"load", "CPU, RAM, GPU, disk, network and temperatures"},
	{"top", "Heaviest programs right now"},
	{"health", "Condition of your SSDs"},
	{"games", "Games open now"},
	{"playtime", "Hours per game, e.g. /playtime 30"},
	{"perf", "How hard a game works the PC, e.g. /perf hades"},
	{"driver", "NVIDIA driver: installed, latest, before and after"},
	{"net", "Ping and speed test, uses up to 56 MB"},
	{"week", "Your last 7 days"},
	{"kill", "Close a frozen program or game, e.g. /kill chrome"},
	{"mute", "Pause alerts, e.g. /mute 2h"},
	{"unmute", "Turn alerts back on"},
	{"screenshot", "Picture of each monitor"},
	{"lock", "Lock the PC"},
	{"shutdown", "Shut down, e.g. /shutdown 30 for minutes"},
	{"restart", "Restart, e.g. /restart 10 for minutes"},
	{"cancel", "Cancel a pending shutdown or restart"},
	{"update", "Install a new version of PCWatch"},
	{"logout", "Lock commands now, before the 30 minutes end"},
}

func helpText() string {
	var b strings.Builder
	for _, c := range menuCommands {
		fmt.Fprintf(&b, "/%s - %s\n", c[0], c[1])
	}
	return strings.TrimSpace(b.String())
}

// Poll waits for new messages (one idle connection, no busy loop) and handles them.
func (b *Bot) Poll(ctx context.Context) error {
	if !b.registered {
		var list []map[string]string
		for _, c := range menuCommands {
			list = append(list, map[string]string{"command": c[0], "description": c[1]})
		}
		if err := b.tg.call(ctx, "setMyCommands", map[string]any{"commands": list}, nil); err != nil {
			return err
		}
		b.registered = true
	}
	var ups []update
	hdr, err := b.tg.do(ctx, b.tg.poller, "getUpdates", map[string]any{
		"offset": b.offset, "timeout": 50, "allowed_updates": []string{"message", "callback_query"}}, &ups)
	if err != nil {
		return err
	}
	// Telegram's clock, because the PC's own can be wrong right after boot.
	now := time.Now()
	if t, err := http.ParseTime(hdr.Get("Date")); err == nil {
		now = t
	}
	for _, u := range ups {
		if u.ID < b.offset {
			continue
		}
		// Saved before acting: a /restart must never run again after the reboot.
		b.offset = u.ID + 1
		b.saveOffset(b.offset)
		b.handle(ctx, u, now)
	}
	return nil
}

// allowed needs both to match, so nobody else can use the bot, groups included.
func (b *Bot) allowed(from, chat int64) bool { return from == b.tg.chatID && chat == b.tg.chatID }

func (b *Bot) handle(ctx context.Context, u update, now time.Time) {
	switch {
	case u.Button != nil:
		q := u.Button
		if q.Message == nil || !b.allowed(q.From.ID, q.Message.Chat.ID) {
			logf("ignored a button press from another account")
			return
		}
		_ = b.tg.call(ctx, "answerCallbackQuery", map[string]any{"callback_query_id": q.ID}, nil)
		// A second tap must not overwrite the result of the first.
		if _, id, _ := strings.Cut(q.Data, ":"); b.answered[id] {
			return
		}
		text := "🔒 Locked. Send the command again."
		if b.gate.open(b.now()) {
			text = b.confirm(q.Data, b.now())
		}
		b.send(ctx, "editMessageText", map[string]any{"chat_id": b.tg.chatID, "message_id": q.Message.ID, "text": text})
	case u.Message != nil:
		m := u.Message
		if !b.allowed(m.From.ID, m.Chat.ID) {
			logf("ignored a message from another account")
			return
		}
		if !strings.HasPrefix(m.Text, "/") {
			b.password(ctx, m, now)
			return
		}
		if age := now.Sub(time.Unix(m.Date, 0)); age > commandTTL {
			b.reply(ctx, fmt.Sprintf("Ignored %s: it was sent %s ago, while the PC was unreachable.", strings.Fields(m.Text)[0], humanDur(age)), nil)
			return
		}
		if !b.gate.open(b.now()) {
			b.reply(ctx, b.gate.ask(m.Text, b.now()), nil)
			return
		}
		b.exec(ctx, m.Text)
	}
}

// exec runs an allowed command and answers it.
func (b *Bot) exec(ctx context.Context, text string) {
	cmd, _, _ := strings.Cut(strings.ToLower(strings.Fields(text)[0]), "@")
	switch cmd {
	case "/screenshot":
	case "/driver": // asks the internet, so it must not hold up other commands
		logf("command: /driver")
		later(ctx, func(ctx context.Context) { b.reply(ctx, b.act.Driver(ctx), nil) })
		return
	case "/net":
		logf("command: /net")
		b.reply(ctx, "Testing, this takes up to 20 seconds...", nil)
		later(ctx, func(ctx context.Context) { b.reply(ctx, b.act.Net(ctx), nil) })
		return
	case "/update":
		logf("command: /update")
		version, start, err := b.act.FindUpdate(ctx)
		switch {
		case err != nil:
			b.reply(ctx, "❌ "+err.Error(), nil)
		case version == "":
			b.reply(ctx, "You have the latest version.", nil)
		default:
			q, buttons := b.askFirst("Install version "+version+"? PCWatch restarts, and then asks for your password again.", "Install it", b.now(), func() string {
				later(ctx, func(ctx context.Context) {
					if err := start(ctx); err != nil {
						b.reply(ctx, "❌ Update failed: "+err.Error(), nil)
					}
				})
				return "⬇️ Downloading version " + version + ". You'll get a message when it's installed."
			})
			b.reply(ctx, q, buttons)
		}
		return
	default:
		answer, buttons := b.run(text, b.now())
		b.reply(ctx, answer, buttons)
		return
	}
	logf("command: /screenshot")
	shots, err := b.act.Screenshot()
	if err != nil {
		b.reply(ctx, "❌ "+err.Error(), nil)
		return
	}
	for _, s := range shots {
		if err := b.tg.SendPhoto(ctx, s); err != nil {
			logf("sending the screenshot failed: %v", err)
			b.reply(ctx, "❌ Sending the picture failed. Try again.", nil)
			return
		}
	}
}

// later runs something slow without holding up other commands. The context it came from ends
// with the next look for messages, so it gets its own.
func later(ctx context.Context, f func(context.Context)) {
	go func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Minute)
		defer cancel()
		f(ctx)
	}()
}

// splitShots reads pictures that each follow their own 4-byte length.
func splitShots(data []byte) (out [][]byte, err error) {
	for len(data) >= 4 {
		n := uint64(binary.LittleEndian.Uint32(data))
		data = data[4:]
		if n == 0 || n > uint64(len(data)) {
			return nil, errors.New("the screenshot arrived incomplete")
		}
		out, data = append(out, data[:n]), data[n:]
	}
	if len(out) == 0 || len(data) != 0 {
		return nil, errors.New("the screen could not be captured")
	}
	return out, nil
}

// password handles plain text, which only matters right after we asked for a password.
func (b *Bot) password(ctx context.Context, m *message, now time.Time) {
	if b.gate.askedAt.IsZero() || m.Text == "" {
		return
	}
	// Remove it from the chat first, whatever happens next.
	note := ""
	if err := b.tg.call(ctx, "deleteMessage", map[string]any{"chat_id": b.tg.chatID, "message_id": m.ID}, nil); err != nil {
		logf("could not delete the password message: %v", err)
		note = "\n⚠️ I couldn't delete your password from this chat. Delete it yourself."
	}
	if now.Sub(time.Unix(m.Date, 0)) > commandTTL || b.now().Sub(b.gate.askedAt) > promptTTL {
		b.gate.close()
		b.reply(ctx, "That took too long. Send the command again."+note, nil)
		return
	}
	reply, cmd := b.gate.try(m.Text, b.now())
	b.reply(ctx, reply+note, nil)
	if cmd != "" {
		b.exec(ctx, cmd)
	}
}

func (b *Bot) reply(ctx context.Context, text string, markup any) {
	p := map[string]any{"chat_id": b.tg.chatID, "text": text}
	if markup != nil {
		p["reply_markup"] = markup
	}
	b.send(ctx, "sendMessage", p)
}

// send tries a few times, because the network often drops out for a moment right after start.
func (b *Bot) send(ctx context.Context, method string, p map[string]any) {
	for try, wait := 1, b.retryWait; ; try, wait = try+1, wait*2 {
		err := b.tg.call(ctx, method, p, nil)
		var ae *apiError
		if err == nil {
			return
		}
		if try == 4 || (errors.As(err, &ae) && ae.Code < 500 && ae.Code != 429) {
			logf("reply failed: %v", err)
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (b *Bot) run(text string, now time.Time) (string, any) {
	f := strings.Fields(text)
	cmd, _, _ := strings.Cut(strings.ToLower(f[0]), "@") // "/load@my_bot"
	arg := strings.ToLower(strings.Join(f[1:], ""))
	logf("command: %s %s", cmd, arg)
	done := func(ok string, err error) (string, any) {
		if err != nil {
			return "❌ " + err.Error(), nil
		}
		return ok, nil
	}
	switch cmd {
	case "/status":
		return b.act.Status(), nil
	case "/load":
		return b.act.Load(), nil
	case "/top":
		return b.act.Top(), nil
	case "/health":
		return b.act.Health(), nil
	case "/games":
		return b.act.Games(), nil
	case "/playtime":
		days := 7
		if arg != "" {
			n, err := strconv.Atoi(strings.TrimSuffix(arg, "d"))
			if err != nil || n < 1 || n > historyDays {
				return fmt.Sprintf("Use a number of days from 1 to %d, e.g. /playtime 30", historyDays), nil
			}
			days = n
		}
		return b.act.Playtime(days), nil
	case "/mute":
		d := time.Hour
		if arg != "" {
			var err error
			if d, err = parseDelay(arg, 7*24*time.Hour); err != nil || d == 0 {
				return "Use a time up to 7 days, e.g. /mute 30m or /mute 2h", nil
			}
		}
		return b.act.Mute(d), nil
	case "/unmute":
		return b.act.Mute(0), nil
	case "/lock":
		return done("🔒 Locked", b.act.Lock())
	case "/logout":
		b.gate.close()
		b.pending = map[string]confirmation{}
		return "🔒 Commands are locked", nil
	case "/cancel":
		b.pending = map[string]confirmation{}
		return done("✅ Cancelled", b.act.Cancel())
	case "/shutdown", "/restart":
		d, err := parseDelay(arg, 24*time.Hour)
		if err != nil {
			return "Use a time up to 24 hours, e.g. " + cmd + " 30 or " + cmd + " 2h", nil
		}
		restart := cmd == "/restart"
		return b.askFirst(powerVerb(restart)+" the PC "+when(d)+"? Unsaved work will be lost.", powerVerb(restart), now, func() string {
			if err := b.act.Power(restart, d); err != nil {
				return "❌ " + err.Error()
			}
			return "⏻ " + powerVerb(restart) + " " + when(d) + ". Send /cancel to stop it."
		})
	case "/perf":
		return b.act.Perf(strings.Join(f[1:], " ")), nil
	case "/week":
		return b.act.Summary(), nil
	case "/kill":
		query := strings.Join(f[1:], " ")
		hits, near, err := b.act.FindKill(query)
		switch {
		case err != nil:
			return "❌ " + err.Error(), nil
		case len(hits) == 0 && len(near) > 0:
			return "Not found. Did you mean: " + strings.Join(near, ", ") + "?", nil
		case len(hits) == 0:
			return "Nothing called " + query + " is running. /top shows the heaviest programs.", nil
		}
		what := query
		if len(hits) > 1 {
			what += fmt.Sprintf(" (%d processes)", len(hits))
		}
		return b.askFirst("Close "+what+"? Unsaved work in it will be lost.", "Close it", now, func() string {
			closed, failed := b.act.Kill(query)
			switch {
			case failed > 0:
				return fmt.Sprintf("❌ Closed %d, but Windows refused for %d. It may be protected.", closed, failed)
			case closed == 0:
				return "It had already closed."
			}
			return "✅ Closed " + query
		})
	}
	return helpText(), nil
}

// askFirst sends Yes and No buttons. Only the newest question can be answered.
func (b *Bot) askFirst(question, yes string, now time.Time, run func() string) (string, any) {
	b.seq++
	id := strconv.FormatInt(b.seq, 36)
	b.pending = map[string]confirmation{id: {run, now}}
	return question, map[string]any{"inline_keyboard": [][]map[string]string{{
		{"text": "Yes, " + strings.ToLower(yes), "callback_data": "ok:" + id},
		{"text": "No", "callback_data": "no:" + id}}}}
}

func (b *Bot) confirm(data string, now time.Time) string {
	answer, id, _ := strings.Cut(data, ":")
	c, ok := b.pending[id]
	delete(b.pending, id)
	switch {
	case !ok || now.Sub(c.asked) > commandTTL:
		return "This request expired. Send the command again."
	case answer != "ok":
		b.answered[id] = true
		return "Not doing it."
	}
	b.answered[id] = true
	logf("confirmed")
	return c.run()
}

func powerVerb(restart bool) string {
	if restart {
		return "Restart"
	}
	return "Shut down"
}

func when(d time.Duration) string {
	if d == 0 {
		return "in 10 seconds"
	}
	return "in " + humanDur(d)
}

// parseDelay reads "", "30" (minutes), "45m", "2h", "1d" or "1h30m".
func parseDelay(s string, limit time.Duration) (time.Duration, error) {
	s = strings.TrimSuffix(strings.TrimSuffix(s, "minutes"), "min")
	if s == "" {
		return 0, nil
	}
	var d time.Duration
	if n, err := strconv.Atoi(s); err == nil {
		if n < 0 || n > 1_000_000 {
			return 0, errors.New("out of range")
		}
		d = time.Duration(n) * time.Minute
	} else if n, err := strconv.Atoi(strings.TrimSuffix(s, "d")); err == nil && n >= 0 && n < 1000 {
		d = time.Duration(n) * 24 * time.Hour
	} else if d, err = time.ParseDuration(s); err != nil {
		return 0, err
	}
	if d < 0 || d > limit || (d > 0 && d < time.Minute) {
		return 0, errors.New("out of range")
	}
	return d, nil
}

// ---- play time ----

const historyDays = 60

type history map[string]map[string]float64 // day -> game -> seconds

func day(t time.Time) string { return t.Local().Format("2006-01-02") }

func (h history) add(titles []string, d time.Duration, now time.Time) {
	if len(titles) == 0 {
		return
	}
	k := day(now)
	if h[k] == nil {
		h[k] = map[string]float64{}
		oldest := day(now.AddDate(0, 0, -historyDays))
		for old := range h {
			if old < oldest {
				delete(h, old)
			}
		}
	}
	for _, t := range titles {
		h[k][t] += d.Seconds()
	}
}

func (h history) report(days int, now time.Time) string {
	from := day(now.AddDate(0, 0, 1-days))
	sum, total := map[string]float64{}, 0.0
	for d, games := range h {
		if d < from {
			continue
		}
		for g, s := range games {
			sum[g] += s
			total += s
		}
	}
	span := fmt.Sprintf("the last %d days", days)
	if days == 1 {
		span = "today"
	}
	if len(sum) == 0 {
		return "No games played in " + span + "."
	}
	names := make([]string, 0, len(sum))
	for g := range sum {
		names = append(names, g)
	}
	sort.Slice(names, func(i, j int) bool {
		if sum[names[i]] != sum[names[j]] {
			return sum[names[i]] > sum[names[j]]
		}
		return names[i] < names[j]
	})
	secs := func(s float64) string { return humanDur(time.Duration(s * float64(time.Second))) }
	out := "🎮 Play time, " + span + ": " + secs(total)
	for i, g := range names {
		if i == 15 {
			out += fmt.Sprintf("\n…and %d more", len(names)-15)
			break
		}
		out += "\n" + g + ": " + secs(sum[g])
	}
	return out
}

// ---- program usage ----

type usage struct {
	name     string
	cpu      float64 // percent of the whole CPU, like Task Manager
	memBytes uint64
}

func topText(list []usage) string {
	part := func(title string, less func(a, b usage) bool, f func(usage) string) string {
		s := append([]usage(nil), list...)
		sort.SliceStable(s, func(i, j int) bool { return less(s[i], s[j]) })
		out := title
		for _, u := range s[:min(5, len(s))] {
			out += "\n" + trimExe(u.name) + ": " + f(u)
		}
		return out
	}
	return part("🔥 CPU", func(a, b usage) bool { return a.cpu > b.cpu }, func(u usage) string { return fmt.Sprintf("%.1f%%", u.cpu) }) +
		"\n\n" + part("🧠 RAM", func(a, b usage) bool { return a.memBytes > b.memBytes }, func(u usage) string { return sizeText(u.memBytes) })
}

func sizeText(b uint64) string {
	if b >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(b)/(1<<30))
	}
	return fmt.Sprintf("%.0f MB", float64(b)/(1<<20))
}

// gpuText turns one line of nvidia-smi CSV into text. Fields a card can't report are skipped.
func gpuText(line string) string {
	f := strings.Split(line, ",")
	if len(f) < 6 {
		return ""
	}
	num := func(i int) (float64, bool) {
		v, err := strconv.ParseFloat(strings.TrimSpace(f[i]), 64)
		return v, err == nil
	}
	var p []string
	if v, ok := num(1); ok {
		p = append(p, fmt.Sprintf("%.0f%%", v))
	}
	if v, ok := num(2); ok {
		p = append(p, fmt.Sprintf("%.0f°C", v))
	}
	used, ok1 := num(3)
	total, ok2 := num(4)
	if ok1 && ok2 {
		p = append(p, fmt.Sprintf("VRAM %.1f/%.1f GB", used/1024, total/1024))
	}
	if v, ok := num(5); ok {
		p = append(p, fmt.Sprintf("%.0f W", v))
	}
	return "GPU: " + strings.Join(p, ", ") + " (" + strings.TrimSpace(f[0]) + ")"
}
