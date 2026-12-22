#!/usr/bin/env bash
set -euo pipefail

module_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
repo_root="$(cd "$module_dir/../.." && pwd)"
cd "$module_dir"

golangci_version="2.16.0"
govulncheck_version="1.11.0"
golangci_install="go install github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v$golangci_version"
govulncheck_install="go install golang.org/x/vuln/cmd/govulncheck@v$govulncheck_version"
status_context="ci/local"

usage() {
  echo "usage: ci.sh [--post-status]"
  echo "  Runs gofmt, go vet, go test, golangci-lint, govulncheck and the release cross-build."
  echo "  --post-status  post the result as a '$status_context' commit status on the pushed HEAD"
}

post_status=0
for arg in "$@"; do
  case "$arg" in
    --post-status) post_status=1 ;;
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
  local conf="$repo_root/.claude/skills/git-workflow/scripts/workflow-config.sh"
  repo="$(cd "$repo_root" && bash "$conf" get REPO 2>/dev/null || true)"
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

if [ "$post_status" = 1 ]; then
  check_postable || exit 1
  tested_sha="$sha"
fi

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
  go vet ./...
}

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
  golangci-lint run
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
