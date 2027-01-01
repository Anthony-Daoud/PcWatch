$ErrorActionPreference = 'Continue'
Start-Process python -ArgumentList '.github/fake.py' -WindowStyle Hidden
for ($i = 0; $i -lt 60; $i++) { try { (New-Object Net.Sockets.TcpClient('127.0.0.1', 8099)).Close(); break } catch { Start-Sleep 1 } }
$data = "$env:ProgramData\PCWatch"
New-Item -ItemType Directory -Force $data, 'C:\Games\Test Game\bin', 'D:\More Games\Second Drive Game' | Out-Null
$json = '{"bot_token":"T","chat_id":5,"pc_name":"CI","api_base":"http://127.0.0.1:8099","game_folders":["C:\\Games","D:\\More Games"],"ssd_hot_c":1,"download_folders":["C:\\LateFolder"]}'
[IO.File]::WriteAllText("$data\config.json", $json)
[IO.File]::WriteAllText("$pwd\in.txt", "1`r`ncorrect horse`r`ncorrect horse`r`n0`r`n"); cmd /c "pcwatch.exe < in.txt"
Start-Sleep 8
if (-not (Get-Service PCWatch -ErrorAction SilentlyContinue)) { "NOT INSTALLED"; exit 1 }
Get-Service PCWatch | Format-List Name, Status, StartType
icacls $data

Copy-Item C:\Windows\System32\ping.exe 'C:\Games\Test Game\bin\game.exe'
Start-Process 'C:\Games\Test Game\bin\game.exe' -ArgumentList '-n 15 127.0.0.1' -WindowStyle Hidden
Copy-Item C:\Windows\System32\ping.exe 'D:\More Games\Second Drive Game\g2.exe'
Start-Process 'D:\More Games\Second Drive Game\g2.exe' -ArgumentList '-n 15 127.0.0.1' -WindowStyle Hidden

function Fake($log, $src, $id, $data) {
  try {
    if (-not [Diagnostics.EventLog]::SourceExists($src)) { New-EventLog -LogName $log -Source $src }
    $i = New-Object Diagnostics.EventInstance($id, 0, [Diagnostics.EventLogEntryType]::Error)
    [Diagnostics.EventLog]::WriteEvent($src, $i, [object[]]$data)
    "wrote $src $id"
  } catch { "could not write $src ${id}: $_" }
}
Fake System Display 4101 @('nvlddmkm', '')
Fake System disk 7 @('\Device\Harddisk0\DR0')
Fake Application 'Windows Error Reporting' 1001 @('', '0', 'LiveKernelEvent', 'Not available', '0', '141')
Fake System User32 1074 @('explorer.exe', 'CI', 'Other', '0x0', 'restart', '', 'me')

