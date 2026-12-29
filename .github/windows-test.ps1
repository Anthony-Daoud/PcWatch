$ErrorActionPreference = 'Continue'
Start-Process python -ArgumentList '.github/fake.py' -WindowStyle Hidden
for ($i = 0; $i -lt 60; $i++) { try { (New-Object Net.Sockets.TcpClient('127.0.0.1', 8099)).Close(); break } catch { Start-Sleep 1 } }
$data = "$env:ProgramData\PCWatch"
New-Item -ItemType Directory -Force $data, 'C:\Games\Test Game\bin', 'D:\More Games\Second Drive Game' | Out-Null
$json = '{"bot_token":"T","chat_id":5,"pc_name":"CI","api_base":"http://127.0.0.1:8099","game_folders":["C:\\Games","D:\\More Games"]}'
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
Say '/screenshot'
Say '/lock'
"lock screen after: $([bool](Get-Process LogonUI -ErrorAction SilentlyContinue))"
Say '/screenshot'
"helpers left running: $(@(Get-Process pcwatch).Count - 1)"
Say 'STRANGER /status'
Say '/shutdown 60'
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
$c = $p.CPU; Start-Sleep 60; $p.Refresh(); "LOAD: cpu over 60s idle: $([math]::Round($p.CPU-$c,3))s"
'--- service log'; Get-Content "$data\pcwatch.log" -Encoding UTF8
[IO.File]::WriteAllText("$pwd\in.txt", "5`r`ny`r`n0`r`n"); cmd /c "pcwatch.exe < in.txt" | Select-String 'Uninstalled|ERROR'
"left over: data=$(Test-Path $data) service=$([bool](Get-Service PCWatch -ErrorAction SilentlyContinue))"
'--- telegram'; Get-Content tg.log -Encoding UTF8
Get-ChildItem shot-*.jpg | ForEach-Object { 'IMG-BEGIN'; [Convert]::ToBase64String([IO.File]::ReadAllBytes($_.FullName), 'InsertLineBreaks'); 'IMG-END' }
exit 0
