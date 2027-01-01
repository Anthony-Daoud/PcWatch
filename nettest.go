package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// Cloudflare runs these addresses for its own public speed test.
var (
	speedBase = "https://speed.cloudflare.com"
	pingHost  = "1.1.1.1:443"
)

const (
	downBytes = 10 << 20 // per connection, four at once
	upBytes   = 4 << 20
	speedTime = 8 * time.Second
)

// pings measures how long a connection takes to open, which is one trip there and back.
func pings(ctx context.Context, n int) (out []time.Duration) {
	d := net.Dialer{Timeout: 2 * time.Second}
	for i := 0; i < n && ctx.Err() == nil; i++ {
		t := time.Now()
		if c, err := d.DialContext(ctx, "tcp", pingHost); err == nil {
			out = append(out, time.Since(t))
			c.Close()
		}
		time.Sleep(50 * time.Millisecond)
	}
	return out
}

func pingText(p []time.Duration, tried int) string {
	if len(p) == 0 {
		return "Ping: no answer"
	}
	jitter := time.Duration(0)
	for i := 1; i < len(p); i++ {
		jitter += (p[i] - p[i-1]).Abs()
	}
	jitter /= time.Duration(max(len(p)-1, 1))
	s := slices.Clone(p)
	slices.Sort(s)
	ms := func(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }
	out := fmt.Sprintf("Ping: %.0f ms, jitter %.0f ms", ms(s[len(s)/2]), ms(jitter))
	if lost := tried - len(p); lost > 0 {
		out += fmt.Sprintf(", %d of %d failed", lost, tried)
	}
	return out
}

type countReader struct {
	r io.Reader
	n *atomic.Int64
}

func (c countReader) Read(b []byte) (int, error) {
	n, err := c.r.Read(b)
	c.n.Add(int64(n))
	return n, err
}

// speed runs four transfers at once and returns Mbit/s. It stops after 8 seconds on slow lines.
func speed(ctx context.Context, one func(ctx context.Context, n *atomic.Int64) error) (float64, error) {
	ctx, cancel := context.WithTimeout(ctx, speedTime)
	defer cancel()
	var n atomic.Int64
	var wg sync.WaitGroup
	errs := make(chan error, 4)
	start := time.Now()
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := one(ctx, &n); err != nil && ctx.Err() == nil {
				errs <- err
			}
		}()
	}
	wg.Wait()
	secs := time.Since(start).Seconds()
	if n.Load() == 0 {
		select {
		case err := <-errs:
			return 0, err
		default:
			return 0, errors.New("nothing arrived in time")
		}
	}
	return float64(n.Load()) * 8 / 1e6 / secs, nil
}

func netTest(ctx context.Context) string {
	const tries = 8
	out := "🌐 Internet\n" + pingText(pings(ctx, tries), tries)
	down, err := speed(ctx, func(ctx context.Context, n *atomic.Int64) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s/__down?bytes=%d", speedBase, downBytes), nil)
		if err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("error %d", resp.StatusCode)
		}
		_, err = io.Copy(io.Discard, countReader{resp.Body, n})
		return err
	})
	out += "\nDownload: " + mbit(down, err)
	zeros := make([]byte, upBytes)
	up, err := speed(ctx, func(ctx context.Context, n *atomic.Int64) error {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, speedBase+"/__up", countReader{bytes.NewReader(zeros), n})
		if err != nil {
			return err
		}
		req.ContentLength = upBytes
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return fmt.Errorf("error %d", resp.StatusCode)
		}
		return nil
	})
	return out + "\nUpload: " + mbit(up, err)
}

func mbit(v float64, err error) string {
	switch {
	case err != nil:
		return "failed (" + err.Error() + ")"
	case v < 10:
		return fmt.Sprintf("%.1f Mbit/s", v)
	}
	return fmt.Sprintf("%.0f Mbit/s", v)
}
