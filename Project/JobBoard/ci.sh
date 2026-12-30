#!/usr/bin/env bash
set -euo pipefail

module_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$module_dir/../.." && pwd)"
cd "$module_dir"

golangci_version="2.16.0"
govulncheck_version="1.11.0"
golangci_install="go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$golangci_version"
govulncheck_install="go install golang.org/x/vuln/cmd/govulncheck@v$govulncheck_version"
node_minimum=22
status_context="ci/local"
config_script="$repo_root/.claude/skills/git-workflow/scripts/workflow-config.sh"
lock_wait_limit=1800
lock_poll_interval=3
lock_message_interval=60

usage() {
  echo "usage: ci.sh [--post-status] [--e2e-all]"
  echo "  Runs gofmt, go vet, the Playwright tests of the web UI in Chromium, go test, golangci-lint, govulncheck and the release cross-build."
  echo "  One run at a time per clone: a second run waits up to $((lock_wait_limit / 60)) minutes for the first."
  echo "  CI_CPU_THREADS in .claude/workflow.conf sets the CPU threads it uses (empty: half the machine's)."
  echo "  --post-status  post the result as a '$status_context' commit status on the pushed HEAD"
  echo "  --e2e-all      run the Playwright tests in Firefox and WebKit too: before a release, and for changes to"
  echo "                 the scripts or styles of the web UI"
}

post_status=0
e2e_browsers=(chromium)
for arg in "$@"; do
  case "$arg" in
    --post-status) post_status=1 ;;
    --e2e-all) e2e_browsers=(chromium firefox webkit) ;;
    -h | --help) usage; exit 0 ;;
    *) echo "ci.sh: unknown argument: $arg" >&2; usage >&2; exit 2 ;;
  esac
done

repo=""
sha=""
check_postable() {
  if ! command -v gh >/dev/null 2>&1; then
    echo "ci.sh: --post-status needs the GitHub CLI (gh); nothing posted." >&2
    return 1
  fi
  repo="$(cd "$repo_root" && bash "$config_script" get REPO 2>/dev/null || true)"
  if [ -z "$repo" ]; then
    echo "ci.sh: REPO is not set in .claude/workflow.conf; nothing posted." >&2
    return 1
  fi
  if [ -n "$(git -C "$repo_root" status --porcelain)" ]; then
    echo "ci.sh: the working tree has uncommitted changes, so a status would not describe the pushed commit; nothing posted." >&2
    echo "       Commit and push, then run ci.sh --post-status again." >&2
    return 1
  fi
  sha="$(git -C "$repo_root" rev-parse HEAD)"
  local branch remote_sha
  branch="$(git -C "$repo_root" symbolic-ref --quiet --short HEAD || true)"
  if [ -z "$branch" ]; then
    echo "ci.sh: HEAD is detached; check out the pushed branch; nothing posted." >&2
    return 1
  fi
  remote_sha="$(git -C "$repo_root" ls-remote origin "refs/heads/$branch" | cut -f1)"
  if [ "$remote_sha" != "$sha" ]; then
    echo "ci.sh: HEAD $sha is not the head of origin/$branch (${remote_sha:-not pushed}); push it first; nothing posted." >&2
    return 1
  fi
}

cpu_threads=""
read_cpu_threads() {
  local machine
  if ! cpu_threads="$(cd "$repo_root" && bash "$config_script" get CI_CPU_THREADS)" ||
    ! machine="$(cd "$repo_root" && bash "$config_script" cpu-threads)"; then
    echo "ci.sh: could not read CI_CPU_THREADS with $config_script." >&2
    return 1
  fi
  if ! [[ "$cpu_threads" =~ ^0*[1-9][0-9]*$ ]]; then
    echo "ci.sh: CI_CPU_THREADS in .claude/workflow.conf is '$cpu_threads'; it must be a whole number of 1 or more, or empty for half the machine's threads." >&2
    return 1
  fi
  cpu_threads="${cpu_threads#"${cpu_threads%%[1-9]*}"}"
  if [ "${#cpu_threads}" -gt "${#machine}" ] || [ "$cpu_threads" -gt "$machine" ]; then
    echo "CI_CPU_THREADS is $cpu_threads, more than this machine has; capped to $machine."
    cpu_threads="$machine"
  fi
  echo "CPU threads: $cpu_threads of $machine"
}

lock_dir="$(git -C "$repo_root" rev-parse --path-format=absolute --git-common-dir)/ci-local-lock"
lock_claim="$lock_dir/$$-$(date +%s)-$RANDOM"
lock_holder=""

