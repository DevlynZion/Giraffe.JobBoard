---
name: do-ticket
description: Claim a Ready ticket from this repo's GitHub project board and implement it in its own worktree, then hand it to review; also address review concerns and finish (merge, Done, unblock dependents, remove the worktree). Runs on its own (/do-ticket, /do-ticket fix N, /do-ticket finish N) or as a sub-agent of the orchestrator. Use when asked to do, pick up, work on or finish a board ticket.
argument-hint: "[issue] | fix <issue> | finish <issue>"
---

# Do Ticket

One agent, one ticket, one worktree. Follow **git-workflow** for every repo change. Settings come from `.claude/workflow.conf`.

```bash
CFG=.claude/skills/git-workflow/scripts/workflow-config.sh
B=.claude/skills/git-workflow/scripts/board.sh
W=.claude/skills/git-workflow/scripts/worktree.sh
```

## Which mode you are in

- **Orchestrated:** your instructions start with `ORCHESTRATED`. The orchestrator already claimed the ticket and gave you its text. **Make no GitHub API calls**: no `gh`, no `board.sh`, no PRs, no comments, no labels. Plain `git fetch` and `git push` are fine, and so is `CI_LOCAL_COMMAND --post-status`: the one GitHub call you make, posting the `ci/local` status on your own pushed head. End every phase with the **report** below as your final message, then stop and wait; the orchestrator resumes you with `GATE`, `FIX`, `REBASE` or `CLEANUP`.
- **Standalone:** the user ran `/do-ticket ...`. You make the GitHub calls yourself with `board.sh` and `gh`, one at a time, and run `bash $B budget` first (exit 3 means wait the printed seconds).

The argument picks the phase: none or an issue number → **Start**; `fix <N>` → **Fix**; `finish <N>` → **Finish**. Orchestrated messages name the phase (a first message can name a phase after Start: then the branch already exists, and maybe its worktree).

## Start

1. **Claim** (standalone only):
   ```bash
   N=<given number, or: bash $B next>
   TOKEN=$(bash $B claim "$N")      # prints your token if you won
   ```
   - Only **Ready** tickets with **every blocker closed** can be claimed; `claim` refuses anything else. Never start a blocked ticket, and never pick a ticket from another column.
   - Exit 4 means another agent claimed it first: run `next` again and try the next one (at most 3 tries), then stop and tell the user.
   - Keep `TOKEN` for the rest of the session.
2. **Read the whole ticket**: `gh issue view N --repo REPO --json title,body,labels,comments` (orchestrated: the text you were given). Read the parts of `DESIGN_DOC`, `TECH_STACK_DOC` and other `Document/` files it points to.
   - A **⛔ Blocked until** input missing (a file, a key, a decision)? Stop. Standalone: `bash $B release N $TOKEN backlog` and comment on the issue what is missing. Orchestrated: report `BLOCKED`.
3. **Worktree:** type `fix` for a `bug` label, `docs`, `test` or `chore` when that's all it is, otherwise `feat`:
   ```bash
   WT=$(bash $W new <type>/<N>-<short-desc> | tail -n 1)
   ```
4. **Implement** with git-workflow steps 2–4: small commits, tests for every rule, `DESIGN_DOC` updated when a rule changes, **no comments in source files** except one package doc comment in a `doc.go`. Do what the ticket's *Decided behaviour* and *Acceptance criteria* say; nothing beyond it. If it is unclear, choose the reading closest to `DESIGN_DOC` and say so in the PR body.
5. **Check yourself before review**, against the eight checks review-pr uses (its step 2): scope (only what the ticket asks, no unrelated refactors or formatting churn); behaviour (each acceptance criterion met, edge cases, failure modes, auth, breaking changes); checks (unit tests pass or "no gate configured yet", formatter, linter and vet clean, tests added for new logic and bug fixes); architecture and naming; security and secrets; no comments in changed source files except one package doc comment in a `doc.go`; docs and configs updated with the behaviour; no debug output or stray files.
6. **Rebase, test, push** (git-workflow step 5).
   **Orchestrated: stop after the push; don't run `CI_LOCAL_COMMAND` yet.** Run the unit tests of the packages you changed, not the whole suite, and say in `tests:` and in the PR body that the full gate has not run yet. Another ticket may merge first, which would void the result: the orchestrator sends `GATE` when it is your turn to merge.
   Standalone (and orchestrated in the `GATE`, `FIX` and `REBASE` phases): run the local CI gate on the pushed head: `CI_LOCAL_COMMAND --post-status` from the worktree root (`{worktree}` = its absolute path). It runs every check the hosted CI ran and posts a `ci/local` commit status, `success` or `failure`, on `HEAD`. It refuses to post when the tree is dirty or `HEAD` isn't pushed: commit and push first. A failing step must be fixed, committed and pushed, then run again; only a `success` goes to review. Run it again after every later push.
   - **One full gate per pushed head**, always with `--post-status`. Don't also run it without the flag on the same commit: the reviewer reuses the posted result. Standalone, and in `FIX` and `REBASE`, still run the full unit tests before the push.
   - **Run it in the background** (`run_in_background`) and wait for it to finish. Only one run at a time is allowed per clone, so it may first wait up to 30 minutes for another agent's run; it prints who holds the lock. Leave the worktree alone until it ends. If it gives up waiting, nothing was tested or posted: run it again.
