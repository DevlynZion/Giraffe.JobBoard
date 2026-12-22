#!/usr/bin/env bash
# Per-repo settings for the git-workflow, do-ticket, review-pr, orchestrator and backlog-grooming skills.
# The settings live in .claude/workflow.conf at the repo root (KEY=value lines, # comments).
# Usage:
#   workflow-config.sh init [--force]   detect the settings from this repo and write the file
#   workflow-config.sh show             print the file, then any required key that is empty
#   workflow-config.sh get <KEY>        print one value (default if unset); exit 1 if empty
#   workflow-config.sh path             print the config file path
#   workflow-config.sh cpu-threads      print how many CPU threads this machine has
set -euo pipefail

# The config sits in the main checkout's .claude/, so every worktree shares one copy
# (it is committed, so a worktree's own copy matches once it is on main).
common="$(git rev-parse --path-format=absolute --git-common-dir)"
main="$(dirname "$common")"
here="$(git rev-parse --show-toplevel)"
conf="$here/.claude/workflow.conf"
[ -f "$conf" ] || conf="$main/.claude/workflow.conf"

# Keys every skill needs; init can't always detect them.
required="REPO MAIN_BRANCH PROJECT_OWNER PROJECT_NUMBER DESIGN_DOC"

cpu_threads() {
  local n
  n="$(getconf _NPROCESSORS_ONLN 2>/dev/null || sysctl -n hw.ncpu 2>/dev/null || echo "${NUMBER_OF_PROCESSORS:-1}")"
  [[ "$n" =~ ^[1-9][0-9]*$ ]] || n=1
  echo "$n"
}

half_cpu_threads() {
  local n
  n=$(($(cpu_threads) / 2))
  [ "$n" -ge 1 ] || n=1
  echo "$n"
}

default_of() {
  case "$1" in
    MAIN_BRANCH) echo main ;;
    WORKTREE_DIR) echo .claude/worktrees ;;
    BRANCH_TYPES) echo "feat fix chore docs test refactor" ;;
    STATUS_FIELD) echo Status ;;
    STATUS_BACKLOG) echo Backlog ;;
    STATUS_READY) echo Ready ;;
    STATUS_IN_PROGRESS) echo "In progress" ;;
    STATUS_IN_REVIEW) echo "In review" ;;
    STATUS_DONE) echo Done ;;
    PRIORITY_FIELD) echo Priority ;;
    SIZE_FIELD) echo Size ;;
    DESIGN_DOC) echo Document/Design.md ;;
    TECH_STACK_DOC) echo Document/Tech-Stack.md ;;
    CI_CPU_THREADS) half_cpu_threads ;;
    MERGE_METHOD) echo squash ;;
    NO_COMMENT_PATHS) echo Project/ ;;
    MAX_DO_TICKET_AGENTS) echo 3 ;;
    MAX_REVIEW_AGENTS) echo 3 ;;
    MAX_REVIEW_ROUNDS) echo 3 ;;
    USAGE_STOP_PERCENT) echo 80 ;;
    USAGE_MAX_AGE) echo 900 ;;
    GITHUB_MIN_REMAINING) echo 500 ;;
  esac
}

get() {
  local v=""
  [ -f "$conf" ] && v="$(sed -n "s/^$1=//p" "$conf" | tail -n 1 | tr -d '\r')"
  [ -n "$v" ] || v="$(default_of "$1")"
  [ -n "$v" ] || return 1
  printf '%s\n' "$v"
}

first_file() { # first existing file among the globs, relative to the repo root
  local g f
  for g in "$@"; do
    for f in $g; do [ -f "$f" ] && { echo "$f"; return; }; done
  done
  return 0
}

# Sets the unit test settings from the first row of the stack table (below) whose marker file is
# found. Keep the table in step with references/Unit-Tests.md. Every stack is handled the same way;
# to support a new one, add a row, not code.
refs=.claude/skills/git-workflow/references/stacks

find_marker() { # $1 = space-separated globs -> "<depth> <path>" of the first match, nearest the root first
  local globs g prefix m
  read -ra globs <<<"$1"
  for prefix in "" "Project/*/" "Project/*/*/"; do
    for g in "${globs[@]}"; do
      m="$(first_file "$prefix$g")"
      if [ -n "$m" ]; then
        g="${g//[!\/]/}"; echo "${#g} $m"; return # depth = folders inside the marker glob
      fi
    done
  done
}

subst() { # $1 with every $2 replaced by $3 (literal text; works on bash 3.2)
  local s="$1" out=""
  while [[ "$s" == *"$2"* ]]; do out="$out${s%%"$2"*}$3" s="${s#*"$2"}"; done
  printf '%s' "$out$s"
}

