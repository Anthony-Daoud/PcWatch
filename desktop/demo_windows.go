//go:build demo

package main

import (
	"encoding/json"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"time"

	"pcwatch/internal/link"
)

func init() {
	dir := filepath.Join(os.TempDir(), "pcwatch-demo")
	os.RemoveAll(dir)
	os.MkdirAll(dir, 0o700)
	rng := rand.New(rand.NewSource(1))
	now := time.Now().Truncate(time.Minute)
	wave := func(i int, a, b, p float64) float64 { return a + b*math.Sin(float64(i)/p) + rng.Float64()*4 }
	for s := 0; s < 14; s++ {
		start := now.AddDate(0, 0, -s*2).Add(-3 * time.Hour)
		id := time.Time.Unix(start)
		p, _ := link.Create(dir, itoa(id)+"-00000001", link.Header{Game: "No Man's Sky", Driver: []string{"566.36", "561.09"}[s/8], RAMTotal: 15.8, VRAMTotal: 8, Temps: []string{"KINGSTON SA400S37960G", "KINGSTON SNV2S500G"}})
		for i := 0; i < 1000; i++ {
			t := start.Add(time.Duration(i) * 10 * time.Second)
			if i > 600 && i < 660 {
				continue // slept
			}
			warm := 1 - math.Exp(-float64(i)/90)
			link.Append(p, link.Reading{T: t, CPU: link.Percent(wave(i, 42, 9, 17)), GPU: link.Percent(wave(i, 86, 8, 40)), GPUTemp: link.Celsius(38 + 30*warm + rng.Float64()*2 - float64(s)/3),
				RAM: 9 + 2*warm + rng.Float64()/5, VRAM: 5.2 + 1.9*float64(i)/1000, Temps: [4]uint8{link.Celsius(30 + 5*warm), link.Celsius(36 + 14*warm), 255, 255},
				FPS: wave(i, 74, 8, 40), Low: wave(i, 52, 6, 31), GPUWatts: wave(i, 142, 12, 40), CPUWatts: wave(i, 51, 9, 17), MilliVolts: wave(i, 1030, 20, 40)})
		}
	}
	n := 0
	demo = func(r link.Request, out any) error {
		var v any
		switch r.Get {
		case "now":
			n++
			v = link.Now{Version: link.Version, PC: "DESKTOP-DEMO", UpSecs: 15000, CPU: wave(n, 40, 10, 5), RAMUsed: 11.2, RAMTotal: 15.8, HasGPU: true, GPU: wave(n, 85, 8, 9), GPUTemp: 67, GPUWatts: 143, CPUWatts: 52, MilliVolts: 1035, FPS: 74,
				VRAMUsed: 6.1, VRAMTotal: 8, Down: 3.4e6, Up: 91000, Temps: []link.Temp{{Name: "KINGSTON SA400S37960G", C: 33}, {Name: "KINGSTON SNV2S500G", C: 47}}, Playing: []string{"No Man's Sky"}}
		case "games":
			v = []link.Game{{Title: "No Man's Sky", Hours30: 38.2, Limit: "GPU (busy almost all the time)", Sessions: link.List(dir)}, {Title: "Hades", Hours30: 4.5, Sessions: []link.Info{}}, {Title: "Elden Ring", Hours30: 1.2, Sessions: []link.Info{}}}
		case "session":
			s, err := link.Load(dir, r.ID)
			if err != nil {
				return err
			}
			s.Marks = []link.Alert{{At: s.Info.Start.Add(95 * time.Minute), Text: "Graphics driver crashed and recovered (nvlddmkm).", Trouble: true}}
			v = s
		case "drives":
			v = link.Drives{Drives: []link.Drive{{Name: "C:", Free: 61, Total: 465}, {Name: "D:", Free: 388, Total: 894}}, Health: []link.Health{
				{Name: "KINGSTON SNV2S500G", Verdict: "Good", Life: 97, Temp: 41, Hours: 3120, Written: 5.1}, {Name: "KINGSTON SA400S37960G", Verdict: "Has recorded errors. Keep a backup", Level: 1, Life: 91, Temp: 33, Hours: 8100, Written: 12, Errors: 2}}}
		case "alerts":
			v = []link.Alert{{At: now.Add(-30 * time.Hour), Text: "PC is on"}, {At: now.Add(-2 * time.Hour), Text: "Opened: No Man's Sky"}, {At: now.Add(-85 * time.Minute), Text: "Graphics driver crashed and recovered (nvlddmkm).", Trouble: true}, {At: now, Text: "Download finished: big-game.zip (12.4 GB)"}}
		case "settings":
			v = link.Settings{GameFolders: []string{`D:\Games`, `E:\More Games`}, Commands: true, MeasureFPS: true, Power: true, GameAlerts: true, WrongPassword: true, DriverNews: true, LowStorage: true, Heat: true, GPUErrors: true, PCErrors: true, Logins: true, AppCrashes: true, Downloads: true, DriveHealth: true, Weekly: true, DownloadMinMB: 100, GPUHot: 85, SSDHot: 70, LowDiskGB: 20}
		}
		b, _ := json.Marshal(v)
		return json.Unmarshal(b, out)
	}
}

func itoa(v int64) string { b, _ := json.Marshal(v); return string(b) }
