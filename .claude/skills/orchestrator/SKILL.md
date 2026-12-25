---
name: orchestrator
description: Work the project board's Ready column with parallel sub-agents — claim tickets, run do-ticket agents (at most MAX_DO_TICKET_AGENTS) and review-pr agents (at most MAX_REVIEW_AGENTS), open and merge PRs, move cards, unblock dependents — while keeping under GitHub's API rate limits and, when the subscription's 5-hour usage reaches USAGE_STOP_PERCENT, claiming nothing new, finishing the open tickets through review and merge, and offering to schedule a new run after the reset. Started only by the user with /orchestrator.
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
S=.claude/skills/orchestrator/schedule.ps1
```
Limits from `.claude/workflow.conf`: `MAX_DO_TICKET_AGENTS` (tickets open at once in this run), `MAX_REVIEW_AGENTS` (reviews running at once), `MAX_REVIEW_ROUNDS`, `USAGE_STOP_PERCENT`, `GITHUB_MIN_REMAINING`. An argument, if given, caps how many tickets this run claims; recovered tickets (step 1) don't count. `0` claims none and only finishes the recovered ones. Without an argument there is no cap.

## Your tracking table

Keep a table in your replies and update it at every event. It is your memory between notifications:

| Issue | Token | Agent id | Branch | PR | Head sha | Round | State |
|---|---|---|---|---|---|---|---|

States: `working` → `waiting` → `gating` → `ready` → `reviewing` → `fixing` → … → `merged` → `done`, or `needs-human`, `blocked`, `failed`.
- `waiting`: implemented and pushed, but it doesn't have the merge turn (step 4), and the full gate has not run.
- `gating`: it has the turn, and its agent is rebasing and running the gate. From here until `merged` it keeps the turn, so at most one ticket is `gating`, `ready`, `reviewing` or `fixing`. Mark it in the table.

## 0. Start

1. `bash $CFG show` and `bash $B check`. Stop on errors.
2. `bash $U`. Exit 0: go on. Exit 3 (the 5-hour usage has reached `USAGE_STOP_PERCENT`): report the usage, offer to schedule a run (step 8) and stop. Exit 2 (no reading, or an old one): the status line records usage only after this session's first reply, so run `sleep 15` and `bash $U` once more. Still 2: the status line isn't recording usage (see the **usage-limits** skill). Ask the user with AskUserQuestion: set it up and restart, or run with a ticket cap only (no usage check). Never guess the usage.
3. `bash $B budget`.
4. On Windows, clear any scheduled run, so a second orchestrator doesn't start beside this one: `powershell.exe -NoProfile -ExecutionPolicy Bypass -File $S Remove`.

## 1. Recover from an earlier run

The board, the PRs and the worktrees are the state; nothing else is. Your claims have tokens starting `orch-`. Leave other claims alone: a person may be running `/do-ticket` by hand.
```bash
bash $B list                        # In progress and In review cards
bash $B claims <N>                  # for each of them
git worktree list
```
For each card whose first claim token starts with `orch-`, and that isn't labelled `needs-human`:
- **In review with an open PR** (`bash $B pr N`): add it to the table as `waiting`, and keep the body from `gh pr view P --repo REPO --json body` as its `pr_body`.
- **In progress with a branch or worktree** (`git ls-remote origin '*/<N>-*'`, `git worktree list`): spawn a do-ticket agent that resumes it (step 3, adding "Resume: the branch and worktree already exist").
- **In progress with neither:** `bash $B release N <token> ready`.

Each recovered ticket takes a do-ticket slot. When all are in the table, give the merge turn as in step 4. If several are `waiting`, one whose head has a `ci/local` status (step 5's command) goes first: it had the turn in the earlier run.

## 2. GitHub discipline

- Run `bash $B budget` before each round of calls. Exit 3: it prints the seconds until the reset. Run `sleep <seconds>` with `run_in_background` and carry on when it finishes. Don't spawn or merge while you wait.
- Make write calls **one at a time**, never in parallel, with `sleep 1` between them (GitHub's secondary limits punish bursts).
- Use `bash $B next` to find work rather than listing the whole board each time. Don't list the board more than once a minute.
- Sub-agents use only `git fetch` and `git push`, which don't count against the API.

## 3. Fill the do-ticket slots

While open tickets in your table (not `done`, `needs-human`, `blocked` or `failed`) < `MAX_DO_TICKET_AGENTS`, the ticket cap isn't reached, you aren't draining (step 6), and `bash $U` exits 0 (on exit 3, start draining; on exit 2, see step 6):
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
Follow the do-ticket skill. Don't run `CI_LOCAL_COMMAND` in this phase: push, report, and wait for `GATE`. No GitHub API calls, except `CI_LOCAL_COMMAND --post-status` on your pushed head from `GATE` on. End with the DO-TICKET REPORT.
```
Record the agent id. Then end your turn. You are woken when an agent finishes; **don't poll**.

