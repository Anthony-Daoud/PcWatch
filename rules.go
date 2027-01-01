package main

import (
	"encoding/xml"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"
	"time"
)

// ---- disk ----

const (
	diskOK = iota
	diskLow
	diskCritical
)

// diskLevel compares free space with the limits. On small drives the limits
// are capped at 10% / 3% of the size. Leaving a level needs 10% extra room, so
// a drive hovering at the limit doesn't spam.
func diskLevel(prev int, free, total uint64, lowGB, critGB float64) int {
	const gb = 1 << 30
	f, t := float64(free)/gb, float64(total)/gb
	low, crit := min(lowGB, t*0.10), min(critGB, t*0.03)
	if prev >= diskLow {
		low *= 1.1
	}
	if prev >= diskCritical {
		crit *= 1.1
	}
	switch {
	case f < crit:
		return diskCritical
	case f < low:
		return diskLow
	}
	return diskOK
}

// ---- games ----

func norm(p string) string {
	return strings.ToLower(strings.TrimRight(strings.ReplaceAll(strings.TrimSpace(p), "/", `\`), `\`))
}

func under(p, dir string) bool { return dir != "" && strings.HasPrefix(norm(p), norm(dir)+`\`) }

func baseName(p string) string {
	return path.Base(strings.ReplaceAll(strings.TrimRight(p, `\/`), `\`, "/"))
}

func trimExe(s string) string {
	if strings.HasSuffix(strings.ToLower(s), ".exe") {
		return s[:len(s)-4]
	}
	return s
}

var helperWords = []string{"unins", "crash", "setup", "redist", "vcredist", "vc_redist", "dxwebsetup",
	"dotnet", "launcher", "updater", "easyanticheat", "beservice", "battleye", "cefprocess", "webhelper", "bugreport", "errorreport"}

func isHelper(exe string) bool {
	e := strings.ToLower(exe)
	for _, w := range helperWords {
		if strings.Contains(e, w) {
			return true
		}
	}
	return false
}

// matchGame maps a running .exe to (key, title). Processes with the same key are one game.
func matchGame(exe string, c Config, gameBar map[string]bool) (key, title string, ok bool) {
	name := baseName(exe)
	for _, ig := range c.IgnoreExes {
		if strings.EqualFold(name, strings.TrimSpace(ig)) || norm(ig) == norm(exe) {
			return "", "", false
		}
	}
	// Explicit entries win, even if the .exe looks like a launcher.
	for _, g := range c.Games {
		if norm(g) == norm(exe) {
			return norm(exe), trimExe(name), true
		}
	}
	if isHelper(name) {
		return "", "", false
	}
	for _, g := range c.Games {
		if under(exe, g) {
			return norm(g), baseName(g), true
		}
	}
	for _, d := range c.GameFolders {
		if !under(exe, d) {
			continue
		}
		d = strings.TrimRight(strings.TrimSpace(d), `\/`)
		rest := strings.ReplaceAll(exe[len(d)+1:], "/", `\`)
		if i := strings.IndexByte(rest, '\\'); i > 0 {
			return norm(d + `\` + rest[:i]), rest[:i], true
		}
		return norm(exe), trimExe(name), true
	}
	if c.UseGameBar && gameBar[norm(exe)] {
		return norm(exe), trimExe(name), true
	}
	return "", "", false
}

type proc struct {
	exe     string
	started time.Time
	pid     uint32
}

type session struct {
	title   string
	missing int
	played  time.Duration // sleep not counted
}

type gameTracker struct {
	open   map[string]*session
	last   time.Time
	primed bool
}

// update takes the current processes and returns messages. A game counts as closed
// after 3 polls without it, so one that restarts itself on launch isn't reported twice.
func (g *gameTracker) update(procs []proc, match func(string) (string, string, bool), now time.Time) (msgs []string) {
	if g.open == nil {
		g.open = map[string]*session{}
	}
	// The PC slept if the last poll was long ago, so that gap isn't time played.
	gap := now.Sub(g.last)
	if g.last.IsZero() || gap < 0 || gap > 30*time.Second {
		gap = 0
	}
	g.last = now
	seen := map[string]bool{}
	for _, p := range procs {
		key, title, ok := match(p.exe)
		if !ok {
			continue
		}
		first := !seen[key]
		seen[key] = true
		if s := g.open[key]; s != nil {
			if first {
				s.played += gap
			}
			s.missing = 0
			continue
		}
		start := p.started
		if start.IsZero() || start.After(now) {
			start = now
		}
		g.open[key] = &session{title: title, played: now.Sub(start)}
		if g.primed {
			msgs = append(msgs, "🎮 Opened: "+title)
		}
	}
	for key, s := range g.open {
		if seen[key] {
			continue
		}
		if s.missing++; s.missing >= 3 {
			msgs = append(msgs, fmt.Sprintf("🎮 Closed: %s (open for %s)", s.title, humanDur(s.played)))
			delete(g.open, key)
		}
	}
	g.primed = true
	return msgs
}

// titles lists what is open right now, sorted.
func (g *gameTracker) titles() (out []string) {
	for _, s := range g.open {
		if s.missing == 0 {
			out = append(out, s.title)
		}
	}
	sort.Strings(out)
	return out
}

func humanDur(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 1:
		return "under a minute"
	case m < 60:
		return fmt.Sprintf("%d min", m)
	}
	return fmt.Sprintf("%d h %02d min", m/60, m%60)
}

// ---- event log ----

// One subscription covers every event we care about; everything else never reaches us.
const eventQuery = `<QueryList>
<Query Id="0" Path="System">
<Select Path="System">*[System[Provider[@Name='User32'] and EventID=1074]]</Select>
<Select Path="System">*[System[Provider[@Name='Microsoft-Windows-Kernel-Power'] and EventID=41]]</Select>
<Select Path="System">*[System[Provider[@Name='Microsoft-Windows-WER-SystemErrorReporting'] and EventID=1001]]</Select>
<Select Path="System">*[System[Provider[@Name='Microsoft-Windows-WHEA-Logger'] and (Level=1 or Level=2)]]</Select>
<Select Path="System">*[System[Provider[@Name='disk'] and (EventID=7 or EventID=11)]]</Select>
<Select Path="System">*[System[Provider[@Name='Ntfs' or @Name='Microsoft-Windows-Ntfs'] and EventID=55]]</Select>
<Select Path="System">*[System[Provider[@Name='Display'] and EventID=4101]]</Select>
<Select Path="System">*[System[Provider[@Name='nvlddmkm'] and (Level=1 or Level=2)]]</Select>
</Query>
<Query Id="1" Path="Application">
<Select Path="Application">*[System[Provider[@Name='Application Error'] and EventID=1000]]</Select>
<Select Path="Application">*[System[Provider[@Name='Windows Error Reporting'] and EventID=1001]] and *[EventData[Data='LiveKernelEvent']]</Select>
</Query>
<Query Id="2" Path="Security">
<Select Path="Security">*[System[EventID=4625]] and *[EventData[Data[@Name='LogonType']='2' or Data[@Name='LogonType']='3' or Data[@Name='LogonType']='7' or Data[@Name='LogonType']='10']]</Select>
</Query>
</QueryList>`

type winEvent struct {
	System struct {
		Provider struct {
			Name string `xml:"Name,attr"`
		} `xml:"Provider"`
		EventID     int `xml:"EventID"`
		TimeCreated struct {
			SystemTime string `xml:"SystemTime,attr"`
		} `xml:"TimeCreated"`
	} `xml:"System"`
	Data []struct {
		Name  string `xml:"Name,attr"`
		Value string `xml:",chardata"`
	} `xml:"EventData>Data"`
}

func parseEvent(s string) (winEvent, error) {
	var e winEvent
	err := xml.Unmarshal([]byte(s), &e)
	return e, err
}

func (e winEvent) time() time.Time {
	t, _ := time.Parse(time.RFC3339Nano, e.System.TimeCreated.SystemTime)
	return t
}

func (e winEvent) at(i int) string {
	if i < len(e.Data) {
		return strings.TrimSpace(e.Data[i].Value)
	}
	return ""
}

func (e winEvent) named(n string) string {
	for _, d := range e.Data {
		if d.Name == n {
			return strings.TrimSpace(d.Value)
		}
	}
	return ""
}

func (e winEvent) joined() string {
	var out []string
	for _, d := range e.Data {
		if v := strings.TrimSpace(d.Value); v != "" {
			out = append(out, v)
		}
	}
	s := []rune(strings.Join(out, " | "))
	if len(s) > 300 {
		s = append(s[:300], '…')
	}
	return string(s)
}

func hexCode(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "" || strings.HasPrefix(s, "0x") {
		return s
	}
	return "0x" + s
}

// GPU timeout / engine codes in LiveKernelEvent reports.
var gpuLiveCodes = map[string]bool{"0x117": true, "0x141": true, "0x1a8": true, "0x1b8": true}

// describeEvent returns the message and a key used to rate-limit repeats.
// lastAlive is when the service last wrote its state before this boot.
func describeEvent(e winEvent, lastAlive time.Time) (msg, key string) {
	switch p := e.System.Provider.Name; p {
	case "Microsoft-Windows-Kernel-Power":
		msg = "⚠️ The last shutdown was unexpected (power cut, crash or freeze)."
		if n, _ := strconv.ParseUint(e.named("BugcheckCode"), 0, 64); n != 0 {
			msg = fmt.Sprintf("💥 The PC crashed with a blue screen (code 0x%x).", n)
		}
		if !lastAlive.IsZero() {
			msg += " Last seen alive " + lastAlive.Local().Format("02 Jan 15:04") + "."
		}
		return msg, "power41"
	case "Microsoft-Windows-WER-SystemErrorReporting":
		return "💥 Blue screen details: " + e.joined(), "bsod"
	case "Microsoft-Windows-WHEA-Logger":
		return fmt.Sprintf("🔥 Hardware error reported by Windows (WHEA event %d). Can be CPU, RAM or PCIe.", e.System.EventID), "whea"
	case "disk":
		if e.System.EventID == 7 {
			return "💽 Bad block on " + e.at(0) + ". Back up that drive.", "disk7" + e.at(0)
		}
		return "💽 Disk controller error on " + e.at(0) + ".", "disk11" + e.at(0)
	case "Ntfs", "Microsoft-Windows-Ntfs":
		return "💽 File system corruption detected. Run chkdsk. " + e.joined(), "ntfs"
	case "Display":
		return "🖥 Graphics driver crashed and recovered (" + e.at(0) + ").", "gpu"
	case "nvlddmkm":
		return fmt.Sprintf("🖥 NVIDIA driver error (event %d): %s", e.System.EventID, e.joined()), "gpu"
	case "Application Error":
		app, mod, code := e.at(0), e.at(3), hexCode(e.at(6))
		return fmt.Sprintf("❌ App crashed: %s (module %s, code %s)", app, mod, code), "app" + strings.ToLower(app)
	case "Microsoft-Windows-Security-Auditing":
		// The typed name is left out: people sometimes type their password there by mistake.
		if t := e.named("LogonType"); t == "3" || t == "10" {
			return "🚨 Wrong password for this PC over the network, from " + e.named("IpAddress") + ".", "login-net"
		}
		return "🚨 Wrong password typed at the PC.", "login"
	case "Windows Error Reporting":
		for i, d := range e.Data {
			if strings.TrimSpace(d.Value) != "LiveKernelEvent" {
				continue
			}
			code := hexCode(e.at(i + 3)) // name, response, cab id, P1
			if gpuLiveCodes[code] {
				return "🖥 GPU hang recorded by Windows (LiveKernelEvent " + code + ").", "gpu"
			}
			return "⚠️ Kernel-level hardware/driver fault (LiveKernelEvent " + code + ").", "live" + code
		}
	}
	return "", ""
}

// limiter lets one message per key through every window, and counts the rest.
type limiter struct {
	window time.Duration
	last   map[string]time.Time
	hidden map[string]int
}

func newLimiter(w time.Duration) *limiter {
	return &limiter{w, map[string]time.Time{}, map[string]int{}}
}

func (l *limiter) allow(key string, now time.Time) (ok bool, hidden int) {
	if t, seen := l.last[key]; seen && now.Sub(t) < l.window {
		l.hidden[key]++
		return false, 0
	}
	hidden = l.hidden[key]
	l.last[key], l.hidden[key] = now, 0
	return true, hidden
}

// shutdownText reads event 1074. The type is text in the Windows language, so
// anything that isn't recognisably a restart is reported as a shutdown.
func shutdownText(e winEvent) string {
	t := strings.ToLower(e.named("param5"))
	if t == "" {
		t = strings.ToLower(e.at(4))
	}
	if strings.Contains(t, "restart") || strings.Contains(t, "redémar") {
		return "🔄 PC is restarting"
	}
	return "🔴 PC is shutting down"
}
