package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const defaultAPIBase = "https://api.telegram.org"

type Config struct {
	BotToken        string   `json:"bot_token"`
	ChatID          int64    `json:"chat_id"`
	Password        string   `json:"password_hash"` // set with menu option 6
	PCName          string   `json:"pc_name"`
	GameFolders     []string `json:"game_folders"` // each subfolder is one game
	Games           []string `json:"games"`        // one game: its folder, or its .exe
	IgnoreExes      []string `json:"ignore_exes"`  // e.g. "obs64.exe"
	UseGameBar      bool     `json:"use_game_bar_list"`
	NotifySleep     bool     `json:"notify_sleep"`
	Power           bool     `json:"notify_power"`
	GameAlerts      bool     `json:"notify_games"`
	WrongPassword   bool     `json:"notify_wrong_password"`
	DriverNews      bool     `json:"notify_driver"`
	LowStorage      bool     `json:"notify_low_storage"`
	Heat            bool     `json:"notify_heat"`
	GPUErrors       bool     `json:"notify_gpu_errors"`
	PCErrors        bool     `json:"notify_pc_errors"`
	AppCrashes      bool     `json:"notify_app_crashes"`
	Commands        bool     `json:"commands"`
	MeasureFPS      bool     `json:"measure_fps"`
	Logins          bool     `json:"notify_logins"`
	Weekly          bool     `json:"weekly_summary"`
	Downloads       bool     `json:"notify_downloads"`
	DownloadMinMB   float64  `json:"download_min_mb"`
	DownloadFolders []string `json:"download_folders"` // besides each user's Downloads
	GPUHot          int      `json:"gpu_hot_c"`        // 0 turns it off
	SSDHot          int      `json:"ssd_hot_c"`
	DriveHealth     bool     `json:"notify_drive_health"`
	LowDiskGB       float64  `json:"low_disk_gb"`
	CritDiskGB      float64  `json:"critical_disk_gb"`
	APIBase         string   `json:"api_base,omitempty"`
}

func defaultConfig() Config {
	host, _ := os.Hostname()
	return Config{PCName: host, UseGameBar: true, NotifySleep: true, Power: true, GameAlerts: true, WrongPassword: true, DriverNews: true, LowStorage: true, Heat: true, GPUErrors: true, PCErrors: true, AppCrashes: true, Commands: true, MeasureFPS: true, Logins: true, Weekly: true, Downloads: true,
		DownloadMinMB: 100, DownloadFolders: []string{}, GPUHot: 85, SSDHot: 70, DriveHealth: true,
		LowDiskGB: 20, CritDiskGB: 5, GameFolders: []string{}, Games: []string{}, IgnoreExes: []string{}}
}

var errBadConfig = errors.New("not valid JSON")

func loadConfig(path string) (Config, error) {
	c := defaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s: %w (backslashes must be doubled): %w", path, errBadConfig, err)
	}
	if c.BotToken == "" || c.ChatID == 0 {
		return c, errors.New("bot_token or chat_id is missing from the config")
	}
	return c, nil
}

// State survives restarts.
type State struct {
	LastAlive   time.Time                `json:"last_alive"`
	LastBoot    time.Time                `json:"last_boot"`
	Bookmark    string                   `json:"bookmark"`
	DiskLevel   map[string]int           `json:"disk_level"`
	Pending     []string                 `json:"pending"`
	Offset      int                      `json:"update_offset"`
	MutedUntil  time.Time                `json:"muted_until"`
	Hidden      int                      `json:"hidden_alerts"`
	Playtime    history                  `json:"playtime"`
	Perf        perfBook                 `json:"game_perf"`
	Health      map[string]*healthMemory `json:"drive_health"`
	Counts      counters                 `json:"event_counts"`
	LastSummary time.Time                `json:"last_summary"`
	SummaryFree map[string]uint64        `json:"summary_free"`
	BotID       string                   `json:"bot_id"`
	Version     string                   `json:"version"`
	Drivers     driverBook               `json:"drivers"`
	DriverSeen  string                   `json:"driver_seen"`
	DriverTold  string                   `json:"driver_told"`
	NvidiaID    nvidiaID                 `json:"nvidia_id"`
}

func loadState(path string) State {
	var s State
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s) // a corrupt state file just means starting fresh
	}
	if s.DiskLevel == nil {
		s.DiskLevel = map[string]int{}
	}
	if s.Drivers == nil {
		s.Drivers = driverBook{}
	}
	if s.Health == nil {
		s.Health = map[string]*healthMemory{}
	}
	if s.Perf == nil {
		s.Perf = perfBook{}
	}
	if s.Counts == nil {
		s.Counts = counters{}
	}
	if s.Playtime == nil {
		s.Playtime = history{}
	}
	return s
}

// writeJSON replaces the file atomically, so a power cut can't leave half a file.
func writeJSON(path string, v any) error {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// forBot forgets the old bot's position and unsent messages when another bot takes over.
func (s *State) forBot(token string) {
	id, _, _ := strings.Cut(token, ":")
	if s.BotID != "" && s.BotID != id {
		s.Offset, s.Pending = 0, nil
	}
	s.BotID = id
}
