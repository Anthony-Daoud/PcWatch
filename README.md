# PcWatch
Lightweight Windows service in Go that sends PC alerts to Telegram: power on/off, low storage, system errors, NVIDIA driver crashes, and games opened or closed.

## Alerts

- PC on, shutdown, restart, sleep, wake
- Low storage (20 GB) and critical (5 GB); lower limits on small drives
- Blue screens, unexpected shutdowns, disk, file system and hardware (WHEA) errors
- NVIDIA driver errors, GPU hangs and driver resets
- App crashes
- Games opened and closed, with how long they were open

## Install

1. Create a bot with [@BotFather](https://t.me/BotFather) and copy its token.
2. Run `pcwatch.exe`, accept the administrator prompt and choose **1**.
3. Paste the token, send your bot a message, then enter the folder that contains your games.

Run `pcwatch.exe` again to add games, send a test message, update or uninstall.

## How games are detected

- **Game folders:** each subfolder counts as one game.
- **Single games:** one game's folder or `.exe`.
- **Windows Game Bar:** games Windows has already recognised.

If a normal app is reported as a game, add its `.exe` name to `ignore_exes`.

## Settings

`C:\ProgramData\PCWatch\config.json`, readable by administrators only because it holds the bot token.
Changes apply within a minute, except the token and chat, which need a service restart.
The log is `pcwatch.log` in the same folder.

## Limits

- A PC that loses power can't send anything. It is reported at the next start.
- A message that can't be sent is kept and sent later, with its original time.
- Repeats of the same error are limited to one alert every 10 minutes.

## Build

```
go mod tidy
go test .
GOOS=windows go build -trimpath -ldflags="-s -w" -o pcwatch.exe .
```
