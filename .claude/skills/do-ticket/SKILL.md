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

- **Orchestrated:** your instructions start with `ORCHESTRATED`. The orchestrator already claimed the ticket and gave you its text. **Make no GitHub API calls**: no `gh`, no `board.sh`, no PRs, no comments, no labels. Plain `git fetch` and `git push` are fine. End every phase with the **report** below as your final message, then stop and wait; the orchestrator resumes you with `FIX`, `REBASE` or `CLEANUP`.
- **Standalone:** the user ran `/do-ticket ...`. You make the GitHub calls yourself with `board.sh` and `gh`, one at a time, and run `bash $B budget` first (exit 3 means wait the printed seconds).

The argument picks the phase: none or an issue number → **Start**; `fix <N>` → **Fix**; `finish <N>` → **Finish**. Orchestrated messages name the phase.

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
5. **Check yourself before review**, against the same list review-pr uses: each acceptance criterion met; tests pass (or "no gate configured yet"); no comments in changed source files except one package doc comment in a `doc.go`; changed docs match the code; no secrets, debug output or stray files.
6. **Rebase, test, push** (git-workflow step 5).
7. **Hand over for review:**
   - Standalone: open the PR (git-workflow step 6) with `Closes #N` in the body, then `bash $B status N in-review` and tell the user: "PR #P is ready: run `/review-pr P`".
   - Orchestrated: report `READY_FOR_REVIEW` with a PR title and body. The orchestrator opens the PR.

## Fix

You get the review's concerns (standalone: `bash $B pr N` gives the PR, then read its newest `review-pr` comment with `gh pr view P --repo REPO --comments`).

1. Work in the same worktree (`bash $W new <same branch>` reuses it).
2. Address **every blocking concern**. If one is wrong, don't change the code for it; give the reason in your reply. Take the non-blocking ones when they are cheap.
3. Rebase, test, commit, push (git-workflow steps 3–5).
4. Standalone: comment on the PR what you changed for each concern, then tell the user to run `/review-pr P` again. Orchestrated: report `READY_FOR_REVIEW` with a `fixes:` line for each concern.

`REBASE` (orchestrated) is the same without concerns: `main` moved, so rebase, re-test, push and report `READY_FOR_REVIEW`.

## Finish

Standalone (`/do-ticket finish N`):
1. `P` from `bash $B pr N`. Its newest review-pr comment must say `verdict:PASS` with `sha:` equal to the PR head (`gh pr view P --repo REPO --json headRefOid,mergeable,mergeStateStatus`). Otherwise stop: it needs `/review-pr P` (again).
2. Not mergeable or behind `MAIN_BRANCH`? Do the `REBASE` steps, push, and ask for a new review instead of merging.
3. Merge, then update the board:
   ```bash
   gh pr merge P --repo REPO --MERGE_METHOD --delete-branch     # e.g. --squash
   bash $B status N done
   bash $B promote N            # moves tickets this one unblocked into Ready
   ```
4. Remove the worktree from outside it: `bash $W remove <branch>`.
5. Tell the user: merged PR, ticket Done, tickets promoted to Ready (and those that stayed, with the reason `promote` printed).

Orchestrated: the orchestrator merges and updates the board. On `CLEANUP`, run `bash $W remove <branch>` from the main checkout's folder and report `CLEANED`.

## Report (orchestrated)

Your final message for each phase is exactly this block, and nothing after it:
```
DO-TICKET REPORT
issue: #<N>
result: READY_FOR_REVIEW | BLOCKED | FAILED | CLEANED
branch: <type>/<N>-<desc>
worktree: <absolute path>
head: <full commit sha you pushed>
tests: <passed counts and new tests | "no unit test gate is configured yet" | what failed>
fixes: <one line per review concern: fixed how, or why not> (Fix only)
pr_title: <title>
pr_body:
<markdown: what changed, tests, assumptions, "Closes #N">
notes: <what's missing for BLOCKED, the error for FAILED, anything the user must do>
```

## Hard rules

- Only Ready tickets, only with every blocker closed, only after you (or the orchestrator) hold the claim.
- Orchestrated: no GitHub API calls of any kind.
- Never merge without a review-pr `PASS` on the current head commit.
- Never touch another ticket's branch, worktree or card.
