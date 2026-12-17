#!/usr/bin/env bash
# One git worktree per agent task. Settings come from .claude/workflow.conf (workflow-config.sh).
# Usage:
#   worktree.sh new <type>/<short-desc>     create (or reuse) <WORKTREE_DIR>/<type>-<short-desc> on a new
#                                           branch off origin/<MAIN_BRANCH>, seed it, print its path last
#   worktree.sh seed                        seed the worktree you are in (e.g. one Claude Code made)
#   worktree.sh remove <branch> [--force]   remove the worktree and local branch once the work is
#                                           committed and pushed or merged; --force skips the checks
#   worktree.sh review <branch>             detached, read-only worktree of origin/<branch> for a
#                                           reviewer (<WORKTREE_DIR>/review-<type>-<desc>); prints its path last
#   worktree.sh unreview <branch>           remove that review worktree
set -euo pipefail

cfg="$(dirname "$0")/workflow-config.sh"
conf() { bash "$cfg" get "$1" 2>/dev/null || true; }

cmd="${1:-}" branch="${2:-}" force="${3:-}"
main="$(dirname "$(git rev-parse --path-format=absolute --git-common-dir)")"
base="$(conf MAIN_BRANCH)"
types="$(conf BRANCH_TYPES)"
side="$(conf SIDE_EFFECT_PATHS)"

if [ "$cmd" = new ] || [ "$cmd" = remove ] || [ "$cmd" = review ] || [ "$cmd" = unreview ]; then
  re="^($(echo "$types" | tr ' ' '|'))/[a-z0-9][a-z0-9-]*\$"
  [[ "$branch" =~ $re ]] || { echo "error: branch must be <${types// /|}>/<short-kebab-desc>" >&2; exit 2; }
fi

ref_exists() { git -C "$main" rev-parse --verify --quiet "$1" >/dev/null; }

worktree_of() { # path of the worktree that has branch $1 checked out
  git -C "$main" worktree list --porcelain | awk -v b="branch refs/heads/$1" '
    /^worktree / { p = substr($0, 10) } $0 == b { print p; exit }'
}

copy_dir() { # $1 src, $2 dst, rest = names to skip at the top of src
  local src="$1" dst="$2"; shift 2
  if command -v robocopy >/dev/null 2>&1 && command -v cygpath >/dev/null 2>&1; then
    # Windows: robocopy is far faster for big trees. Full paths so /XD and /XF only match
    # at the top level; /R:0 /W:0 skips files an open editor has locked instead of waiting.
    local x=() n rc=0
    for n in "$@"; do x+=("$(cygpath -w "$src/$n")"); done
    MSYS2_ARG_CONV_EXCL='*' robocopy "$(cygpath -w "$src")" "$(cygpath -w "$dst")" /E /MT:16 /R:0 /W:0 \
      /NFL /NDL /NJH /NJS /NP ${x[@]+/XD "${x[@]}"} ${x[@]+/XF "${x[@]}"} >/dev/null || rc=$?
    [ "$rc" -lt 8 ] || echo "warn: robocopy reported errors ($rc); missing files are rebuilt on first run." >&2
  else
    mkdir -p "$dst"
    cp -R "$src/." "$dst/"
    for n in "$@"; do rm -rf "${dst:?}/$n"; done
  fi
}

seed() { # copy WORKTREE_SEED folders from the main checkout into worktree $1
  local wt="$1" s start
  for s in $(conf WORKTREE_SEED); do
    if [ -e "$wt/$s" ]; then echo "$s already present; left as is."; continue; fi
    if [ ! -d "$main/$s" ]; then echo "No $s in the main checkout; the first run builds it."; continue; fi
    start=$SECONDS
    # shellcheck disable=SC2046
    copy_dir "$main/$s" "$wt/$s" $(conf WORKTREE_SEED_EXCLUDE)
    echo "Seeded $s from the main checkout in $((SECONDS - start))s."
  done
}

