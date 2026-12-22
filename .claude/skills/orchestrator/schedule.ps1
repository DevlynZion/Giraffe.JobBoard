# Starts /orchestrator in a new Claude Code window when the 5-hour usage window resets, using a
# one-shot Windows scheduled task. The user must be signed in; a sleeping PC is woken if it allows it.
# Usage (add -DryRun to Add to see the task without registering it):
#   schedule.ps1 Add [-ResetsAt <epoch seconds>] [-MaxTickets <n>] [-PermissionMode <mode>]
#   schedule.ps1 Show | Remove
# Add replaces an earlier schedule for this repo. Without -ResetsAt it uses the recorded reading.
# It starts 2 minutes after the reset, or 2 minutes from now if the reset has passed.
param(
  [Parameter(Mandatory = $true, Position = 0)][ValidateSet('Add', 'Show', 'Remove')][string]$Action,
  [long]$ResetsAt = 0,
  [ValidateRange(0, 1000)][int]$MaxTickets = 0,
  [ValidateSet('', 'manual', 'acceptEdits', 'auto')][string]$PermissionMode = '',
  [switch]$DryRun
)
$ErrorActionPreference = 'Stop'

$common = git -C $PSScriptRoot rev-parse --path-format=absolute --git-common-dir
if ($LASTEXITCODE -ne 0) { Write-Error 'not in a git repository' }
$repo = [IO.Path]::GetFullPath((Split-Path -Parent $common))
$name = "Claude orchestrator - $(Split-Path -Leaf $repo)"
$task = Get-ScheduledTask -TaskName $name -ErrorAction SilentlyContinue

if ($Action -eq 'Show') {
  if ($task) { "'$name' starts at $($task.Triggers[0].StartBoundary) ($($task.State))" } else { 'nothing scheduled' }
  exit 0
}
if ($Action -eq 'Remove') {
  if ($task) { Unregister-ScheduledTask -TaskName $name -Confirm:$false; "removed '$name'" } else { 'nothing scheduled' }
  exit 0
}

if ($ResetsAt -eq 0) {
  $file = if ($env:CLAUDE_USAGE_FILE) { $env:CLAUDE_USAGE_FILE } else { Join-Path $HOME '.claude/usage/rate-limits' }
  if (Test-Path $file) {
    $line = Get-Content $file | Where-Object { $_ -match '^FIVE_HOUR_RESETS=(\d+)' } | Select-Object -Last 1
    if ($line -match '(\d+)') { $ResetsAt = [long]$Matches[1] }
  }
  if ($ResetsAt -eq 0) { Write-Error 'no 5-hour reset time recorded: pass -ResetsAt <epoch seconds>' }
}
$now = [DateTimeOffset]::UtcNow.ToUnixTimeSeconds()
if ($ResetsAt -gt $now + 5 * 3600 + 600) { Write-Error "reset time $ResetsAt is more than 5 hours away" }
$start = [DateTimeOffset]::FromUnixTimeSeconds([Math]::Max($ResetsAt, $now) + 120).LocalDateTime

$claude = (Get-Command claude -CommandType Application | Select-Object -First 1).Source
$prompt = '/orchestrator'
if ($MaxTickets -gt 0) { $prompt += " $MaxTickets" }
$arguments = "`"$prompt`""
if ($PermissionMode) { $arguments = "--permission-mode $PermissionMode $arguments" }

if (-not $DryRun) {
  $trigger = New-ScheduledTaskTrigger -Once -At $start
  $trigger.EndBoundary = $start.AddHours(12).ToString('s')
  $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -WakeToRun -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -DeleteExpiredTaskAfter ([TimeSpan]::FromHours(1))
  $run = New-ScheduledTaskAction -Execute $claude -Argument $arguments -WorkingDirectory $repo
  Register-ScheduledTask -TaskName $name -Trigger $trigger -Settings $settings -Action $run -Force | Out-Null
}
"$(if ($DryRun) { 'would schedule' } else { 'scheduled' }) '$name' at $($start.ToString('yyyy-MM-dd HH:mm')): $claude $arguments (in $repo)"
