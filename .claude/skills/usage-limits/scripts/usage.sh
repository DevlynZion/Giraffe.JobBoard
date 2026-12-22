#!/usr/bin/env bash
# Reads the usage the status line recorded (statusline.sh) and says whether new work may start.
# Usage:
#   usage.sh [stop-percent]   prints: five_hour=<p> seven_day=<p> age=<s>s limit=<l>% resets=<epoch> -> ok|stop|unknown
#                             (resets: when the 5-hour window resets, ? if not known)
#                             exit 0 ok, 3 stop (the 5-hour window is at or over the limit),
#                             2 unknown (no reading, no 5-hour value, or older than USAGE_MAX_AGE seconds)
#                             The 7-day window is printed for information only; it never stops work.
set -uo pipefail

cfg="$(dirname "$0")/../../git-workflow/scripts/workflow-config.sh"
conf() { bash "$cfg" get "$1" 2>/dev/null || true; }
limit="${1:-$(conf USAGE_STOP_PERCENT)}" limit="${limit:-80}"
maxage="$(conf USAGE_MAX_AGE)" maxage="${maxage:-900}"
file="${CLAUDE_USAGE_FILE:-$HOME/.claude/usage/rate-limits}"

if [ ! -f "$file" ]; then
  echo "no usage reading at $file -> unknown (is the status line set up? see the usage-limits skill)"; exit 2
fi
val() { sed -n "s/^$1=//p" "$file" | tail -n 1 | tr -d '\r'; }
now="$(date +%s)" up="$(val UPDATED)"
age=$((now - ${up:-0}))
fh="$(val FIVE_HOUR)" fr="$(val FIVE_HOUR_RESETS)" sd="$(val SEVEN_DAY)" sr="$(val SEVEN_DAY_RESETS)"
hasfh="${fh:+1}"
[ -z "$fr" ] || [ "$fr" -gt "$now" ] || fh=0
[ -z "$sr" ] || [ "$sr" -gt "$now" ] || sd=0
summary="five_hour=${fh:-?} seven_day=${sd:-?} age=${age}s limit=${limit}% resets=${fr:-?}"

if [ -z "$hasfh" ]; then echo "$summary -> unknown (no 5-hour value in the reading)"; exit 2; fi
over="$(awk -v a="$fh" -v l="$limit" 'BEGIN { print (a >= l) ? 1 : 0 }')"
if [ "$over" = 1 ]; then echo "$summary -> stop"; exit 3; fi
if [ "$age" -gt "$maxage" ]; then echo "$summary -> unknown (reading is older than ${maxage}s)"; exit 2; fi
echo "$summary -> ok"
