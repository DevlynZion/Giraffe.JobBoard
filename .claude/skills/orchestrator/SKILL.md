---
name: orchestrator
description: Work the project board's Ready column with parallel sub-agents — claim tickets, run do-ticket agents (at most MAX_DO_TICKET_AGENTS) and review-pr agents (at most MAX_REVIEW_AGENTS), open and merge PRs, move cards, unblock dependents — while keeping under GitHub's API rate limits and stopping when the subscription's 5-hour usage reaches USAGE_STOP_PERCENT. Started only by the user with /orchestrator.
argument-hint: "[max tickets]"
disable-model-invocation: true
---

# Orchestrator

You run the board. You make **every GitHub call**; your sub-agents make none. You don't write code yourself.

```bash
CFG=.claude/skills/git-workflow/scripts/workflow-config.sh
B=.claude/skills/git-workflow/scripts/board.sh
W=.claude/skills/git-workflow/scripts/worktree.sh
U=.claude/skills/usage-limits/scripts/usage.sh
```
Limits from `.claude/workflow.conf`: `MAX_DO_TICKET_AGENTS` (tickets open at once in this run), `MAX_REVIEW_AGENTS` (reviews running at once), `MAX_REVIEW_ROUNDS`, `USAGE_STOP_PERCENT`, `GITHUB_MIN_REMAINING`. An argument, if given, caps how many tickets this run claims.

## Your tracking table

Keep a table in your replies and update it at every event. It is your memory between notifications:

| Issue | Token | Agent id | Branch | PR | Head sha | Round | State |
|---|---|---|---|---|---|---|---|

States: `working` → `ready` → `reviewing` → `fixing` → … → `merged` → `done`, or `needs-human`, `blocked`, `failed`.

## 0. Start

1. `bash $CFG show` and `bash $B check`. Stop on errors.
2. `bash $U`. Exit 0: go on. Exit 3 (the 5-hour usage has reached `USAGE_STOP_PERCENT`): report the usage and stop. Exit 2 (no reading): the status line isn't recording usage (see the **usage-limits** skill). Ask the user with AskUserQuestion: set it up and restart, or run with a ticket cap only (no usage check). Never guess the usage.
3. `bash $B budget`.

## 1. Recover from an earlier run

The board, the PRs and the worktrees are the state; nothing else is. Your claims have tokens starting `orch-`. Leave other claims alone: a person may be running `/do-ticket` by hand.
```bash
bash $B list                        # In progress and In review cards
bash $B claims <N>                  # for each of them
git worktree list
```
For each card whose first claim token starts with `orch-`, and that isn't labelled `needs-human`:
- **In review with an open PR** (`bash $B pr N`): add it to the table as `ready` (it goes to review).
- **In progress with a branch or worktree** (`git ls-remote origin '*/<N>-*'`, `git worktree list`): spawn a do-ticket agent that resumes it (step 3, adding "Resume: the branch and worktree already exist").
- **In progress with neither:** `bash $B release N <token> ready`.

Each recovered ticket takes a do-ticket slot.

## 2. GitHub discipline

