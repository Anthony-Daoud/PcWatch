package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"pcwatch/internal/link"
	"runtime/debug"
	"strings"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

const svcName = "PCWatch"

var (
	dataDir = filepath.Join(envOr("ProgramData", `C:\ProgramData`), svcName)
	instDir = filepath.Join(envOr("ProgramFiles", `C:\Program Files`), svcName)
	cfgFile = filepath.Join(dataDir, "config.json")
	stFile  = filepath.Join(dataDir, "state.json")
	logFile = filepath.Join(dataDir, "pcwatch.log")
	instExe = filepath.Join(instDir, "pcwatch.exe")
	stdin   = bufio.NewReader(os.Stdin)
)

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "service" { // how Windows starts us, see install()
		if fi, err := os.Stat(logFile); err == nil && fi.Size() > 1<<20 {
			os.Rename(logFile, logFile+".old")
		}
		if f, err := os.OpenFile(logFile, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600); err == nil {
			logOut = f
		}
		debug.SetMemoryLimit(48 << 20) // a soft limit: collect garbage harder before growing
		if err := svc.Run(svcName, handler{}); err != nil {
			logf("service: %v", err)
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "shot" { // started by /screenshot
		os.Exit(shotHelper())
	}
	if len(os.Args) > 1 {
		if f, ok := adminTasks[os.Args[1]]; ok { // started by the desktop window, after Windows asked
			if err := f(); err != nil {
				fmt.Fprintln(os.Stderr, err)
				if f, e := os.OpenFile(logFile, os.O_APPEND|os.O_WRONLY, 0o600); e == nil {
					logOut = f
					logf("%s: %v", os.Args[1], err)
				}
				os.Exit(1)
			}
			return
		}
	}
	if len(os.Args) > 1 && os.Args[1] == "run" { // foreground mode, for debugging
		w, err := newWatcher(cfgFile, stFile)
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		w.Start()
		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt)
		<-c
		w.Stop(false)
		return
	}
	if !windows.GetCurrentProcessToken().IsElevated() {
		exe, _ := os.Executable()
		verb, _ := windows.UTF16PtrFromString("runas")
		p, _ := windows.UTF16PtrFromString(exe)
		if err := windows.ShellExecute(0, verb, p, nil, nil, windows.SW_SHOWNORMAL); err != nil {
			fmt.Println("Administrator rights are needed to install a service:", err)
			ask("Press Enter to close.")
		}
		return
	}
	menu()
}

// ---- service ----

type handler struct{}

func (handler) Execute(_ []string, req <-chan svc.ChangeRequest, st chan<- svc.Status) (bool, uint32) {
	st <- svc.Status{State: svc.StartPending}
	w, err := newWatcher(cfgFile, stFile)
	if err != nil {
		logf("cannot start: %v", err)
		return true, 1
	}
	w.Start()
	running := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptPreShutdown | svc.AcceptPowerEvent | svc.AcceptSessionChange}
	st <- running
	for c := range req {
		switch c.Cmd {
		case svc.Interrogate:
			st <- c.CurrentStatus
		case svc.SessionChange:
			w.Session(c.EventType)
		case svc.PowerEvent:
			switch c.EventType {
			case 0x4: // PBT_APMSUSPEND
				w.Suspend()
			case 0x12: // PBT_APMRESUMEAUTOMATIC
				w.Resume()
			}
		case svc.Stop, svc.PreShutdown:
			st <- svc.Status{State: svc.StopPending, WaitHint: 10000}
			w.Stop(c.Cmd == svc.PreShutdown)
			return false, 0
		}
	}
	return false, 0
}

// ---- setup ----

func ask(q string) string {
	fmt.Print(q + " ")
	s, err := stdin.ReadString('\n')
	if err != nil && s == "" {
		os.Exit(1) // window closed
	}
	return strings.Trim(strings.TrimSpace(s), `"`)
}