case "$cmd" in
  new)
    path="$main/$(conf WORKTREE_DIR)/${branch//\//-}"
    git -C "$main" fetch --quiet origin
    existing="$(worktree_of "$branch")"
    if [ -n "$existing" ]; then
      echo "Reusing the existing worktree for $branch."; path="$existing"
    elif ref_exists "refs/heads/$branch"; then
      git -C "$main" worktree add --quiet "$path" "$branch"; echo "Checked out the existing local branch $branch."
    elif ref_exists "refs/remotes/origin/$branch"; then
      git -C "$main" worktree add --quiet -b "$branch" --track "$path" "origin/$branch"; echo "Checked out $branch from origin."
    else
      git -C "$main" worktree add --quiet -b "$branch" --no-track "$path" "origin/$base"; echo "Created $branch from origin/$base."
    fi
    seed "$path"
    echo "$path"
    ;;

  review)
    git -C "$main" fetch --quiet origin "$branch"
    path="$main/$(conf WORKTREE_DIR)/review-${branch//\//-}"
    if [ -d "$path" ]; then
      git -C "$path" checkout --quiet --detach "origin/$branch"; echo "Refreshed the review worktree to origin/$branch."
    else
      git -C "$main" worktree add --quiet --detach "$path" "origin/$branch"; echo "Created a read-only review worktree at origin/$branch."
    fi
    seed "$path"
    echo "$path"
    ;;

  unreview)
    path="$main/$(conf WORKTREE_DIR)/review-${branch//\//-}"
    if [ -e "$path" ]; then
      git -C "$main" worktree remove --force "$path" 2>/dev/null || true
      [ ! -e "$path" ] || rm -rf "$path"
      git -C "$main" worktree prune
      echo "Removed review worktree $path."
    fi
    ;;

  seed)
    here="$(git rev-parse --show-toplevel)"
    [ "$(cd "$here" && pwd -P)" != "$(cd "$main" && pwd -P)" ] || { echo "error: you are in the main checkout; run seed from your worktree." >&2; exit 2; }
    seed "$here"
    ;;

  remove)
    path="$(worktree_of "$branch")"
    if [ "$force" != --force ]; then
      if [ -n "$path" ]; then
        dirty="$(git -C "$path" status --porcelain | cut -c4- | { if [ -n "$side" ]; then grep -Ev "$side"; else cat; fi; } || true)"
        [ -z "$dirty" ] || { printf 'error: uncommitted changes in %s:\n%s\nCommit or discard them, or pass --force.\n' "$path" "$dirty" >&2; exit 1; }
      fi
      if ref_exists "refs/heads/$branch"; then
        git -C "$main" fetch --quiet --prune origin
        merged="$(gh pr list --repo "$(conf REPO)" --head "$branch" --state merged --json number --jq length 2>/dev/null || echo 0)"
        if [ "${merged:-0}" -eq 0 ]; then
          ref_exists "refs/remotes/origin/$branch" || { echo "error: $branch isn't pushed and has no merged PR. Pass --force to drop it anyway." >&2; exit 1; }
          unpushed="$(git -C "$main" log --oneline "origin/$branch..refs/heads/$branch")"
          [ -z "$unpushed" ] || { printf 'error: unpushed commits on %s:\n%s\nPush them, or pass --force.\n' "$branch" "$unpushed" >&2; exit 1; }
        fi
      fi
    fi
    if [ -n "$path" ]; then
      git -C "$main" worktree remove --force "$path" 2>/dev/null || true
      # git can fail on very long paths (e.g. build caches on Windows); finish the job.
      [ ! -e "$path" ] || rm -rf "$path"
      git -C "$main" worktree prune
      echo "Removed worktree $path."
    fi
    if ref_exists "refs/heads/$branch"; then
      # -D: squash-merged branches don't look merged to git.
      git -C "$main" branch -D "$branch" >/dev/null; echo "Deleted local branch $branch."
    fi
    ;;

  *) sed -n '2,11p' "$0"; exit 2 ;;
esac
