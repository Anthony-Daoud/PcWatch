package main

import (
	"context"
	"os"
	"path/filepath"

	"pcwatch/internal/link"
	"pcwatch/internal/secret"
)

// wizard sets up PCWatch the first time, or moves it to another Telegram bot.
type wizard struct {
	first   bool
	step    int
	busy    bool
	problem string

	setup  link.Setup
	bot    string
	who    *link.Person
	offset int
	stop   context.CancelFunc
}

const (
	wToken = iota
	wAccount
	wPassword
	wGames
	wInstall
)

func (z *wizard) names() []string {
	if z.first {
		return []string{"Telegram bot", "Your account", "Password", "Games", "Install"}
	}
	return []string{"New bot", "Your account", "Switch"}
}

func (z *wizard) index() int {
	if !z.first && z.step == wInstall {
		return 2
	}
	return z.step
}

// try runs something slow in the background, and ignores its answer once the step was left.
func (z *wizard) try(a *app, f func(context.Context) error, done func()) {
	ctx, cancel := context.WithCancel(context.Background())
	z.busy, z.problem, z.stop = true, "", cancel
	go func() {
		err := f(ctx)
		a.w.do(func() {
			if a.wiz != z || ctx.Err() != nil {
				return
			}
			cancel()
			z.busy = false
			if err != nil {
				z.problem = err.Error() + "."
				return
			}
			done()
		})
	}()
}

func (z *wizard) cancel() {
	if z.stop != nil {
		z.stop()
	}
	z.busy = false
}

func (z *wizard) back(a *app) {
	z.cancel()
	z.problem, z.who = "", nil
	switch {
	case z.step == wToken:
		a.w.dropEdits()
		a.wiz = nil
	case z.step == wInstall && !z.first:
		z.step = wToken
	default:
		z.step--
		if z.step == wAccount {
			z.step = wToken
		}
	}
}

func (z *wizard) next(a *app) {
	if z.busy {
		return
	}
	z.problem = ""
	switch z.step {
	case wToken:
		t := a.w.text("token")
		for len(t) > 0 && (t[0] == ' ' || t[len(t)-1] == ' ') {
			if t[0] == ' ' {
				t = t[1:]
			} else {
				t = t[:len(t)-1]
			}
		}
		if !link.GoodToken(t) {
			z.problem = "That isn't a bot token. It looks like 123456789:AAE... and comes from @BotFather."
			return
		}
		z.try(a, func(ctx context.Context) (err error) {
			z.bot, err = link.BotName(ctx, t)
			return err
		}, func() {
			z.setup.BotToken, z.step, z.offset = t, wAccount, 0
			z.listen(a)
		})
	case wAccount:
		if z.who == nil {
			z.listen(a) // after a problem: try again
			return
		}
		z.setup.ChatID, z.step = z.who.ID, wPassword
		if !z.first {
			z.step = wInstall
		}
	case wPassword:
		pw := a.w.text("password")
		if err := secret.Check(pw); err != nil {
			z.problem = "Choose another password: " + err.Error() + "."
			return
		}
		if pw != a.w.text("again") {
			z.problem = "The two passwords are not the same."
			return
		}
		z.try(a, func(context.Context) (err error) {
			z.setup.Password, err = secret.Hash(pw, secret.Rounds)
			return err
		}, func() { z.step = wGames })
	case wGames:
		z.step = wInstall
	case wInstall:
		z.install(a)
	}
}

// listen waits until someone writes to the bot. Anyone can find a bot, so you confirm it's you.
func (z *wizard) listen(a *app) {
	z.who = nil
	var p link.Person
	z.try(a, func(ctx context.Context) (err error) {
		p, err = link.WaitForMessage(ctx, z.setup.BotToken, &z.offset)
		return err
	}, func() { z.who = &p })
}

func (z *wizard) install(a *app) {
	z.try(a, func(context.Context) error {
		path, sum, err := link.WriteSetup(z.setup)
		if err != nil {
			return err
		}
		defer os.Remove(path)
		if z.first {
			me, err := os.Executable()
			if err != nil {
				return err
			}
			return elevated(me, 1, "install", path, sum)
		}
		return elevated(filepath.Join(programDir(), "pcwatch.exe"), 0, "bot", path, sum)
	}, func() {
		a.w.dropEdits()
		a.wiz, a.message = nil, "Done. Your bot just sent you a message in Telegram."
		if z.first {
			a.message += " PCWatch is on your desktop now."
		}
		a.saved, a.games = nil, nil
		page := a.page
		go a.fetch(page)
		a.wake()
	})
}

