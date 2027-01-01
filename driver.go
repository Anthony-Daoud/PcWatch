package main

import (
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

// driverVersion turns Windows' number (32.0.15.6636) into NVIDIA's (566.36).
func driverVersion(win string) string {
	d := strings.ReplaceAll(win, ".", "")
	if len(d) < 5 || strings.Count(win, ".") != 3 {
		return ""
	}
	d = d[len(d)-5:]
	if _, err := strconv.Atoi(d); err != nil {
		return ""
	}
	return strings.TrimLeft(d[:3], "0") + "." + d[3:]
}

// ---- asking NVIDIA for the latest one ----

type nvidiaID struct {
	GPU     string `json:"gpu"`
	Series  string `json:"series"`
	Product string `json:"product"`
}

func plainGPU(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	return strings.Join(strings.Fields(strings.TrimPrefix(s, "nvidia ")), " ")
}

// findProduct looks the card up in NVIDIA's own product list.
func findProduct(list []byte, gpu string) (nvidiaID, error) {
	var x struct {
		Values []struct {
			Parent string `xml:"ParentID,attr"`
			Name   string `xml:"Name"`
			Value  string `xml:"Value"`
		} `xml:"LookupValues>LookupValue"`
	}
	if err := xml.Unmarshal(list, &x); err != nil {
		return nvidiaID{}, errors.New("NVIDIA's product list is unreadable")
	}
	for _, v := range x.Values {
		if plainGPU(v.Name) == plainGPU(gpu) && v.Value != "" {
			return nvidiaID{gpu, v.Parent, v.Value}, nil
		}
	}
	return nvidiaID{}, errors.New("NVIDIA's list doesn't have " + gpu)
}

type latestDriver struct {
	Version, Date, URL string
}

func parseLatest(b []byte) (latestDriver, error) {
	var x struct {
		IDs []struct {
			Info struct {
				Version string `json:"Version"`
				Date    string `json:"ReleaseDateTime"`
				URL     string `json:"DetailsURL"`
			} `json:"downloadInfo"`
		} `json:"IDS"`
	}
	if err := json.Unmarshal(b, &x); err != nil || len(x.IDs) == 0 {
		return latestDriver{}, errors.New("NVIDIA's answer has changed, so the latest driver is unknown")
	}
	i := x.IDs[0].Info
	if v, err := strconv.ParseFloat(i.Version, 64); err != nil || v < 100 {
		return latestDriver{}, errors.New("NVIDIA's answer has no driver version")
	}
	d := latestDriver{Version: i.Version}
	if t, err := time.Parse("Mon Jan 2, 2006", strings.TrimSpace(i.Date)); err == nil {
		d.Date = t.Format("2 Jan 2006")
	}
	link, err := url.QueryUnescape(i.URL)
	if u, e := url.Parse(link); err == nil && e == nil && u.Scheme == "https" && (u.Host == "nvidia.com" || strings.HasSuffix(u.Host, ".nvidia.com")) {
		d.URL = u.String()
	}
	return d, nil
}

// ---- before and after ----

const keepDrivers = 5

type driverGame struct {
	Secs float64 `json:"secs"`
	GPU  stat    `json:"gpu"`
	Temp stat    `json:"temp"`
	FPS  stat    `json:"fps"`
	Low  stat    `json:"low"`
}

type driverStats struct {
	Since  time.Time              `json:"since"`
	Last   time.Time              `json:"last"`
	Secs   float64                `json:"secs"` // played, one game at a time
	Errors int                    `json:"errors"`
	Games  map[string]*driverGame `json:"games"`
}

type driverBook map[string]*driverStats

func (b driverBook) get(version string, now time.Time) *driverStats {
	d := b[version]
	if d == nil {
		if len(b) >= keepDrivers {
			delete(b, b.order()[len(b)-1])
		}
		d = &driverStats{Since: now, Games: map[string]*driverGame{}}
		b[version] = d
	}
	d.Last = now
	return d
}

// order lists the versions, last used first.
func (b driverBook) order() []string {
	var v []string
	for k := range b {
		v = append(v, k)
	}
	sort.Slice(v, func(i, j int) bool { return b[v[i]].Last.After(b[v[j]].Last) })
	return v
}

// add counts a sample for one game. With two games open, the time played counts once.
func (b driverBook) add(version, t string, s sample, count bool, now time.Time) {
	if version == "" || !s.hasGPU {
		return
	}
	d := b.get(version, now)
	if count {
		d.Secs += perfInterval.Seconds()
	}
	g := d.Games[t]
	if g == nil {
		if len(d.Games) >= perfMaxGames {
			return
		}
		g = &driverGame{}
		d.Games[t] = g
	}
	g.Secs += perfInterval.Seconds()
	g.GPU.add(s.gpu)
	g.Temp.add(s.temp)
	if s.fps > 0 {
		g.FPS.add(s.fps)
		g.Low.add(s.low)
	}
}

// compare sets the current driver against the one used before it.
func (b driverBook) compare(current string) string {
	now := b[current]
	old := ""
	for _, v := range b.order() {
		if v != current && b[v].Secs > 0 {
			old = v
			break
		}
	}
	if old == "" {
		return "No older driver to compare with yet. That starts after your next driver update."
	}
	if now == nil || now.Secs == 0 {
		return "Play a game to compare this driver with " + old + "."
	}
	was := b[old]
	hours := func(s float64) string { return humanDur(time.Duration(s) * time.Second) }
	out := fmt.Sprintf("Compared with %s:\nDriver errors: %d in %s of play (was %d in %s)", old, now.Errors, hours(now.Secs), was.Errors, hours(was.Secs))
	var names []string
	for t, g := range now.Games {
		if o := was.Games[t]; o != nil && g.Secs >= perfMinimum && o.Secs >= perfMinimum {
			names = append(names, t)
		}
	}
	sort.Slice(names, func(i, j int) bool { return now.Games[names[i]].Secs > now.Games[names[j]].Secs })
	for _, t := range names[:min(len(names), 8)] {
		g, o := now.Games[t], was.Games[t]
		out += "\n" + t + ":"
		if g.FPS.N > 0 && o.FPS.N > 0 {
			out += fmt.Sprintf(" %.0f FPS, 1%% low %.0f (was %.0f, %.0f),", g.FPS.avg(), g.Low.avg(), o.FPS.avg(), o.Low.avg())
		}
		out += fmt.Sprintf(" GPU %.0f%%, %.0f°C (was %.0f%%, %.0f°C)", g.GPU.avg(), g.Temp.avg(), o.GPU.avg(), o.Temp.avg())
	}
	if len(names) == 0 {
		return out + "\nNo game was played for 10 minutes on both yet."
	}
	return out + "\nGame settings and room temperature change these too."
}
