---
name: usage-limits
description: Read how much of the Claude subscription's 5-hour and 7-day usage limits is used, and whether new agent work may start (stops at USAGE_STOP_PERCENT, default 80%). Includes the status line script that records the usage, and how to set it up. Use before spawning agents, or when asked how much usage is left.
---

# Usage Limits

An agent can't see the subscription usage directly. Claude Code passes it to the **status line** command, in `rate_limits.five_hour` and `rate_limits.seven_day` (each `used_percentage` 0–100 and `resets_at`). This is only for Pro, Max and Ultra plans, and only after the session's first reply. `scripts/statusline.sh` writes those numbers to `~/.claude/usage/rate-limits` (or `$CLAUDE_USAGE_FILE`), and `scripts/usage.sh` reads them.

## Check before starting work

```bash
bash .claude/skills/usage-limits/scripts/usage.sh          # limit from USAGE_STOP_PERCENT
bash .claude/skills/usage-limits/scripts/usage.sh 90       # another limit
```
| Exit | Meaning | Do |
|---|---|---|
| 0 | `ok`: both windows are under the limit | start work |
| 3 | `stop`: a window is at or over the limit | start nothing new |
| 2 | `unknown`: no reading, or it's older than `USAGE_MAX_AGE` seconds | ask the user; never guess |

The numbers are account-wide, so sub-agents' usage counts too. The reading refreshes each time the session that runs the status line replies. Run the check in that session, which is the orchestrator.

## Set it up

The project's `.claude/settings.json` already runs it:
```json
"statusLine": { "type": "command", "command": "bash .claude/skills/usage-limits/scripts/statusline.sh" }
```
The status line shows `Model | 5h 23% | 7d 41%`. If you have your own status line in `~/.claude/settings.json`, the project one wins in this repo. To keep yours instead, pipe its input through `statusline.sh` first (`tee >(bash .../statusline.sh >/dev/null)`).

**Checking it works:** start a session, send one message, then run `usage.sh`. It should print `-> ok` or `-> stop` with real numbers. If `rate_limits` never appears (API-key billing, or an old Claude Code), the orchestrator falls back to a ticket cap that the user sets.
