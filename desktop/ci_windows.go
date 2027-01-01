//go:build ci

package main

import (
	"fmt"
	"os"
	"strings"
	"time"

	"pcwatch/internal/link"
)

// Test builds talk to a fake Telegram, and press buttons by name through real mouse messages.
func init() {
	link.TelegramBase = "http://127.0.0.1:8099"
	onOpen = func(a *app) {
		in, out := os.Getenv("TEMP")+`\pcw-click.txt`, os.Getenv("TEMP")+`\pcw-clicked.txt`
		for ; ; time.Sleep(200 * time.Millisecond) {
			b, err := os.ReadFile(in)
			if err != nil {
				continue
			}
			os.Remove(in)
			cmd := strings.TrimSpace(string(b))
			res := make(chan string, 1)
			a.w.do(func() {
				if key, text, ok := strings.Cut(cmd, "="); ok {
					if e := a.w.edits[key]; e != nil {
						call(user32, "SetWindowTextW", e.h, wstr(text))
						res <- "typed"
						return
					}
					res <- "no box " + key
					return
				}
				for i := len(a.hits) - 1; i >= 0; i-- {
					if r := a.hits[i]; r.label == cmd && r.h > 4 && r.y+r.h/2 < float64(a.w.hh)/a.w.scale {
						x, y := uint32((r.x+r.w/2)*a.w.scale), uint32((r.y+r.h/2)*a.w.scale)
						call(user32, "PostMessageW", a.w.h, 0x201, 1, uintptr(y<<16|x))
						res <- "clicked"
						return
					}
				}
				res <- "not in view: " + cmd
			})
			os.WriteFile(out, []byte(fmt.Sprint(<-res)), 0o600)
		}
	}
}
