---
name: git-workflow
description: The required git workflow for this repo — work in your own git worktree on a new branch, commit, run and pass the unit tests, push, then open a PR when asked. Use whenever you are about to modify, commit, or push changes to this repository, or when the user asks to save/submit/PR their work.
---

# Git Workflow

Every change follows the same ordered flow. **Never commit directly to the main branch.**

## Repo settings

Names, paths and commands for this repo live in `.claude/workflow.conf`. Read it first:
```bash
CFG=.claude/skills/git-workflow/scripts/workflow-config.sh
bash $CFG show          # all settings; lists MISSING / NOT FOUND keys at the end
```
- **No config yet?** Run `bash $CFG init`. It detects the repo, main branch, project board, docs, and the project's stack and unit test commands (any stack in `references/Unit-Tests.md`), then writes the file.
- **A key is missing or wrong?** Fill it from `TECH_STACK_DOC`, `DESIGN_DOC` and the code; for unit tests, use the stack table in `references/Unit-Tests.md`. Ask the user only for what you can't find. Then commit the file on your branch so every worktree gets it.
- Below, `MAIN_BRANCH`, `REPO`, `UNIT_TEST_COMMAND` etc. mean the values from that file.

## One agent, one worktree

Several agents may work on this repo at the same time, so **every task gets its own git worktree** (its own folder and branch). Agents never share a working folder and never touch the main checkout's files.

- **The main checkout belongs to the user.** It stays on `MAIN_BRANCH`, and their editor or IDE may have it open. Don't switch its branch, edit its files, stash in it, or commit there.
- **Your worktree** lives at `WORKTREE_DIR/<type>-<short-desc>` under the main checkout (git-ignored). Every file you read or edit, and every command you run, uses that folder. With Read/Edit/Write, give the worktree's absolute path; a path into the main checkout edits the user's copy.
- **Already in a worktree?** (started with `isolation: "worktree"`, or the session says so.) Don't make another. Check with `git rev-parse --git-dir --git-common-dir`: two different paths mean you're in one.
- **The stash is shared** by every worktree. Don't use bare `git stash` / `git stash pop`. Set work aside with a WIP commit on your own branch.
- **Don't touch other agents' worktrees or branches.** `git worktree list` shows what's in use.

## The flow

0. **For a board issue, check its dependencies first.** It must be Ready (or already In progress), and every blocker closed with its PR merged. Full pick-up checks: issue-workflow step 1.
   ```bash
   bash .claude/skills/issue-workflow/scripts/board.sh blockers <N>
   ```
   If a blocker is open, don't start and don't build on its unmerged branch. Tell the user what it's waiting on.

1. **Create your worktree and branch before any edits.**
   ```bash
   WT=$(bash .claude/skills/git-workflow/scripts/worktree.sh new <type>/<short-desc> | tail -n 1)
   ```
   It fetches, creates the worktree on a new branch off `origin/MAIN_BRANCH`, and copies any `WORKTREE_SEED` folders (git-ignored caches or dependencies the stack needs) from the main checkout so the first unit test run is fast. The last line is the path.
   - Branch names: one of `BRANCH_TYPES` + `/` + short kebab-case (e.g. `fix/tick-alloc` → folder `fix-tick-alloc`). The script rejects others.
   - **Continuing a task?** Run the same `new` command. It reuses the worktree or checks out the existing branch.
   - **Already in a worktree?** `git fetch origin && git switch -c <type>/<short-desc> --no-track origin/MAIN_BRANCH`, then `worktree.sh seed` from inside it.
   - Shell `cd` may not carry between commands: use `git -C "$WT"` and absolute paths.
   - Edited the main checkout by mistake? Don't stash or restore there. Copy your changes into your worktree and tell the user which files you touched.

2. **Make the change**, small and testable, following the project's coding standards (`TECH_STACK_DOC`, any coding-standards doc next to it, and the style of the surrounding code).
   - Every rule you add or change gets a unit test, including worked examples from `DESIGN_DOC`.
   - For a bug fix, add a regression unit test and **prove it fails on the old code**: revert the fix, run just that test (`UNIT_TEST_ONE`), restore. Report the failure message.
   - When a design rule changes, update `DESIGN_DOC` in the same branch.

3. **Commit** with a clear message. Stage files by name, not `git add -A`, so tool side effects (`SIDE_EFFECT_PATHS`, files an IDE, editor or build tool rewrote) never get in. End the message with the co-author trailer from the session's own instructions; don't copy one from older commits.

4. **Run the unit tests. They must pass before you go further.**
   Run `UNIT_TEST_COMMAND` from your worktree root, with `{worktree}` = its absolute path and `{results}` = a file in your session's scratchpad (never a shared path). `UNIT_TEST_ONE` runs one test or group (`{name}`). It's the project's own test runner, whatever the stack (table: `references/Unit-Tests.md`). Read `UNIT_TEST_NOTES` first if it is set (exit codes, caching, timing, open-IDE clashes).
   - Test **your worktree's** code. An editor, IDE or dev server the user has open runs the main checkout.
   - A new worktree has no git-ignored files: install dependencies first if the stack needs them (`references/Unit-Tests.md` → *Rules for every stack*).
   - Use a long timeout for the first run in a new worktree; don't kill it as hung.
   - **No release builds, packaging or deploys** unless `TECH_STACK_DOC` says agents make them. If a change could break a build or a size budget, say so in your summary.
   - Failing? Fix, re-commit, re-run. Never report unit tests as passing that were skipped or failed, or when none ran. If you couldn't run them, say so.

5. **Push so the user can test it**, as soon as tests pass, without being asked:
   ```bash
   git -C "$WT" push -u origin <branch>
   ```
   Tell the user the branch and the worktree path. They can open the worktree folder directly, or in the main checkout run `git switch --detach origin/<branch>` (then switch back). If they commit tweaks in the worktree, check `git -C "$WT" log` before your next commit.

6. **Open the PR only when the user asks** (after they've tested). Re-run the step 0 check for a board issue. If `MAIN_BRANCH` moved under you with related changes, `git -C "$WT" fetch origin && git -C "$WT" rebase origin/MAIN_BRANCH`, re-run the unit tests, and state any merge order.
   ```bash
   gh pr create --repo REPO --base MAIN_BRANCH --head <branch> --title "<summary>" --body-file <scratchpad>/body.md
   ```
   Body: what changed, the unit test results (counts, new tests), defaults you assumed, and that no build was made if none was. End with the PR attribution line from the session's instructions.

7. **Remove the worktree after the PR is merged** (or the work is abandoned and the user agrees). Run it from outside the worktree:
   ```bash
   bash .claude/skills/git-workflow/scripts/worktree.sh remove <type>/<short-desc>
   ```
   It refuses on uncommitted changes (side-effect paths aside), or unpushed commits with no merged PR. Fix what it reports; use `--force` only if the user agrees to drop the work. Ask the user to close the worktree in their editor first. Never remove another agent's worktree or one whose PR is open.

## Hard rules

- Don't commit or push to `MAIN_BRANCH`. Don't edit, switch branches or stash in the main checkout.
- Don't touch another agent's worktree or branch.
- Don't open a PR until the unit tests have run and passed, and the user asked for it.
- Don't start an issue that is in Backlog or has an open blocker.
- Once the unit tests are green, commit and push without asking.
- Never commit the user's editor files or build side effects.
