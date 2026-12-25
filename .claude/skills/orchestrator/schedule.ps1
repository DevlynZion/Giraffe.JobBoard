# Starts /orchestrator in a new Claude Code window when the 5-hour usage window resets, using a
# one-shot Windows scheduled task. The user must be signed in; a sleeping PC is woken if it allows it.
# Usage (add -DryRun to Add to see the task without registering it):
#   schedule.ps1 Add [-ResetsAt <epoch seconds>] [-MaxTickets <n>] [-PermissionMode <mode>] [-RemoteControl]
#   schedule.ps1 Show | Remove
#   schedule.ps1 Start [-MaxTickets <n>] [-PermissionMode <mode>] [-RemoteControl]   (what the task runs)
# Add replaces an earlier schedule for this repo. Without -ResetsAt it uses the recorded reading.
# -MaxTickets 0 only resumes open tickets and claims none; leave it out for no cap.
# -RemoteControl starts a Remote Control session, to follow and answer from claude.ai/code or the mobile app.
# It always passes a name: --remote-control takes an optional one, and could read the prompt as the name.
# It starts 2 minutes after the reset, or 2 minutes from now if the reset has passed.
# Start pulls the main branch into the main checkout, then opens Claude there. It skips the pull, with a
# warning, if another branch is checked out, tracked files have changes, or the pull fails.
param(
  [Parameter(Mandatory = $true, Position = 0)][ValidateSet('Add', 'Show', 'Remove', 'Start')][string]$Action,
  [long]$ResetsAt = 0,
  [ValidateRange(-1, 1000)][int]$MaxTickets = -1,
  [ValidateSet('', 'manual', 'acceptEdits', 'auto')][string]$PermissionMode = '',
  [switch]$RemoteControl,
  [switch]$DryRun
)
$ErrorActionPreference = 'Stop'

$common = git -C $PSScriptRoot rev-parse --path-format=absolute --git-common-dir
if ($LASTEXITCODE -ne 0) { Write-Error 'not in a git repository' }
$repo = [IO.Path]::GetFullPath((Split-Path -Parent $common))
$name = "Claude orchestrator - $(Split-Path -Leaf $repo)"
$claude = (Get-Command claude -CommandType Application | Select-Object -First 1).Source
$prompt = '/orchestrator'
if ($MaxTickets -ge 0) { $prompt += " $MaxTickets" }

if ($Action -eq 'Start') {
  Set-Location $repo
  $main = 'main'
  $line = Get-Content .claude/workflow.conf -ErrorAction SilentlyContinue | Where-Object { $_ -match '^MAIN_BRANCH=\S' } | Select-Object -Last 1
  if ($line) { $main = $line.Substring(12).Trim() }
  $branch = git branch --show-current
  $changes = git status --porcelain --untracked-files=no
  if ($branch -ne $main) { Write-Warning "not pulling: the checkout is on '$branch', not '$main'" }
  elseif ($changes) { Write-Warning 'not pulling: the checkout has uncommitted changes' }
  else {
    $env:GIT_TERMINAL_PROMPT = '0'; $env:GCM_INTERACTIVE = 'never'
    foreach ($try in 1..3) {
      git pull --ff-only origin $main
      if ($LASTEXITCODE -eq 0) { break }
      if ($try -lt 3) { Start-Sleep 10 } else { Write-Warning 'the pull failed: starting with the files as they are' }
    }
    Remove-Item Env:GIT_TERMINAL_PROMPT, Env:GCM_INTERACTIVE
  }
  $options = @(
    if ($RemoteControl) { '--remote-control', $name }
    if ($PermissionMode) { '--permission-mode', $PermissionMode }
  )
  & $claude @options $prompt
  exit $LASTEXITCODE
}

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

$script = Join-Path $repo '.claude\skills\orchestrator\schedule.ps1'
if (-not $DryRun -and -not (Test-Path $script)) { Write-Error "$script not found: update the main checkout first" }
$arguments = "-NoProfile -ExecutionPolicy Bypass -File `"$script`" Start"
if ($MaxTickets -ge 0) { $arguments += " -MaxTickets $MaxTickets" }
if ($PermissionMode) { $arguments += " -PermissionMode $PermissionMode" }
if ($RemoteControl) { $arguments += ' -RemoteControl' }

if (-not $DryRun) {
  $trigger = New-ScheduledTaskTrigger -Once -At $start
  $trigger.EndBoundary = $start.AddHours(12).ToString('s')
  $settings = New-ScheduledTaskSettingsSet -StartWhenAvailable -WakeToRun -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries -ExecutionTimeLimit ([TimeSpan]::Zero) -DeleteExpiredTaskAfter ([TimeSpan]::FromHours(1))
  $run = New-ScheduledTaskAction -Execute 'powershell.exe' -Argument $arguments -WorkingDirectory $repo
  Register-ScheduledTask -TaskName $name -Trigger $trigger -Settings $settings -Action $run -Force | Out-Null
}
$remote = if ($RemoteControl) { "--remote-control `"$name`" " }
"$(if ($DryRun) { 'would schedule' } else { 'scheduled' }) '$name' at $($start.ToString('yyyy-MM-dd HH:mm')): git pull, then claude $remote$(if ($PermissionMode) { "--permission-mode $PermissionMode " })`"$prompt`" (in $repo)"
