"--- desktop"
$pf = "$env:ProgramFiles\PCWatch"; $pw = "$pf\pcwatch.exe"; $conf = "$env:ProgramData\PCWatch\config.json"
$env:PCWATCH_QUIET = '1'
Copy-Item 'PCWatch Desktop.exe' "$env:TEMP\PCWatch Desktop.exe"
$i = Start-Process "$env:TEMP\PCWatch Desktop.exe" -ArgumentList 'install' -Wait -PassThru -RedirectStandardError inst.err
"install exit: $($i.ExitCode) $(Get-Content inst.err -Raw)"
"service: $((Get-Service PCWatch).Status), shortcuts: $(Test-Path "$env:PUBLIC\Desktop\PCWatch.lnk") $(Test-Path "$env:ProgramData\Microsoft\Windows\Start Menu\Programs\PCWatch.lnk"), leftovers: $(Test-Path "$pf\pcwatch-new.exe")"
$sc = (New-Object -ComObject WScript.Shell).CreateShortcut("$env:PUBLIC\Desktop\PCWatch.lnk"); "shortcut opens: $($sc.TargetPath)"

function Ask($q) {
  try {
    $c = New-Object IO.Pipes.NamedPipeClientStream('.', 'PCWatch', 'InOut'); $c.Connect(5000)
    $b = [Text.Encoding]::UTF8.GetBytes("$q`n"); $c.Write($b, 0, $b.Length)
    $r = (New-Object IO.StreamReader($c)).ReadToEnd(); $c.Dispose(); $r
  } catch { "ERR $_" }
}
Start-Sleep 5
"unknown request: $(Ask '{"get":"config"}')"
"path trick: $(Ask '{"get":"session","id":"..\\..\\config"}')"
"garbage: $(Ask 'hello')"
$all = (Ask '{"get":"settings"}') + (Ask '{"get":"now"}') + (Ask '{"get":"alerts"}')
"secrets visible: $($all -match 'bot_token|password_hash|pbkdf2|chat_id')"
"settings: $(Ask '{"get":"settings"}')"

Start-Process 'D:\More Games\Second Drive Game\g2.exe' -ArgumentList '-n 300 127.0.0.1' -WindowStyle Hidden
Start-Sleep 95
$s = Get-Process pcwatch; $s0 = $s.CPU
Start-Process "$env:PUBLIC\Desktop\PCWatch.lnk"; Start-Sleep 10
Add-Type -AssemblyName System.Windows.Forms, System.Drawing
Add-Type 'using System;using System.Runtime.InteropServices;public class U{[DllImport("user32.dll",CharSet=CharSet.Unicode)]public static extern IntPtr FindWindow(string c,string t);[DllImport("user32.dll")]public static extern bool PostMessage(IntPtr h,int m,IntPtr w,IntPtr l);[DllImport("user32.dll")]public static extern bool SetForegroundWindow(IntPtr h);[DllImport("user32.dll")]public static extern bool SetWindowPos(IntPtr h,IntPtr a,int x,int y,int w,int hh,int f);}'
$w = [U]::FindWindow('PCWatchDesktop', 'PCWatch'); "window found: $($w -ne [IntPtr]::Zero)"
[U]::SetWindowPos($w, [IntPtr](-1), 0, 0, 1000, 720, 0x40) | Out-Null
foreach ($k in 1..5) {
  [U]::PostMessage($w, 0x100, [IntPtr](0x30 + $k), [IntPtr]0) | Out-Null; Start-Sleep 2
  $bmp = New-Object Drawing.Bitmap 1000, 720; $g = [Drawing.Graphics]::FromImage($bmp); $g.CopyFromScreen(0, 0, 0, 0, $bmp.Size); $bmp.Save("$pwd\gui-$k.png"); $g.Dispose(); $bmp.Dispose()
}
Start-Sleep 60
$d = Get-Process 'PCWatch Desktop'; $s.Refresh()
"GUI: working set $([math]::Round($d.WorkingSet64/1MB,1)) MB, private $([math]::Round($d.PrivateMemorySize64/1MB,1)) MB, cpu $([math]::Round($d.CPU,2))s in 90s, handles $($d.HandleCount)"
"SERVICE while the window is open: $([math]::Round($s.CPU-$s0,2))s cpu in 90s, working set $([math]::Round($s.WorkingSet64/1MB,1)) MB"
$script:guiBad = ($d.WorkingSet64 -gt 100MB) -or ($s.WorkingSet64 -gt 100MB)
[U]::SetWindowPos($w, [IntPtr](-2), 0, 0, 1000, 720, 0x40) | Out-Null
Stop-Process -Name 'PCWatch Desktop'
Stop-Process -Name g2
"games: $(Ask '{"get":"games"}')"

