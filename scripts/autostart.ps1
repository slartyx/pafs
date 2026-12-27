# Starts plain.audio.fs when you log on to Windows (native install, not docker).
#   powershell -File scripts\autostart.ps1 -Install                 register the task for the current user (default script: local\run.ps1)
#   powershell -File scripts\autostart.ps1 -Install -Script X.ps1   use another run script (a copy of scripts\run.example.ps1)
#   powershell -File scripts\autostart.ps1 -Status                  show the task and its last result
#   powershell -File scripts\autostart.ps1 -Remove                  remove the task
# At logon the task waits (up to -WaitSeconds) until the database port answers - Docker Desktop needs a while
# after a reboot - and then runs the script, output goes to tmp\pafs.log. It starts a scan only if your run script does.
# Restarts up to 3 times, one minute apart, when the server exits with an error.
param(
  [switch]$Install, [switch]$Remove, [switch]$Status,
  [switch]$Run,                       # used by the task itself: wait for the database, then run the script
  [string]$Script = "local\run.ps1",  # relative to the repository root, or absolute
  [int]$WaitPort = 55432,             # database port on this PC; 0 = do not wait
  [int]$WaitSeconds = 300
)
$ErrorActionPreference = "Stop"
$root = Split-Path -Parent $PSScriptRoot
$taskName = "plain.audio.fs"
$scriptPath = if ([IO.Path]::IsPathRooted($Script)) { $Script } else { Join-Path $root $Script }

function Wait-Port([int]$port, [int]$seconds) {
  $deadline = (Get-Date).AddSeconds($seconds)
  while ((Get-Date) -lt $deadline) {
    $c = New-Object Net.Sockets.TcpClient
    try {
      if ($c.ConnectAsync("127.0.0.1", $port).Wait(1000) -and $c.Connected) { return $true }
    } catch { } finally { $c.Close() }
    Start-Sleep -Seconds 3
  }
  return $false
}

if ($Run) {
  if (-not (Test-Path $scriptPath)) { throw "run script not found: $scriptPath" }
  New-Item -ItemType Directory -Force "$root\tmp" | Out-Null
  $log = "$root\tmp\pafs.log"
  if ((Test-Path $log) -and (Get-Item $log).Length -gt 5MB) { Move-Item $log "$log.old" -Force }
  if ($WaitPort -gt 0 -and -not (Wait-Port $WaitPort $WaitSeconds)) {
    Add-Content $log "$(Get-Date -Format s) database port $WaitPort did not answer within $WaitSeconds s - starting anyway"
  }
  Set-Location $root
  # cmd does the redirect: pafs logs to stderr, which PowerShell 5.1 would wrap in error records
  $p = Start-Process cmd.exe -WindowStyle Hidden -Wait -PassThru -ArgumentList `
    "/c `"`"powershell.exe`" -NoProfile -ExecutionPolicy Bypass -File `"$scriptPath`" >> `"$log`" 2>&1`""
  exit $p.ExitCode
}

if ($Status) {
  $t = Get-ScheduledTask -TaskName $taskName -ErrorAction SilentlyContinue
  if (-not $t) { Write-Host "no task '$taskName'"; return }
  $i = Get-ScheduledTaskInfo -TaskName $taskName
  Write-Host "task '$taskName': $($t.State), last run $($i.LastRunTime), last result $($i.LastTaskResult)"
  Write-Host "runs: $($t.Actions.Execute) $($t.Actions.Arguments)"
  return
}

if ($Remove) {
  Unregister-ScheduledTask -TaskName $taskName -Confirm:$false
  Write-Host "task '$taskName' removed"
  return
}

if ($Install) {
  if (-not (Test-Path $scriptPath)) { throw "run script not found: $scriptPath" }
  $me = "$env:USERDOMAIN\$env:USERNAME"
  $args = "-NoProfile -ExecutionPolicy Bypass -WindowStyle Hidden -File `"$PSScriptRoot\autostart.ps1`" -Run -Script `"$scriptPath`" -WaitPort $WaitPort -WaitSeconds $WaitSeconds"
  $action = New-ScheduledTaskAction -Execute "powershell.exe" -Argument $args -WorkingDirectory $root
  $trigger = New-ScheduledTaskTrigger -AtLogOn -User $me
  $trigger.Delay = "PT30S"
  $principal = New-ScheduledTaskPrincipal -UserId $me -LogonType Interactive -RunLevel Limited
  $settings = New-ScheduledTaskSettingsSet -AllowStartIfOnBatteries -DontStopIfGoingOnBatteries -StartWhenAvailable `
    -RestartCount 3 -RestartInterval (New-TimeSpan -Minutes 1) -ExecutionTimeLimit ([TimeSpan]::Zero) -MultipleInstances IgnoreNew
  Register-ScheduledTask -TaskName $taskName -Action $action -Trigger $trigger -Principal $principal -Settings $settings `
    -Description "plain.audio.fs server (scripts\autostart.ps1)" -Force | Out-Null
  Write-Host "task '$taskName' registered: runs $scriptPath 30 s after you log on, once port $WaitPort answers; log: $root\tmp\pafs.log"
  return
}

Write-Host "usage: autostart.ps1 -Install | -Status | -Remove   (see the comments at the top)"