7. **Write the PR body.** The reviewer works from it and doesn't read the ticket, so it must stand alone:
   ```markdown
   ## Why
   <the problem or goal, in one to three sentences>

   ## Ticket #N
   <copied from the ticket, word for word: Summary, Decided behaviour, Acceptance criteria
   (a checkbox each, ticked when met), and what stays unchanged>

   ## What changed
   <the changes, by area, with the main files; any reading you chose where the ticket was unclear>

   ## Breaking changes
   <changed flags, config keys, formats, exit codes or APIs, and the upgrade path; or "None">

   ## Tests
   <unit test counts and the new or changed tests; format, lint and vet results; or "no unit test gate is configured yet">

   Closes #N
   ```
   End it with the PR attribution line from the session's instructions.
8. **Hand over for review:**
   - Standalone: open the PR (git-workflow step 6) with that body, then `bash $B status N in-review` and tell the user: "PR #P is ready: run `/review-pr P`".
   - Orchestrated: report `READY_FOR_REVIEW` with a PR title and that body. The orchestrator opens the PR.

## Gate (orchestrated)

`GATE` means your ticket has the **merge turn**: no other ticket of this run merges until yours is merged or given up, so your gate result stays valid.

1. Work in the same worktree (`bash $W new <same branch>` reuses it). Rebase onto the latest `origin/MAIN_BRANCH` and push (git-workflow step 5), even if you rebased a short while ago. The gate runs the unit tests, so don't run them separately first, unless you had to resolve conflicts: then run those of the packages they touched.
2. Run `CI_LOCAL_COMMAND --post-status` on the pushed head (Start step 6). If a step fails, fix it, commit, push and run it again.
3. Report `READY_FOR_REVIEW` with the gate's result in `tests:`, and the whole `pr_body` with its Tests section updated. The review starts only now.

## Fix

You get the review's concerns (standalone: `bash $B pr N` gives the PR, then read its newest `review-pr` comment with `gh pr view P --repo REPO --comments`).

1. Work in the same worktree (`bash $W new <same branch>` reuses it).
2. Address **every blocking concern**. If one is wrong, don't change the code for it; give the reason in your reply. Take the non-blocking ones when they are cheap.
3. Rebase, test, commit, push (git-workflow steps 3–5), then run `CI_LOCAL_COMMAND --post-status` on the pushed head (Start step 6).
4. If a fix changes what the PR body says (what changed, breaking changes, tests), update the body too. Standalone: `gh pr edit P --repo REPO --body-file <scratchpad>/body.md`. Orchestrated: put the whole new body in `pr_body`.
5. Standalone: comment on the PR what you changed for each concern, then tell the user to run `/review-pr P` again. Orchestrated: report `READY_FOR_REVIEW` with a `fixes:` line for each concern. You keep the merge turn, so the gate runs in this phase, without another `GATE`.

`REBASE` (orchestrated) is the same without concerns: you have the merge turn, but `main` moved outside this run, so rebase, re-test, push, run `CI_LOCAL_COMMAND --post-status` and report `READY_FOR_REVIEW`.

## Finish

Standalone (`/do-ticket finish N`):
1. `P` from `bash $B pr N`. Its newest review-pr comment must say `verdict:PASS` with `sha:` equal to the PR head (`gh pr view P --repo REPO --json headRefOid,mergeable,mergeStateStatus`). Otherwise stop: it needs `/review-pr P` (again).
2. Not mergeable or behind `MAIN_BRANCH`? Do the `REBASE` steps, push, and ask for a new review instead of merging.
3. CI must be green on that head. Green means a `ci/local` status of `success` on the PR's current head sha: `gh pr checks P --repo REPO` lists `ci/local` as `pass`. Nothing else counts. "No checks reported", or no `ci/local` row, is **not** green: run `CI_LOCAL_COMMAND --post-status` in the worktree on that head, then check again. If `ci/local` is `fail`, don't merge: its description names the failed steps. Run `CI_LOCAL_COMMAND` to see them, fix them as in **Fix**, and ask for a new review.
4. Merge, then update the board:
   ```bash
   gh pr merge P --repo REPO --MERGE_METHOD --delete-branch     # e.g. --squash
   bash $B status N done
   bash $B promote N            # moves tickets this one unblocked into Ready
   ```
5. Remove the worktree from outside it: `bash $W remove <branch>`.
6. Tell the user: merged PR, ticket Done, tickets promoted to Ready (and those that stayed, with the reason `promote` printed).

Orchestrated: the orchestrator merges and updates the board. `CLEANUP` gives you the merged head sha: run `bash $W remove <branch> --merged <head sha>` from the main checkout's folder and report `CLEANED`. `--merged` keeps the script from calling GitHub. If it refuses, don't use `--force`: report `FAILED` with its output.

## Report (orchestrated)

Your final message for each phase is exactly this block, and nothing after it:
```
DO-TICKET REPORT
issue: #<N>
result: READY_FOR_REVIEW | BLOCKED | FAILED | CLEANED
branch: <type>/<N>-<desc>
worktree: <absolute path>
head: <full commit sha you pushed>
tests: <passed counts and new tests | "no unit test gate is configured yet" | what failed; the ci.sh step results and the ci/local state posted on head, or after Start: "the full gate has not run yet">
fixes: <one line per review concern: fixed how, or why not> (Fix only)
pr_title: <title>
pr_body:
<markdown: the PR body from Start step 7, with the ticket's requirements; the whole body again after a gate or fix that changes it>
notes: <what's missing for BLOCKED, the error for FAILED, anything the user must do>
```

## Hard rules

- Only Ready tickets, only with every blocker closed, only after you (or the orchestrator) hold the claim.
- Orchestrated: no GitHub API calls of any kind, except `CI_LOCAL_COMMAND --post-status` on your own pushed head, in the `GATE`, `FIX` and `REBASE` phases (when you have the merge turn), never in Start.
- Never merge without a review-pr `PASS` on the current head commit.
- Never touch another ticket's branch, worktree or card.