func menu() {
	for {
		fmt.Print("\nPCWatch\n  1  Install or update\n  2  Add a folder that CONTAINS games (one subfolder per game)\n" +
			"  3  Add one game (its folder or .exe)\n  4  Send a test message\n  5  Uninstall\n  6  Set the password for Telegram commands\n  0  Exit\n")
		var err error
		switch ask(">") {
		case "1":
			err = install(false)
		case "2":
			err = addPath(false)
		case "3":
			err = addPath(true)
		case "4":
			var c Config
			if c, err = loadConfig(cfgFile); err == nil {
				err = sendTest(c)
			}
		case "5":
			if yes("Remove PCWatch and its settings? [y/n]") {
				err = uninstall()
			}
		case "6":
			var c Config
			if c, err = loadConfig(cfgFile); err == nil {
				if err = setPassword(&c); err == nil {
					err = writeJSON(cfgFile, c)
				}
			}
			if err == nil {
				fmt.Println("Password saved. The running service uses it within a minute.")
			}
		case "0":
			return
		}
		if err != nil {
			fmt.Println("\nERROR:", err)
		}
	}
}

// askHidden doesn't show what is typed. Input that isn't a console is read as is.
func askHidden(q string) string {
	h := windows.Handle(os.Stdin.Fd())
	var mode uint32
	if windows.GetConsoleMode(h, &mode) == nil {
		windows.SetConsoleMode(h, mode&^windows.ENABLE_ECHO_INPUT)
		defer func() { windows.SetConsoleMode(h, mode); fmt.Println() }()
	}
	fmt.Print(q + " ")
	s, err := stdin.ReadString('\n')
	if err != nil && s == "" {
		os.Exit(1)
	}
	return strings.TrimRight(s, "\r\n")
}

func setPassword(c *Config) error {
	fmt.Println("Telegram commands need a password every 30 minutes. Don't reuse one from another account.")
	for i := 0; i < 5; i++ {
		pw := askHidden("New password (typing stays hidden):")
		if err := checkPasswordRules(pw); err != nil {
			fmt.Println("Not accepted:", err)
			continue
		}
		if askHidden("Type it again:") != pw {
			fmt.Println("The two don't match.")
			continue
		}
		h, err := hashPassword(pw, hashRounds)
		c.Password = h
		return err
	}
	return errors.New("no password was set")
}

func sendTest(c Config) error {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := newTelegram(c).Send(ctx, "["+c.PCName+"] ✅ PCWatch is connected"); err != nil {
		return err
	}
	fmt.Println("Test message sent. Check Telegram.")
	return nil
}

func setupTelegram(c *Config) error {
	c.BotToken = ask("Paste your bot token from @BotFather:")
	tg := newTelegram(*c)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var me struct {
		Username string `json:"username"`
	}
	if err := tg.call(ctx, "getMe", struct{}{}, &me); err != nil {
		return err
	}
	fmt.Printf("Bot found. Now open @%s in Telegram and send it any message (waiting up to 2 minutes)...\n", me.Username)
	offset := 0
	for ctx.Err() == nil {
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
		if err := tg.call(ctx, "getUpdates", map[string]any{"offset": offset, "timeout": 8}, &ups); err != nil {
			var ae *apiError
			if errors.As(err, &ae) && ae.Code == 409 {
				return errors.New("another program is already reading this bot's messages; create a separate bot for PCWatch")
			}
			return err
		}
		for _, u := range ups {
			offset = u.ID + 1
			ch := u.Message.Chat
			if ch.Type != "private" {
				continue
			}
			// Anyone can message a bot, so confirm it's really you.
			if yes(fmt.Sprintf("Message from %s (@%s). Send alerts to this account? [y/n]", ch.FirstName, ch.Username)) {
				c.ChatID = ch.ID
				return nil
			}
		}
	}
	return errors.New("no message arrived")
}

func yes(q string) bool { return strings.HasPrefix(strings.ToLower(ask(q)), "y") }

// secureDir limits the data folder to SYSTEM and administrators: it holds the bot token.
func secureDir(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	sd, err := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)")
	if err != nil {
		return err
	}
	dacl, _, err := sd.DACL()
	if err != nil {
		return err
	}
	return windows.SetNamedSecurityInfo(dir, windows.SE_FILE_OBJECT,
		windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, dacl, nil)
}

