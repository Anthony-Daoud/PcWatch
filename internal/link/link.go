// Package link is what the PCWatch service and the desktop window share: the
// saved readings and the messages on the private pipe between them.
package link

import (
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

// Version must be raised with every release, so the window can offer to update the service.
var Version = "1.0.0"

const PipeName = `\\.\pipe\PCWatch`

// Request asks for one thing. The service only ever answers; it changes nothing.
type Request struct {
	Get string `json:"get"` // now, games, session, drives, alerts, settings
	ID  string `json:"id,omitempty"`
}

type Now struct {
	Version    string   `json:"version"`
	PC         string   `json:"pc"`
	UpSecs     int64    `json:"up_secs"`
	CPU        float64  `json:"cpu"`
	RAMUsed    float64  `json:"ram_used"` // GB
	RAMTotal   float64  `json:"ram_total"`
	HasGPU     bool     `json:"has_gpu"`
	GPU        float64  `json:"gpu"`
	GPUTemp    float64  `json:"gpu_temp"`
	VRAMUsed   float64  `json:"vram_used"`
	VRAMTotal  float64  `json:"vram_total"`
	GPUWatts   float64  `json:"gpu_watts"` // these are 0 when unknown
	CPUWatts   float64  `json:"cpu_watts"`
	MilliVolts float64  `json:"millivolts"`
	FPS        float64  `json:"fps"`
	Down       float64  `json:"down"` // bytes per second
	Up         float64  `json:"up"`
	Temps      []Temp   `json:"temps"`
	Playing    []string `json:"playing"`
	Muted      string   `json:"muted"`
}

type Temp struct {
	Name string `json:"name"`
	C    int    `json:"c"`
}

type Game struct {
	Title    string    `json:"title"`
	Last     time.Time `json:"last"`
	Hours30  float64   `json:"hours_30"`
	Limit    string    `json:"limit"`
	Sessions []Info    `json:"sessions"` // newest first
}

type Drive struct {
	Name  string  `json:"name"`
	Free  float64 `json:"free"` // GB
	Total float64 `json:"total"`
}

type Health struct {
	Name    string  `json:"name"`
	Verdict string  `json:"verdict"`
	Level   int     `json:"level"` // 0 good, 1 warning, 2 bad, 3 unknown
	Life    int     `json:"life"`  // -1 when unknown, like the rest
	Temp    int     `json:"temp"`
	Hours   int64   `json:"hours"`
	Written float64 `json:"written"`
	Errors  int64   `json:"errors"`
}

type Drives struct {
	Drives []Drive  `json:"drives"`
	Health []Health `json:"health"`
}

type Alert struct {
	At      time.Time `json:"at"`
	Text    string    `json:"text"`
	Trouble bool      `json:"trouble"`
}

// Settings are the only ones the window can show or change. The bot token, chat and
// password are left out on purpose. Names match config.json.
type Settings struct {
	GameFolders   []string `json:"game_folders"`
	Games         []string `json:"games"`
	NotifySleep   bool     `json:"notify_sleep"`
	Power         bool     `json:"notify_power"`
	GameAlerts    bool     `json:"notify_games"`
	WrongPassword bool     `json:"notify_wrong_password"`
	DriverNews    bool     `json:"notify_driver"`
	LowStorage    bool     `json:"notify_low_storage"`
	Heat          bool     `json:"notify_heat"`
	GPUErrors     bool     `json:"notify_gpu_errors"`
	PCErrors      bool     `json:"notify_pc_errors"`
	AppCrashes    bool     `json:"notify_app_crashes"`
	Commands      bool     `json:"commands"`
	MeasureFPS    bool     `json:"measure_fps"`
	Logins        bool     `json:"notify_logins"`
	Weekly        bool     `json:"weekly_summary"`
	Downloads     bool     `json:"notify_downloads"`
	DownloadMinMB float64  `json:"download_min_mb"`
	GPUHot        int      `json:"gpu_hot_c"`
	SSDHot        int      `json:"ssd_hot_c"`
	DriveHealth   bool     `json:"notify_drive_health"`
	LowDiskGB     float64  `json:"low_disk_gb"`
}

// Check refuses values that would break the service.
func (s Settings) Check() error {
	switch {
	case s.GPUHot < 0 || s.GPUHot > 120 || s.SSDHot < 0 || s.SSDHot > 120:
		return errors.New("a temperature limit is out of range")
	case !(s.LowDiskGB >= 0 && s.LowDiskGB <= 10000) || !(s.DownloadMinMB >= 1 && s.DownloadMinMB <= 1e6):
		return errors.New("a size limit is out of range")
	case len(s.GameFolders) > 100 || len(s.Games) > 500:
		return errors.New("too many game folders")
	}
	for _, p := range append(append([]string{}, s.GameFolders...), s.Games...) {
		if len(p) < 4 || p[1] != ':' || len(p) > 400 {
			return fmt.Errorf("not a full folder path: %q", p)
		}
	}
	return nil
}

// ---- saved sessions ----

const (
	oldMagic   = "PCW1" // test versions, without FPS and power
	oldSize    = 16
	magic      = "PCW2"
	recordSize = 28
	MaxTemps   = 4
	Unknown    = 255
)

// Reading is one moment in a game. Percentages and temperatures are whole numbers;
// Unknown means the part didn't report.
type Reading struct {
	T                  time.Time
	CPU, GPU, GPUTemp  uint8
	RAM, VRAM          float64 // GB
	Temps              [MaxTemps]uint8
	FPS, Low           float64 // these are 0 when unknown
	GPUWatts, CPUWatts float64
	MilliVolts         float64
}

type Header struct {
	Game      string   `json:"game"`
	Driver    string   `json:"driver,omitempty"`
	RAMTotal  float64  `json:"ram_total"`
	VRAMTotal float64  `json:"vram_total"`
	Temps     []string `json:"temps"` // drive names
}

type Session struct {
	Header
	Info  Info    `json:"info"`
	Raw   []byte  `json:"raw"`
	Marks []Alert `json:"marks"`
}

// Info is a session without its readings. Averages are -1 when unknown.
type Info struct {
	ID       string    `json:"id"`
	Game     string    `json:"game"`
	Driver   string    `json:"driver,omitempty"`
	Start    time.Time `json:"start"`
	End      time.Time `json:"end"`
	N        int       `json:"n"`
	GPU      float64   `json:"gpu"`
	CPU      float64   `json:"cpu"`
	GPUTemp  float64   `json:"gpu_temp"`
	PeakTemp float64   `json:"peak_temp"`
	FPS      float64   `json:"fps"`
	Low      float64   `json:"low"`
	GPUWatts float64   `json:"gpu_watts"`
}

func clampByte(v float64) uint8 { return uint8(min(max(v+0.5, 0), 254)) }

// Percent and Celsius turn a value into its stored form.
func Percent(v float64) uint8 { return clampByte(min(v, 100)) }
func Celsius(v float64) uint8 { return clampByte(v) }

func (r Reading) encode() []byte {
	b := make([]byte, recordSize)
	binary.LittleEndian.PutUint32(b, uint32(r.T.Unix()))
	b[4], b[5], b[6] = r.CPU, r.GPU, r.GPUTemp
	binary.LittleEndian.PutUint16(b[8:], uint16(min(max(r.RAM*100+0.5, 0), 65535))) // steps of 10 MB
	binary.LittleEndian.PutUint16(b[10:], uint16(min(max(r.VRAM*100+0.5, 0), 65535)))
	copy(b[12:], r.Temps[:])
	for i, v := range []float64{r.FPS * 10, r.Low * 10, r.GPUWatts * 10, r.CPUWatts * 10, r.MilliVolts} {
		binary.LittleEndian.PutUint16(b[16+2*i:], uint16(min(max(v+0.5, 0), 65535)))
	}
	return b
}

func Decode(raw []byte) []Reading {
	out := make([]Reading, 0, len(raw)/recordSize)
	for ; len(raw) >= recordSize; raw = raw[recordSize:] { // a power cut can leave half a record at the end
		r := Reading{T: time.Unix(int64(binary.LittleEndian.Uint32(raw)), 0), CPU: raw[4], GPU: raw[5], GPUTemp: raw[6],
			RAM:  float64(binary.LittleEndian.Uint16(raw[8:])) / 100,
			VRAM: float64(binary.LittleEndian.Uint16(raw[10:])) / 100}
		copy(r.Temps[:], raw[12:16])
		n := func(i int) float64 { return float64(binary.LittleEndian.Uint16(raw[16+2*i:])) }
		r.FPS, r.Low, r.GPUWatts, r.CPUWatts, r.MilliVolts = n(0)/10, n(1)/10, n(2)/10, n(3)/10, n(4)
		if n := len(out); n > 0 && !r.T.After(out[n-1].T) {
			continue // the clock moved back
		}
		out = append(out, r)
	}
	return out
}

// Create starts a session file: magic, header length, header, then 16-byte records.
func Create(dir, id string, h Header) (string, error) {
	j, err := json.Marshal(h)
	if err != nil || len(j) > 60000 {
		return "", errors.New("bad session header")
	}
	b := append([]byte(magic), 0, 0)
	binary.LittleEndian.PutUint16(b[4:], uint16(len(j)))
	p := filepath.Join(dir, id+".pcw")
	return p, os.WriteFile(p, append(b, j...), 0o600)
}

func Append(path string, r Reading) error {
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(r.encode())
	return errors.Join(err, f.Close())
}

var idPattern = regexp.MustCompile(`^[0-9]{9,11}-[0-9a-f]{8}$`)

// Load reads one session. The ID is checked, so it can't point outside the folder.
func Load(dir, id string) (Session, error) {
	var s Session
	if !idPattern.MatchString(id) {
		return s, errors.New("unknown session")
	}
	b, err := os.ReadFile(filepath.Join(dir, id+".pcw"))
	if err != nil {
		return s, errors.New("unknown session")
	}
	if len(b) < 6 || (string(b[:4]) != magic && string(b[:4]) != oldMagic) {
		return s, errors.New("damaged session")
	}
	n := 6 + int(binary.LittleEndian.Uint16(b[4:]))
	if n > len(b) || json.Unmarshal(b[6:n], &s.Header) != nil {
		return s, errors.New("damaged session")
	}
	s.Raw = b[n:]
	if string(b[:4]) == oldMagic { // bring old charts into the new form
		var raw []byte
		for o := s.Raw; len(o) >= oldSize; o = o[oldSize:] {
			raw = append(append(raw, o[:oldSize]...), make([]byte, recordSize-oldSize)...)
		}
		s.Raw = raw
	}
	s.Info = Info{ID: id, Game: s.Game, Driver: s.Driver, GPU: -1, CPU: -1, GPUTemp: -1, PeakTemp: -1}
	rs := Decode(s.Raw)
	if s.Info.N = len(rs); len(rs) == 0 {
		return s, errors.New("empty session")
	}
	s.Info.Start, s.Info.End = rs[0].T, rs[len(rs)-1].T
	avg := func(get func(Reading) uint8) (mean, peak float64) {
		sum, k := 0.0, 0
		mean, peak = -1, -1
		for _, r := range rs {
			if v := get(r); v != Unknown {
				sum, k, peak = sum+float64(v), k+1, max(peak, float64(v))
			}
		}
		if k > 0 {
			mean = sum / float64(k)
		}
		return mean, peak
	}
	s.Info.GPU, _ = avg(func(r Reading) uint8 { return r.GPU })
	s.Info.CPU, _ = avg(func(r Reading) uint8 { return r.CPU })
	s.Info.GPUTemp, s.Info.PeakTemp = avg(func(r Reading) uint8 { return r.GPUTemp })
	plain := func(get func(Reading) float64) float64 {
		sum, k := 0.0, 0
		for _, r := range rs {
			if v := get(r); v > 0 {
				sum, k = sum+v, k+1
			}
		}
		if k == 0 {
			return -1
		}
		return sum / float64(k)
	}
	s.Info.FPS = plain(func(r Reading) float64 { return r.FPS })
	s.Info.Low = plain(func(r Reading) float64 { return r.Low })
	s.Info.GPUWatts = plain(func(r Reading) float64 { return r.GPUWatts })
	return s, nil
}

// List describes every session, newest first.
func List(dir string) []Info {
	files, _ := os.ReadDir(dir)
	var out []Info
	for _, f := range files {
		if id, ok := strings.CutSuffix(f.Name(), ".pcw"); ok {
			if s, err := Load(dir, id); err == nil {
				out = append(out, s.Info)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Start.After(out[j].Start) })
	return out
}
