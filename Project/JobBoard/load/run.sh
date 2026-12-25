#!/usr/bin/env bash
set -euo pipefail

load_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
module_dir="$(cd "$load_dir/.." && pwd)"
repo_root="$(cd "$module_dir/../.." && pwd)"

usage() {
  cat <<'USAGE'
usage: run.sh <scenario>
  smoke    10 agents for about a minute
  steady   500 agents on one board for 10 minutes
  boards   2,000 agents on 4 boards for 10 minutes, with the rate limits of the Team profile
  burst    500 agents that ask for work at the same moment, 3 times
  restart  500 agents on one board; the instance restarts during the run
  outage   500 agents with claims and a 30-minute outage, on a test build with an accelerated clock
Runs an instance of its own on a temporary folder and a free port, and removes it afterwards.
Results stay in Build/JobBoard/load/<scenario>/ (git-ignored). Run one scenario at a time and nothing
else that is heavy next to it, such as ci.sh.
LOAD_AGENTS and LOAD_SECONDS make a run smaller or shorter to try a script; such a run confirms no target.
USAGE
}

fail() {
  echo "run.sh: $*" >&2
  exit 1
}

[ "$#" -eq 1 ] || { usage >&2; exit 2; }
scenario="$1"
agents=500 boards=1 seconds=600 ramp=60 script=agents.js tags="" version=loadtest-run
work_min=30 work_max=60 review_min=5 review_max=15 heartbeat=15
restart_after=0 down_for=0 clock_speed=20 claim_next_p99_ms=300
settings=()
case "$scenario" in
  smoke) agents=10 seconds=30 ramp=2 work_min=3 work_max=6 review_min=1 review_max=2 heartbeat=2 ;;
  steady) ;;
  boards) agents=2000 boards=4 claim_next_p99_ms=5000 settings=(-setting rate_limit_per_account=600 -setting rate_limit_global=120000) ;;
  burst) script=burst.js seconds=190 claim_next_p99_ms=5000 ;;
  restart) seconds=360 restart_after=120 down_for=10 ;;
  outage) script=outage.js seconds=345 restart_after=30 down_for=$((30 * 60 / clock_speed)) tags=loadtest ;;
  -h | --help) usage; exit 0 ;;
  *) echo "run.sh: unknown scenario: $scenario" >&2; usage >&2; exit 2 ;;
esac
size="full"
if [ -n "${LOAD_AGENTS:-}${LOAD_SECONDS:-}" ]; then
  size="reduced (LOAD_AGENTS=${LOAD_AGENTS:-} LOAD_SECONDS=${LOAD_SECONDS:-})"
fi
agents="${LOAD_AGENTS:-$agents}"
seconds="${LOAD_SECONDS:-$seconds}"
[[ "$agents" =~ ^[1-9][0-9]*$ && "$seconds" =~ ^[1-9][0-9]*$ ]] || fail "LOAD_AGENTS and LOAD_SECONDS must be whole numbers"
[ $((agents % boards)) -eq 0 ] || fail "$agents agents cannot be divided over $boards boards"
if [ "$scenario" = outage ] && [ "$seconds" -lt 345 ]; then fail "outage needs at least 345 seconds to pass the outage and the grace period"; fi
if [ "$scenario" = restart ] && [ "$restart_after" -ge "$seconds" ]; then restart_after=$((seconds / 2)); fi
burst_gap=$((seconds > 25 ? (seconds - 10) / 3 : 5))
silent=$((agents >= 100 ? 10 : 1))

if ! command -v k6 >/dev/null 2>&1; then
  {
    echo "run.sh: k6 is not installed. Install it and run this again:"
    echo "  Windows: winget install k6 --source winget"
    echo "  macOS:   brew install k6"
    echo "  Linux:   https://grafana.com/docs/k6/latest/set-up/install-k6/"
  } >&2
  exit 1
fi
command -v curl >/dev/null 2>&1 || fail "curl is not installed"

native() {
  if command -v cygpath >/dev/null 2>&1; then cygpath -m "$1"; else printf '%s\n' "$1"; fi
}

exe="$(go env GOEXE)"
work=""
server_pid=""
k6_pid=""
pause_pid=""
base_url=""

running() {
  [ -n "$1" ] && kill -0 "$1" 2>/dev/null
}