owner_running() {
  local pid="$1" state args
  if [ -d "/proc/$$" ]; then
    [ -d "/proc/$pid" ] || return 1
    state="$(sed 's/.*) //' "/proc/$pid/stat" 2>/dev/null || true)"
    args="$(tr '\0' ' ' 2>/dev/null <"/proc/$pid/cmdline" || true)"
  else
    state="$(ps -o stat= -p "$pid" 2>/dev/null || true)"
    [ -n "$state" ] || return 1
    args="$(ps -o args= -p "$pid" 2>/dev/null || true)"
  fi
  case "$state" in Z*) return 1 ;; esac
  case "$args" in
    "" | *"<defunct>"* | *ci.sh*) return 0 ;;
    *) return 1 ;;
  esac
}

find_lock_holder() {
  local claim pid
  lock_holder=""
  for claim in "$lock_dir"/*; do
    if [ ! -e "$claim" ] || [ "$claim" = "$lock_claim" ]; then continue; fi
    pid="${claim##*/}"
    pid="${pid%%-*}"
    if [ "$pid" != "$$" ] && owner_running "$pid"; then
      lock_holder="process $pid in $(cat "$claim" 2>/dev/null || true)"
      return 0
    fi
    echo "Removing the CI lock of process $pid, which is no longer running."
    rm -f "$claim"
  done
  return 1
}

release_lock() {
  rm -f "$lock_claim"
}

acquire_lock() {
  local started=$SECONDS next_message=0 waited
  mkdir -p "$lock_dir" || return 1
  while true; do
    if ! find_lock_holder; then
      printf '%s\n' "$repo_root" >"$lock_claim" || return 1
      if ! find_lock_holder; then
        return 0
      fi
      release_lock
      sleep "0.$((RANDOM % 9 + 1))"
      continue
    fi
    waited=$((SECONDS - started))
    if [ "$waited" -ge "$lock_wait_limit" ]; then
      echo "ci.sh: gave up after waiting $((waited / 60)) minutes for the CI lock held by $lock_holder; nothing was tested and no status was posted. Run ci.sh again when that run ends." >&2
      return 1
    fi
    if [ "$next_message" = 0 ]; then
      echo "Waiting for another ci.sh run: $lock_holder"
      next_message=$lock_message_interval
    elif [ "$waited" -ge "$next_message" ]; then
      echo "Still waiting after $((waited / 60)) min: $lock_holder"
      next_message=$((waited + lock_message_interval))
    fi
    sleep "$lock_poll_interval"
  done
}

read_cpu_threads || exit 1
if [ "$post_status" = 1 ]; then
  check_postable || exit 1
fi

trap release_lock EXIT
trap 'exit 129' HUP
trap 'exit 130' INT
trap 'exit 143' TERM
acquire_lock || exit 1

if [ "$post_status" = 1 ]; then
  check_postable || exit 1
  tested_sha="$sha"
fi

export GOMAXPROCS="$cpu_threads"
GOFLAGS="$(go env GOFLAGS 2>/dev/null || true) -p=$cpu_threads"
export GOFLAGS

failed=()
race_skipped=0
report=()

run_step() {
  local name="$1"
  shift
  echo
  echo "==> $name"
  if "$@"; then
    report+=("PASS  $name")
  else
    report+=("FAIL  $name")
    failed+=("$name")
  fi
}

step_gofmt() {
  local out
  out="$(gofmt -l .)" || return 1
  if [ -n "$out" ]; then
    echo "These files need gofmt -w:"
    printf '%s\n' "$out"
    return 1
  fi
}

step_vet() {
  go vet ./... || return 1
  go vet -tags e2e ./internal/cli ./internal/instance || return 1
  go vet -tags loadtest ./internal/instance
}

e2e_not_ready() {
  echo "$1 Install what the tests need, then run ci.sh again:"
  echo "  cd \"$module_dir/e2e\" && npm ci && npx playwright install --no-remove --only-shell ${e2e_browsers[*]}"
  return 1
}