$before = Get-Content $conf -Raw | ConvertFrom-Json
function B64($t) { [Convert]::ToBase64String([Text.Encoding]::UTF8.GetBytes($t)) }
$ok = '{"game_folders":["C:\\Games","D:\\More Games"],"games":[],"notify_sleep":false,"notify_app_crashes":true,"commands":true,"measure_fps":true,"notify_logins":true,"weekly_summary":true,"notify_downloads":true,"download_min_mb":100,"gpu_hot_c":90,"ssd_hot_c":70,"notify_drive_health":true,"low_disk_gb":20}'
& $pw set (B64 $ok); "set: exit $LASTEXITCODE"
& $pw set (B64 ($ok -replace '^\{', '{"bot_token":"STOLEN",')) 2>&1 | Out-Null; "set a new bot token: exit $LASTEXITCODE"
& $pw set (B64 ($ok -replace '"gpu_hot_c":90', '"gpu_hot_c":9000')) 2>&1 | Out-Null; "set 9000 degrees: exit $LASTEXITCODE"
$after = Get-Content $conf -Raw | ConvertFrom-Json
"after: gpu limit $($after.gpu_hot_c), sleep alerts $($after.notify_sleep), token kept $($after.bot_token -eq $before.bot_token), password kept $($after.password_hash -eq $before.password_hash)"
$null = Ask '{"get":"settings"}'
$n0 = @(Select-String -Path tg.log -Pattern 'Opened: Test Game').Count
Start-Process 'C:\Games\Test Game\bin\game.exe' -ArgumentList '-n 12 127.0.0.1' -WindowStyle Hidden; Start-Sleep 14
"game alerts off: telegram got $(@(Select-String -Path tg.log -Pattern 'Opened: Test Game').Count - $n0), app lists it: $((Ask '{"get":"alerts"}') -match 'Opened: Test Game","trouble":false}(,\{[^}]*\})?\]')"
"service log: $(Select-String -Path "$env:ProgramData\PCWatch\pcwatch.log" -Pattern 'switched off' -Encoding UTF8 | Select-Object -Last 1 -ExpandProperty Line)"
& $pw clear-charts; "charts left: $(@(Get-ChildItem "$env:ProgramData\PCWatch\sessions\*.pcw").Count)"

function Press($t, $wait = 3) {
  Remove-Item "$env:TEMP\pcw-clicked.txt" -ErrorAction SilentlyContinue
  [IO.File]::WriteAllText("$env:TEMP\pcw-x", $t); Move-Item "$env:TEMP\pcw-x" "$env:TEMP\pcw-click.txt" -Force
  Start-Sleep $wait; "  [$t] $(Get-Content "$env:TEMP\pcw-clicked.txt" -ErrorAction SilentlyContinue)"
}
function Shot($name, $ww = 1000, $hh = 720) {
  $bmp = New-Object Drawing.Bitmap $ww, $hh; $g = [Drawing.Graphics]::FromImage($bmp); $g.CopyFromScreen(0, 0, 0, 0, $bmp.Size); $bmp.Save("$pwd\gui-$name.png"); $g.Dispose(); $bmp.Dispose()
}
function Front { $script:w = [U]::FindWindow('PCWatchDesktop', 'PCWatch'); [U]::SetWindowPos($script:w, [IntPtr](-1), 0, 0, 1000, 720, 0x40) | Out-Null; Start-Sleep 1 }
function Key($k) { [U]::PostMessage($script:w, 0x100, [IntPtr](0x30 + $k), [IntPtr]0) | Out-Null; Start-Sleep 3 }
function Wheel($n) { 1..$n | ForEach-Object { [U]::PostMessage($script:w, 0x20A, [IntPtr](-7864320), [IntPtr]0) | Out-Null }; Start-Sleep 1 }
function Conf { Get-Content $conf -Raw | ConvertFrom-Json }