func (a *app) drawWizard(c *canvas, w, h float64) {
	z := a.wiz
	title := "Set up PCWatch"
	if !z.first {
		title = "Change Telegram bot"
	}
	cw := min(w-80, 600)
	x, y := (w-cw)/2, max((h-520)/2, 30)
	c.text(title, x, y, cw, 36, 24, true, cInk, left)
	y += 52
	names := z.names()
	sw := (cw - 8*float64(len(names)-1)) / float64(len(names))
	for i, n := range names {
		col, ink := cGrid, cInk2
		if i <= z.index() {
			col = cAccent
		}
		if i == z.index() {
			ink = cInk
		}
		sx := x + float64(i)*(sw+8)
		c.round(sx, y, sw, 4, 2, col)
		c.text(n, sx, y+8, sw, 20, 12, i == z.index(), ink, left)
	}
	y += 48
	a.card(c, x, y, cw, 300)
	ix, iw := x+24, cw-48
	line := func(s string, height float64) { c.para(s, ix, y+20, iw, height, 14, cInk); y += height }
	button, can := "Continue", !z.busy
	top := y
	switch z.step {
	case wToken:
		line("1. In Telegram, open @BotFather and send /newbot.\n2. Follow its steps. It then gives you a token.\n3. Paste the token here.", 76)
		a.w.edit(c, "token", ix, y+24, iw, true, "Bot token")
		c.para("The token is saved on this PC, where only administrators can read it. Never share it.", ix, y+74, iw, 40, 12, cInk2)
		if z.busy {
			button = "Checking..."
		}
	case wAccount:
		line("Open @"+z.bot+" in Telegram, press Start and send it any message.", 50)
		if z.who != nil {
			c.round(ix, y+24, iw, 64, 8, cHover)
			c.text("Message from "+z.who.Name, ix+16, y+32, iw-32, 24, 14, true, cInk, left)
			c.text("Is this you? Only this account will get alerts and can send commands.", ix+16, y+56, iw-32, 20, 12, false, cInk2, left)
			button = "Yes, that's me"
			a.button(c, "No, wait for another", ix, y+104, 170, false, func() { z.listen(a) })
		} else if z.problem == "" {
			c.text("Waiting for your message...", ix, y+24, iw, 24, 13, false, cInk2, left)
			can = false
		} else {
			button = "Try again"
		}
	case wPassword:
		line("Choose a password for the Telegram commands. The bot asks for it every 30 minutes. Don't use one from another account.", 56)
		a.w.edit(c, "again", ix, y+74, iw, true, "The same password again")
		a.w.edit(c, "password", ix, y+24, iw, true, "Password, at least 8 characters")
	case wGames:
		line("Which folders hold your games? Each subfolder counts as one game. You can change this later.", 50)
		for i, p := range z.setup.GameFolders {
			if i < 3 {
				c.text(p, ix, y+20+float64(i)*34, iw-100, 30, 13, false, cInk, left)
				a.button(c, "Remove", ix+iw-84, y+20+float64(i)*34, 84, false, func() {
					z.setup.GameFolders = append(append([]string{}, z.setup.GameFolders[:i]...), z.setup.GameFolders[i+1:]...)
				})
			}
		}
		if n := len(z.setup.GameFolders); n < 3 {
			a.button(c, "Add a folder", ix, y+24+float64(n)*34, 130, false, func() {
				if p := pickFolder(a.w.h); p != "" {
					if z.problem = ""; len(filepath.Clean(p)) < 4 {
						z.problem = "Choose a folder, not a whole drive."
						return
					}
					z.setup.GameFolders = append(z.setup.GameFolders, p)
				}
			})
		}
		if len(z.setup.GameFolders) == 0 {
			button = "Skip"
		}
	case wInstall:
		if z.first {
			line("PCWatch will run in the background and start with Windows. It uses about 20 MB of memory.\n\nWindows asks for your approval next, and your bot then sends you a first message.", 110)
			button = "Install"
		} else {
			line("PCWatch will switch to @"+z.bot+". Your password, games and charts stay.\n\nThe new bot sends you a message first. If that fails, the old bot keeps working.", 110)
			button = "Switch"
		}
		if z.busy {
			button = "Working..."
		}
	}
	y = top + 300
	if z.problem != "" {
		c.para(z.problem, ix, y-56, iw, 44, 13, cWarn)
	}
	y += 16
	if can {
		a.button(c, button, x+cw-150, y, 150, true, func() { z.next(a) })
	} else {
		c.round(x+cw-150, y, 150, 30, 6, cCard)
		c.text(button, x+cw-150, y, 150, 30, 13, false, cAxis, center)
	}
	if z.step == wToken && !z.first {
		a.button(c, "Cancel", x, y, 90, false, func() { z.back(a) })
	} else if z.step > wToken && !(z.step == wInstall && z.busy) {
		a.button(c, "Back", x, y, 90, false, func() { z.back(a) })
	}
}