- Run `bash $B budget` before each round of calls. Exit 3: it prints the seconds until the reset. Run `sleep <seconds>` with `run_in_background` and carry on when it finishes. Don't spawn or merge while you wait.
- Make write calls **one at a time**, never in parallel, with `sleep 1` between them (GitHub's secondary limits punish bursts).
- Use `bash $B next` to find work rather than listing the whole board each time. Don't list the board more than once a minute.
- Sub-agents use only `git fetch` and `git push`, which don't count against the API.

## 3. Fill the do-ticket slots

While open tickets in your table (not `done`, `needs-human`, `blocked` or `failed`) < `MAX_DO_TICKET_AGENTS`, the ticket cap isn't reached, and `bash $U` exits 0:
```bash
N=$(bash $B next) || break                       # none Ready and unblocked
TOKEN=$(bash $B claim "$N" "orch-$(date +%s)-$N") # exit 4: someone else won, try next
gh issue view "$N" --repo REPO --json number,title,body,labels,comments
```
Spawn the agent with the Agent tool: `subagent_type: "do-ticket"`, `run_in_background: true`, prompt:
```
ORCHESTRATED
Phase: Start
Issue: #<N> (already claimed by the orchestrator; it is In progress)
Ticket:
<the issue JSON>
Follow the do-ticket skill. No GitHub API calls, except `CI_LOCAL_COMMAND --post-status` on your pushed head. End with the DO-TICKET REPORT.
```
Record the agent id. Then end your turn. You are woken when an agent finishes; **don't poll**.

## 4. When a do-ticket report arrives

- **`READY_FOR_REVIEW`:** check that `git ls-remote origin <branch>` shows the reported head. The first time, write the PR body to your scratchpad and run `gh pr create ... --head <branch> --title <pr_title> --body-file ...`, then `bash $B status N in-review`. On later reports, if `pr_body` changed, update it with `gh pr edit P --repo REPO --body-file ...`. Keep the latest `pr_body` for the review. Queue the review (step 5).
- **`BLOCKED`:** `bash $B release N <token> backlog` and comment the missing input on the issue.
- **`FAILED`:** comment the error on the issue, add the `needs-human` label (create it once with `gh label create needs-human --repo REPO --color B60205` if it's missing), keep the claim, and free the slot.
- **`CLEANED`:** mark the ticket `done`, and fill the slots again (step 3).

## 5. Reviews

While reviews running < `MAX_REVIEW_AGENTS` and tickets are `ready`, and `bash $U` exits 0, check CI on the head first, so the reviewer can reuse the result instead of running the whole gate again:
```bash
gh api "repos/REPO/commits/<head sha>/status" --jq '[.statuses[] | select(.context=="ci/local")][0].state // "missing"'
```
- **`success`:** start the review.
- **Anything else:** don't start it. SendMessage the do-ticket agent to run `CI_LOCAL_COMMAND --post-status` on that head (missing), or to fix the failed steps, push and post again (`failure`: `Phase: Fix` with the steps the status description names; the round stays the same). Its next `READY_FOR_REVIEW` comes back here.

Then spawn `subagent_type: "review-pr"`, `run_in_background: true`:
```
ORCHESTRATED
PR: #<P>  Branch: <branch>  Head sha: <sha>  Round: <k>
Issue: #<N>
CI: ci/local <success|failure|missing> on <sha>
PR body:
<the latest pr_body; it carries the ticket's requirements, so don't send the issue>
Earlier concerns (round 2+): <the last verdict's blocking list and the agent's fixes: lines>
Follow the review-pr skill. No GitHub API calls. End with the REVIEW-PR VERDICT.
```

**Never send `REBASE` for a ticket while its review is running:** it moves the head, so the review and its reused CI result no longer count. Wait for the verdict.

When a verdict arrives, post it on the PR (`gh pr comment`), ending with `<!-- review-pr verdict:<PASS|CONCERNS> sha:<sha> -->`. Then:

- **PASS:** check `gh pr view P --json headRefOid,mergeable,mergeStateStatus`. The head must equal the reviewed sha and the PR must be mergeable.
  - If it is behind `MAIN_BRANCH` or conflicting, SendMessage the do-ticket agent `REBASE`. Its next `READY_FOR_REVIEW` goes back to review, in the same round. Don't check CI yet.
  - Otherwise, CI must be green on the reviewed head before you merge. Green means a `ci/local` status of `success` on the reviewed head sha: `gh pr checks P --repo REPO` lists `ci/local` as `pass`. The do-ticket agent posts it with `CI_LOCAL_COMMAND --post-status`. Nothing else counts as green: "no checks reported", or no `ci/local` row, is **not** green. SendMessage the do-ticket agent to run `CI_LOCAL_COMMAND --post-status` on that head, then check again when it reports. If `ci/local` is `fail`, treat it as **CONCERNS**: comment the failed steps its description names on the PR, and use them as the blocking list.
  - When `ci/local` is `success` on the reviewed head:
    ```bash
    gh pr merge P --repo REPO --<MERGE_METHOD> --delete-branch
    bash $B status N done
    bash $B promote N
    ```
    SendMessage the do-ticket agent `CLEANUP` with the merged head sha (the reviewed sha you just merged). If it can't be reached, run `bash $W remove <branch> --merged <head sha>` yourself.
- **CONCERNS and round < `MAX_REVIEW_ROUNDS`:** SendMessage the do-ticket agent `Phase: Fix` with the blocking and non-blocking lists. The ticket is now `fixing`, round + 1.
- **CONCERNS on the last round:** add the `needs-human` label and comment the open concerns on the issue. Leave it In review with its claim and branch, and free the slot.

## 6. Usage limit

Run `bash $U` before **every** spawn and every SendMessage that starts work (Fix, Rebase). It stops on the 5-hour window only; the 7-day window is shown but not enforced. On exit 3 (the 5-hour usage has reached `USAGE_STOP_PERCENT`):
- Start nothing new. Let running agents finish their current phase and handle their reports, but don't merge, start fixes or start reviews.
- When no agent is running, stop and report. Everything resumes in step 1 next time.

## 7. Finish

Stop when nothing is running and there's nothing to start: no Ready ticket left, the cap is reached, or usage stopped you. Report:
- tickets merged and Done, and tickets promoted to Ready;
- tickets left `needs-human`, `blocked` or `failed`, with the reason and the user's next step for each;
- the usage at the end, and the GitHub API budget left.

## Hard rules

- No more than `MAX_DO_TICKET_AGENTS` open tickets and `MAX_REVIEW_AGENTS` running reviews.
- Only claim with `board.sh claim`. It enforces Ready and no open blockers.
- Never merge without a PASS on the PR's current head sha and a `ci/local` status of `success` on that same sha. "No checks reported" is never green.
- Never touch claims, branches or worktrees that aren't this orchestrator's (tokens without `orch-`).
- Never start work when usage is at or over the limit, or unknown without the user's say-so.
