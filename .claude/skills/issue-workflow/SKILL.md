---
name: issue-workflow
description: How to pick up and finish a GitHub issue from this repo's project board, from card to merged PR, keeping the card's status in sync. Only Ready cards whose blockers are closed are worked on. Use when the user asks to pick up, work on, handle or continue an issue or card (e.g. "pick up #14", "take the next card"), to open the PR for one, to address PR review comments on one, or to close one out after merge.
---

# Issue Workflow

Takes one issue from the project board to a merged PR. All git steps follow the **git-workflow** skill; load it too. This skill adds the board, the issue conversation and the review loop around it.

## The board

The repo, board and field names come from `.claude/workflow.conf` (see git-workflow → *Repo settings*). `board.sh` looks the field and option IDs up by name, so use it rather than raw IDs:
```bash
B=".claude/skills/issue-workflow/scripts/board.sh"
bash $B check                    # once per session: the config matches the board
bash $B list                     # cards not Done, in board order, with item ids
bash $B show N                   # status | priority | size
bash $B status N in-progress     # backlog | ready | in-progress | in-review | done
bash $B set N size S             # priority / size / any single-select field
```
If `gh` reports a missing `project` scope, ask the user to run `! gh auth refresh -s project`, and keep working on the code meanwhile. If `check` fails, fix the names in the config (`bash $B fields` lists the board's).

**Card status rule:** start → **in-progress**; PR opened → **in-review**; PR merged → **done**. The board may move a card to Done by itself when the issue closes, so check before you set it.

## The flow

### 1. Pick up the card (Ready only, blockers closed)
- **Only work on Ready cards.** A Backlog card hasn't been groomed, is blocked, or is a parked idea (`idea` label). Don't start it, even if the user names it. Tell them why it's waiting (from its body) and offer to groom it with **backlog-grooming**. Cards already In progress or In review are fine to continue.
- **Check its dependencies:** `bash $B blockers N`. Every blocker must be closed and its PR merged. Also read the body's *Blocked until* / *Dependencies* sections for unlinked blockers and **inputs the user must supply** (e.g. files at a given path), and check they exist. If anything is open or missing, stop, say what it's waiting on, and suggest another Ready card.
- No number given? Take the **top Ready card whose blockers are all closed** (the column is kept in pick-up order) and confirm with the user.
- Read the issue and comments: `gh issue view N --repo REPO --json title,body,comments,labels`.
- Check In progress / In review cards for overlap (same files, or listed as related). Mention it and note the merge order on the issue.
- **Claim it**, since other agents may pick at the same time. Re-read its status right before; if it's no longer Ready, pick the next card. Then at once: `status N in-progress`, `gh issue edit N --add-assignee @me`, set a Size if it has none, and comment `Picked up — branch <type>/<short-desc>`. Agents may share one GitHub account, so the status and that comment tell them apart. Never take an In progress card unless the user asks you to continue it.

### 2. Understand it before you change anything
- Find the cause in the code, not just the symptom. Check `DESIGN_DOC`: if the code already does what it says, the report is a design change, not a bug. Tell the user.
- When a short or ambiguous request has readings that behave differently, ask with `AskUserQuestion`: a short note per option on how it behaves, recommended option first. Batch the questions (tuning values, scope, auth fixes).
- Don't ask what the code or a sensible default answers.

### 3. Post the plan on the issue
Comment the cause and the agreed plan, including starting values to tune later. The thread should explain *why* to someone who never saw the chat.

### 4. Implement (git-workflow steps 1–4)
- Your own worktree on a new branch off `origin/MAIN_BRANCH`. Never work in the main checkout.
- Match the surrounding code: naming, comment density, where tunables and config values live.
- When a new feature is off, existing behaviour stays identical. Say so in the code and test it.
- When a design rule changes, update `DESIGN_DOC` (and any constants table) in the same branch.
- Every new rule gets a unit test. For a bug, write a regression unit test and **prove it fails on the old code** (`UNIT_TEST_ONE`), then restore. Report the failure message.

### 5. Run the unit tests
Run `UNIT_TEST_COMMAND` against your worktree, exactly as in git-workflow step 4. No release builds, packaging or deploys unless `TECH_STACK_DOC` says so. If a reviewer asks for a build check, say the user covers it. If a change could affect a build, say so in the issue comment and PR body.

### 6. Push and hand over for testing
Commit, push, and comment the result on the issue (branch, unit test counts). Tell the user the branch and worktree path and how to try it (git-workflow step 5). **Wait for the user to test before opening a PR.**

### 7. Feedback and other problems found along the way
- A follow-up on **the same issue** goes on the same branch, as a new commit and issue comment.
- **Another problem** (a different bug, a rule gap, a clean-up) gets **its own issue for another agent**. Don't fix it here or fold it into this branch. Check the board first, since it may already exist. Otherwise:
  ```bash
  gh issue create --repo REPO --title "<short problem statement>" --body-file <scratchpad>/issue.md
  bash $B add <issue-url>              # lands in the default column
  bash $B block <blocked> <blocker>    # only if one must land first
  ```
  Write it for an agent starting cold: what you saw and how to reproduce it, the cause if found (file and function), the relevant `DESIGN_DOC` rule, a suggested fix or the open questions, how it relates to this issue (merge order?), and a link back. Leave it in **Backlog** so the user decides when it's Ready. Tell the user its number and mention it on the current issue.

### 8. Open the PR (only when the user says to)
```bash
gh pr create --repo REPO --base MAIN_BRANCH --head <branch> --title "<summary> (#N)" --body-file <scratchpad>/body.md
```
Body: `Closes #N`; **What changed** (cause, fix, tunables); **Testing** (unit test counts, new tests, "tested by the user", builds made or not); **Defaults taken**. Call out any commits from the user on the branch. End with the attribution line from the session's instructions.

Then `status N in-review` and comment the PR link on the issue. **Don't add the PR to the board**: it creates a duplicate card, and the issue card already links it.

### 9. Review comments
- Read everything: `gh pr view P --repo REPO --json comments,reviews` and `gh api repos/REPO/pulls/P/comments`.
- The user often answers some points in a comment ("1. fine for now, 3. do it"). Follow those, and handle every point they didn't answer: fix it, or explain with evidence why no change is needed.
- Check that a suggested fix pays off before doing it the suggested way.
- Re-run the unit tests, push, reply point by point (decision, fix and commit, or reasoning), and update the PR body's Testing section.

### 10. After merge
Confirm with `gh pr view P --repo REPO --json state,mergedAt`. Make sure the card is Done. Remove your worktree and local branch (git-workflow step 7).

List what this issue was blocking: `bash $B blocking N`. For each one whose blockers are now all closed, tell the user it can move to Ready. Don't move it yourself; that re-check is part of grooming (backlog-grooming → *Re-grooming*).

## Handing off to a new session
Give the user a paste-ready prompt with: the issue, branch, worktree path and last commit hash; cause, fix and test status; what's left, the card's status and item id; related PRs/branches and merge order; new issues created; and the notes from this skill that apply.

## Environment notes
- Don't assume Python or Node. Parse JSON with `gh --jq` (or PowerShell `ConvertFrom-Json` on Windows).
- Git Bash `sed` on Windows: match on LF; check `.gitattributes` for the repo's line endings.