detect_unit_tests() {
  tstack="" test="" one="" notes="" seed="" exclude="" side="" ci=""
  local marker name need cmd single note sd ex se found depth m d p proj s
  while IFS='|' read -r marker name need cmd single note sd ex se; do
    case "$marker" in '' | '#'*) continue ;; esac
    found="$(find_marker "$marker")"; [ -n "$found" ] || continue
    depth="${found%% *}" m="${found#* }"
    d="$(dirname "$m")"
    while [ "$depth" -gt 0 ]; do d="$(dirname "$d")"; depth=$((depth - 1)); done
    if [ -n "$need" ]; then
      grep -qsE "$need" "$d"/* "$d"/*/* 2>/dev/null || continue
    fi
    p=""; [ "$d" = . ] || p="$d/"
    proj="{worktree}${p:+/${p%/}}"
    # {project} = the project folder, {marker} = the marker file's name. A command without
    # {project} runs from the project folder, so it gets a cd when that isn't the worktree root.
    s="$(basename "$m")"
    cmd="$(subst "$cmd" '{marker}' "$s")" single="$(subst "$single" '{marker}' "$s")"
    if [ -n "$p" ] && [[ "$cmd" != *"{project}"* ]]; then
      cmd="cd \"$proj\" && $cmd" single="cd \"$proj\" && $single"
    fi
    cmd="$(subst "$cmd" '{project}' "$proj")" single="$(subst "$single" '{project}' "$proj")"
    tstack="$name" test="$cmd" one="$single"
    [ ! -f "${p}ci.sh" ] || ci="bash \"$proj/ci.sh\""
    [ -z "$note" ] || notes="$refs/$note"
    for s in $sd; do seed="${seed:+$seed }$p$s"; done
    exclude="$ex"
    [ -z "$se" ] || side="^$p($se)"
    return
  done <<'TABLE'
# marker globs (space-separated) | stack | build files in the project folder must match this regex (optional)
#   | UNIT_TEST_COMMAND | UNIT_TEST_ONE | notes file in references/stacks/ | WORKTREE_SEED (relative to the project)
#   | WORKTREE_SEED_EXCLUDE | SIDE_EFFECT_PATHS regex (relative to the project; the only field that may hold a |)
# Order matters where markers overlap: the first match wins.
# Unity before .NET: Unity generates a .sln and .csproj files for its project.
ProjectSettings/ProjectVersion.txt|Unity (Unity Test Framework, EditMode)||unity test "{project}" --mode EditMode --output "{results}" --non-interactive|unity test "{project}" --mode EditMode --output "{results}" --non-interactive --filter "{name}"|Unity.md|Library|Bee BuildHistory BuildPlayerData PlayerDataCache TempArtifacts Search UnityCli Pipeline ArtifactDB-lock SourceAssetDB-lock burst.pid ilpp.pid LastBuild.buildreport|UserSettings/|[^/]*\.slnx?$|ProjectSettings/ProjectAuditorSettings\.asset$
*.sln *.slnx *.csproj *.fsproj|.NET (MSTest, xUnit or NUnit)||dotnet test "{project}/{marker}" --logger "trx;LogFileName={results}"|dotnet test "{project}/{marker}" --logger "trx;LogFileName={results}" --filter "FullyQualifiedName~{name}"|DotNet.md|||
go.mod|Go||go test ./...|go test ./... -run "{name}"|Go.md|||
Cargo.toml|Rust||cargo test|cargo test "{name}"||||
# Android before plain Gradle: run only the debug variant's JVM unit tests (plain "test" runs every variant).
gradlew settings.gradle.kts settings.gradle build.gradle.kts build.gradle|Android (Gradle, JVM unit tests)|com\.android\.application|./gradlew testDebugUnitTest|./gradlew testDebugUnitTest --tests "{name}"|Gradle.md|||
gradlew settings.gradle.kts settings.gradle build.gradle.kts build.gradle|Android (Gradle, JVM unit tests)|com\.android\.library|./gradlew testDebugUnitTest|./gradlew testDebugUnitTest --tests "{name}"|Gradle.md|||
gradlew settings.gradle.kts settings.gradle build.gradle.kts build.gradle|Java/Kotlin (Gradle)||./gradlew test|./gradlew test --tests "{name}"|Gradle.md|||
mvnw|Java (Maven wrapper)||./mvnw test|./mvnw test -Dtest="{name}"||||
pom.xml|Java (Maven)||mvn test|mvn test -Dtest="{name}"||||
deno.json deno.jsonc|Deno||deno test|deno test --filter "{name}"||||
pnpm-lock.yaml|Node.js (pnpm test script)||pnpm test|pnpm test -t "{name}"||||
yarn.lock|Node.js (yarn test script)||yarn test|yarn test -t "{name}"||||
bun.lock bun.lockb|Node.js (bun test script)||bun run test|bun run test -t "{name}"||||
package.json|Node.js (npm test script)||npm test|npm test -- -t "{name}"||||
uv.lock|Python (uv, pytest)||uv run pytest|uv run pytest -k "{name}"||||
poetry.lock|Python (Poetry, pytest)||poetry run pytest|poetry run pytest -k "{name}"||||
pyproject.toml setup.py setup.cfg requirements.txt pytest.ini tox.ini|Python (pytest)||python -m pytest|python -m pytest -k "{name}"||||
Gemfile|Ruby (RSpec)|rspec|bundle exec rspec|bundle exec rspec -e "{name}"||||
Gemfile|Ruby (Minitest, rake)||bundle exec rake test|bundle exec rake test TESTOPTS="--name=/{name}/"||||
composer.json|PHP (PHPUnit)||vendor/bin/phpunit|vendor/bin/phpunit --filter "{name}"||||
mix.exs|Elixir (ExUnit)||mix test|mix test "{name}"||||
pubspec.yaml|Flutter|sdk:[[:space:]]*flutter|flutter test|flutter test --plain-name "{name}"||||
pubspec.yaml|Dart||dart test|dart test --plain-name "{name}"||||
Package.swift|Swift (SwiftPM)||swift test|swift test --filter "{name}"||||
CMakeLists.txt|C/C++ (CMake, CTest)||cmake -S . -B build && cmake --build build && ctest --test-dir build --output-on-failure|cmake -S . -B build && cmake --build build && ctest --test-dir build --output-on-failure -R "{name}"||||
TABLE
}

