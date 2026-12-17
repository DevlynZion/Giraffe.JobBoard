---
name: backlog-grooming
description: How to groom this repo's project board so every card is ready for an AI agent to pick up cold — clear scope, full context, concerns split out, dependencies linked, priority and size set, and the Ready column in pick-up order. Use when the user asks to groom, refine, triage, prioritise or clean up the backlog, board, tickets or issues, or to make cards "ready".
---

# Backlog Grooming

Turns rough board cards (often just a title) into tickets an agent can implement without asking anything. Agents that pick cards up follow **do-ticket** (by hand or through the **orchestrator**) and only take **Ready** cards whose blockers are closed, so grooming decides what gets worked on and in what order.

Repo, board and doc names come from `.claude/workflow.conf` (git-workflow → *Repo settings*); board commands use `board.sh` (git-workflow → *Scripts*):
```bash
B=".claude/skills/git-workflow/scripts/board.sh"
bash $B check
```

Grooming changes only GitHub (issues, labels, board fields, dependencies), so it needs no branch. If you change repo files along the way (e.g. this skill), follow git-workflow and use your own worktree. Other agents may be working cards while you groom: don't change the scope of an In progress or In review card without telling the user, and comment on the issue if you do.

## The flow

### 1. Survey the whole board first
```bash
bash $B list                     # status | #number | priority | size | title | type | item id
bash $B body <N or PVTI_ id>     # an issue's or draft card's text
```
- Include **draft cards** (`#draft`, type `DraftIssue`) and **In progress / In review** cards (new tickets may depend on them).
- Look for **duplicates**. Ask before closing one; a "duplicate" may be a mis-titled different ticket.

### 2. Research before asking
For each card, find the context in the repo so the user only gets asked real decisions:
- **`DESIGN_DOC`:** if the code already does what it says, the card is a **design change, not a bug**. Say so, and make the doc update part of the ticket. Check its open questions too; a card may answer one.
- **`TECH_STACK_DOC` and other `Document/` files:** they often already say how a feature must work.
- **The code:** the exact files, functions and data that change, what exists (and is half-built), what's missing, and behaviour that would surprise the implementer.
- **Missing foundations:** groundwork two cards share, or setup a card needs that doesn't exist yet, becomes its own prerequisite ticket (step 4).

Then give the user a one-table overview: each card, what you found, proposed priority.

### 3. One card at a time, decisions in plan mode
- Go in priority order (step 6). For each card that needs decisions, enter **plan mode** and ask with `AskUserQuestion`: up to 4 questions, a short note on how each option behaves, recommended option first with "(Recommended)". Typical: which reading of an ambiguous title, scope, edge cases, where inputs (data, files, credentials, designs) come from, this ticket or a new one.
- Don't ask what the code, the design doc or a sensible default answers.
- Write the finished ticket into the plan file, then `ExitPlanMode`. Apply it only after approval, then go to the next card.
- If the user answers with a correction or a question, address it before going on.

### 4. Concerns: this ticket or a new one?
- **Same ticket:** part of doing this card well (an edge case, a doc update, a test).
- **New ticket:** separate work, shared groundwork, or a different problem. Create it, add it, link it as a blocker:
  ```bash
  gh issue create --repo REPO --title "<title>" --body-file <scratchpad>/new.md --label enhancement
  bash $B add <issue-url>
  ```
- **Not designed yet** (a big idea with no rules): don't fake a spec. Park it as an issue with the `idea` label, a "not ready, don't pick up" note, the questions its design must answer, and no Priority or Size. Turn a draft card into an issue with `bash $B convert <PVTI_ id>`.

### 5. Write the ticket for an agent starting cold
Title: a clear statement of the outcome. Body sections:
- **Summary:** what and why, in two or three sentences. Say if it's a design change.
- **⛔ Blocked until** (only if blocked): blocker issues and any **user-supplied inputs**, with the exact path they'll land at, and "if missing, stop and ask".
- **Decided behaviour:** every decision as rules, with edge cases and what stays unchanged.
- **Where to change:** repo-relative paths and functions, helpers to reuse, tunables (starting values) and where they live.
- **Doc updates** that go in the same branch (`DESIGN_DOC` etc.).
- **Unit tests:** concrete cases, including a regression proof for bugs.
- **Acceptance criteria:** checkboxes, ending with "all unit tests green". For risky changes, note that a build should be checked (by the user, unless `TECH_STACK_DOC` says agents build).
- **Dependencies:** blocked by, blocks, related, and whether merge order matters.

Write the body to a scratchpad file and apply it with `gh issue edit N --repo REPO --title "…" --body-file <file>`. Refer to tickets by `#number`; create new tickets first so their numbers exist.

### 6. Label, prioritise, size
- **Label:** `bug` (the code does something the design doc says it shouldn't) or `enhancement` (new or changed behaviour); `idea` for parked ideas; `duplicate` when closing one. `needs-human` marks a ticket an agent gave up on (failed, or review concerns left after the last round): groom it again, remove the label and free it with `bash $B release N <token> ready` (token from `bash $B claims N`) to put it back in play. Use the repo's existing labels (`gh label list --repo REPO`) if they differ.
- **Priority** (`bash $B set N priority P1`): P0 = breaking bugs (crash, hang, wrong result, data loss); P1 = other bugs and rule changes; P2 = features, polish, infrastructure. Within a level, prerequisites first. If the board's options differ (`bash $B fields`), map these levels onto them.
- **Size** (`bash $B set N size M`): XS (config or a few lines), S (one rule plus tests), M (a few files, or one new screen, endpoint or command), L (a new subsystem across several layers), XL (split it).

### 7. Link dependencies natively
```bash
bash $B block <blocked> <blocker>
bash $B blockers <blocked>       # verify
```
Also list them in the body's *Dependencies* section.

### 8. Set the status
- **Ready** (`bash $B status N ready`): fully specified, no open blockers, no missing inputs.
- **Backlog:** blocked, missing an input, not groomed, or a parked idea. Say in the ticket why it's waiting.
- Never set In progress / In review / Done while grooming; those belong to do-ticket and the orchestrator. When a ticket is Done, `board.sh promote` moves the tickets it unblocked into Ready, but only groomed ones (Priority and Size set, no `idea` or `needs-human` label), so grooming still decides what is Ready.

### 9. Order the Ready column
Agents take the **top** Ready card. Order by priority, then prerequisites first, then smaller size:
```bash
bash $B order 12 7 9             # these cards go to the top, in this order
```

### 10. Wrap up
Show the final board (Ready in order, then Backlog with why each waits), new tickets, anything closed, and **actions only the user can take** (e.g. "add the sample data to `<path>`", "create the API key", "approve the design spike").

## Re-grooming
Start with cards that changed state. If a **Backlog card's blockers are all closed** and its inputs exist, re-check that its "Where to change" still matches the code (merged work may have renamed things), then move it to Ready and re-order. Look for new untriaged cards too.

## Environment notes
- Don't assume Python or Node. Use `gh --jq` (or PowerShell `ConvertFrom-Json`).
- To pull a ticket body out of a plan file, `awk` between the ```` ```markdown ```` fence and its closing fence. Keep each fence on its own line.