"--- save button"
Start-Process "$env:PUBLIC\Desktop\PCWatch.lnk"; Start-Sleep 6; Front; Key 5; Wheel 4
"before: weekly $((Conf).weekly_summary)"
Press 'Weekly summary' 2; Shot 'save'
Press 'Save' 6
"after: weekly $((Conf).weekly_summary)"

"--- change bot"
Wheel 40
Press 'Change Telegram bot' 2
Press 'token=987654321:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB' 2
Press 'Continue' 3
[IO.File]::WriteAllText("$pwd\cmd.tmp", 'hello'); Move-Item cmd.tmp cmd.txt -Force; Start-Sleep 4
Press "Yes, that's me" 2
Press 'Switch' 12; Shot 'bot'
$c = Conf; "token is new: $($c.bot_token -like '987654321:*'), chat $($c.chat_id), password kept $($c.password_hash -eq $before.password_hash), service $((Get-Service PCWatch).Status)"
"setup files left in temp: $(@(Get-ChildItem "$env:TEMP\pcwatch-setup-*").Count)"
Stop-Process -Name 'PCWatch Desktop'

"--- new commands"
$reg = 'HKLM:\SYSTEM\CurrentControlSet\Control\Class\{4d36e968-e325-11ce-bfc1-08002be10318}\0019'
New-Item $reg -Force | Out-Null
Set-ItemProperty $reg ProviderName 'NVIDIA'; Set-ItemProperty $reg DriverDesc 'NVIDIA GeForce RTX 4060 Ti'; Set-ItemProperty $reg DriverVersion '32.0.15.6109'
Start-Sleep 15
Say '/status'; Say 'correct horse'
"energy counters: $((Get-Counter -ListSet 'Energy Meter' -ErrorAction SilentlyContinue).PathsWithInstances -join ' ')"
gcc -O1 -o d3d.exe .github/d3d.c -ld3d11 -lwinmm; "d3d build: $LASTEXITCODE"
gcc -shared -o C:\Windows\System32\nvapi64.dll .github/nvapi.c; "nvapi build: $LASTEXITCODE"
New-Item -ItemType Directory -Force 'D:\More Games\Frame Game' | Out-Null; Copy-Item d3d.exe 'D:\More Games\Frame Game\frames.exe'
$s = Get-Process pcwatch
Start-Process 'D:\More Games\Frame Game\frames.exe' -ArgumentList '60 50'; Start-Sleep 12; $s.Refresh(); $s1 = $s.CPU; Start-Sleep 33; $s.Refresh()
"60 FPS game: service used $([math]::Round($s.CPU-$s1,3))s cpu in 33s, trace running: $([bool](logman query 'PCWatch frames' -ets | Select-String 'PCWatch frames'))"
Start-Sleep 8; "program says $(Get-Content d3d.txt) FPS"
Say '/perf frame'
Say '/load'
Start-Process 'D:\More Games\Frame Game\frames.exe' -ArgumentList '240 50'; Start-Sleep 12; $s.Refresh(); $s1 = $s.CPU; Start-Sleep 33; $s.Refresh()
"240 FPS game: service used $([math]::Round($s.CPU-$s1,3))s cpu in 33s, working set $([math]::Round($s.WorkingSet64/1MB,1)) MB"
Start-Sleep 8; "program says $(Get-Content d3d.txt) FPS"
$g = ((Ask '{"get":"games"}') | ConvertFrom-Json).data | Where-Object title -eq 'Frame Game'
$g.sessions | ForEach-Object { "session: fps $([math]::Round($_.fps,1)), low $([math]::Round($_.low,1)), gpu $($_.gpu_watts) W" }
Start-Sleep 20; "trace after the game: $([bool](logman query 'PCWatch frames' -ets 2>$null | Select-String 'PCWatch frames'))"
Remove-Item C:\Windows\System32\nvapi64.dll; "nvapi released: $(-not (Test-Path C:\Windows\System32\nvapi64.dll))"
Say '/driver'; Start-Sleep 12
Say '/net'; Start-Sleep 20
Remove-Item $reg -Recurse