wait_for_end() {
  local pid="$1" tries="$2"
  while running "$pid" && [ "$tries" -gt 0 ]; do
    sleep 0.5
    tries=$((tries - 1))
  done
  ! running "$pid"
}

pause() {
  sleep "$1" &
  pause_pid=$!
  wait "$pause_pid"
  pause_pid=""
}

stop_server() {
  running "$server_pid" || { server_pid=""; return 0; }
  : >"$work/data/instance.stop"
  if ! wait_for_end "$server_pid" 60; then
    echo "run.sh: the instance did not stop when asked; ending process $server_pid" >&2
    kill -9 "$server_pid" 2>/dev/null || true
  fi
  wait "$server_pid" 2>/dev/null || true
  server_pid=""
}

cleanup() {
  local code=$?
  trap '' HUP INT TERM
  trap - EXIT
  set +e
  if running "$pause_pid"; then kill "$pause_pid" 2>/dev/null; fi
  if running "$k6_pid"; then
    kill -9 "$k6_pid" 2>/dev/null
    wait "$k6_pid" 2>/dev/null
  fi
  if [ -n "$work" ]; then
    stop_server
    cp "$work/server.log" "$results/server.log" 2>/dev/null
    local tries=10
    until rm -rf "$work" 2>/dev/null || [ "$tries" -eq 0 ]; do
      sleep 0.5
      tries=$((tries - 1))
    done
    if [ -e "$work" ]; then
      echo "run.sh: could not remove $work" >&2
      [ "$code" -ne 0 ] || code=1
    else
      echo "Stopped the instance and removed $work."
    fi
  fi
  exit "$code"
}

start_server() {
  "$work/jobboard$exe" server run --data-dir "$work_native/data" "$@" >>"$work/server.out" 2>>"$work/server.log" &
  server_pid=$!
  local tries=120 port=""
  while [ "$tries" -gt 0 ]; do
    if ! running "$server_pid"; then
      tail -n 20 "$work/server.log" >&2
      fail "the instance ended during its start"
    fi
    port="$(sed -nE 's/.*"port": *([0-9]+).*/\1/p' "$work/data/instance.pid" 2>/dev/null || true)"
    if [ -n "$port" ] && curl --silent --fail --noproxy '*' --max-time 2 --output /dev/null "http://127.0.0.1:$port/healthz"; then
      base_url="http://127.0.0.1:$port"
      return 0
    fi
    sleep 0.25
    tries=$((tries - 1))
  done
  fail "the instance did not answer within 30 seconds"
}

run_k6() {
  k6 run --config "$work_native/k6.json" --no-usage-report --no-color --quiet \
    --summary-trend-stats "count,avg,med,p(95),p(99),max" --summary-mode compact "$@" &
  k6_pid=$!
}

wait_k6() {
  local code=0
  wait "$k6_pid" || code=$?
  k6_pid=""
  return "$code"
}

save_metrics() {
  curl --silent --fail --noproxy '*' --max-time 10 "$base_url/metrics" >"$results/$1" || echo "run.sh: could not read /metrics" >&2
}

results="$repo_root/Build/JobBoard/load/$scenario"
trap cleanup EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM

rm -rf "$results"
mkdir -p "$results"
work="$(mktemp -d "${TMPDIR:-/tmp}/jobboard-load.XXXXXX")"
work_native="$(native "$work")"
mkdir "$work/home"
echo '{}' >"$work/k6.json"

for name in $(compgen -e); do
  case "$name" in JOBBOARD_* | K6_*) unset "$name" ;; esac
done
export JOBBOARD_HOME="$work_native/home"
export NO_PROXY="127.0.0.1" no_proxy="127.0.0.1"
ulimit -n 8192 2>/dev/null || true

commit="$(git -C "$repo_root" rev-parse HEAD)"
[ -z "$(git -C "$repo_root" status --porcelain)" ] || commit="$commit with uncommitted changes"
{
  echo "scenario:   $scenario, $size size"
  echo "started:    $(date -u +%Y-%m-%dT%H:%M:%SZ)"
  echo "commit:     $commit"
  echo "k6:         $(k6 version | head -n 1)"
  echo "agents:     $agents on $boards board(s), run time $seconds s"
  echo "build tags: ${tags:-none}"
  echo "settings:   ${settings[*]:-the defaults}"
} | tee "$results/run.txt"

