package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const defaultAPIBase = "https://api.telegram.org"

type Config struct {
	BotToken    string   `json:"bot_token"`
	ChatID      int64    `json:"chat_id"`
	Password    string   `json:"password_hash"` // set with menu option 6
	PCName      string   `json:"pc_name"`
	GameFolders []string `json:"game_folders"` // each subfolder is one game
	Games       []string `json:"games"`        // one game: its folder, or its .exe
	IgnoreExes  []string `json:"ignore_exes"`  // e.g. "obs64.exe"
	UseGameBar  bool     `json:"use_game_bar_list"`
	NotifySleep bool     `json:"notify_sleep"`
	AppCrashes  bool     `json:"notify_app_crashes"`
	Commands    bool     `json:"commands"`
	LowDiskGB   float64  `json:"low_disk_gb"`
	CritDiskGB  float64  `json:"critical_disk_gb"`
	APIBase     string   `json:"api_base,omitempty"`
}

func defaultConfig() Config {
	host, _ := os.Hostname()
	return Config{PCName: host, UseGameBar: true, NotifySleep: true, AppCrashes: true, Commands: true,
		LowDiskGB: 20, CritDiskGB: 5, GameFolders: []string{}, Games: []string{}, IgnoreExes: []string{}}
}

func loadConfig(path string) (Config, error) {
	c := defaultConfig()
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	if err := json.Unmarshal(b, &c); err != nil {
		return c, fmt.Errorf("%s is not valid JSON (backslashes must be doubled): %w", path, err)
	}
	if c.BotToken == "" || c.ChatID == 0 {
		return c, errors.New("bot_token or chat_id is missing from the config")
	}
	return c, nil
}

// State survives restarts.
type State struct {
	LastAlive  time.Time      `json:"last_alive"`
	LastBoot   time.Time      `json:"last_boot"`
	Bookmark   string         `json:"bookmark"`
	DiskLevel  map[string]int `json:"disk_level"`
	Pending    []string       `json:"pending"`
	Offset     int            `json:"update_offset"`
	MutedUntil time.Time      `json:"muted_until"`
	Hidden     int            `json:"hidden_alerts"`
	Playtime   history        `json:"playtime"`
}

func loadState(path string) State {
	var s State
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &s) // a corrupt state file just means starting fresh
	}
	if s.DiskLevel == nil {
		s.DiskLevel = map[string]int{}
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
