---
name: git-workflow
description: The required git workflow for this repo — before changing anything, branch off into your own git worktree; commit, pass the unit tests, push; never touch the main checkout or another agent's worktree. Also holds the shared scripts for the config (workflow-config.sh), worktrees (worktree.sh) and the project board (board.sh). Use whenever you are about to modify, commit or push changes to this repository.
---

# Git Workflow

Every change follows the same ordered flow. **Never commit directly to the main branch, and never edit in the main checkout.**

## Repo settings

Names, paths, limits and commands for this repo live in `.claude/workflow.conf`. Read it first:
```bash
CFG=.claude/skills/git-workflow/scripts/workflow-config.sh
bash $CFG show          # all settings; lists MISSING / NOT FOUND keys at the end
bash $CFG get REPO      # one value
```
- **No config yet?** `bash $CFG init` detects the repo, branch, board, docs and the stack's unit test commands (`references/Unit-Tests.md`) and writes the file.
- **A key is missing or wrong?** Fill it from `TECH_STACK_DOC`, `DESIGN_DOC` and the code; ask the user only for what you can't find. Commit the change on your branch.
- Below, `MAIN_BRANCH`, `REPO`, `UNIT_TEST_COMMAND` etc. mean the values from that file.

## Scripts

| Script | What it does |
|---|---|
| `scripts/workflow-config.sh` | Reads and creates `.claude/workflow.conf`. |
| `scripts/worktree.sh` | `new`, `seed`, `remove` your worktree; `review` / `unreview` a read-only worktree for a reviewer. |
| `scripts/board.sh` | The project board: list, show, status, claim, release, promote, blockers, budget and more. Run it with no arguments for the full list. |

## One agent, one worktree

Several agents work on this repo at once, so **every task gets its own git worktree** (its own folder and branch). Agents never share a working folder.

- **The main checkout belongs to the user.** Their editor may have it open. Don't switch its branch, edit its files, stash in it or commit there.
- **Your worktree** lives at `WORKTREE_DIR/<type>-<short-desc>` under the main checkout (git-ignored). Every file you read or edit, and every command you run, uses that folder. With Read/Edit/Write, give the worktree's absolute path; a path into the main checkout edits the user's copy.
- **Already in a worktree?** (`git rev-parse --git-dir --git-common-dir` prints two different paths.) Don't make another.
- **The stash is shared** by every worktree. Don't use `git stash`; set work aside with a WIP commit on your own branch.
- **Don't touch other agents' worktrees or branches.** `git worktree list` shows what's in use.

## The flow

0. **For a board ticket, check it may be worked on.** It must be claimed by you (do-ticket) and every blocker closed:
   ```bash
   bash .claude/skills/git-workflow/scripts/board.sh blockers <N>
   ```
   If a blocker is open, don't start and don't build on its unmerged branch.

1. **Create your worktree and branch before any edit.**
   ```bash
   WT=$(bash .claude/skills/git-workflow/scripts/worktree.sh new <type>/<short-desc> | tail -n 1)
   ```
   It fetches, creates the worktree on a new branch off `origin/MAIN_BRANCH` and seeds `WORKTREE_SEED` folders. The last line is the path.
   - Branch names: one of `BRANCH_TYPES` + `/` + short kebab-case. For a ticket, start the description with its number: `feat/42-login-form`.
   - **Continuing a task?** Run the same `new` command; it reuses the worktree or checks out the existing branch.
   - Shell `cd` may not carry between commands: use `git -C "$WT"` and absolute paths.
   - Edited the main checkout by mistake? Don't stash or restore there. Copy the changes into your worktree and tell the user which files you touched.

