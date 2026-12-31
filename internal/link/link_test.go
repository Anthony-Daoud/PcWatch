package link

import (
	"os"
	"testing"
	"time"
)

func TestSessionRoundTrip(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Unix(1798750000, 0)
	id := "1798750000-0a1b2c3d"
	p, err := Create(dir, id, Header{Game: "No Man's Sky", RAMTotal: 15.8, VRAMTotal: 8, Temps: []string{"SSD"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		r := Reading{T: t0.Add(time.Duration(i) * 10 * time.Second), CPU: Percent(40), GPU: Percent(86.6), GPUTemp: Celsius(float64(60 + i)), RAM: 11.234, VRAM: 6.1, Temps: [4]uint8{38, Unknown, Unknown, Unknown}}
		if err := Append(p, r); err != nil {
			t.Fatal(err)
		}
	}
	f, _ := os.OpenFile(p, os.O_APPEND|os.O_WRONLY, 0)
	f.Write([]byte{1, 2, 3}) // cut off by a power cut
	f.Close()
	s, err := Load(dir, id)
	if err != nil || s.Game != "No Man's Sky" || s.Info.N != 3 || s.Info.GPU != 87 || s.Info.GPUTemp != 61 || s.Info.PeakTemp != 62 {
		t.Fatalf("%+v %v", s.Info, err)
	}
	r := Decode(s.Raw)[2]
	if r.RAM != 11.23 || r.VRAM != 6.1 || r.Temps[0] != 38 || r.Temps[1] != Unknown || !r.T.Equal(t0.Add(20*time.Second)) {
		t.Errorf("%+v", r)
	}
	if fi, _ := os.Stat(p); fi.Size() > 200 {
		t.Error("too big:", fi.Size())
	}
	if l := List(dir); len(l) != 1 || l[0].ID != id {
		t.Error(l)
	}
	for _, bad := range []string{"", "..", `..\config`, "../config", "1798750000-0a1b2c3d.pcw", `1798750000-0a1b2c3d\..\x`} {
		if _, err := Load(dir, bad); err == nil {
			t.Errorf("%q must be refused", bad)
		}
	}
}

func TestDamagedSessions(t *testing.T) {
	dir := t.TempDir()
	for i, b := range []string{"", "PCW1", "PCW1\xff\xff{}", "XXXX\x02\x00{}", "PCW1\x02\x00{}"} {
		id := "179875000" + string(rune('0'+i)) + "-0a1b2c3d"
		os.WriteFile(dir+"/"+id+".pcw", []byte(b), 0o600)
		if _, err := Load(dir, id); err == nil {
			t.Errorf("%q accepted", b)
		}
	}
	if len(List(dir)) != 0 {
		t.Error("damaged files listed")
	}
}

func TestSettingsCheck(t *testing.T) {
	ok := Settings{GPUHot: 85, SSDHot: 70, DownloadMinMB: 100, LowDiskGB: 20, GameFolders: []string{`D:\Games`}}
	if err := ok.Check(); err != nil {
		t.Error(err)
	}
	for _, f := range []func(s *Settings){
		func(s *Settings) { s.GPUHot = 999 }, func(s *Settings) { s.DownloadMinMB = 0 }, func(s *Settings) { s.LowDiskGB = -1 },
		func(s *Settings) { s.GameFolders = []string{"Games"} }, func(s *Settings) { s.Games = []string{`\\server\x`} }, func(s *Settings) { s.GameFolders = []string{`D:\`} },
	} {
		s := ok
		f(&s)
		if s.Check() == nil {
			t.Errorf("accepted %+v", s)
		}
	}
}