// adminTasks are the only changes the desktop window can ask for. Each needs administrator
// rights, which Windows asks about before this starts.
var adminTasks = map[string]func() error{
	"update": func() error { return install(true) },
	"set": func() error {
		if len(os.Args) != 3 {
			return errors.New("no settings given")
		}
		b, err := base64.StdEncoding.DecodeString(os.Args[2])
		if err != nil {
			return err
		}
		c, err := loadConfig(cfgFile)
		if err != nil {
			return err
		}
		if c, err = applySettings(c, b); err != nil {
			return err
		}
		return writeJSON(cfgFile, c)
	},
	"setup": func() error {
		err := install(false)
		if err != nil {
			fmt.Println("\nERROR:", err)
		}
		ask("Press Enter to close.")
		return err
	},
	"password": func() error {
		c, err := loadConfig(cfgFile)
		if err == nil {
			err = setPassword(&c)
		}
		if err == nil {
			err = writeJSON(cfgFile, c)
		}
		return err
	},
	"setup-from": func() error { return fromWindow(true) },
	"bot":        func() error { return fromWindow(false) },
	"clear-charts": func() error {
		files, err := filepath.Glob(filepath.Join(dataDir, "sessions", "*.pcw"))
		for _, f := range files {
			err = errors.Join(err, os.Remove(f))
		}
		return err
	},
}

// fromWindow takes the bot, and at first also the password and games, from the desktop window.
// Nothing is replaced until the new bot has delivered a message.
func fromWindow(first bool) error {
	if len(os.Args) != 4 {
		return errors.New("no setup given")
	}
	s, err := link.ReadSetup(os.Args[2], os.Args[3])
	if err != nil {
		return err
	}
	if err := secureDir(dataDir); err != nil {
		return err
	}
	c, err := loadConfig(cfgFile)
	if err != nil && (!first || errors.Is(err, errBadConfig)) {
		return err
	}
	c.BotToken, c.ChatID = s.BotToken, s.ChatID
	if first {
		if s.Password == "" {
			return errors.New("the password is missing")
		}
		c.Password = s.Password
		if len(s.GameFolders) > 0 {
			c.GameFolders = s.GameFolders
		}
	}
	if err := sendTest(c); err != nil {
		return err
	}
	if err := writeJSON(cfgFile, c); err != nil {
		return err
	}
	if first {
		return install(true)
	}
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	sv, err := m.OpenService(svcName)
	if err != nil {
		return err
	}
	defer sv.Close()
	if err := stopService(sv); err != nil {
		return err
	}
	return sv.Start()
}

// install asks for what is missing. With quiet it only updates an existing installation.
func install(quiet bool) error {
	if err := secureDir(dataDir); err != nil {
		return fmt.Errorf("securing %s: %w", dataDir, err)
	}
	c, err := loadConfig(cfgFile)
	if err != nil {
		if _, statErr := os.Stat(cfgFile); statErr == nil {
			return err // a broken config is yours to fix, not ours to overwrite
		}
		if quiet {
			return errors.New("PCWatch isn't set up yet")
		}
		if err := setupTelegram(&c); err != nil {
			return err
		}
		for {
			p := ask("Folder that contains your games, e.g. D:\\Games (Enter to finish):")
			if p == "" {
				break
			}
			if err := addTo(&c, p, false); err != nil {
				fmt.Println(err)
			}
		}
		if err := writeJSON(cfgFile, c); err != nil {
			return err
		}
	}
	if c.Password == "" && !quiet {
		if err := setPassword(&c); err != nil {
			return err
		}
		if err := writeJSON(cfgFile, c); err != nil {
			return err
		}
	}
	if !quiet {
		if err := sendTest(c); err != nil {
			return err
		}
	}

	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	s, err := m.OpenService(svcName)
	exists := err == nil
	if exists {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
	}
	// Runs as SYSTEM, so the .exe must live where normal programs can't replace it.
	if err := copySelf(); err != nil {
		return err
	}
	if !exists {
		s, err = m.CreateService(svcName, instExe, mgr.Config{StartType: mgr.StartAutomatic,
			DisplayName: "PCWatch Telegram alerts", Description: "Sends PC status, errors and game activity to Telegram."}, "service")
		if err != nil {
			return err
		}
		defer s.Close()
	}
	if err := s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: time.Minute}}, 86400); err != nil {
		fmt.Println("Note: auto-restart after a crash could not be set:", err)
	}
	if err := s.Start(); err != nil {
		return err
	}
	fmt.Println("Installed and running. It starts with Windows from now on.\nSettings:", cfgFile)
	return nil
}

