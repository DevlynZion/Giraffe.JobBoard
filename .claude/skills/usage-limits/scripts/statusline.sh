#!/usr/bin/env bash
# Claude Code status line that also records subscription usage for the orchestrator.
# Claude Code pipes session JSON on stdin; its rate_limits object (Pro, Max and Ultra plans, after
# the first reply of a session) holds five_hour and seven_day { used_percentage, resets_at }.
# This writes them to $CLAUDE_USAGE_FILE (default ~/.claude/usage/rate-limits) as KEY=value lines
# and prints one status line. No jq, Python or Node needed.
set -uo pipefail

file="${CLAUDE_USAGE_FILE:-$HOME/.claude/usage/rate-limits}"
json="$(tr -d '\n\r' )"

window() { # <name> <field> -> number, or empty
  printf '%s' "$json" | grep -o "\"$1\"[[:space:]]*:[[:space:]]*{[^}]*}" | head -n 1 \
    | grep -o "\"$2\"[[:space:]]*:[[:space:]]*[0-9.]*" | grep -o '[0-9.]*$'
}

model="$(printf '%s' "$json" | grep -o '"display_name"[[:space:]]*:[[:space:]]*"[^"]*"' | head -n 1 | sed 's/.*"\([^"]*\)"$/\1/')"
fh="$(window five_hour used_percentage)" fr="$(window five_hour resets_at)"
sd="$(window seven_day used_percentage)" sr="$(window seven_day resets_at)"

if [ -n "$fh$sd" ]; then
  mkdir -p "$(dirname "$file")"
  tmp="$file.$$"
  printf 'UPDATED=%s\nFIVE_HOUR=%s\nFIVE_HOUR_RESETS=%s\nSEVEN_DAY=%s\nSEVEN_DAY_RESETS=%s\n' \
    "$(date +%s)" "$fh" "$fr" "$sd" "$sr" > "$tmp" && mv -f "$tmp" "$file"
fi

line="${model:-Claude}"
[ -z "$fh" ] || line="$line | 5h ${fh%.*}%"
[ -z "$sd" ] || line="$line | 7d ${sd%.*}%"
printf '%s\n' "$line"
