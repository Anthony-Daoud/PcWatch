# PcWatch
Lightweight Windows service in Go that sends PC alerts to Telegram: power on/off, low storage, system errors, NVIDIA driver crashes, and games opened or closed.

![Charts for one game session](docs/games.png)

![Settings, with a switch for every alert](docs/settings.png)

*Pictures with sample data.*

## Alerts

- PC on, shutdown, restart, sleep, wake
- Low storage (20 GB) and critical (5 GB); lower limits on small drives
- Blue screens, unexpected shutdowns, disk, file system and hardware (WHEA) errors
- NVIDIA driver errors, GPU hangs and driver resets
- App crashes
- Games opened and closed, with how long they were open
- GPU at 85°C or SSD at 70°C, and again when it has cooled down
- A drive that is failing, wearing out (20, 10 and 5% left) or recording new errors, checked every 6 hours
- PC signed in or unlocked, and wrong Windows passwords
- A new NVIDIA driver, and when yours changed
- Downloads of 100 MB or more that finished
- A weekly summary on Sunday at 20:00, or at the next start

## Commands

| Command | Does |
|---|---|
| `/status` | Uptime, free storage, open games |
| `/load` | CPU, RAM, GPU, disk and network load, GPU and SSD temperatures |
| `/top` | Heaviest programs by CPU and RAM |
| `/health` | Condition of each SSD: life left, errors, temperature, data written |
| `/games`, `/playtime 30` | Games open now; hours per game over some days (default 7, up to 60) |
| `/mute 2h`, `/unmute` | Pause alerts (default 1 hour). Hidden alerts are counted, not sent later |
| `/perf hades` | FPS, 1% low, power, and average and peak GPU, VRAM, CPU and RAM use in a game, and the likely limit. Without a name: the last game played |
| `/driver` | NVIDIA driver: installed, latest, and how your games ran before and after the last update |
| `/net` | Ping, download and upload speed. Uses up to 56 MB |
| `/update` | Install a new signed version |
| `/week` | The weekly summary, any time |
| `/kill chrome` | Close a frozen program or game. Asks for confirmation. Refuses anything that belongs to Windows |
| `/screenshot` | One picture per monitor. Doesn't work while the PC is locked |
| `/lock` | Lock the PC |
| `/shutdown 30`, `/restart 30` | After a delay in minutes, or 10 seconds without one. Asks for confirmation |
| `/cancel` | Stop a pending shutdown or restart |
| `/logout` | Lock the commands before the 30 minutes end |

### Security

- **One account:** only the Telegram account chosen during setup, in its private chat, gets an answer. Everyone else is ignored.
- **Password:** commands ask for it every 30 minutes, and again after a restart. The bot deletes it from the chat.
  Five wrong tries block commands for 15 minutes. Without a password set, commands stay off.
- **Storage:** only a salted PBKDF2 hash is saved on the PC.
- **No open ports:** the PC only makes outgoing HTTPS connections to Telegram.
- **Alerts** don't need the password.

Change the password by running `pcwatch.exe` and choosing **6**. Commands older than a minute are ignored,
so a `/shutdown` sent while the PC is off doesn't run at the next start.
Set `"commands": false` in the settings to turn them off.

There is no CPU temperature: Windows doesn't provide a reliable one without installing a hardware driver.

## Install

1. Download `PCWatch.Desktop.exe` from the [releases](https://github.com/Anthony-Daoud/PcWatch/releases) and run it. 64-bit Windows only.
   It isn't signed by a paid certificate, so SmartScreen may warn you.
2. Follow the steps: paste your bot's token, confirm your Telegram account, choose a password and your games folders.
3. Click **Install** and accept the administrator prompt. Your bot sends you a first message.

To update, run a newer `PCWatch Desktop.exe` and click **Update**. Your settings and charts stay.
To use another bot, for example after a token leaked: **Settings**, then **Change Telegram bot**.

To uninstall, run `C:\Program Files\PCWatch\pcwatch.exe` and choose **5**.

## The window

- **Now:** live load, temperatures, power, FPS and network
- **Games:** play time, and charts of load, temperature, FPS, power and GPU voltage for every session, with the date and time and a mark
  where something crashed. **All sessions** shows whether temperatures creep up.
- **Drives:** free space and health
- **Alerts:** the last 300
- **Settings:** alerts, limits and game folders. Saving needs administrator approval.

It only uses memory while it is open. It talks to the service over a private Windows pipe that can only read.
The bot token is never shown.

While a game is open, the service saves one line of numbers every 10 seconds, about 10 KB per hour, in
`C:\ProgramData\PCWatch\sessions`. They stay on the PC and are deleted after a year.

## How games are detected

- **Game folders:** each subfolder counts as one game.
- **Single games:** one game's folder or `.exe`.
- **Windows Game Bar:** games Windows has already recognised.

If a normal app is reported as a game, add its `.exe` name to `ignore_exes`.

## Settings

`C:\ProgramData\PCWatch\config.json`, readable by administrators only because it holds the bot token.
Changes apply within a minute, except the token and chat, which need a service restart.
The log is `pcwatch.log` in the same folder.

Every alert has its own switch on the Settings page. Switching one off stops the Telegram message;
the app still lists it. In `config.json` they are the `notify_...` settings and `weekly_summary`.

### Game stats

While a game is open, PCWatch takes one reading every 10 seconds. `/perf` shows the averages and peaks. The numbers
cover the whole PC, except FPS, which belongs to the game.

- **FPS** comes from Windows' own frame events, as in Intel's PresentMon. Nothing is loaded into the game.
  The 1% low shows stutter that an average hides. It can be switched off in Settings.
- **GPU power** comes from NVIDIA's driver. **GPU voltage** does too, but through a call NVIDIA doesn't document.
- **CPU power** is only there if Windows gets it from your processor. CPU and motherboard voltages need an extra
  hardware driver, so they aren't included.

## Limits

- Wrong Windows passwords are only reported if Windows records them. To make sure it does, run this once as administrator:
  `auditpol /set /subcategory:"{0CCE9215-69AE-11D9-BED3-505054503030}" /failure:enable`
- Drive health is what the drive reports about itself. A drive can still fail without warning, so keep backups.
- Downloads are watched in the Downloads folder itself, not in its subfolders.

- A PC that loses power can't send anything. It is reported at the next start.
- A message that can't be sent is kept and sent later, with its original time.
- Repeats of the same error are limited to one alert every 10 minutes.

## Privacy

PCWatch talks to Telegram, and nothing else on its own except NVIDIA's driver page, twice a day, if you have an
NVIDIA card. `/net` uses Cloudflare's public speed test, and `/update` uses GitHub.

## Signed updates

`/update` installs a release only if its `.sig` file was made with the key that belongs to the public key inside
PCWatch. `go run ./sign` makes that key and signs files. The key never leaves the PC it was made on.

## Build

```
go test ./...
./build.sh
```