cd "$module_dir"
echo "Building the instance"
CGO_ENABLED=0 go build -trimpath -tags "$tags" -ldflags "-s -w -X main.version=$version" -o "$work_native/jobboard$exe" ./cmd/jobboard
CGO_ENABLED=0 go build -trimpath -o "$work_native/prepare$exe" ./load/prepare

if [ "$scenario" = outage ]; then
  export JOBBOARD_LOADTEST_CLOCK_SPEED="$clock_speed"
  JOBBOARD_LOADTEST_CLOCK_ORIGIN_MS="$(date +%s)000"
  export JOBBOARD_LOADTEST_CLOCK_ORIGIN_MS
fi

start_server --port 0
echo "Instance running at $base_url (process $server_pid)"
"$work/prepare$exe" -data-dir "$work_native/data" -address "$base_url" -out "$work_native/boards.json" \
  -boards "$boards" -agents-per-board "$((agents / boards))" ${settings[@]+"${settings[@]}"}
if [ "${#settings[@]}" -gt 0 ]; then
  stop_server
  start_server
fi

echo "Enrolling $agents agents"
enroll_vus=1
enroll_ips=()
if [ "$(uname -s)" != Darwin ]; then
  enroll_vus=$(((agents + 24) / 25))
  [ "$enroll_vus" -le 250 ] || enroll_vus=250
  enroll_ips=(--local-ips "127.0.0.2-127.0.0.$((enroll_vus + 1))")
fi
run_k6 ${enroll_ips[@]+"${enroll_ips[@]}"} --console-output "$work_native/agents.jsonl" --log-format raw \
  -e BASE_URL="$base_url" -e BOARDS_FILE="$work_native/boards.json" -e AGENTS="$agents" -e ENROLL_VUS="$enroll_vus" \
  -e TICKETS_PER_AGENT=2 "$(native "$load_dir/enroll.js")" >"$results/enroll.txt" 2>&1
wait_k6 || { cat "$results/enroll.txt" >&2; fail "enrolling the agents failed"; }
enrolled="$(grep -c '"token"' "$work/agents.jsonl" || true)"
[ "$enrolled" = "$agents" ] || fail "only $enrolled of $agents agents were enrolled"

echo "Running $script for about $seconds seconds"
run_k6 -e BASE_URL="$base_url" -e AGENTS_FILE="$work_native/agents.jsonl" \
  -e DURATION_SECONDS="$seconds" -e RAMP_SECONDS="$ramp" -e HEARTBEAT_SECONDS="$heartbeat" \
  -e WORK_MIN_SECONDS="$work_min" -e WORK_MAX_SECONDS="$work_max" \
  -e REVIEW_MIN_SECONDS="$review_min" -e REVIEW_MAX_SECONDS="$review_max" \
  -e BURST_ROUNDS=3 -e BURST_GAP_SECONDS="$burst_gap" -e CLAIM_NEXT_P99_MS="$claim_next_p99_ms" \
  -e CLOCK_SPEED="$clock_speed" -e CLAIM_WITHIN_SECONDS=10 -e SILENT_AGENTS="$silent" \
  --summary-export "$(native "$results")/summary.json" "$(native "$load_dir/$script")" >"$results/k6.txt" 2>"$results/k6.log"
if [ "$restart_after" -gt 0 ]; then
  pause "$restart_after"
  save_metrics metrics-before.txt
  stop_server
  echo "$(date -u +%H:%M:%SZ) instance stopped" | tee -a "$results/run.txt"
  pause "$down_for"
  start_server
  echo "$(date -u +%H:%M:%SZ) instance answers again" | tee -a "$results/run.txt"
fi
passed=0
wait_k6 || passed=$?
save_metrics metrics.txt
cat "$results/k6.txt"
grep -v "Request Failed" "$results/k6.log" | head -n 20 || true
grep -E '^jobboard_claim_next' "$results/metrics.txt" || true
if [ "$passed" -ne 0 ]; then
  echo "result:     FAILED: k6 ended with $passed; see the thresholds above" | tee -a "$results/run.txt"
  exit 1
fi
echo "result:     passed" | tee -a "$results/run.txt"
