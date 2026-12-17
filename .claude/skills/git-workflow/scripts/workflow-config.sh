#!/usr/bin/env bash
# Per-repo settings for the git-workflow, issue-workflow and backlog-grooming skills.
# The settings live in .claude/workflow.conf at the repo root (KEY=value lines, # comments).
# Usage:
#   workflow-config.sh init [--force]   detect the settings from this repo and write the file
#   workflow-config.sh show             print the file, then any required key that is empty
#   workflow-config.sh get <KEY>        print one value (default if unset); exit 1 if empty
#   workflow-config.sh path             print the config file path
set -euo pipefail

# The config sits in the main checkout's .claude/, so every worktree shares one copy
# (it is committed, so a worktree's own copy matches once it is on main).
common="$(git rev-parse --path-format=absolute --git-common-dir)"
main="$(dirname "$common")"
here="$(git rev-parse --show-toplevel)"
conf="$here/.claude/workflow.conf"
[ -f "$conf" ] || conf="$main/.claude/workflow.conf"

# Keys every skill needs; init can't always detect them.
required="REPO MAIN_BRANCH PROJECT_OWNER PROJECT_NUMBER DESIGN_DOC UNIT_TEST_COMMAND"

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

# Sets the unit test settings from the first stack whose marker file is found. Keep in step with
# references/Unit-Tests.md. Commands run from the worktree root; "in <dir>" prefixes a cd when the
# project sits in a subfolder (e.g. Project/<name>/).
refs=.claude/skills/git-workflow/references
detect_unit_tests() {
  tstack="" test="" one="" notes="" seed="" exclude="" side=""
  local m d in
  # Unity first: its generated .sln would otherwise read as a plain .NET solution.
  if m="$(first_file 'Project/*/ProjectSettings/ProjectVersion.txt' 'ProjectSettings/ProjectVersion.txt')" && [ -n "$m" ]; then
    d="${m%ProjectSettings/ProjectVersion.txt}"; d="${d%/}"; [ -n "$d" ] || d=.
    tstack="Unity (Unity Test Framework, EditMode)"
    local p=""; [ "$d" = . ] || p="$d/"
    test="unity test \"{worktree}${p:+/${p%/}}\" --mode EditMode --output \"{results}\" --non-interactive"
    one="$test --filter \"{name}\""
    notes="$refs/Unit-Tests-Unity.md"
    seed="${p}Library"
    exclude="Bee BuildHistory BuildPlayerData PlayerDataCache TempArtifacts Search UnityCli Pipeline ArtifactDB-lock SourceAssetDB-lock burst.pid ilpp.pid LastBuild.buildreport"
    side="^$p(UserSettings/|[^/]*\\.slnx?\$|ProjectSettings/ProjectAuditorSettings\\.asset\$)"
    return
  fi
  if m="$(first_file '*.sln' '*.slnx' 'Project/*/*.sln' 'Project/*/*.slnx' 'Project/*/*/*.sln' 'Project/*/*/*.slnx' '*.csproj' 'Project/*/*.csproj')" && [ -n "$m" ]; then
    tstack=".NET (Visual Studio solution; MSTest, xUnit or NUnit)"
    test="dotnet test \"{worktree}/$m\" --logger \"trx;LogFileName={results}\""
    one="$test --filter \"FullyQualifiedName~{name}\""
    notes="$refs/Unit-Tests-DotNet.md"
    return
  fi
  # Gradle (Java, Kotlin, Android): the wrapper or settings file marks the root build. Android runs
  # only the debug variant's JVM unit tests (plain "test" runs every variant).
  if m="$(first_file gradlew settings.gradle.kts settings.gradle build.gradle.kts build.gradle \
      'Project/*/gradlew' 'Project/*/settings.gradle.kts' 'Project/*/settings.gradle' \
      'Project/*/build.gradle.kts' 'Project/*/build.gradle')" && [ -n "$m" ]; then
    d="$(dirname "$m")"; in=""; [ "$d" = . ] || in="cd \"{worktree}/$d\" && "
    local task=test
    if grep -qsE 'com\.android\.(application|library)' "$d"/*.gradle* "$d"/*/*.gradle* "$d"/gradle/libs.versions.toml; then
      tstack="Android (Gradle, JVM unit tests)"; task=testDebugUnitTest
    else
      tstack="Java/Kotlin (Gradle)"
    fi
    test="${in}./gradlew $task"
    one="${in}./gradlew $task --tests \"{name}\""
    notes="$refs/Unit-Tests-Gradle.md"
    return
  fi
  # Other stacks: marker file | stack | unit test command | one test ({name}).
  while IFS='|' read -r marker name cmd single; do
    m="$(first_file "$marker" "Project/*/$marker")"; [ -n "$m" ] || continue
    d="$(dirname "$m")"; in=""; [ "$d" = . ] || in="cd \"{worktree}/$d\" && "
    tstack="$name" test="$in$cmd" one="$in$single"
    return
  done <<'TABLE'
package.json|Node.js (npm test script)|npm test|npm test -- -t "{name}"
Cargo.toml|Rust|cargo test|cargo test "{name}"
go.mod|Go|go test ./...|go test ./... -run "{name}"
pyproject.toml|Python (pytest)|python -m pytest|python -m pytest -k "{name}"
pom.xml|Java (Maven)|mvn test|mvn test -Dtest="{name}"
TABLE
}

init() {
  local force="${1:-}" repo branch owner number projects fields doc stack tstack test one notes seed exclude side
  if [ -f "$conf" ] && [ "$force" != --force ]; then
    echo "error: $conf exists. Edit it, or pass --force to detect again." >&2; exit 2
  fi
  cd "$here"
  conf="$here/.claude/workflow.conf"

  repo="$(gh repo view --json nameWithOwner --jq .nameWithOwner 2>/dev/null || true)"
  if [ -z "$repo" ]; then # no gh auth: read it from the remote URL
    repo="$(git remote get-url origin 2>/dev/null | sed -E 's#(\.git)?$##; s#^.*github\.com[:/]##')"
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
# Settings for the git-workflow, issue-workflow and backlog-grooming skills.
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
# Stack notes (exit codes, timing, open-editor clashes), if the stack has any.
UNIT_TEST_NOTES=$notes

# Worktrees: folder, allowed branch prefixes, folders copied from the main checkout into a new
# worktree to skip a slow first build/import (space-separated), names skipped inside them,
# and a regex of paths tools rewrite that are never committed and never block removal.
WORKTREE_DIR=.claude/worktrees
BRANCH_TYPES=feat fix chore docs test refactor
WORKTREE_SEED=$seed
WORKTREE_SEED_EXCLUDE=$exclude
SIDE_EFFECT_PATHS=$side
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
  *) sed -n '2,8p' "$0"; exit 2 ;;
esac