2. **Make the change**, small and testable, following `TECH_STACK_DOC`, any coding-standards doc and the style of the surrounding code.
   - **No comments in source files** under `NO_COMMENT_PATHS`: no line, block or doc comments, and no commented-out code. Remove existing comments from any source file you change. Only machine-read directives stay (`#!` lines, `//go:build`, `//go:embed`, `//go:generate`, `#pragma` and the like). The one exception: a file named `doc.go` may hold one package doc comment, a `// Package <name> …` paragraph directly above the `package` clause, and nothing else commented. Doc comments on exported identifiers stay banned. Names and tests carry the meaning instead.
   - Every rule you add or change gets a unit test, including worked examples from `DESIGN_DOC`.
   - For a bug fix, add a regression test and **prove it fails on the old code** (revert the fix, run `UNIT_TEST_ONE`, restore).
   - When a design rule changes, update `DESIGN_DOC` in the same branch.

3. **Commit** with a clear message. Stage files by name, not `git add -A`, so tool side effects (`SIDE_EFFECT_PATHS`, editor files) never get in. End the message with the co-author trailer from the session's instructions.

4. **Run the unit tests. They must pass before you go further.**
   Run `UNIT_TEST_COMMAND` from your worktree root, with `{worktree}` = its absolute path and `{results}` = a file in your scratchpad. `UNIT_TEST_ONE` runs one test (`{name}`). Read `UNIT_TEST_NOTES` first if set. In an orchestrated run, do-ticket's *Start* step 6 and its `GATE` phase say which tests to run instead, here and in step 5; `FIX` and `REBASE` run the full unit tests before the push.
   - **`UNIT_TEST_COMMAND` is empty** until the project has tests. If your change adds the first tests, set the `UNIT_TEST_*` keys in `.claude/workflow.conf` (stack table: `references/Unit-Tests.md`) in the same branch. Otherwise say plainly "no unit test gate is configured yet"; never claim tests passed.
   - A new worktree has no git-ignored files: install dependencies first if the stack needs them. Use a long timeout for the first run.
   - No release builds, packaging or deploys unless `TECH_STACK_DOC` says agents make them.
   - Failing? Fix, re-commit, re-run. Never report skipped or failed tests as passing.

5. **Bring your branch up to date and push.**
   ```bash
   git -C "$WT" fetch origin && git -C "$WT" rebase origin/MAIN_BRANCH   # then re-run the unit tests
   git -C "$WT" push --force-with-lease -u origin <branch>
   ```
   `--force-with-lease` is only for your own branch after a rebase. Never force-push anything else.

6. **Open the PR.** For a board ticket, do-ticket says when (and the orchestrator may open it for you). For other work, open it when the user asks:
   ```bash
   gh pr create --repo REPO --base MAIN_BRANCH --head <branch> --title "<summary>" --body-file <scratchpad>/body.md
   ```
   Body: why and what changed, breaking changes (or "None"), unit test results (or "no gate configured yet"), assumptions, then the PR attribution line from the session's instructions. For a board ticket, use do-ticket's body (Start step 7): it copies the ticket's requirements into the PR so review-pr needn't read the issue, and ends with `Closes #N`.

7. **Remove the worktree after the PR is merged** (or the work is abandoned and the user agrees). Run it from outside the worktree:
   ```bash
   bash .claude/skills/git-workflow/scripts/worktree.sh remove <type>/<short-desc>
   ```
   It refuses on uncommitted changes, and on commits that are neither pushed nor in a merged PR's head, including commits added after the merge: it lists them and removes nothing. It asks GitHub for the merged heads. If you already know the merged head, or may not call GitHub, add `--merged <head sha>` (the full sha): it then makes no GitHub call and refuses any commit that isn't in that head. `--force` only if the user agrees to drop the work. Never remove another agent's worktree.

## Hard rules

- Don't commit or push to `MAIN_BRANCH`. Don't edit, switch branches or stash in the main checkout.
- Don't touch another agent's worktree or branch.
- Don't open a PR until the unit tests have passed (in an orchestrated run, those of the packages you changed; or you have said no gate is configured yet).
- Don't start a ticket that isn't claimed by you, or that has an open blocker.
- No comments in source files under `NO_COMMENT_PATHS`, except one package doc comment in a `doc.go`.
- Never commit secrets, the user's editor files, `Build/` output or build side effects.
