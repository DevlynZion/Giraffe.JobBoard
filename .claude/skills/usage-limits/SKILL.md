---
name: usage-limits
description: Read how much of the Claude subscription's 5-hour and 7-day usage limits is used, and whether new tickets may be claimed (stops when the 5-hour window reaches USAGE_STOP_PERCENT, default 80%; the 7-day window is shown but not enforced). Includes the status line script that records the usage, and how to set it up. Use before spawning agents, or when asked how much usage is left.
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
| 0 | `ok`: the 5-hour window is under the limit | start work |
| 3 | `stop`: the 5-hour window is at or over the limit | claim nothing new; finish the tickets already open |
| 2 | `unknown`: no reading, no 5-hour value, or it's older than `USAGE_MAX_AGE` seconds | ask the user; never guess |

Only the 5-hour window decides `ok` or `stop`. The 7-day figure is printed in the summary line and shown in the status line for information, but it never stops work on its own. `resets=` in the summary line is when the 5-hour window resets, in epoch seconds. A 5-hour window whose reset time has passed counts as 0. The optional limit argument applies to the 5-hour window.

The numbers are account-wide, so sub-agents' usage counts too. The reading refreshes each time the session that runs the status line replies. Run the check in that session, which is the orchestrator.

## Set it up

The project's `.claude/settings.json` already runs it:
```json
"statusLine": { "type": "command", "command": "bash .claude/skills/usage-limits/scripts/statusline.sh" }
```
The status line shows `Model | 5h 23% | 7d 41%`. If you have your own status line in `~/.claude/settings.json`, the project one wins in this repo. To keep yours instead, pipe its input through `statusline.sh` first (`tee >(bash .../statusline.sh >/dev/null)`).

**Checking it works:** start a session, send one message, then run `usage.sh`. It should print `-> ok` or `-> stop` with real numbers. If `rate_limits` never appears (API-key billing, or an old Claude Code), the orchestrator falls back to a ticket cap that the user sets.