func copySelf() error {
	src, err := os.Executable()
	if err != nil || strings.EqualFold(src, instExe) {
		return err
	}
	if err := os.MkdirAll(instDir, 0o755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(instExe)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func stopService(s *mgr.Service) error {
	st, err := s.Query()
	if err != nil || st.State == svc.Stopped {
		return err
	}
	// A service that is still starting refuses to stop, so try for a few seconds.
	for i := 0; ; i++ {
		if _, err = s.Control(svc.Stop); err == nil {
			break
		}
		if i == 25 {
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	for i := 0; i < 75; i++ {
		if st, err = s.Query(); err != nil || st.State == svc.Stopped {
			time.Sleep(500 * time.Millisecond) // let Windows release the .exe
			return err
		}
		time.Sleep(200 * time.Millisecond)
	}
	return errors.New("the service did not stop in time")
}

func uninstall() error {
	m, err := mgr.Connect()
	if err != nil {
		return err
	}
	defer m.Disconnect()
	if s, err := m.OpenService(svcName); err == nil {
		defer s.Close()
		if err := stopService(s); err != nil {
			return err
		}
		if err := s.Delete(); err != nil {
			return err
		}
	}
	for _, f := range []string{cfgFile, stFile, stFile + ".tmp", cfgFile + ".tmp", logFile, logFile + ".old", instExe,
		filepath.Join(dataDir, "alerts.json"), filepath.Join(dataDir, "update.exe"), filepath.Join(instDir, "pcwatch-new.exe"), filepath.Join(instDir, "PCWatch Desktop.exe")} {
		if err := os.Remove(f); err != nil && !os.IsNotExist(err) {
			fmt.Println("Could not remove", f, "-", err)
		}
	}
	if old, _ := filepath.Glob(filepath.Join(dataDir, "sessions", "*.pcw")); true {
		for _, f := range old {
			os.Remove(f)
		}
	}
	os.Remove(filepath.Join(dataDir, "sessions"))
	for _, id := range []*windows.KNOWNFOLDERID{windows.FOLDERID_PublicDesktop, windows.FOLDERID_CommonPrograms} {
		if p, err := windows.KnownFolderPath(id, 0); err == nil {
			os.Remove(filepath.Join(p, "PCWatch.lnk"))
		}
	}
	os.Remove(dataDir) // only succeeds when empty
	os.Remove(instDir)
	fmt.Println("Uninstalled.")
	return nil
}

func addTo(c *Config, p string, single bool) error {
	p = filepath.Clean(p)
	fi, err := os.Stat(p)
	switch {
	case err != nil:
		return fmt.Errorf("not found: %s", p)
	case !filepath.IsAbs(p) || len(p) <= 3:
		return errors.New("give a full folder path, not a whole drive")
	case !single && !fi.IsDir():
		return errors.New("that is a file; use option 3 for a single .exe")
	}
	if single {
		c.Games = append(c.Games, p)
	} else {
		c.GameFolders = append(c.GameFolders, p)
	}
	fmt.Println("Added", p)
	return nil
}

func addPath(single bool) error {
	c, err := loadConfig(cfgFile)
	if err != nil {
		return err
	}
	if err := addTo(&c, ask("Path:"), single); err != nil {
		return err
	}
	if err := writeJSON(cfgFile, c); err != nil {
		return err
	}
	fmt.Println("The running service picks this up within a minute.")
	return nil
}
