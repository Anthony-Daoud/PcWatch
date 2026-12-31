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
$ok = '{"game_folders":["C:\\Games","D:\\More Games"],"games":[],"notify_sleep":false,"notify_app_crashes":true,"commands":true,"notify_logins":true,"weekly_summary":true,"notify_downloads":true,"download_min_mb":100,"gpu_hot_c":90,"ssd_hot_c":70,"notify_drive_health":true,"low_disk_gb":20}'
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
"--- desktop end"
foreach ($k in 1..5) { 'IMG-BEGIN'; [Convert]::ToBase64String([IO.File]::ReadAllBytes("$pwd\gui-$k.png"), 'InsertLineBreaks'); 'IMG-END' }