"--- update"
Say '/update'; Say 'YES'; Start-Sleep 30
"version now: $((Ask '{"get":"now"}') -match '"version":"9.9.9"'), service $((Get-Service PCWatch).Status), update.exe left: $(Test-Path "$env:ProgramData\PCWatch\update.exe"), same settings: $((Conf).bot_token -eq $c.bot_token)"
$vs = Get-Process pcwatch; "after update: working set $([math]::Round($vs.WorkingSet64/1MB,1)) MB, peak $([math]::Round($vs.PeakWorkingSet64/1MB,1)) MB"
Get-Content tg.log -Encoding UTF8 | Select-Object -Last 45 | ForEach-Object { "  tg| $_" }

"--- signing tool"
$env:APPDATA_OLD = $env:APPDATA; 'test' | Set-Content t.exe
[IO.File]::WriteAllText("$pwd\in.txt", "$pwd\t.exe`r`n2.2.0`r`n`r`n"); cmd.exe /c "sign.exe < in.txt" | Select-String 'Done|ERROR'
"sig: $(Get-Content t.exe.sig)"

"--- sample pictures"
Start-Process .\demo\demo.exe; Start-Sleep 8; Front; Key 2; Start-Sleep 3
[U]::SetWindowPos($script:w, [IntPtr](-1), 0, 0, 1016, 740, 0x40) | Out-Null
[Windows.Forms.Cursor]::Position = New-Object Drawing.Point 760, 330; Start-Sleep 2; Shot 'games' 1016 740
Add-Type 'using System;using System.Runtime.InteropServices;public class M{[DllImport("user32.dll")]public static extern void mouse_event(int f,int x,int y,int d,IntPtr e);}'
[Windows.Forms.Cursor]::Position = New-Object Drawing.Point 840, 164; Start-Sleep 1; [M]::mouse_event(2,0,0,0,[IntPtr]0); [M]::mouse_event(4,0,0,0,[IntPtr]0); Start-Sleep 1; [Windows.Forms.Cursor]::Position = New-Object Drawing.Point 640, 330; Start-Sleep 1; Shot 'fps' 1016 740
[Windows.Forms.Cursor]::Position = New-Object Drawing.Point 920, 164; Start-Sleep 1; [M]::mouse_event(2,0,0,0,[IntPtr]0); [M]::mouse_event(4,0,0,0,[IntPtr]0); Start-Sleep 1; [Windows.Forms.Cursor]::Position = New-Object Drawing.Point 640, 330; Start-Sleep 1; Shot 'power' 1016 740
Key 5; [Windows.Forms.Cursor]::Position = New-Object Drawing.Point 100, 500; Start-Sleep 1; Shot 'settings' 1016 740
Stop-Process -Name demo
"--- desktop end"
foreach ($k in 'save', 'bot', 'games', 'fps', 'power', 'settings') { 'IMG-BEGIN'; [Convert]::ToBase64String([IO.File]::ReadAllBytes("$pwd\gui-$k.png"), 'InsertLineBreaks'); 'IMG-END' }