init() {
  local force="${1:-}" repo branch owner number projects fields doc stack tstack test one notes seed exclude side ci
  if [ -f "$conf" ] && [ "$force" != --force ]; then
    echo "error: $conf exists. Edit it, or pass --force to detect again." >&2; exit 2
  fi
  cd "$here"
  conf="$here/.claude/workflow.conf"

  repo="$(gh repo view --json nameWithOwner --jq .nameWithOwner 2>/dev/null || true)"
  if [ -z "$repo" ]; then # no gh auth: read it from the remote URL
    repo="$(git remote get-url origin 2>/dev/null | sed -E 's#(\.git)?$##; s#^.*github\.com[:/]##' || true)"
  fi
  branch="$(git symbolic-ref --short refs/remotes/origin/HEAD 2>/dev/null | sed 's#^origin/##' || true)"
  [ -n "$branch" ] || branch="$(gh repo view --json defaultBranchRef --jq .defaultBranchRef.name 2>/dev/null || echo main)"
  owner="${repo%%/*}"

  # The project board: the open one linked to this repo, if there is exactly one.
  projects="$(gh repo view --json projectsV2 --jq '.projectsV2.Nodes[] | select(.closed|not) | "\(.number)\t\(.title)\t\(.resourcePath)"' 2>/dev/null || true)"
  number=""
  if [ "$(printf '%s' "$projects" | grep -c . || true)" = 1 ]; then
    number="$(printf '%s' "$projects" | cut -f1)"
    owner="$(printf '%s' "$projects" | cut -f3 | cut -d/ -f3)"
  fi
  fields=""
  [ -n "$number" ] && fields="$(gh project field-list "$number" --owner "$owner" --format json \
    --jq '.fields[] | select(.options) | "#   \(.name): \([.options[].name] | join(", "))"' 2>/dev/null || true)"

  doc="$(first_file Document/Design.md 'Document/*Design*.md' 'Document/*GDD*.md' 'docs/*[Dd]esign*.md')"
  stack="$(first_file Document/Tech-Stack.md 'Document/*[Tt][Ee][Cc][Hh]*[Ss][Tt][Aa][Cc][Kk]*.md' 'docs/*[Tt]ech*[Ss]tack*.md')"

  detect_unit_tests

  mkdir -p "$(dirname "$conf")"
  cat > "$conf" <<EOF
# Settings for the git-workflow, do-ticket, review-pr, orchestrator and backlog-grooming skills.
# Detected by .claude/skills/git-workflow/scripts/workflow-config.sh init; edit freely.
# KEY=value, no quotes. Empty keys fall back to the defaults in that script.

# GitHub repo (owner/name) and the branch PRs go to.
REPO=$repo
MAIN_BRANCH=$branch

# Project board: owner (user or org) and number from its URL, e.g. users/<owner>/projects/<number>.
PROJECT_OWNER=$owner
PROJECT_NUMBER=$number
EOF
  if [ -z "$number" ] && [ -n "$projects" ]; then
    { echo "# Several boards are linked to this repo; set PROJECT_NUMBER to one of:"
      printf '%s\n' "$projects" | sed 's/^/#   /'; } >> "$conf"
  fi
  [ -n "$fields" ] && { echo "# The board's single-select fields (map the names below to these):"; printf '%s\n' "$fields"; } >> "$conf"
  cat >> "$conf" <<EOF

# Board field and option names. Change them if your board uses other names.
STATUS_FIELD=Status
STATUS_BACKLOG=Backlog
STATUS_READY=Ready
STATUS_IN_PROGRESS=In progress
STATUS_IN_REVIEW=In review
STATUS_DONE=Done
PRIORITY_FIELD=Priority
SIZE_FIELD=Size

# Docs: the design doc (rules the code must follow) and the tech stack doc (how to build and test).
DESIGN_DOC=$doc
TECH_STACK_DOC=$stack

# Unit tests: the gate every change must pass. Run from the worktree root, with
# {worktree} = the worktree's absolute path, {results} = a results file in your scratchpad,
# {name} = a test or group name. Stack table: .claude/skills/git-workflow/references/Unit-Tests.md
UNIT_TEST_STACK=$tstack
UNIT_TEST_COMMAND=$test
UNIT_TEST_ONE=$one
# Stack notes (exit codes, caching, timing, open-IDE clashes), if the stack has any.
UNIT_TEST_NOTES=$notes

# Local CI: the full gate before review and merge (format, vet, tests, lint, vulnerability check,
# cross-build). Run from the worktree root, with {worktree} = the worktree's absolute path, like
# UNIT_TEST_COMMAND. Add --post-status to post the result as a ci/local commit status on the pushed HEAD.
# Detected from a ci.sh in the project folder; empty means no local CI gate.
CI_LOCAL_COMMAND=$ci
# CPU threads the local CI may use: a whole number of 1 or more, capped to the machine's count.
# Empty means half the machine's threads.
CI_CPU_THREADS=

# Worktrees: folder, allowed branch prefixes, folders copied from the main checkout into a new
# worktree to skip a slow first build/import (space-separated), names skipped inside them,
# and a regex of paths tools rewrite that are never committed and never block removal.
WORKTREE_DIR=.claude/worktrees
BRANCH_TYPES=feat fix chore docs test refactor
WORKTREE_SEED=$seed
WORKTREE_SEED_EXCLUDE=$exclude
SIDE_EFFECT_PATHS=$side

# Pull requests: how PRs are merged (squash, merge or rebase), and the folders whose source
# files may hold no comments at all, except one package doc comment in a doc.go (space-separated;
# review-pr enforces it).
MERGE_METHOD=squash
NO_COMMENT_PATHS=Project/

# Orchestrator: agents at once, review rounds before a ticket goes to a human, the subscription
# usage (percent of the 5-hour limit; the 7-day limit is shown but not enforced) at which it claims
# no new tickets and only finishes the open ones, how old a usage
# reading may be in seconds, and the GitHub API calls left at which it waits for the reset.
MAX_DO_TICKET_AGENTS=3
MAX_REVIEW_AGENTS=3
MAX_REVIEW_ROUNDS=3
USAGE_STOP_PERCENT=80
USAGE_MAX_AGE=900
GITHUB_MIN_REMAINING=500
EOF
  echo "wrote $conf"
  show
}

show() {
  [ -f "$conf" ] || { echo "no config: run workflow-config.sh init" >&2; exit 1; }
  grep -v '^#' "$conf" | grep .
  local k missing=""
  for k in $required; do get "$k" >/dev/null || missing="$missing $k"; done
  [ -z "$missing" ] || echo "MISSING:$missing"
  local p
  for k in DESIGN_DOC TECH_STACK_DOC UNIT_TEST_NOTES; do
    p="$(get "$k" || true)"
    [ -z "$p" ] || [ -f "$here/$p" ] || echo "NOT FOUND: $k=$p"
  done
}

case "${1:-}" in
  init) init "${2:-}" ;;
  show) show ;;
  get) [ $# -ge 2 ] || { echo "usage: get <KEY>" >&2; exit 2; }; get "$2" ;;
  path) echo "$conf" ;;
  cpu-threads) cpu_threads ;;
  *) sed -n '2,9p' "$0"; exit 2 ;;
esac