## 4. When a do-ticket report arrives

- **`READY_FOR_REVIEW`:** check that `git ls-remote origin <branch>` shows the reported head. The first time, write the PR body to your scratchpad and run `gh pr create ... --head <branch> --title <pr_title> --body-file ...`, then `bash $B status N in-review`. On later reports, if `pr_body` changed, update it with `gh pr edit P --repo REPO --body-file ...`. Keep the latest `pr_body` for the review. If the ticket has the merge turn, it is now `ready`: queue the review (step 5). If not, it is `waiting`: give the turn if it is free (below).
- **`BLOCKED`:** `bash $B release N <token> backlog` and comment the missing input on the issue.
- **`FAILED`** (but not because the usage limit cut the agent off; see step 6)**:** comment the error on the issue, add the `needs-human` label (create it once with `gh label create needs-human --repo REPO --color B60205` if it's missing), keep the claim, and free the slot and, if it had it, the merge turn.
- **`CLEANED`:** mark the ticket `done`, and fill the slots again (step 3).

### The merge turn

The full gate runs only for the ticket that is next to merge, because a merge voids the gate result of every other open ticket. **At most one ticket has the turn**, and you merge no other ticket meanwhile.

- **Give it** whenever it is free and a ticket is `waiting`: to the one that has waited longest. SendMessage its do-ticket agent `GATE`; the ticket is now `gating`. A ticket that becomes `waiting` while the turn is free gets it at once, so a ticket that is open alone never waits.
- **It stays** with that ticket through its gate, review, fixes and rebases.
- **It is free again** when the ticket is `merged`, `needs-human`, `blocked` or `failed`. Give it to the next one straight away; after a merge, once the board is updated (step 5).
- **Already gated** (a recovered ticket): if `ci/local` is `success` on its head and that head contains the latest `MAIN_BRANCH` (`git fetch origin && git merge-base --is-ancestor origin/MAIN_BRANCH <head sha>`), it has the turn but needs no `GATE`: make it `ready`.
- **No agent to message** (a recovered ticket): whenever a step says to SendMessage its do-ticket agent `GATE`, `REBASE` or `Phase: Fix`, spawn one as in step 3, but with this prompt, because step 3's forbids the gate:
  ```
  ORCHESTRATED
  Phase: <GATE | REBASE | Fix>
  Issue: #<N> (already claimed by the orchestrator; it is In review)  PR: #<P>
  Resume: the branch <branch> already exists, and maybe its worktree.
  PR body:
  <the latest pr_body; it carries the ticket's requirements>
  Concerns (Fix only): <the blocking and non-blocking lists>
  Follow the do-ticket skill. You have the merge turn: run `CI_LOCAL_COMMAND --post-status` on your pushed head in this phase. No other GitHub API calls. End with the DO-TICKET REPORT.
  ```

## 5. Reviews

Only the ticket with the merge turn is reviewed, after its gate. When it is `ready` and reviews running < `MAX_REVIEW_AGENTS`, check CI on the head first, so the reviewer can reuse the result instead of running the whole gate again:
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
  - If it is behind `MAIN_BRANCH` or conflicting, SendMessage the do-ticket agent `REBASE` (something outside this run moved `MAIN_BRANCH`; the ticket keeps the turn). Its next `READY_FOR_REVIEW` goes back to review, in the same round. Don't check CI yet.
  - Otherwise, CI must be green on the reviewed head before you merge. Green means a `ci/local` status of `success` on the reviewed head sha: `gh pr checks P --repo REPO` lists `ci/local` as `pass`. The do-ticket agent posts it with `CI_LOCAL_COMMAND --post-status`. Nothing else counts as green: "no checks reported", or no `ci/local` row, is **not** green. SendMessage the do-ticket agent to run `CI_LOCAL_COMMAND --post-status` on that head, then check again when it reports. If `ci/local` is `fail`, treat it as **CONCERNS**: comment the failed steps its description names on the PR, and use them as the blocking list.
  - When `ci/local` is `success` on the reviewed head:
    ```bash
    gh pr merge P --repo REPO --<MERGE_METHOD> --delete-branch
    bash $B status N done
    bash $B promote N
    ```
    SendMessage the do-ticket agent `CLEANUP` with the merged head sha (the reviewed sha you just merged). If it can't be reached, run `bash $W remove <branch> --merged <head sha>` yourself. The ticket is `merged`: give the turn to the next `waiting` ticket (step 4).
- **CONCERNS and round < `MAX_REVIEW_ROUNDS`:** SendMessage the do-ticket agent `Phase: Fix` with the blocking and non-blocking lists. The ticket is now `fixing`, round + 1, and keeps the merge turn.
- **CONCERNS on the last round:** add the `needs-human` label and comment the open concerns on the issue. Leave it In review with its claim and branch, and free the slot and the merge turn.

## 6. Usage limit: drain, then stop

Run `bash $U` before **every claim**, and each time an agent reports. It stops on the 5-hour window only; the 7-day window is shown but not enforced. On exit 3 (the 5-hour usage has reached `USAGE_STOP_PERCENT`), start **draining**: tell the user, and note the `resets=` value it prints for step 8.

- **Claim nothing new**, whatever is Ready. Draining lasts until this run ends, even if the window resets meanwhile.
- **Finish every ticket already open** in your table. Merge turns, CI runs, reviews, fixes, rebases, merges and cleanups all go on as in steps 4 and 5, with the same gates and `MAX_REVIEW_ROUNDS`. The usage check never holds these back; the 20% or so left is for them.
- When every open ticket is `done`, `needs-human`, `blocked` or `failed`, go to step 7.

**Exit 2 in the middle of a run** usually means the reading went stale while you waited for agents. Your reply refreshes it, so run `sleep 15` and `bash $U` once more, and act on that result. If it is still 2:
- The user chose in step 0 to run on a ticket cap without the usage check: go on claiming up to the cap.
- Otherwise claim nothing yet, carry on with the open tickets, and check again at the next agent report. When no ticket is open and it is still 2, don't sit idle: ask the user as in step 0.

**If the limit itself is hit** (an agent stops with a usage limit error), the ticket hasn't failed: don't label it `needs-human` or release it. Leave its card, claim, branch and worktree as they are, start nothing more, and go to step 7. The next run picks it up in step 1.

## 7. Finish

Stop when nothing is running and there's nothing to start: no Ready ticket left, the cap is reached, or you have finished draining. Report:
- tickets merged and Done, and tickets promoted to Ready;
- tickets left `needs-human`, `blocked` or `failed`, with the reason and the user's next step for each;
- tickets left open because the usage limit was hit, which the next run resumes;
- the usage at the end, and the GitHub API budget left.

If usage stopped the run, go on to step 8.

## 8. Offer the next run

Only when usage stopped you, and there is work left: a Ready ticket (`bash $B next`), or an open ticket to resume. If a ticket cap was given and is used up, Ready tickets don't count: only offer a run if there are open tickets to resume, and pass `-MaxTickets 0` so it claims none.

If the user already said how to schedule the next run, do that and don't ask again. Otherwise ask with AskUserQuestion, two questions in one call. First, whether to start a new orchestrator in a new session when the 5-hour window resets. Give the local reset time (`date -d @<resets>`) and what is left to do. Options:
- **Schedule it:** the new session uses the user's default permission mode, and may wait for them at a permission prompt.
- **Schedule it in auto mode:** it adds `-PermissionMode auto`, so it can run while they are away.
- **Don't schedule:** they run `/orchestrator` themselves.

Second, whether to make it a Remote Control session, which works with or without auto mode. Options:
- **No Remote Control:** they follow it in the window on this computer.
- **Remote Control:** it adds `-RemoteControl`, so they can also follow and answer it from claude.ai/code or the mobile app.

Never schedule unless the user chose it, here or earlier. Then, on Windows:
```bash
powershell.exe -NoProfile -ExecutionPolicy Bypass -File $S Add -ResetsAt <resets> [-MaxTickets <what is left of the cap, 0 included>] [-PermissionMode auto] [-RemoteControl]
```
Leave `-MaxTickets` out only when this run had no cap. Pass the `resets=` value you noted when usage stopped you: after a reset, the recorded reading already names the next one. It registers a one-time Windows task that opens a new Claude Code window in the main checkout 2 minutes after the reset (or 2 minutes from now, if that has passed). The task first runs `git pull --ff-only` there, so the run uses the latest skills and config; it skips the pull with a warning if the checkout isn't on `MAIN_BRANCH`, has uncommitted changes, or the pull fails. Tell the user the time it prints, that they must stay signed in to Windows, and that `schedule.ps1 Remove` or starting `/orchestrator` earlier cancels it.

On other systems, or if it fails, say so and give the user the time and the command to run: `claude "/orchestrator"`, with what is left of the cap if there was one (`claude "/orchestrator 0"`). Don't use CronCreate instead: it only fires inside this session.

## Hard rules

- No more than `MAX_DO_TICKET_AGENTS` open tickets and `MAX_REVIEW_AGENTS` running reviews.
- One merge turn at a time. Only the ticket that has it runs the full gate, is reviewed and is merged.
- Only claim with `board.sh claim`. It enforces Ready and no open blockers.
- Never merge without a PASS on the PR's current head sha and a `ci/local` status of `success` on that same sha. "No checks reported" is never green.
- Never touch claims, branches or worktrees that aren't this orchestrator's (tokens without `orch-`).
- Never claim a ticket when usage is at or over the limit, or unknown without the user's say-so. Always finish the tickets already open.
- Never schedule another run unless the user chose it, in step 8 or earlier.