function Say($t) {
  Add-Content tg.log ">>> $t" -Encoding UTF8
  [IO.File]::WriteAllText("$pwd\cmd.tmp", $t); Move-Item cmd.tmp cmd.txt -Force
  Start-Sleep 7
}
Say '/shutdown'
Say 'not the password'
Say '/status'
Say 'correct horse'
foreach ($c in '/status', '/load', '/top', '/playtime 1', '/games', '/cancel', '/mute 30m') { Say $c }
Fake System disk 11 @('\Device\Harddisk9\DR9')
Say '/unmute'
"lock screen before: $([bool](Get-Process LogonUI -ErrorAction SilentlyContinue))"
Start-Process 'C:\Games\Test Game\bin\game.exe' -ArgumentList '-n 300 127.0.0.1' -WindowStyle Hidden
Start-Sleep 6
Say '/kill test'
Say '/kill svchost'
Say '/kill Test Game'
Say 'YES'
"game still running after kill: $([bool](Get-Process game -ErrorAction SilentlyContinue))"
New-Item -ItemType Directory C:\Staging | Out-Null
fsutil file createnew C:\Staging\old-driver.exe 157286400
Rename-Item C:\Staging LateFolder
$dl = "$env:USERPROFILE\Downloads"
fsutil file createnew "$dl\movie.mkv.crdownload" 157286400
Start-Sleep 20
Rename-Item "$dl\movie.mkv.crdownload" movie.mkv
net use \\localhost\IPC$ /user:nobody wrongpass 2>&1 | Select-Object -First 1
Start-Sleep 35
fsutil file createnew C:\LateFolder\new-game.zip 157286400
Start-Sleep 35
Say '/health'
"--- windows' own view"; Get-PhysicalDisk | Select-Object FriendlyName, BusType, MediaType, HealthStatus | Format-Table | Out-String
Get-PhysicalDisk | Get-StorageReliabilityCounter -ErrorAction SilentlyContinue | Select-Object DeviceId, Temperature, Wear, PowerOnHours | Format-Table | Out-String
"--- end"
Say '/perf'
gcc -shared -o C:\Windows\System32\nvml.dll .github/nvml.c; "fake nvml: $LASTEXITCODE"
Start-Process 'D:\More Games\Second Drive Game\g2.exe' -ArgumentList '-n 600 127.0.0.1' -WindowStyle Hidden
Start-Sleep 8
$g = Get-Process pcwatch; $g0 = $g.CPU
Start-Sleep 125
$g.Refresh(); $play = $g.CPU - $g0
"LOAD while a game is open, 125s: $([math]::Round($play,3))s cpu, working set $([math]::Round($g.WorkingSet64/1MB,1)) MB"
Say '/perf'
Say '/perf second'
Say '/perf nope'
Say '/kill Second Drive Game'
Say 'YES'
Start-Sleep 20
. ./.github/gui-test.ps1
Start-Sleep 10
Remove-Item C:\Windows\System32\nvml.dll -ErrorAction SilentlyContinue; "driver file released after the game: $(-not (Test-Path C:\Windows\System32\nvml.dll))"
Say '/week'
Say '/screenshot'
Say '/lock'
Start-Sleep 5
"lock screen after: $([bool](Get-Process LogonUI -ErrorAction SilentlyContinue))"
Say '/screenshot'
"helpers left running: $(@(Get-Process pcwatch).Count - 1)"
Say 'STRANGER /status'
Say '/shutdown 60'
Say 'YES'
Say 'YES'
Say '/status'
Say '/cancel'
Say '/status'
Say '/logout'
Say '/status'
"password in log or settings: $([bool](Select-String -Path "$data\*" -Pattern 'correct horse' -SimpleMatch))"
"--- signed-in sessions"; query user
# A real crash, reported by Windows itself.
Add-Type -OutputAssembly "$pwd\crashme.exe" -OutputType ConsoleApplication -TypeDefinition 'public class P { public static void Main() { System.Environment.FailFast("x"); } }'
Start-Process .\crashme.exe -Wait -WindowStyle Hidden
Start-Sleep 45
$p = Get-Process pcwatch
"LOAD: cpu $($p.CPU)s, working set $([math]::Round($p.WorkingSet64/1MB,1)) MB, private $([math]::Round($p.PrivateMemorySize64/1MB,1)) MB, processes $((Get-Process).Count)"
$c = $p.CPU; Start-Sleep 125; $p.Refresh(); $used = $p.CPU - $c; "PEAK working set: $([math]::Round($p.PeakWorkingSet64/1MB,1)) MB"; $bad = $guiBad -or ($p.PeakWorkingSet64 -gt 100MB) -or ($p.PrivateMemorySize64 -gt 100MB) -or ($used -gt 1.25) -or ($play -gt 1.25); "LIMITS BROKEN: $bad"; "LOAD: cpu over 125s idle: $([math]::Round($p.CPU-$c,3))s"
'--- service log'; Get-Content "$data\pcwatch.log" -Encoding UTF8
[IO.File]::WriteAllText("$pwd\in.txt", "5`r`ny`r`n0`r`n"); cmd /c "pcwatch.exe < in.txt" | Select-String 'Uninstalled|ERROR'
"desktop left over: $(Test-Path "$env:ProgramFiles\PCWatch") $(Test-Path "$env:PUBLIC\Desktop\PCWatch.lnk")"
"left over: data=$(Test-Path $data) service=$([bool](Get-Service PCWatch -ErrorAction SilentlyContinue))"
"--- first install"
New-Item -ItemType Directory -Force $data | Out-Null
[IO.File]::WriteAllText("$data\config.json", '{"api_base":"http://127.0.0.1:8099"}')
Start-Process '.\PCWatch Desktop.exe'; Start-Sleep 6; Front
Press 'token=555555555:CCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCCC' 2
Press 'Continue' 3
[IO.File]::WriteAllText("$pwd\cmd.tmp", 'hello'); Move-Item cmd.tmp cmd.txt -Force; Start-Sleep 4
Press "Yes, that's me" 2
Press 'password=new user pass' 1; Press 'again=new user pass' 1; Press 'Continue' 4
Press 'Skip' 2
Press 'Install' 20; Shot 'done'
$c = Conf; "installed: service $((Get-Service PCWatch).Status), token $($c.bot_token -like '555555555:*'), password hashed $($c.password_hash -like 'pbkdf2*'), shortcut $(Test-Path "$env:PUBLIC\Desktop\PCWatch.lnk")"
icacls $data
Stop-Process -Name 'PCWatch Desktop'
Say '/status'; Say 'new user pass'
'IMG-BEGIN'; [Convert]::ToBase64String([IO.File]::ReadAllBytes("$pwd\gui-done.png"), 'InsertLineBreaks'); 'IMG-END'
'--- telegram' ; Get-Content tg.log -Encoding UTF8
if ($bad) { exit 1 }
exit 0
