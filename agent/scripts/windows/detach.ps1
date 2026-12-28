<#
Runs a script as a one-off scheduled task of the current user, so that it goes on when the SSH connection drops.
  detach.ps1 -Name tools -Script .\install-tools.ps1     start; output goes to C:\foxsync-test\logs\tools.log
  detach.ps1 -Name tools -Wait                           wait for the end, print the log tail, remove the task
#>
param([Parameter(Mandatory)][string]$Name, [string]$Script, [string]$Arguments = '', [switch]$Wait, [int]$Tail = 40, [int]$TimeoutSec = 540, [int]$Hours = 1)
$ErrorActionPreference = 'Stop'
$logs = 'C:\foxsync-test\logs'
New-Item -ItemType Directory -Force $logs | Out-Null
$task = "foxsync-test-$Name"
$log = "$logs\$Name.log"
$done = "$logs\$Name.exit"
if ($Script) {
    $path = (Resolve-Path -LiteralPath $Script).Path
    Remove-Item -LiteralPath $done -ErrorAction SilentlyContinue
    $inner = "& '$path' $Arguments *> '$log'; `$c = if (`$?) { [int]`$LASTEXITCODE } else { 1 }; Set-Content '$done' `$c"
    $enc = [Convert]::ToBase64String([Text.Encoding]::Unicode.GetBytes($inner))
    $action = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument "-NoProfile -ExecutionPolicy Bypass -EncodedCommand $enc" -WorkingDirectory $env:USERPROFILE
    $who = New-ScheduledTaskPrincipal -UserId "$env:COMPUTERNAME\$env:USERNAME" -LogonType S4U -RunLevel Highest
    $set = New-ScheduledTaskSettingsSet -Priority 4 -ExecutionTimeLimit (New-TimeSpan -Hours $Hours)
    Register-ScheduledTask -TaskName $task -Action $action -Principal $who -Settings $set -Force | Out-Null
    Start-ScheduledTask -TaskName $task
    Write-Host "started $task, log $log"
}
if ($Wait) {
    $clock = [Diagnostics.Stopwatch]::StartNew()
    while (-not (Test-Path $done) -and $clock.Elapsed.TotalSeconds -lt $TimeoutSec) { Start-Sleep -Seconds 5 }
    if (Test-Path $log) { Get-Content $log -Tail $Tail }
    if (Test-Path $done) {
        Write-Host "== $Name ended with exit $(Get-Content $done) after $([int]$clock.Elapsed.TotalSeconds)s of waiting"
        Unregister-ScheduledTask -TaskName $task -Confirm:$false -ErrorAction SilentlyContinue
    } else { Write-Host "== $Name still running (task state: $((Get-ScheduledTask $task).State))" }
}