step_e2e() (
  cd e2e || return 1
  major="$(node --version 2>/dev/null | sed -nE 's/^v([0-9]+)\..*/\1/p')"
  if [ "${major:-0}" -lt "$node_minimum" ] || ! command -v npm >/dev/null 2>&1; then
    echo "Node.js $node_minimum or later with npm is required, found ${major:-none}. Install it from https://nodejs.org/ first."
    e2e_not_ready "The tests also need npm packages and browsers."
    return 1
  fi
  if ! npm ls >/dev/null 2>&1; then
    e2e_not_ready "The npm packages of the end-to-end tests are missing or have other versions than package-lock.json."
    return 1
  fi
  playwright=(node node_modules/@playwright/test/cli.js)
  folders="$("${playwright[@]}" install --dry-run --only-shell "${e2e_browsers[@]}" | sed -nE 's/^ *Install location: *//p')" || return 1
  [ -n "$folders" ] || { echo "Playwright did not name the folders of its browsers."; return 1; }
  while IFS= read -r folder; do
    if [ ! -f "$folder/INSTALLATION_COMPLETE" ]; then
      e2e_not_ready "The browser in $folder is missing."
      return 1
    fi
  done <<<"$folders"
  npm run --silent typecheck || return 1
  "${playwright[@]}" test --workers="$cpu_threads" "${e2e_browsers[@]/#/--project=}"
)

step_test() {
  local cc
  cc="$(go env CC)"
  if [ "$(go env CGO_ENABLED)" = 1 ] && [ -n "$cc" ] && command -v "$cc" >/dev/null 2>&1; then
    go test -race ./...
  else
    race_skipped=1
    echo "race: skipped, no C compiler"
    go test ./...
  fi
}

step_golangci() {
  if ! command -v golangci-lint >/dev/null 2>&1; then
    echo "golangci-lint is not installed. Install v$golangci_version:"
    echo "  $golangci_install"
    return 1
  fi
  local version
  version="$(golangci-lint version 2>&1 | sed -nE 's/.*version v?([0-9]+\.[0-9]+\.[0-9]+).*/\1/p' | head -n 1)"
  if [ "$version" != "$golangci_version" ]; then
    echo "golangci-lint is ${version:-an unknown version}, but v$golangci_version is required. Install it:"
    echo "  $golangci_install"
    return 1
  fi
  golangci-lint run --concurrency "$cpu_threads"
}

step_govulncheck() {
  if ! command -v govulncheck >/dev/null 2>&1; then
    echo "govulncheck is not installed. Install v$govulncheck_version:"
    echo "  $govulncheck_install"
    return 1
  fi
  local version
  version="$(govulncheck -version 2>&1 | sed -nE 's/.*govulncheck@v?([0-9]+\.[0-9]+\.[0-9]+).*/\1/p' | head -n 1)"
  if [ "$version" != "$govulncheck_version" ]; then
    echo "govulncheck is ${version:-an unknown version}, but v$govulncheck_version is required. Install it:"
    echo "  $govulncheck_install"
    return 1
  fi
  govulncheck ./...
}

step_build() {
  local goos goarch ok=0
  for goos in windows darwin linux; do
    for goarch in amd64 arm64; do
      echo "Building ${goos}/${goarch}"
      CGO_ENABLED=0 GOOS="$goos" GOARCH="$goarch" ./build.sh || ok=1
    done
  done
  return "$ok"
}

run_step "gofmt" step_gofmt
run_step "go vet" step_vet
run_step "e2e" step_e2e
run_step "go test" step_test
if [ "$race_skipped" = 1 ]; then
  report[${#report[@]}-1]="${report[${#report[@]}-1]} (race: SKIP, no C compiler)"
fi
run_step "golangci-lint" step_golangci
run_step "govulncheck" step_govulncheck
run_step "cross-build" step_build

echo
echo "==> Summary"
printf '%s\n' "${report[@]}"

exit_code=0
if [ "${#failed[@]}" -gt 0 ]; then
  exit_code=1
  state="failure"
  description="failed: $(IFS=,; echo "${failed[*]}" | sed 's/,/, /g')"
else
  state="success"
  description="all checks passed"
fi
if [ "$race_skipped" = 1 ]; then
  description="$description; race skipped"
fi
echo "Result: $state ($description)"

if [ "$post_status" = 1 ]; then
  check_postable || exit 1
  if [ "$sha" != "$tested_sha" ]; then
    echo "ci.sh: HEAD moved during the run (tested $tested_sha, now $sha); nothing posted. Run ci.sh --post-status again on the new head." >&2
    exit 1
  fi
  if gh api "repos/$repo/statuses/$sha" --method POST \
    -f state="$state" -f context="$status_context" -f description="${description:0:140}" >/dev/null; then
    echo "Posted $status_context $state on $sha"
  else
    echo "ci.sh: posting the $status_context status failed." >&2
    exit_code=1
  fi
fi

exit "$exit_code"
