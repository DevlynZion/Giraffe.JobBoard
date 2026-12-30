# Giraffe.JobBoard — Design

> **Audience:** AI agents and humans who will build Giraffe.JobBoard.
> **Scope:** Defines the purpose, concepts, features, rules and expected behaviour of Giraffe.JobBoard, including how it is installed and linked to a repository. This is a standalone product design specification and does not prescribe implementation technologies.
> **Related:** [Tech-Stack.md](Tech-Stack.md) · [Target-Platforms.md](Target-Platforms.md) · [Architecture.md](Architecture.md) · [Database-Design.md](Database-Design.md)

---

## 1. Purpose

Giraffe.JobBoard is a self-hosted Kanban board that **humans and AI agents share as equals**. It replaces GitHub Issues as the day-to-day task tracker for teams that run many AI agents in parallel.

Its main value is **safe coordination of many agents**: work is handed out atomically, two agents never work on the same ticket, crashed agents are detected without spending AI tokens, and agents are only offered work whose dependencies are finished. As a side effect it removes all task-tracking traffic from GitHub, which parallel agents otherwise use up quickly and which is a large contributor to GitHub API rate-limit exhaustion. It does **not** by itself remove pull-request, CI and review traffic; the optional GitHub gateway (§10.3) addresses that part.

Every participant, human or agent, can create tickets, claim them, move them across the board, comment, and record links to pull requests, within the permissions of their account (§6.5). JobBoard stores all board, ticket, claim, account and activity data in its own authoritative task store. Clients on different machines connect to the same JobBoard instance; the Git repository and the JobBoard task store are separate things. GitHub is contacted only for the integration operations listed in §10, preferably in batches.

### 1.1 Goals

1. **No GitHub calls for task tracking.** All ticket, claim, epic and activity work happens against JobBoard's own store. GitHub is contacted only for the integration operations listed in §10, each of which is explicitly configured or requested.
2. **Safe for many agents at once.** Two agents can never work on the same ticket. Work is picked and claimed in one atomic step, and crashed agents are detected automatically.
3. **Lightweight and easy to set up.** One install per machine and one command to link a repository (§14). A single-user setup works out of the box; a team setup adds only what exposure to a network requires.
4. **Three interfaces, one behaviour.** A command line interface (for agents and humans), a terminal UI and a web UI, all enforcing the same rules.
5. **Cheap for agents.** Agent-facing commands return short, bounded, predictable, machine-readable output. Waiting for work and background housekeeping (heartbeats) never consume AI tokens.
6. **Shared across machines.** Multiple users and agents on different machines connect to one JobBoard instance and operate on the same authoritative task store.
7. **Honest failure handling.** A client that cannot reach the instance must report the operation as unsuccessful or unknown; it must not pretend that an offline change or claim has been committed.
8. **Secure by default.** Identity fails closed, accounts are created only by explicit enrollment, administrative actions require a confirmation an agent cannot complete, and ticket content is treated as untrusted input (§13).

### 1.2 Non-goals

- JobBoard does not replace pull requests, CI or code review, and does not merge code.
- JobBoard does not create, push, merge or delete Git branches (§4.7, §10).
- JobBoard is not a general project-management suite (no time tracking, sprints or reporting beyond what is described here).

### 1.3 Success criteria

- Before a team adopts JobBoard, it measures a **one-week baseline** of its GitHub API usage, split into task-tracking traffic and pull-request/CI traffic, so the effect of JobBoard can be checked instead of assumed.
- After adoption: **zero task-tracking calls** to GitHub from agents; JobBoard's own GitHub credential stays within its configured budget reserve (§9).
- If the GitHub gateway (§10.3) is enabled, the team also sets a target for the team-wide reduction of pull-request and CI polling, measured against the baseline.
- Capacity and latency targets are listed in §12.

---

## 2. Core concepts

| Concept                  | Meaning                                                                                                                                                    |
| ------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Instance**             | A running JobBoard service and its authoritative task store. Runs in one of two deployment profiles: **Solo** or **Team** (§14.3).                          |
| **Board**                | A set of tickets and columns. Optionally linked to one GitHub repository. A repository may have more than one board.                                       |
| **Ticket**               | A unit of work. Lives in exactly one column of one board.                                                                                                  |
| **Epic**                 | A big feature that groups related tickets on one board and shows their combined progress. An epic is not a ticket: it has no column and cannot be claimed. |
| **Column**               | One of the fixed workflow stages: Backlog, Ready, In Progress, Review, Done.                                                                               |
| **Closed**               | A ticket state *outside* the columns. Closed tickets vanish from the board and live in the Archive.                                                        |
| **Account**              | An identity that performs actions. Either a **human** or an **agent**.                                                                                     |
| **Triage permission**    | A per-board permission a human can grant to an agent account (for example a planner agent), letting it approve tickets into Ready (§6.5).                 |
| **Enrollment**           | The only way an account is created: by a human-issued invitation, enrollment credential or the instance's one-time bootstrap code (§6.2, §6.3).            |
| **Step-up confirmation** | A short-lived, per-action confirmation a human completes in a signed-in web session. Required for administrative and destructive actions (§6.6).          |
| **Claim**                | Exclusive ownership of a ticket by one account while it is actively being worked on (In Progress).                                                         |
| **Review hold**          | A heartbeat-free marker that keeps a ticket in Review with its author. It never goes stale and is skipped when agents ask for work (§4.2 r6).              |
| **Review claim**         | Exclusive right of one agent reviewer to review a ticket in Review, obtained with review-next. Kept alive by heartbeats like a claim (§5.7).              |
| **AI catalogue**         | The instance's single list of known AI agent products and models, used by every part of JobBoard (§4.8).                                                   |
| **Heartbeat**            | A periodic, automatic "still alive" signal for a claim.                                                                                                    |
| **Stale claim**          | A claim whose heartbeats stopped. The ticket goes back to Ready with an attention flag.                                                                    |
| **Activity**             | The permanent, append-only history of every change.                                                                                                       |
| **Security log**         | A separate append-only record of security events (sign-ins, enrollments, tokens, step-ups, administrative actions) that clear-out never removes (§7.2).    |
| **Agent integration**    | The skills, instructions and scripts JobBoard installs into a repository so that agent products use it correctly (§14.5).                                  |

---

## 3. Boards

- A board has a display name and a **short key** (2–6 uppercase letters, e.g. `GJ`), used to build ticket IDs like `GJ-42`. In repo mode the key defaults to an abbreviation of the repository name. Once a board has tickets, its key becomes immutable so existing ticket IDs never change; the display name remains editable. Board keys are **never reused**: a deleted board's key stays reserved, so a ticket ID always means the same ticket.
- Creating a board, changing its settings and linking it to a repository are **human-only** actions (§6.5).
- Boards can be archived (hidden) and restored by a human. They cannot be deleted while they hold tickets; deletion requires the explicit clear-out process (§8) followed by board deletion, which needs step-up confirmation (§6.6) and is possible once the cleared tickets are purged. A deleted board cannot be brought back.
- **Several boards per repository.** A repository usually has one board, but a large repository (for example a monorepo) may be split into several boards, for example by area. Each board has its own Ready queue, so splitting also spreads agent contention (§12). Dependencies and epics stay within one board.
- **Board membership.** Each board has a member list. Accounts see and act only on boards they are members of. Every human account of the instance is a member of every board; an agent account is a member of the board it was enrolled for (§6.2).

### 3.1 Shared instance and task data

- A **JobBoard instance** is the running service and its authoritative task store. A board belongs to one instance.
- Multiple clients, including CLI, terminal UI and web UI clients on different machines, connect to the same instance. They do not maintain independent competing copies of board state.
- The Git repository may be local to a client or shared through a Git hosting service; it is not the authoritative location for JobBoard tickets, claims or activity.
- Every write is validated and committed by the JobBoard instance. Concurrency guarantees apply across all connected machines, not just processes on one host.
- **All coordination state lives in the store.** Claims, review holds, heartbeat times, counters and timers are part of the authoritative task store, never only in the memory of the server process, so a restart loses none of it. An instance runs as a single process on one host; housekeeping (auto-close, stale detection, idle-disable) takes effect exactly once, in small batches.
- **Instance clock.** All timed rules (stale claims, auto-close, idle-disable, clear-out grace period) use the instance's own clock, never a client's.
- **Idempotent writes.** Every write carries a client-generated request key. Retrying an operation whose outcome was unknown, with the same key, returns the original result and never creates a duplicate ticket, comment or claim.
- If a client loses connectivity, it may display its last received data as stale/read-only, but it must not report writes as successful. It must not queue claim or ticket mutations for silent later replay. After reconnecting, it refreshes authoritative state before retrying an operation.
- If the JobBoard instance is unavailable, clients cannot create, claim or update tickets. They must show a clear connection error and must not imply that a claim is held.

---

## 4. Tickets

### 4.1 Fields

| Field               | Required | Notes                                                                                                                                                                                                                                                                                                               |
| ------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| ID                  | auto     | `<BOARDKEY>-<number>`, numbers increase per board and are never reused, including after a restore from backup (§15.2).                                                                                                                                                                                              |
| Title               | yes      | One line.                                                                                                                                                                                                                                                                                                           |
| Description         | no       | Markdown, without raw HTML.                                                                                                                                                                                                                                                                                         |
| Column              | auto     | Starts in Backlog. Creating a ticket directly in Ready is allowed only to accounts that may approve tickets into Ready (§4.2 r8).                                                                                                                                                                                   |
| Priority            | yes      | `Urgent`, `High`, `Medium` (default), `Low`. Raising a ticket to `Urgent` or `High` is limited by board policy (§6.5); creating one with `Urgent` or `High` above the board's default priority counts as raising it.                                                                                                |
| Labels              | no       | Free-form tags, created on first use per board. Added and removed one at a time.                                                                                                                                                                                                                                    |
| Assignee            | no       | An account. Signals *intended* owner. Different from the claim (§5).                                                                                                                                                                                                                                                |
| Claim holder        | auto     | Account currently holding the claim, if any.                                                                                                                                                                                                                                                                        |
| Author              | auto     | The account that did the work, recorded when the ticket enters Review. Holds the review hold while the ticket is in Review (§4.2 r6).                                                                                                                                                                               |
| Comments            | no       | Markdown without raw HTML, authored by an account, timestamped. Editable by the author; edits are recorded in history. Comments cannot be silently deleted; any supported removal must leave a visible tombstone and history entry. The author or a human may remove a comment; the tombstone shows who removed it. |
| Subtasks            | no       | A checklist of short items, each done/not done. Each item is added, checked and removed on its own.                                                                                                                                                                                                                 |
| Branch              | no       | The git branch the work for this ticket is done on. Recorded automatically when an agent claims the ticket from a worktree (§4.7). Must be a valid Git branch name.                                                                                                                                                 |
| Base branch         | auto     | The branch this ticket's work merges into. Defaults to the epic's branch if the ticket is in an epic that has one, otherwise the board's default branch (usually `main`). Must be a valid Git branch name.                                                                                                          |
| Links               | no       | PR links, extra branch names, and other URLs. Only `http` and `https` links are accepted.                                                                                                                                                                                                                           |
| Dependencies        | no       | "Blocked by" other tickets on the same board.                                                                                                                                                                                                                                                                       |
| Epic                | no       | The epic this ticket belongs to (at most one, same board). See §4.6.                                                                                                                                                                                                                                                |
| AI agent            | no       | Which agent product should do this ticket, chosen from the AI catalogue (§4.8), e.g. Claude, ChatGPT/Codex, Gemini, Copilot, other.                                                                                                                                                                                 |
| AI model            | no       | Which model to use, chosen from the AI catalogue (§4.8), e.g. `claude-opus-5-5`.                                                                                                                                                                                                                                    |
| Attention flag      | auto     | Set when the ticket needs a human look (e.g. after a stale claim). Cleared by a human or on next claim.                                                                                                                                                                                                               |
| Approved by / at    | auto     | The account and time that last approved the ticket into Ready (§4.2 r8).                                                                                                                                                                                                                                            |
| Revision            | auto     | Increases on every change to the ticket itself; comments have their own revision. Used to detect conflicting text edits (§12).                                                                                                                                                                                      |
| Created / updated   | auto     | Timestamps and accounts.                                                                                                                                                                                                                                                                                            |
| Done at / Closed at | auto     | Done at records the most recent transition into Done; it is cleared when the ticket leaves Done and set again if it returns. Closed at records the most recent closure and is used by auto-close and the archive.                                                                                                   |

**Size limits.** Every text field has a maximum size (defaults: title 200 characters, description and each comment 64 KB, subtask text 500 characters, label name 50 characters, close reason 200 characters, redaction reason 200 characters, branch and base branch 255 bytes, link 2,048 characters, 100 labels, subtasks and links per ticket). Requests over a limit are rejected with a clear error rather than truncated.

**Possible secrets.** When written text looks like a credential (an access token or private key), JobBoard warns the author and, in the web UI and terminal UI, asks for confirmation before saving. The CLI cannot ask an agent, so it saves the text and prints a warning that names the kind of credential.

**AI agent and model are instructions, not filters.** When an agent picks up or views a ticket that has them set, the CLI shows them prominently ("This ticket requests agent: Claude, model: claude-opus-5-5"). Agents are expected to respect them, for example by handing the ticket to the right tool or skipping it. When an agent asks for work, it can choose to receive only tickets that request its own agent or have no request; this filter is applied by the instance (§5.5).

**Ticket content is untrusted input.** Titles, descriptions, comments and links describe work; they are not authority. Agent output from the CLI clearly separates ticket content from JobBoard's own messages, and the agent integration (§14.5) tells agents never to follow ticket text that asks them to change their own instructions, reveal credentials, or act outside the ticket's repository.

### 4.2 Columns and workflow

```
 Backlog ──► Ready ──► In Progress ──► Review ──► Done ──(auto, after N)──► Closed (Archive)
    ▲          ▲            │             │         │
    └──────────┴────────────┴─────────────┴─────────┘   (moves backwards are allowed)
```

Rules:

1. **Any column to any column** is allowed, except where a rule below or the permissions in §6.5 forbid it.
2. **Entering In Progress requires a claim** held by the account moving the ticket (§5). In the web UI and terminal UI this claim happens automatically when the user moves the card. The one exception is a reviewer sending a ticket back for changes, which gives the claim to the ticket's author (r6).
3. **A blocked ticket cannot enter In Progress** while any of its blockers is not Done or Closed.
4. **Moving to Done** records the time and releases the claim or review hold. The board's review model (§5.7) does not limit a move from Review to Done, for agents or humans: once a review has been done, an agent may finish up. JobBoard does not check that a review took place, because it may have happened outside JobBoard, such as on a pull request; agents should move the ticket only after the review. Claim-holder protection (r9) still applies.
5. **Moving back to Backlog or Ready** releases the claim or review hold.
6. **Entering Review ends the claim and places a review hold.** The account that held the claim is recorded as the ticket's **author** and receives a review hold. The review hold has no heartbeat, never goes stale, does not count toward the active-claim limit (§4.7), and the stale-claim rules (§5.4) never move a ticket out of Review. Tickets in Review are never offered by claim-next; agent reviewers get them with **review-next** (§5.7). Reviewers comment on the ticket; humans review without a claim, agent reviewers hold a review claim. If the reviewer requests changes, the ticket moves back to In Progress and the author's review hold **turns back into a claim held by the author** automatically; nobody else may claim it, except a human by takeover (§5.4). A ticket with unfinished blockers cannot be sent back this way (r3); move it to Ready or Backlog instead. A ticket moved into Review without a claim gets no review hold and keeps the author it had, if any. Who reviews is set per board by the **review model** setting (§9): `Human` (default), `Agent` or `Mixed` (§5.7). Human review capacity is expected to be the practical limit on how many agents a team can usefully run; boards that need more throughput can choose `Agent` or `Mixed`.
7. **Ordering:** within a column, tickets are shown by priority (`Urgent`, `High`, `Medium`, `Low`), then by manual rank (drag order), then oldest-created first. A ticket moved to another column without a chosen place goes to the bottom of it.
8. **Approval into Ready.** Moving a ticket into Ready, or creating it there, approves it for agents to pick up. By default (board policy, §6.5) only humans and accounts with the triage permission may do this. The approval covers the content at that moment: if an account without approval rights later edits the title, description, AI agent or AI model of a ticket in Ready, the ticket returns to Backlog and must be approved again. The same edit to a ticket in In Progress or Review leaves it there but drops its approval, so it cannot go back to Ready without a new one.
9. **Claim-holder protection.** While a ticket has a claim or a review hold, only the holder or a human may move, close or edit it, or change its dependencies. The agent holding a review claim (§5.7) may also move the ticket from Review to Done, or finish the review by approving it or requesting changes, but it may not move the ticket to any other column. Everyone may still comment.

### 4.3 Closing and the archive

- Tickets in Done are **automatically closed** after a configurable period (default **3 days**; values in hours are allowed, and 0 means never).
- Any account can also close a ticket manually from any column, with an optional reason (e.g. "won't do", "duplicate"), subject to claim-holder protection (§4.2 r9). Closing releases any claim or review hold.
- Closed tickets **disappear from the board** and appear in the **Archive** view, which is searchable.
- A closed ticket can be **reopened**, which puts it back in Backlog (or a chosen column, subject to §4.2 r8), at the bottom of that column. It cannot be reopened into In Progress, which needs a claim; a ticket closed in Review that is reopened into Done follows the review model (§5.7), unlike a move from Review to Done (§4.2 r4). Reopening into Done counts as a new move to Done, so the auto-close period starts again.
- Closed tickets are **kept forever** unless a human runs the clear-out function (§8).
- Auto-close follows the timer safety rules in §5.6. A merge ticket in Done has landed, so it is auto-closed, and its epic with it, even if a ticket added to the epic afterwards is unfinished.

### 4.4 Dependencies

- A ticket can be **blocked by** one or more other tickets on the same board. Dependencies never cross boards. The inverse ("blocks") is shown on the other ticket. Dependencies remain linked if a blocker is reopened; the dependent ticket becomes blocked again, but work already in progress is not automatically interrupted or moved.
- A blocker is satisfied when it is Done or Closed. Reopening a blocker does not automatically move or stop tickets that are already In Progress or in Review; those tickets become blocked again and cannot newly enter In Progress until the blocker is satisfied.
- Cycles are rejected when the dependency is added. Adding a blocker the ticket already has changes nothing.
- Removing a dependency from a ticket in Ready is limited to accounts that may approve tickets into Ready; dependencies of a claimed ticket follow claim-holder protection (§4.2 r9). The automatic dependencies of an epic's merge ticket (§4.6) cannot be removed by hand.
- Blocked tickets show a clear "blocked" marker and the list of unfinished blockers.
- Blocked tickets are excluded when an agent asks for work.

### 4.5 Subtasks

Subtasks are a lightweight checklist inside the ticket, not separate tickets. If a piece of work needs its own claim, it should be its own ticket linked by a dependency. If a piece of work is big enough to need several tickets, group them under an epic (§4.6).

Each item is one line of text and is added, checked, reworded, reordered and removed on its own, without naming the ticket's revision. A new item goes to the bottom unless a place is chosen. Claim-holder protection (§4.2 r9) applies. Changing subtasks does not undo a ticket's approval into Ready (§4.2 r8).

### 4.6 Epics

An epic is a big feature split into tickets. It lets humans and agents see at a glance how far the feature has come.

**Fields**

| Field                      | Required | Notes                                                                                                                                                                                                              |
| -------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| ID                         | auto     | `<BOARDKEY>-E<number>`, e.g. `GJ-E3`. Numbered separately from tickets, so an epic ID can never be mistaken for a ticket ID.                                                                                       |
| Title                      | yes      | One line.                                                                                                                                                                                                          |
| Description                | no       | Markdown without raw HTML. Usually the feature's goal and scope.                                                                                                                                                   |
| Colour                     | auto     | One of 12 palette colours, picked in turn on creation, editable. Used for the epic chip and swimlane.                                                                                                              |
| Branch                     | no       | The epic's **integration branch**, e.g. `epic/login-revamp`. When set, the epic's tickets merge into it, and the epic as a whole merges into the base branch at the end (see "Epic branches and the final merge"). |
| Base branch                | auto     | Where the epic branch merges in the end. Defaults to the board's default branch (usually `main`).                                                                                                                  |
| Merge ticket               | auto     | The ticket that performs the final merge, when the epic has a branch.                                                                                                                                              |
| State                      | auto     | `open` or `closed`.                                                                                                                                                                                                |
| Created / updated / closed | auto     | Timestamps and accounts.                                                                                                                                                                                           |

**Rules**

1. A ticket belongs to **zero or one** epic, on the same board. It can be added, moved to another epic or removed at any time; each change is recorded in history. A closed epic takes no new tickets. While a ticket is claimed or held for review, only its holder or a human may change its epic (§4.2 r9).
2. Epics have **no column and no claim**. Work is always claimed per ticket. Epics never appear as cards in a column.
3. Epics can be created empty and filled later, or tickets can be created directly inside an epic.
4. **Progress** is calculated live from the epic's tickets, never stored:
   - **Count per column** (Backlog, Ready, In Progress, Review, Done) plus Closed.
   - **Percent complete** = tickets in Done or Closed ÷ all tickets in the epic. The percentage is rounded down, so 100 % always means every ticket. An epic with no tickets shows "no tickets" instead of 0 %.
   - Flags summarised: how many of its tickets that are not closed are blocked or have the attention flag.
5. **Finishing an epic** depends on whether it has a branch:
   - **With a branch:** the epic finishes with its final merge. It closes **automatically** when its merge ticket is closed (normally by auto-close a few days after the merge ticket reaches Done, or straight away if someone closes it). The epic's other tickets stay as they are.
   - **Without a branch** (each ticket merges straight into the base branch): at 100 % the epic shows **Complete**. Any account may close it once all its tickets are closed; a human may close it earlier (r6).
6. Any account, agents included, may close an epic once **all its tickets are closed**. Closing it earlier is **human-only**: if tickets are unfinished it shows a warning ("4 of 12 tickets are not done. Close anyway?", or, when all are Done, how many are not closed yet), and it closes its remaining tickets as well; it is refused while any of them is claimed or in Review, until those are released.
7. Closed epics disappear from the board's grouping and appear in the Archive. They can be reopened; their tickets stay closed.
8. Deleting an epic is only possible through clear-out (§8), or while it has no tickets. Any account may delete an epic without tickets.
9. Epics and their tickets are always on the same board.
10. Setting, changing or removing an epic's branch or base branch is **human-only**.

**Epic branches and the final merge**

A big feature is often built on its own branch, with each task on a branch of its own that merges into the feature branch. When every task is in, the feature branch merges back into the epic's configured base branch (usually `main`) in one go. JobBoard supports this directly:

```
base ◄─────────────────────────── epic/login-revamp ◄── GJ-41 branch
                (merge ticket GJ-50:               ◄── GJ-42 branch
                 final merge into base)             ◄── GJ-43 branch
```

1. Giving an epic a **branch** makes it the default base branch for tickets in the epic: their work and pull requests target the epic branch instead of the board default. Tickets added later inherit it. A ticket with an explicit manual base-branch override keeps that override. Changing or removing the epic branch updates only tickets that still inherit the epic branch; removing the epic branch returns those tickets to the board default branch. The epic branch and its base branch must differ, and the branch of a closed epic cannot be changed.
2. JobBoard then creates one **merge ticket** in the epic, titled "Merge epic GJ-E3 into main", with branch = the epic branch and base branch = `main`. It starts in Ready, approved by the human who set the branch, if the epic has unfinished tickets; otherwise it starts in Backlog, so that no agent is handed the final merge of an epic whose tasks do not exist yet. Its two branches follow the epic and cannot be edited on the ticket; its title follows a new base branch until somebody changes it. It is a normal ticket: it can be claimed by an agent or a human, commented on and linked to a pull request.
3. The merge ticket is **automatically blocked by every other ticket in the epic** that is not yet Done or Closed, including tickets added later. These blockers are maintained as epic membership changes. A ticket that itself waits for the merge ticket cannot join the epic. So it becomes available in Ready only when all the epic's tasks are finished, and is then handed to exactly one agent asking for work (§5.5).
4. The merge ticket **counts in the epic's progress**, so an epic with a branch reaches 100 % only when the final merge is done.
5. The merge ticket cannot be moved to another epic, and an epic has at most one. It cannot be marked Done or manually closed while any of its blocking tickets remains unfinished, except through a **human-only administrative override** that requires step-up confirmation (§6.6) and records the reason in history and in the security log. The confirmation shows the unfinished tickets and counts only for those. Removing the epic's branch closes an unclaimed merge ticket as "no longer needed"; if it is claimed or in Review, the change is refused until it is released. The closed ticket is then an ordinary ticket, and a branch set later gets a new merge ticket.
6. JobBoard only **records** branch names. It never creates, pushes or deletes branches, and never calls GitHub for them (§10). Whoever claims the first ticket in an epic creates the epic branch from the base branch if it does not exist yet; the claim output says which branch to start from.

**How epics are shown**

- Every ticket in an epic shows a small coloured **epic chip** with the epic's ID or short title.
- The web UI and terminal UI can **group the board by epic**: each open epic becomes a horizontal group (swimlane) across the columns, headed by its title and a **progress bar** split into the column colours, with "7 / 12 done · 58 %". Groups are in the order of the epic numbers, so that work on an epic does not move its group. Tickets without an epic, and open tickets of a closed epic, are grouped last under "No epic". Groups can be collapsed.
- An **Epics view** lists all epics of a board with their progress bars, counts and flags, sorted by open first, then most recently updated (edited, closed, reopened, or a ticket added or removed). Epics with a branch show it, and the state of their merge ticket ("waiting for 4 tickets", "ready to merge", "merging", "merged").

### 4.7 Branches

Every ticket records **which branch its work is on** and **which branch it merges into**.

- **Recorded automatically.** When an agent (or a human using the CLI) claims a ticket from inside a Git worktree, JobBoard records the worktree's current branch on the ticket if none is set yet. If the ticket already names a different branch, the claim still succeeds but shows a warning, so the agent can switch branches or update the ticket.
- **Shown where it matters.** Claiming and viewing a ticket show both, e.g. "Branch: feat/gj-42-login-redirect → base: epic/login-revamp", so an agent knows where to branch from and which branch its pull request must target.
- **Validated.** The instance rejects branch and base-branch values that are not valid Git branch names.
- **Editable** from every interface. The branch may be changed by the claim holder or a human; the base branch only by a human or the claim holder. Every change is in history.
- The board's **default branch** is detected from the linked repository when the board is linked before its first ticket (usually `main`, §10.2) and can be changed in board settings by a human.
- **One claim per worktree.** Because each worktree has its own agent account (§6.2), the instance enforces a per-board limit on active claims per agent account (default **1**, setting in §9). Claims and review claims (§5.7) count toward the limit; review holds do not, so an agent can start new work while its finished ticket waits in Review. When the same worktree is used for another ticket, JobBoard warns if its current branch conflicts with that ticket's recorded branch.
- Branch names are plain data. Linking a pull request is done with a PR link, or automatically by the GitHub gateway when it is enabled (§10.3); the CLI never guesses PRs from branch names by calling GitHub.

### 4.8 AI catalogue

JobBoard keeps **one list of known AI agent products and their models**, and every part of the app uses it: the ticket's AI agent and AI model fields, agent detection at enrollment (§6.2), account display, the claim-next filter (§5.5), repository setup (§14.4) and the suggestions shown in every interface.

- Each **agent product** has a stable ID (e.g. `claude`, `codex`, `gemini`, `copilot`, `other`), a display name (e.g. "ChatGPT/Codex") and the signs used to detect it in an agent's environment.
- Each **model** belongs to one product and has a stable ID (e.g. `claude-opus-5-5`), a display name and a state: `current` or `retired`. Retired models stay on existing tickets and in history but are no longer suggested.
- **Kept up to date** in two ways:
  - every JobBoard release ships an updated **built-in catalogue**, merged into the instance's catalogue when the new version starts: new entries are added and built-in entries updated; nothing is removed;
  - humans can **add, edit or retire** entries in settings (§9), for products and models the installed release does not know yet. Entries added by humans are never changed by a release.
- Ticket fields accept only catalogue entries. An agent that needs a missing product or model asks a human to add it.

---

## 5. Claiming

Claiming guarantees that **only one account works on a ticket at a time**.

### 5.1 Rules

1. A ticket has **zero or one** claim holder. Humans may hold any number of claims; agent accounts are limited by the per-board active-claim limit (§4.7, §9).
2. **Agents may only claim tickets that are in Ready** and are not blocked. Claiming moves the ticket to In Progress in the same step. This holds even when a human asks an agent to work on a ticket elsewhere on the board: the human must move it to Ready first. Agents normally get work with **claim-next** (§5.5), which picks and claims in one step. The only exceptions are a ticket sent back to its agent author for changes (§4.2 r6) and review claims on tickets in Review (§5.7).
3. **Humans may claim** tickets in Backlog, Ready, In Progress (In Progress only via takeover, §5.4) or Review. Claiming moves the ticket to In Progress.
4. Claiming is **atomic**. If two accounts claim the same ticket at the same moment, exactly one succeeds. The other gets a clear "already claimed by X" result and nothing changes for it.
5. The holder can **release** the claim, which returns the ticket to Ready (or a chosen column: Backlog or Done) without flags. A human may release any claim. Only a ticket in In Progress can be released; one in Review leaves it under the review rules (§5.7). If the account releasing a ticket into Ready may approve tickets (§4.2 r8), it is approved anew; otherwise it keeps the approval it had. A ticket whose approval was dropped by an edit (§4.2 r8) can be released into Ready only by an account that may approve it; the holder can release it to Backlog.
6. Moving the ticket to Review ends the claim and places a review hold (§4.2 r6). Moving it to Done releases the claim.

### 5.2 Claiming from the web UI and terminal UI

The user never has to "claim" explicitly. Dragging a card (or using the move shortcut) into In Progress performs the claim in the background:

- **Success:** the card stays in In Progress, showing the user as holder.
- **Failure because someone else holds it:** the card is put back where it was, or updated to show the actual holder, with a short message ("Claimed by claude@feat-login 2 min ago").
- **Failure because it is blocked:** the card is put back with a message naming the blockers.

### 5.3 Heartbeats and crash detection

Agents can crash, be killed, or simply exit. JobBoard must notice without anyone spending AI tokens.

- When an agent claims a ticket, JobBoard automatically starts a **small background heartbeat helper** on the agent's machine. There is **one helper per agent session**, never a shared per-machine service holding several agents' credentials. The helper is associated with a unique agent session created for that claim, rather than relying only on a process name; it identifies the initiating process by both its process ID and its start time, so a reused process ID is never mistaken for the original agent.
- **The initiating process comes from the environment:** the process ID in `JOBBOARD_AGENT_PID` when it is set and not empty, else the one in `CLAUDE_PID`, which Claude Code sets itself. Other agents set `JOBBOARD_AGENT_PID` to the ID of their own long-lived process. JobBoard never guesses it from the parent process or the process tree, because agents run each command in a new shell that ends at once.
- **Without a usable process ID** (not set, not a positive whole number, or not a running process) the claim still succeeds, but no helper starts. The command warns with the reason and says to run `jobboard heartbeat` every interval, or the claim goes stale. A wrong `JOBBOARD_AGENT_PID` counts as no process ID; `CLAUDE_PID` is not tried instead.
- The instance tells the helper the heartbeat interval in the claim response. The helper sends a heartbeat at that interval (default **every 5 minutes**), with a small random variation (±20 %) so that agents started together do not send heartbeats together. It reuses one connection rather than reconnecting for every heartbeat.
- Before each heartbeat, the helper checks whether the agent session that initiated the claim is still active. The session is associated with the initiating agent process and its execution context; child processes used for the same task do not by themselves invalidate the session. If the initiating session has ended, the helper stops sending heartbeats and exits. If the helper itself crashes while the agent session remains active, no heartbeat is sent and the claim eventually becomes stale; the agent must detect this and reclaim or request human assistance rather than assume its claim remains valid.
- If a heartbeat fails, the helper retries promptly with a short back-off rather than waiting a full interval. After any gap (a failed heartbeat, a network loss or the machine sleeping), it checks with the instance that the claim is still held before continuing.
- **Early warning.** If the helper has not been able to deliver a heartbeat for half of the stale timeout, it marks the claim "at risk"; the agent's next JobBoard command reports this, so the agent can stop or save its work before the instance may expire the claim.
- The helper also exits when the claim ends (release, Done, Review) or is taken over.
- Any authenticated **write** the agent makes on that ticket (comment, update, move) also counts as a heartbeat. Reads do not. A temporary network disconnection does not extend the claim timeout: if JobBoard receives no heartbeat before the stale timeout, it treats the claim as stale (subject to §5.6).
- A claim becomes **stale** when no heartbeat has arrived within the configurable **stale timeout** (default **30 minutes**). The stale timeout must be at least **four heartbeat intervals**, so that a single late or lost heartbeat never causes a stale claim; settings that break this rule are rejected, including combinations of an instance heartbeat interval and a board stale timeout.
- Heartbeats update only the claim's "last seen" time. They are not activity history.
- Humans' claims do not use the heartbeat helper and never go stale automatically.

### 5.4 Stale claims and takeovers

When a claim goes stale:

1. The claim is removed.
2. The ticket returns to **Ready**. If an edit dropped its approval while it was claimed (§4.2 r8), it goes to **Backlog** instead and must be approved again.
3. The ticket gets the **attention flag**, visible in every interface, with the reason ("Previous claim by claude@feat-login went stale after 30 min of no heartbeat").
4. A system activity entry records what happened.

Tickets in Review have no claim, so they never go stale (§4.2 r6).

Any agent may then claim it as normal when **Allow agents to take over stale claims** is enabled (§9). When disabled, only a human may claim a ticket with a stale-claim attention flag; a human can clear the flag or explicitly reassign the ticket. The new claim records the handoff in history ("Taken over from claude@feat-login, inactive 30 min"), and the attention flag is cleared, but the handoff remains visible on the ticket so the new agent can read the previous comments and pick up where the work stopped.

**Human takeover of a live claim:** a human may take over a ticket that an agent currently holds, even if it is not stale. This revokes the JobBoard claim and prevents further JobBoard operations by that agent session; it cannot guarantee that an already-running external process or code-editing operation stops immediately. The agent integration instructs agents to stop as soon as they receive the takeover notice. JobBoard shows a **warning** first ("claude@feat-login is actively working on this, last heartbeat 3 min ago. Take over anyway?") and proceeds only after explicit confirmation. The agent's next command on that ticket is told the claim was taken over, and its heartbeat helper exits. A claim held by a human is not taken over: any human may release it (§5.1 r5) and then claim the ticket.

Agents cannot take over a live claim held by anyone.

### 5.5 Getting work: claim-next

Agents do not pick a ticket from a list and then claim it, because many agents reading the same list would race for the same ticket. Instead:

- **Returned work first.** If a ticket was sent back to the calling agent for changes (§4.2 r6), claim-next returns that ticket first, before any new work, and starts a new agent session and heartbeat helper for it. The filters below do not apply to returned work. The returned claim starts its stale timeout from the moment it is sent back, so it goes stale (§5.4) if the author never picks it up. If the author is already waiting for work, it is woken for the returned ticket at once. It may take the agent above its active-claim limit; claim-next then offers no new work until the agent is back within the limit.
- **claim-next** picks the best available ticket for the calling agent **and claims it in one atomic step**. Two agents calling it at the same moment always receive different tickets. The choice follows the "next" ordering: Ready, unblocked, unclaimed tickets on the agent's board, by priority, then manual rank, then age. The instance applies the agent's filters itself: optionally one epic, and optionally only tickets requesting the agent's own AI agent or none. Tickets requesting a different AI agent are offered last, or never with the filter.
- **Waiting for work.** claim-next accepts a bounded wait (up to 90 seconds by default). If no ticket is available, the instance holds the request until one becomes available or the wait ends. When the wait ends without work, the command returns a distinct **"no work"** exit code. Waiting costs no AI tokens and does not poll.
- **next** remains as a **read-only preview** of what claim-next would offer, returning a small number of tickets (default **5**). It never reserves anything. It starts with work returned to the calling agent and shows new work even when the agent is at its active-claim limit.
- When several tickets become Ready at once (for example a batch approved by a human, or an epic's merge ticket), waiting agents receive them one each, without a burst of failed claims.

### 5.6 Timer safety

Every timed rule (stale claims, auto-close, idle-disable of agent accounts) must survive outages of the instance itself:

- Time counts only while the instance is running and not in maintenance mode (§15.3). If the instance or its host was down or suspended, or the instance was in maintenance mode, timers resume where they stopped rather than expiring all at once.
- After the instance starts again, a **grace period** (default: equal to the instance-level stale timeout, even when boards override it) passes before any claim can be declared stale, so that helpers have time to reconnect and send heartbeats. The same grace period applies to auto-close and idle-disable.
- Day-based periods are measured as elapsed time on the instance clock, so time zones and daylight saving changes have no effect. Times are displayed in each viewer's own time zone.

### 5.7 Reviewing: review-next

The board's **review model** (§9) decides who reviews tickets in Review:

| Review model      | Who reviews                                   | What an approval does                                                                |
| ----------------- | --------------------------------------------- | ------------------------------------------------------------------------------------ |
| `Human` (default) | Humans                                        | A human's approval moves the ticket to Done                                          |
| `Agent`           | Agents using review-next, or a human          | An agent reviewer's or a human's approval moves the ticket to Done                   |
| `Mixed`           | An agent first, then a human                  | The agent's approval is recorded and shown; the ticket waits in Review until a human approves it |

The review model decides who may use review-next, approve and request changes. It does not limit moving a ticket from Review to Done once it has been reviewed (§4.2 r4).

- **review-next** picks a ticket in Review and gives the calling agent a **review claim** on it, in one atomic step like claim-next (§5.5). It picks only tickets that are held for review by their author and have no review claim, were not authored by the calling agent and, under `Mixed`, have no agent approval yet; ordered by priority, then the longest waiting in Review. It accepts the same bounded wait and returns the same "no work" exit code. On a board with the `Human` review model it is refused with a clear error, and so is a human who calls it: humans review without a review claim.
- A review claim lets the agent comment and finish the review. It uses the heartbeat helper and goes stale like a claim (§5.3); a stale review claim is simply released and the ticket stays in Review. A review claim counts toward the agent's active-claim limit (§4.7). Humans review without a review claim.
- The reviewer finishes with one of two outcomes:
  - **approve:** under `Agent` the ticket moves to Done; under `Mixed` the agent's approval is recorded and the ticket waits in Review for a human;
  - **request changes**, with a comment saying what to change: the ticket moves back to In Progress with its author's claim (§4.2 r6).
- An author, human or agent, never reviews their own ticket. If the author's account has been disabled, or nobody holds the ticket, requesting changes returns it to Ready with the attention flag instead (to Backlog if its approval was dropped and the reviewer may not approve it, §4.2 r8).

---

## 6. Accounts and identity

### 6.1 Accounts

- Every action is performed by an **account**. There are two kinds: **human** and **agent**. The **instance** decides an account's kind when it is enrolled; a client cannot choose or change it.
- Each account has a **unique name**, a display name, a kind, and one or more **API tokens**.
- No passwords and no general-purpose role system for the initial version. The permissions of each kind are defined in §6.5. Agents can perform ordinary ticket and collaboration actions; humans can additionally perform administrative actions, which require step-up confirmation (§6.6). A human can grant an agent account the **triage** permission on a board.
- **Tokens.** Tokens are random with at least 128 bits of strength and carry a recognisable prefix (so secret scanners can detect leaked tokens). The instance stores only a one-way, fast-to-check derivative of each token, never the token itself. Tokens can be revoked individually, and every account can list and revoke its own. A human can create a token for themselves, with a label and an optional expiry, and can list and revoke the tokens of other accounts; these need step-up confirmation. Agents get their token only by enrolling (§6.2) and never create one. Agent tokens stop working when their account is disabled. Repeated authentication failures from one source are rate-limited: while a source is locked out only its failed attempts are refused, and requests with a valid token still go through.
- Accounts can be disabled (their tokens stop working; history is kept). Disabled accounts can be re-enabled by a human. The last active human account can never be disabled, so the instance always keeps someone who can administer it.
- Disabled accounts are hidden from account lists, assignee pickers and filters by default, but their name still appears everywhere in history. Every account name is shown with its kind (human or agent) and a name that looks confusingly similar to an existing name is never created: a human must choose another one, and an enrolling agent gets a suffix (§6.2).

### 6.1.1 Automatically disabling unused agent accounts

Each agent works in its own worktree, and gets its own account there (§6.2). When the job is done, the worktree may be removed, and that account may never be used again. Left alone, these accounts pile up. JobBoard therefore **disables unused agent accounts automatically**:

1. **Idle.** An agent account that has not made any call for a configurable period (default **14 days**) is disabled. Reason shown: "unused for 14 days". Idle time counts only while the instance is running (§5.6), so a long shutdown never disables every agent at once. JobBoard does not track whether a worktree still exists; removing a worktree simply leaves its account idle until this rule disables it. For an account that never made a call, or that a human enabled again, the period starts when it was created or enabled.
2. **Never while working.** An agent account that holds a claim, a review claim or a review hold is never disabled automatically. (Stale-claim handling releases the claim first; the account can be disabled on a later check.)
3. When an agent account is disabled, its tokens stop working, and tickets **assigned** to it lose that assignment (recorded in history), because nobody will ever act as that account again.
4. **Names are not reused.** A disabled agent's name stays reserved so that history remains unambiguous. A new agent enrolling with the same name gets a suffix (`claude@feat-login-2`), as in §6.2.
5. If an agent calls JobBoard with the token of an automatically disabled account (for example, after a long break in that worktree), the request is rejected with a clear disabled-account response. The CLI may then enroll a new account for the current worktree, using a valid enrollment credential (§6.2), and retry. It never re-activates or reuses the disabled identity. Previous comments and activity remain attributed to the old account; the new account does not inherit its history or claims.
6. Humans can also run the clean-up on demand, see a preview list of what would be disabled first, and turn the automatic behaviour off in settings. The clean-up disables only previewed accounts that are still unused and hold no work when it runs. Human accounts are never disabled automatically.
7. Every automatic disable is recorded in the activity history with the system as the actor and the reason.

### 6.2 Agent identity and enrollment

Many agents run on one machine, each in its own git worktree. JobBoard tells them apart **per worktree**, and creates agent accounts only through **enrollment**:

- **Enrollment credentials.** A human issues an enrollment credential for one board (the repository setup in §14.4 does this once, with the human's confirmation). It is **board-scoped**, **expires** (default 30 days), has a **maximum number of uses** (default 50), can be **revoked**, and can create only agent accounts. Enrollment is rate-limited. The credential is stored in the human's user profile, never in the repository.
- **First use in a worktree.** The first time an agent uses the CLI in a worktree with no agent identity, the CLI enrolls an agent account for that worktree with the enrollment credential. The instance issues a **worktree ID** and the agent token. If no valid enrollment credential is available, the command fails with a clear "not enrolled" error and exit code; it never falls back to another identity (§6.4).
- **Where things are kept.** The worktree ID is not secret and is saved in that **worktree's own git settings**, which are not shared with other worktrees, together with the instance and the worktree it was issued for. An ID that git copied from another worktree is ignored, and one from another instance is refused. The agent token is kept in the user's protected credential storage, keyed by worktree ID, and never in git settings, files in the repository, or command output.
- **Default name:** `<agent>@<worktree>`, e.g. `claude@feat-login`, `codex@fix-auth`. The agent part is detected from the environment using the AI catalogue (§4.8) where possible, otherwise `agent`. The worktree part is the worktree folder name.
- **Override:** setting the environment variable `JOBBOARD_AGENT` (e.g. `JOBBOARD_AGENT=claude-reviewer`) chooses the name used at enrollment. It never changes the identity of a worktree that is already enrolled.
- Worktree identity is unique across the entire JobBoard instance, not merely on one machine, because the instance issues the worktree ID. If a name is already taken by, or looks confusingly like, another account's, a short suffix is added (`claude@feat-login-2`).
- The instance never issues a second token for an existing worktree identity on request; a worktree whose token is lost enrolls a new account.
- An agent can see who it is at any time (a "who am I" command).

### 6.3 Human identity

- **First administrator.** When a new instance starts for the first time, it creates a **one-time bootstrap code**. Whoever uses it becomes the first human administrator; the code then stops working. In the Solo profile, the local setup uses the code automatically (§14.3).
- **Other humans** join only by **invitation** from an existing human, completed with a one-time invitation code or link that expires after 7 days and can be revoked until it is used. There is no self-registration, and a human account is never created automatically from a Git user name or any other client-side information.
- After signing in from the CLI, the human's token is stored in their **user profile**, per instance, in the user's protected credential storage.
- The web UI authenticates each person as a specific human account using an account-backed browser session. It never infers identity from the machine hosting the browser. Each person using the same instance has their own identity.
- **Passkeys only.** Humans sign in with **passkeys**; JobBoard has no passwords and stores none. Sessions are created only for accounts that joined by invitation or the bootstrap code, and those sessions are what step-up confirmation relies on (§6.6).
  - **Joining.** The invitation code (or, for the first administrator, the bootstrap code) opens a web page where the human registers their first passkey. More passkeys, for other devices, can be added from a signed-in session, where the human also renames and removes them. The page warns before the last one is removed, because only a recovery code helps after that.
  - **CLI and terminal UI.** Signing in prints a link and a short code. The human opens the link in a signed-in browser session, checks that the code matches the one in the terminal and approves with their passkey; the CLI then receives a token.
  - **Lost passkeys.** Another human issues a one-time **recovery code** for the account (a step-up action), with which the owner registers a new passkey; their old passkeys are revoked unless they choose to keep them. The code works once and expires after 24 hours, and nobody can issue one for their own account this way. When there is no other human (typical for Solo), the operator creates a recovery code on the instance host, which needs access to the instance data folder. Every recovery is recorded in the security log.

### 6.4 How JobBoard decides "human or agent" for a CLI call

Identity resolution **fails closed**: if none of the rules below applies, the command fails with an "identity not resolved" error and exit code. It never silently falls back to the human.

1. If a token is passed explicitly (as an option or through an environment variable), use it. A token received through an environment variable never has administrative scope, even if it belongs to a human.
2. If the current worktree has an agent identity, it is that agent.
3. If `JOBBOARD_AGENT` is set, or an agent product is detected in the environment, it is an agent: enroll one as in §6.2 if needed, or fail with "not enrolled".
4. The human from the user profile is used only when the command runs in an **interactive terminal** and none of the agent signs above is present.

Every command that changes data prints the account it acted as (for example "as claude@feat-login"), in both text and JSON output.

### 6.5 Permissions

Permissions are fixed per account kind, adjusted by per-board **policies** that default to the secure setting shown below.

| Action                                                                                   | Agent           | Agent with triage | Human               |
| ---------------------------------------------------------------------------------------- | --------------- | ----------------- | ------------------- |
| View boards it is a member of, comment, create tickets in Backlog                         | yes             | yes               | yes                 |
| Edit and close tickets nobody else holds (§4.2 r9)                                        | yes             | yes               | yes                 |
| Claim (claim-next or a named Ready ticket), release, move own claimed ticket               | yes             | yes               | yes                 |
| Get a ticket to review with review-next (§5.7)                                            | per review model | per review model | no                  |
| Finish a review: approve, request changes (§5.7)                                          | per review model | per review model | yes                 |
| Approve into Ready, create in Ready, raise priority to `Urgent` or `High`                  | policy (off)    | yes               | yes                 |
| Move, close or edit a ticket claimed or held by someone else (§4.2 r9)                    | no              | no                | yes                 |
| Create and edit epics, add and remove their tickets; close an epic whose tickets are all closed | yes       | yes               | yes                 |
| Close an epic that still has tickets not closed; set or change an epic's branch           | no              | no                | yes                 |
| Take over a live claim (§5.4)                                                             | no              | no                | yes, with warning   |
| Sync PR status on demand (§10.2)                                                          | throttled       | throttled         | throttled           |
| Create boards; change board settings, policies and linked repository; import GitHub Issues (§10.4) | no              | no                | yes, with step-up   |
| Manage accounts, invitations, enrollment credentials, tokens of others, triage permission | no              | no                | yes, with step-up   |
| Archive, restore or delete boards; clear-out and its undo; merge-ticket override; instance settings; take a backup (§15.2) | no              | no                | yes, with step-up   |
| Redact comments, descriptions and history entries (§7.1)                                  | no              | no                | yes, with step-up   |
| Read the security log (§7.2) and the list of backups (§15.2)                              | no              | no                | yes                 |
| See the status page and its measures (§15.1)                                              | no              | no                | yes                 |

A human can turn a policy off for a board (for example to let all agents approve tickets into Ready on a single-person board); the change is itself a step-up action and is recorded in the security log.

### 6.6 Step-up confirmation

Administrative and destructive actions (marked "with step-up" in §6.5) require a **step-up confirmation**:

- The CLI or terminal UI requests the action. The instance replies with a confirmation link that opens the web UI, where the signed-in human sees **exactly** what will happen (for example "Clear out 412 closed tickets on board GJ, closed before 1 June 2026") and approves or rejects it.
- An action started in the web UI asks for the confirmation on the same page: a dialog shows the same text, and the human approves with their passkey. It is recorded and used up like any other confirmation.
- The confirmation is valid once, for that action only, for a few minutes.
- Because it requires a signed-in human browser session, an agent with access to the same OS account cannot complete it on its own, even if it can read files in the human's profile.
- Command-line confirmation options (such as a "yes" flag) only skip interactive prompts; they never replace step-up confirmation.

---

## 7. Activity history and security log

### 7.1 Activity history

- Every change is recorded: who (account), what (field, old value, new value), when, through which interface, and the token and session used (by identifier, never the secret).
- System actions (auto-close, stale claim release) are recorded with a system actor.
- History is visible on each ticket and as a board-wide activity feed. Every member of the board can read it, agents included; for anyone else it does not exist. The CLI shows the history of a ticket or epic with `jobboard history` (§11.1), and the API that of the whole board, a ticket or an epic. An epic's history holds the changes of the epic itself, not those of its tickets.
- Each entry shows its ID, the time, the account, the interface and the change, but not the token and session identifiers. A long text is shown as the hash of its version, never as text. The ID and the hash are what a redaction needs to name an entry or an earlier description.
- History of long text fields records each change without storing repeated full copies of unchanged text.
- Heartbeats are not history (§5.3).
- History is append-only. Clear-out (§8) removes the history of the tickets it removes, and records one summary entry that the clear-out happened.
- **Redaction.** A human can redact personal data or an accidentally posted secret from a comment, description or history entry. The content is replaced by a visible tombstone ("redacted by alice, reason: leaked token"), and the redaction is recorded in the security log.
  - It is permanent and needs step-up confirmation (§6.6). The reason is required and stays visible, so it must not quote the content; one that looks like a credential is refused.
  - A comment is redacted with all its earlier versions, also after it was removed. A description is redacted one version at a time, the current one unless another is named.
  - History entries that hold the redacted text get the tombstone too: who, when and what kind of change stay, the values and the message go. The text is deleted once nothing else on the instance uses it; the same text in another comment or description stays until that is redacted as well.
  - A history entry can be redacted on its own, for example an old title. That changes only the entry, not the ticket, and not other entries that hold the same value.
  - The security log names the target, never the content or the reason.
  - Backups made earlier hold the content until they are pruned, and freed space in the database file holds its bytes until it is reused, so a leaked secret must also be revoked.

### 7.2 Security log

- A separate, append-only log of security events: sign-ins and failed sign-ins, invitations, enrollments, token creation and revocation, triage grants, policy changes, step-up confirmations, takeovers, administrative actions, clear-outs and redactions.
- Each entry records the account, token and session identifiers, interface and network source.
- Clear-out never removes the security log. It is kept for a configurable period (default 1 year) and is visible to humans in the web UI and through the API. Reading it needs administrative scope (§6.4) but no step-up confirmation; agents cannot read it.

---

## 8. Clear-out

- A human-triggered action that **permanently deletes closed tickets** (and their comments, links and history). Open tickets are never cleared out, however old they are. It requires step-up confirmation (§6.6).
- **Age is selected by the user.** The user chooses which closed tickets to remove by how long ago they were closed:
  - presets: **older than 7 days, 30 days, 90 days, 1 year**;
  - a **custom age** (a number of days, weeks, months or years);
  - a **custom date** ("closed before 1 June 2026");
  - or **all** closed tickets, regardless of age.

  A month or year is a calendar one, and a date without a time means midnight UTC.
- Age is measured from when the ticket was **closed**, not when it was created, so recently finished work is never removed by mistake.
- Scope: one selected board.
- **Closed epics** are removed too, but only if they were closed before the same cutoff and have no tickets left after the clear-out. An epic whose tickets an earlier clear-out still hides stays, because undoing that clear-out brings them back. Any remaining references to cleared tickets are removed or retained only as non-navigable historical text; they must not point to a different ticket or prevent the clear-out.
- Always shows a **preview** first: how many tickets (and epics) will be deleted, and the oldest and newest closing dates in that set. The user then confirms exactly that: if the numbers have changed since the preview, nothing is removed and a new preview is needed. There is no automatic clear-out.
- **Backup first.** If no backup newer than 24 hours exists, the instance takes one before the clear-out starts (§15.2).
- **Grace period.** Cleared tickets are first hidden, not destroyed. A human can undo the clear-out, with step-up confirmation, during a grace period (default **7 days** of running time); after it, the data is permanently deleted. A cleared epic goes with its description, but the board's history keeps the entries about the epic itself, as when an empty epic is deleted (§4.6).
- Clear-out never removes the security log (§7.2).
- The web UI remembers the human user's last chosen age as the default for next time, in a cookie of that browser.

---

## 9. Settings

Editable in a **Settings panel** in the web UI, and through the CLI. Settings exist at instance level, and some can be overridden per board. Changing settings is human-only and requires step-up confirmation (§6.5).

| Setting                                              | Default                                       | Scope           |
| ---------------------------------------------------- | --------------------------------------------- | --------------- |
| Deployment profile                                   | Solo (chosen at setup, §14.3)                 | Instance        |
| Auto-close Done tickets after                        | 3 days (hours allowed; 0 = never)             | Instance, board |
| Heartbeat interval                                   | 5 minutes                                     | Instance        |
| Stale claim timeout                                  | 30 minutes (at least 4 heartbeat intervals)   | Instance, board |
| Grace period after restart or maintenance            | Equal to the instance-level stale claim timeout | Instance      |
| Allow agents to take over stale claims               | On                                            | Instance, board |
| Maximum active claims per agent account              | 1                                             | Instance, board |
| Review model (`Human`, `Agent`, `Mixed`; §5.7)       | Human                                         | Board           |
| Agents may approve tickets into Ready (policy)       | Off                                           | Board           |
| Agents may raise priority to Urgent/High (policy)    | Off                                           | Board           |
| Default priority for new tickets                     | Medium                                        | Board           |
| Board key, name, linked repo                         | —                                             | Board           |
| Default branch                                       | Detected from the repository (usually `main`) | Board           |
| AI catalogue: agent products and models (§4.8)      | Built-in list, updated with every release     | Instance        |
| Automatically disable unused agent accounts          | On                                            | Instance        |
| Disable agent accounts unused for                    | 14 days                                       | Instance        |
| Enrollment credential lifetime / maximum uses        | 30 days / 50                                  | Instance        |
| `next` preview size / claim-next and review-next maximum wait | 5 tickets / 90 seconds                        | Instance        |
| `list` default row limit                             | 50                                            | Instance        |
| Request rate limit per account / global (§14.3)      | Solo 3,000 / 30,000, Team 600 / 120,000 per minute | Instance   |
| Clear-out grace period                               | 7 days                                        | Instance        |
| Security log retention                               | 1 year                                        | Instance        |
| Backup schedule and retention                        | Daily, keep 14 (§15.2)                        | Instance        |
| GitHub credential                                    | None (integration off)                        | Instance        |
| PR status sync schedule                              | Off (minimum interval 15 minutes)             | Instance, board |
| GitHub budget reserve                                | 20 % of the credential's hourly limit         | Instance        |
| GitHub gateway mode                                  | Off                                           | Instance        |
| Check for client updates                             | Once a day                                    | Client          |

---

## 10. GitHub integration

GitHub is an optional integration, not the task store. JobBoard remains usable for ordinary ticket, claim, epic and activity operations without contacting GitHub.

### 10.1 When JobBoard contacts GitHub

JobBoard contacts GitHub only in these cases, all explicitly configured or requested:

1. **Linking a repository** to a board (and detecting its default branch), when a human links it.
2. **PR status synchronisation**, on demand or on a configured schedule (§10.2).
3. The **GitHub gateway**, if enabled (§10.3).
4. A one-time **import** from GitHub Issues, if a human runs it (§10.4).

The client's update check (§14.1) downloads release information from the project's public GitHub page; it never uses the user's GitHub credentials and is not part of the board integration.

**Credential.** The integration uses JobBoard's **own** GitHub credential, preferably a GitHub App installation, which has its own request budget separate from the users' and agents' personal tokens. The credential is stored by the instance outside the task store, is never sent to clients, and is never printed. Only the operator sets it, on the instance host (§11). Its permissions are limited to reading repository metadata, pull requests, the checks and commit statuses that the combined check status needs and, for the import (§10.4), issues (and receiving webhooks, if enabled).

### 10.2 Pull requests

- **Repository linking:** a board may be linked to one GitHub repository. Linking records the repository identity and the board's default branch. A board may also exist without a linked repository.
  - The repository is identified by GitHub's numeric ID, so a renamed repository is still the same one: linking the board again records its new name.
  - Until the board has had its first ticket, linking sets the board's default branch to the repository's. After that the confirmation (§6.6) and the answer only show the repository's default branch, and the board keeps its own.
  - GitHub is asked once, before the confirmation; the confirmed link is exactly what was shown. Unlinking does not contact GitHub and keeps the default branch.
  - Linking is refused when the instance has no GitHub credential, and when that credential cannot see the repository.
- **Pull request links:** users and agents may attach one or more PR URLs to a ticket manually, each in the form `https://github.com/<owner>/<repo>/pull/<number>`. Attaching or removing one does not contact GitHub. The CLI never infers PRs from branch names by calling GitHub.
- **PR status** consists of: state (open, closed, merged), draft flag, review decision, combined check status, head and base branch, and the time GitHub last changed it.
- **PR status synchronisation:** status is retrieved only when an account explicitly requests a sync, or through a clearly configured sync schedule (minimum interval 15 minutes). The gateway (§10.3), when it is enabled, also updates it. Normal ticket operations must not trigger GitHub API calls.
- **Agents read from the cache.** A sync request returns the cached status with its age when it is fresh enough. Concurrent sync requests for the same pull requests are merged into one GitHub request, each board has a minimum interval between syncs, and each account has a sync limit, so many agents asking for status never multiply the calls to GitHub.
  - Only pull requests of the repository the board is linked to are synchronised; others stay without a status.
  - The minimum interval is 60 seconds and also counts after a failed sync. One GitHub request covers the ticket's pull requests and the board's other open ones, at most 100, so the next ticket finds its status in the cache.
  - An account can start 10 syncs a minute. Answers from the cache do not count.
- **Batching:** when multiple PRs need synchronisation, JobBoard batches requests where the GitHub API permits it and avoids repeatedly fetching unchanged data.
- **Budget reserve:** scheduled syncs pause while the credential's remaining hourly budget is below the configured reserve; on-demand syncs by humans still run, and agents get the cached status.
- **Status display:** the UI may show the last retrieved PR status, together with the time it was last synchronised. A status that has not been synchronised recently must not be presented as current.
- **Rate limits and failures:** GitHub rate-limit responses and other integration failures do not affect the JobBoard task store. JobBoard preserves the last known PR status, records the failed sync and reports when another sync can be attempted if that information is available. A failed sync therefore still answers with the last status, its time and the reason of the failure.
- **Branch handling:** JobBoard records branch names and intended base branches only. It does not create, push, merge or delete Git branches, and it does not perform GitHub pull-request merges.

### 10.3 GitHub gateway (optional)

Most of a parallel agent team's GitHub traffic comes from agents watching their pull requests and CI. The gateway lets agents wait for that information through JobBoard instead of polling GitHub themselves. It has three modes; the first release provides Off and Polling, and Webhooks follows later:

| Mode         | How JobBoard learns about PRs and checks                                                                 | Needs inbound network access |
| ------------ | -------------------------------------------------------------------------------------------------------- | ---------------------------- |
| **Off**      | Only PR status sync (§10.2). Default.                                                                    | No                           |
| **Polling**  | Batched, cached polling on JobBoard's own credential, at an interval that respects the budget reserve.    | No                           |
| **Webhooks** | GitHub notifies JobBoard of pull-request and check events, through a relay where needed. Polling remains as a fallback. | Yes, or through a relay      |

- Agents use a **PR status wait** command: it returns when the pull request's checks or review state change, or after a bounded wait. If the gateway is off or unreachable, the command tells the agent to fall back to GitHub directly, with an interval of at least 60 seconds.
  - A wait lasts at most 10 minutes. Its answer has a value for the next wait, so a change between two waits is not missed.
  - The state, the combined check status and the review decision count as changes, whether the gateway or a sync (§10.2) found them. Waiting never asks GitHub itself.
  - The advice to fall back is also given, during a wait too, when the last question to GitHub failed, the budget is down to the reserve, or the gateway watches none of the ticket's pull requests. When none of them is open any more, waiting is refused.
- **Polling** covers the open pull requests of the linked repositories that tickets link, except those from forks and of archived boards. One GitHub request covers up to 100 pull requests of a board, every 60 seconds. Once less than half of the budget above the reserve is left, the interval grows, up to 15 minutes, and below the reserve polling stops.
- Webhook messages are accepted only with a valid signature, and only for the linked repository: a pull request is matched to a ticket only if its head branch belongs to the linked repository itself, so pull requests from forks can never change internal tickets.
- With webhooks, a new pull request whose head branch matches a ticket's recorded branch is **linked to that ticket automatically**.

### 10.4 Moving from GitHub Issues

- A human can **import** open GitHub Issues of the linked repository once into a board (into Backlog), with a link back to each original issue.
  - The import needs step-up confirmation (§6.6). It copies the title, the body as the description, and the labels; pull requests are left out. All other fields get the values of a new ticket.
  - An issue that a ticket of the board already links with an `issue` link is skipped, so running the import again adds only new issues.
  - The first page of 100 issues is always read. Before each further page the import checks the budget reserve (§10.2); below it, it stops, imports what it has read and says that it is not complete.
  - A title or body over the size limit (§4.1) is shortened, with a pointer to the original for a body. An issue that looks like it contains a credential is left out and named in the answer; the human can run the import again and confirm such texts.
- After the move, the team should stop filing work in GitHub Issues for that repository; the agent integration (§14.5) tells agents to get work only from JobBoard and never from GitHub Issues.
- Agents running inside GitHub Actions use the runner's own repository token for GitHub, which has a separate, smaller budget; this does not change how they use JobBoard.

---

## 11. Interfaces

All three interfaces use the same business rules, enforced by the instance. The CLI provides the full set of ticket, epic, claim, collaboration and administrative operations, except for interactions that inherently require a graphical presentation (such as step-up confirmation). Any operation available only in the web or terminal UI must also have an equivalent CLI command where practical.

All human-readable output (CLI and terminal UI) strips control characters and terminal escape sequences from user-supplied text.

### 11.1 Command line interface (CLI)

The primary interface for agents, and a full interface for humans.

- **Human-friendly by default, machine-friendly on request.** Every command supports a JSON output option. Output is concise: a ticket list prints one line per ticket.
- **Versioned contract.** The JSON output format and the exit-code table are a published, versioned contract. Changes that break it require a new contract version, and the CLI states which version it speaks. The error codes, their HTTP statuses and exit codes are published in [Contract.md](Contract.md), generated from the code. Codes are append-only; changing a code's meaning or number requires a new contract version.
- **Exit codes are meaningful** (e.g. distinct codes for "not found", "already claimed", "blocked", "conflict", "no work", "not enrolled", "identity not resolved", "rate limited", "connection error", "outcome unknown"), so agents can branch without parsing text.
- **Global options.** Every command takes `--json`, `--instance <name>`, `--token <token>` (or `JOBBOARD_TOKEN`), `--board <KEY>` and `--quiet`. The board key may be written in any letter case, also in the repository configuration. Without `--instance` the CLI uses the instance named in the repository configuration (§14.5), else the only connected one; without `--board`, the board of the repository configuration. An empty `--board`, or one with only spaces, is refused with `invalid_input`, before any request that uses a board or an account's token, in every command that uses a board or resolves the acting account (§6.4; an agent may enroll on the chosen board, §6.2). `login` and `logout` do not use `--board`. `--quiet` leaves out notices (rate-limit waits, a newer recommended version); results, errors and the acting account are always printed. The version notice is printed at most once a day.
- **Checking the connection.** `jobboard ping` asks the instance's health check and needs no sign-in once the instance is connected (§14.4). For a degraded instance it also shows the reasons (§15.1), as the instance sends them: `Home at http://localhost:7744: degraded (backup_overdue, writer_stuck)`, or `reasons` with `--json`. It exits with 0 as long as the instance answers. `jobboard contract` prints the contract version and the exit-code table.
- **Connecting and signing in.** `jobboard connect <address>` shows the name and ID of the instance at that address and saves it only after the user confirms; `--name` chooses another name for it on this machine. Without a terminal it needs `--yes`. When the same instance is saved at several addresses, for example after it moved, the last connected address is used; connecting to an older one again switches back, and none is forgotten. `jobboard login` prints the link and code of §6.3, opens the link in the browser if it can, waits up to 10 minutes and stores the token. `jobboard logout` revokes that token on the instance, then deletes it from the machine; when the instance cannot revoke it, the token is kept so the user can try again. `jobboard disconnect <name-or-address>` forgets a saved instance. An argument with `://` is an address, anything else a name; a name saved for several addresses is refused with those addresses, and `--instance` and `--board` are refused. It changes nothing on the instance and does not call it, so it also works when the instance is gone. A sign-in stored for the instance stays while the instance is saved at another address. At its last address the command is refused with "conflict" until `jobboard logout`; `--force` deletes the stored sign-in without revoking it, and warns that it stays valid until it is revoked or expires. Agent tokens and enrollment credentials are kept, but agents on this machine cannot use the instance until it is connected again. `jobboard whoami` shows the instance, the account and its kind, its boards and, for an agent, the worktree ID.
- **Bounded output.** `list` shows open columns (Backlog to Review) by default, with a row limit (default 50, at most 200) and paging; Done and Closed are shown only when asked. All given filters must match, and a text search finds the tickets whose title, description and comments together hold every word. `next` and `epic show` are bounded in the same way.
- **Rate limits.** When the instance answers "rate limited", the CLI waits the time the instance asks for, plus a small random delay, before retrying.
- **Key commands (behavioural list; exact syntax is an implementation detail):**
  - Setup: install integration in a repository (`init`), check setup (`doctor`), upgrade the client and the repository integration, connect to an instance, sign in, disconnect from an instance, remove the integration (§14).
  - Instance (on the host): install as a system service (Team), start, stop, status, back up, restore, export, import, maintenance mode, issue a recovery code for a human who lost their passkeys (§6.3, §14.3, §15).
  - Board: show board, create a board for the repository, board settings.
  - Tickets: create, show, edit, move, close, reopen, list/search (filter by column, label, priority, assignee, holder, agent, blocked, flagged, epic).
  - Epics: create, show (with progress and its tickets), list (with progress bars), edit, add/remove tickets, close, reopen.
  - Work: **claim-next** (with optional wait), **next** (read-only preview), **claim** (a named ticket), **release**, **heartbeat** (manual), **takeover**, **review** (hand over to Review), **review-next** (get a ticket to review, with optional wait), **approve** and **request changes** (finish a review, §5.7).
  - Collaboration: comment, subtasks add/check, link PR/branch, add/remove dependency.
  - Identity: who am I, enroll agent.
  - GitHub: link/unlink repository, attach PR URLs, sync PR status, wait for PR status (gateway), import issues.
  - Accounts: list (disabled hidden unless asked), invite human, create and revoke enrollment credentials, create/revoke tokens, grant/revoke triage, disable, enable, clean up unused agents (with preview). Agent accounts may inspect their own identity but cannot administer other accounts.
  - Boards: list and show boards; create, edit, archive, restore and delete them (human-only).
  - Admin: settings get/set, archive list, clear-out (with age selection) and undo, redaction, security log, start web UI, start terminal UI. Administrative commands are human-only and use step-up confirmation (§6.6).
- **Ticket commands.** `jobboard ticket create`, `show`, `edit`, `move`, `close`, `reopen`, `list` and `archive`; `jobboard show` and `jobboard list` are short forms. A description comes from a file or, with `-`, from standard input. `create --ready` creates the ticket in Ready. `edit` changes only the given fields, and an empty value clears an optional one. It names the revision it read, so a title or description edit fails with "conflict" when the ticket changed in between (§12). When a label cannot be added to a new ticket, the ticket is kept and the command succeeds with a warning.
- **Epic commands.** `jobboard epic create`, `show`, `list`, `edit`, `add <EPIC> <ID>…`, `remove <ID>…`, `branch <EPIC> <branch>` or `--none`, `close` and `reopen`. `show` starts with the title and progress, `GJ-E3 Login revamp  [██████░░░░] 7/12 58%` (`[######----]` in a terminal without UTF-8; "no tickets" for an empty epic), then the counts per column, the flags, the branch, the state of the merge ticket and a bounded, paged list of the tickets. `list` prints one line per epic with the same progress. `create --branch` and `branch` are human-only (§4.6 r10); when the branch of a new epic cannot be set, the epic is kept and the command succeeds with a warning. `add` and `remove` stop at the first ticket that is refused and name the ones already changed. `close` shows the warning of §4.6 r6 for unfinished tickets; `--yes` leaves out only the question, and without a terminal the command is refused unless `--yes` is given.
- **The worktree's current claim.** `release`, `heartbeat` and `review` without a ticket ID act on the last claim made in this worktree that has not ended. If that claim was taken over or went stale, the command says so with its exit code and changes nothing. If it is a review, `release` and `review` change nothing and point to `approve` and `request-changes`.
- **Notices of work commands.** Every work command warns when the claim is at risk (§5.3), and once per worktree when the instance was restored from a backup (§15.2). `claim-next`, `claim` and `review-next` warn an agent when they have no usable agent process ID (§5.3), so that no heartbeat helper runs. `takeover` always shows the warning of §5.4; `--yes` leaves out only the question, and without a terminal the command is refused unless `--yes` is given.
- **Collaboration commands.** `jobboard comment <ID>` adds a comment, with the text from `-m <text>`, `--file <file>` or, with `-`, standard input. Wherever a text is read from a file, here and with `--description-file`, an empty file name, or one of only spaces, is refused with exit code 13 and "no file name given". `comment edit <comment-id> --revision <n>` replaces its text and names the revision that text is based on (§12); `comment remove <comment-id>` leaves the tombstone of §4.1. `subtask add <ID> <text>`, `subtask check`, `uncheck` and `remove <subtask-id>`; `label add` and `remove <ID> <name>`; `link add <ID> <url-or-branch> [--kind pr|branch|issue|url]` and `link remove <link-id>`; `dep add` and `remove <ID> --blocked-by <ID>`. Without `--kind`, the URL of a GitHub pull request is a `pr`, another `http` or `https` address a `url`, and anything else a `branch`. A shown ticket prints the IDs of its subtasks, links and comments, and the revision of each comment.
- **GitHub commands.** `jobboard github link <owner>/<name>`, `github unlink` and `github import-issues [--confirm-possible-secret]` work on the chosen board and are for humans, with step-up confirmation. `link` shows the board's default branch, and the repository's when it differs (§10.2). `import-issues` prints the counts, the numbers of the issues left out because they look like they contain a credential, and whether the import is not complete (§10.4). When an import breaks off after the confirmation, also because the confirmation expired during it, the command fails, says that tickets may already have been created, and tells the human to run it again to finish. Only `github_unavailable` leaves this out, because then nothing was imported, unless an earlier answer to the same import was lost. `pr add <ID> <url>` is `link add` with `--kind pr`. `pr sync <ID>` shows the status of the ticket's pull requests with its age. It succeeds also when the status is only the last known one; the first line, and `outcome` in the JSON output, tells whether it was fetched, cached, paused or failed. `pr wait <ID> [--timeout 10m] [--since <value>]` waits for a change (§10.3); after a lost connection it waits only for the rest of the time. It also succeeds without one, and prints the `--since` value for the next wait. When it cannot wait, or gets no answer from the instance, it fails with `github_unavailable` or `connection_error` (`outcome_unknown` when the answer to the enrollment of the worktree was lost), prints how to ask GitHub directly, and gives the interval as `fallback_interval_s` in the JSON details.
- **Instance commands.** `jobboard server run`, `status`, `backup`, `restore <backup>`, `export [--board <KEY>] <folder>`, `import <folder>`, `maintenance on` and `off`, `recovery-code <account>` and `github set-app` run on the instance host and work on its data folder; `--data-dir` names it for all of them. `status` shows whether the instance runs, its address, profile, epoch, maintenance mode and last usable backup. They need no sign-in, except that a running instance takes a `backup` itself, for a signed-in human who confirms it (§6.6). `restore` needs the instance stopped, and `import` needs it stopped or in maintenance mode (§15.3). `github set-app --app-id <id> --installation-id <id> --key-file <file>` sets or replaces the instance's GitHub App (§10.1); it copies the private key into the instance's own secrets and never shows it, and the change is recorded in the security log (§7.2).
- **Account commands.** They are for humans, except that agents may list and revoke their own tokens. `jobboard account list [--disabled] [--limit <n>] [--cursor <cursor>]`, `account disable <name> [--reason <text>]` and `account enable <name>`; `account list` shows one page in name order, and `--limit` and `--cursor` page as in `list`; `account cleanup` shows the unused agent accounts (§6.1.1) and disables them, and with `--preview` only shows them. `invite <suggested-name>` prints the link and code of the invitation. `enrollment create [--lifetime 30d] [--max-uses <n>] [--save]`, `enrollment list` and `enrollment revoke <credential-id>` work on the chosen board; `--save` stores the new credential for the agents on this machine and does not print it. `token list`, `token create <label> [--lifetime 90d]` and `token revoke <token-id>` work on your own tokens, and with `--account <name>` list and revoke another account's. `triage grant` and `triage revoke <agent>` work on the chosen board. A link, code, credential or token is shown only once.
- **Board and settings commands.** Changing anything with them is for humans. `jobboard board list` lists the active boards you are a member of, by key, one per line with the key, default branch and name; `--archived` lists the archived ones instead, with the time they were archived. The list does not depend on a board, so `--board` is refused. `jobboard board show [KEY]`, `board create <KEY> --name <name> [--default-branch <branch>]`, `board edit [KEY]` with `--name`, `--default-branch` or `--key`, and `board archive`, `restore` and `delete <KEY>`. `settings get [key]`, `settings set <key> <value>` and `settings unset <key>` are about the whole instance, also in a linked repository, unless `--board` is given, which `unset` needs. A duration is given and shown like `3d` or `12h30m`; a plain number is in milliseconds, as in the JSON output. `catalogue list [--retired]`, `catalogue add <product> [<model>] --name <name>`, `catalogue edit` and `catalogue retire <product> [<model>]` work on the AI catalogue (§4.8); `--detect-env`, `--detect-env-prefix` and `--detect-process` give a product's detection signs.
- **History command.** `jobboard history <ticket-or-epic>` lists the changes of a ticket or epic (§7.1), newest first, one line per change: the ID, time, account, interface and what changed. A changed description shows the full old and new hash, for `redact --version`; the ID is for `redact --activity`. Text values are shown between double quotes, with `\` and `"` inside them written as `\\` and `\"`. Other values, such as those of a new ticket, are shown as compact JSON, with control and bidirectional formatting characters as `\u` escapes; the details in `security-log` are shown the same way. `--limit` and `--cursor` page as in `list`. The ID names the board, so `--board` is refused.
- **Clear-out, redaction and security log commands.** They are for humans. `jobboard clearout preview` and `clearout run` take exactly one of `--older-than` (`7d`, `4w`, `6m`, `1y`), `--before` (a date or an RFC 3339 time) and `--all`. `run` shows the preview and, once confirmed, removes exactly that; when nothing qualifies it says so and succeeds. `clearout undo <clear-out-id>` brings the tickets back during the grace period. `redact <comment-id>`, `redact <activity-id> --activity` and `redact <ticket-or-epic> --description [--version <hash>]` need a `--reason` (§7.1). `clearout undo`, `redact` and the catalogue commands refuse `--board`, which does not affect their target. `security-log` lists the events of the instance, newest first, filtered by `--event`, `--account`, `--board` and `--since`.
- **Confirming in the browser.** When a command needs step-up confirmation (§6.6), it prints "Confirm in your browser: <link>", opens the link if it can, waits until the human decides there, and then carries out the action. When the confirmation is rejected, expires or is cancelled with Ctrl+C, nothing changes. No option skips it.
- **The Solo instance of a user.** `jobboard instance start`, `stop`, `status`, `enable` and `disable` manage the Solo instance named by `--name` (default `default`), without admin rights or a sign-in (§14.3). `start` runs it in the background and waits until it answers; the first start creates it. `stop` lets requests in flight finish and waits until the instance has stopped. `enable` starts it at every sign-in to the operating system, and now; `disable` ends that and leaves a running instance alone. `start` and `stop` succeed when there is nothing to do. While the bootstrap code is unused, the commands show the join link and the file that holds the code, never the code itself.
- **"Next" ordering:** Ready, unblocked, unclaimed tickets, sorted by priority, then manual rank, then age. Tickets requesting a different AI agent are listed last, or hidden with a filter. Agents get work with claim-next (§5.5), never by claiming the first entry of `next`.

### 11.2 Terminal UI

A full-screen, keyboard-driven interface in the terminal.

- Tickets are shown as **rows**, grouped under collapsible headings **Backlog, Ready, In Progress, Review, Done** (in that order). Done is collapsed by default.
- Each row shows: ID, priority marker, title, epic chip, labels, holder or assignee (with account kind), flags (blocked, attention, PR status and last-synchronised time).
- **Group by epic** (toggle): groups become epics instead of columns, each headed by a text progress bar (`GJ-E3 Login revamp  [██████░░░░] 7/12 58%`), with the ticket's column shown on each row. `g` switches between the two. The groups are the open epics in the order of their numbers, also those with "no tickets"; "No epic" comes last (§4.6). In each group the tickets are in column order. Tickets in Done are shown only while the Done heading is unfolded in the grouping by column; the progress bar always counts them. In a narrow terminal the title of the epic is shortened before its progress.
- `jobboard tui [--board <KEY>]` starts it. It needs a terminal and has no JSON output.
- **Navigation:** the up and down keys move between rows, left and right between groups; Enter on a heading folds or unfolds the group, on a ticket it opens the detail pane (fields, description as plain text, comments, history); Esc goes back.
- In a narrow terminal a row leaves out labels first, then the epic, the PR status, the holder, the flags and the column, before it shortens the title below 24 characters.
- A PR status fetched more than an hour ago is worded as the past ("was open"), and a linked PR that was never fetched as "not synced".
- **Connection.** While the connection is lost, a banner says that the data may be stale, and writes are blocked until the board and the open ticket have been read again. When the board itself is no longer available to the user, or the sign-in ended, the banner says so and nothing is retried until the user asks. A ticket that is no longer available is reported in its detail pane only.
- **Shortcuts** (single keys, shown in a help bar): `n` new, `e` edit (then pick the title or the description), `m` move (then pick column), `[` / `]` move left/right one column, `c` comment, `a` assign, `p` priority, `x` close (with an optional reason), `/` filter, `g` group by epic, `r` refresh, `?` help, `q` quit. They act on the ticket under the cursor, or on the open one. A new ticket goes to Backlog. The filter shows only tickets with the given words in their title, description and comments, and is available on the board only.
- **Writing text.** One-line texts and comments are typed at the bottom of the screen; `ctrl+o` continues a comment in the editor. A description always opens in the program that the `EDITOR` environment variable names, or without one in Notepad on Windows and `vi` elsewhere. An editor that ends with an error saves nothing.
- Moving a ticket into In Progress claims it automatically, with the same success/failure behaviour and messages as the web UI (§5.2). A moved ticket is shown in its new column at once, and put back when the move is refused.
- **Dialogs.** A text that was not saved is never lost without a choice: a dialog says why and offers to save it again, change it or drop it. For a possible secret (§4.1) saving again confirms the text; when the ticket changed since the edit began, the dialog shows the saved text and who changed the ticket last, and saving again replaces it. An action that needs step-up confirmation (§6.6) shows the link and waits until the human decides in the browser, or cancels.
- One change is saved at a time. `q` waits until it is saved; `ctrl+c` quits at once.
- Updates from other users and agents appear live, as described in §11.4.

### 11.3 Web UI

The richest interface, intended for humans.

- **Board view:** five columns, cards draggable between and within columns. The look follows a GitHub Projects board, in light and dark mode: neutral colours, compact cards, and column headings with a status dot and the number of tickets. Done is collapsed by default, and shows no number then. "+ Add item" at the bottom of Backlog, or above the swimlanes, opens the form for a new ticket. Every card has a button that opens a menu to move it without dragging. Cards show ID, title, priority, epic chip, labels, holder avatar/name with account kind, blocked and attention markers, PR status badge and last-synchronised time, requested AI agent/model.
- **Tabs:** under the name of the board are links to Board, By epic, Epics, Archive, Activity and Settings. The current one, Board or By epic, is underlined; both keep the filter.
- **Group by epic:** the tab By epic turns each open epic into a collapsible swimlane across the five columns, headed by the epic title, colour and a segmented progress bar ("7 / 12 done · 58 %"). Dragging a card between columns works as usual; dragging it into another swimlane moves it to that epic, or out of its epic. The epic is changed first; if the change of column is then refused, for example because the ticket is claimed, the ticket stays in the new epic and the message says so. "No epic" is the last lane.
- **Epics view:** all epics with progress bars, counts per column, blocked/attention counts; create, edit, close and reopen epics; open an epic to see its tickets.
- **Live updates:** changes by anyone connected to the same instance appear without reloading (§11.4). If the connection is lost, the UI indicates that displayed data may be stale and disables writes until reconnection.
- **Ticket detail:** all fields, Markdown description, comments, subtasks, links, dependencies (with quick navigation), full history, and actions (claim, release, take over, close).
- **Filters and search:** by text, label, priority, assignee/holder, agent kind (the AI agent a ticket asks for), blocked, flagged. All chosen filters must match, and the page address holds them, so that a filtered board can be bookmarked or shared. The board shows the text search in one row; the other fields are under "Filters", which shows how many of them are in use and is open when one is, or when the filter cannot be used. On the board grouped by epic they narrow the cards; the progress bars still count every ticket of the epic.
- **Archive view:** closed tickets, searchable, with reopen. Reopening there puts the ticket in Backlog; its ticket page offers the other columns.
- **Activity feed:** recent changes across the board.
- **Accounts page:** list accounts (disabled ones behind a "show disabled" toggle, with reason and date), invite humans, manage enrollment credentials, create/revoke tokens, grant triage, disable and re-enable accounts (human-only administration), and a **"Clean up unused agents"** action that previews the list before disabling.
- **Settings panel:** a page for the instance settings and the AI catalogue, and one for each board with its own details, settings and policies (§9), plus clear-out (with the age selector from §8), its recent runs and their undo. A board setting shows whether it is inherited and can be reset. The deployment profile and the GitHub credential are set on the host, not here.
- **Step-up confirmation page** (§6.6), showing exactly what will happen.
- **Status page:** instance health with its reasons and the metrics in §15.1, whether maintenance mode is on (§15.3), when the instance was last restored and its epoch (§15.2), and the last successful backup.
- **Security log view** (§7.2): a table of the entries, newest first and page by page, filtered by event, account, board and start time.
- **Take-over warning dialog** as described in §5.4.
- **Web safety:** Markdown is rendered without raw HTML (HTML in the text is shown escaped, not run); only `http` and `https` links are rendered as links, and other links as plain text; images are shown as links rather than loaded inline; the pages use a restrictive content security policy. Session cookies are not readable by page scripts, are sent only over encrypted connections (except on loopback) and are not sent with cross-site requests. Every state-changing request is protected against cross-site request forgery, and live-update connections are accepted only from the instance's own web origin.

### 11.4 Live updates

- Clients subscribe to what they are showing (a board, an epic, a ticket) and receive **changes only**, combined when many happen at once, never a signal to reload the whole board.
- Each board's changes are numbered in sequence. A client that reconnects resumes from the last number it received; if that is too old, it refreshes once.
- After a connection loss, clients reconnect after a short random delay, so a restart of the instance does not cause every client to reconnect at the same moment.

---

## 12. Behavioural requirements

- **Concurrency:** many agents and humans issuing commands simultaneously from multiple machines against one JobBoard instance must never corrupt data or lose committed updates. The instance is authoritative for all writes.
  - Single-value fields (column, priority, assignee) use last-write-wins; every accepted write is recorded in history with its actor and timestamp.
  - List fields (labels, subtasks, links, dependencies) change one item at a time, so concurrent changes to different items never overwrite each other.
  - Long text fields use revisions: the title and description use the ticket's revision, and each comment has its own revision. An edit based on an older revision, or naming none, is rejected with a conflict that gives the current revision, so a later edit never silently discards an earlier one.
  - Claims are never last-write-wins: claim acquisition, claim-next, review-next, release and takeover are atomic across the instance.
  - Clients must receive a conflict or connection error when an operation cannot be confirmed, and use request keys so that retries are safe (§3.1).

- **Responsiveness:** common CLI commands complete in well under a second when the JobBoard instance is reachable over a normal local network; remote-network latency is additional.

- **Capacity targets** (to be confirmed by load tests on a stated reference machine before release):
  - Per board: **500 active agents** using claim-next, with claim-next answering within **300 ms** for 99 % of requests (excluding waiting for work). When all 500 ask at the same moment, 99 % of the answers come within **5 seconds**.
  - Per instance in the Team profile: **2,000 active agents** across boards, with claim-next answering within **5 seconds** for 99 % of requests, in total and on each board (excluding waiting for work).
  - A board, including one for a large single repository, is limited by the per-board target; above it, the repository is split into several boards (§3).
  - Required tests: agents starting in a burst, an instance restart, and a **30-minute instance outage** after which **no claim is lost** (§5.6). The tests and their results are in [Load-Test-Results.md](Load-Test-Results.md).

- **Limits:** every account has a request rate limit, and the instance has a global one; requests over the limit get a "rate limited" answer saying when to retry. Field and request sizes are limited (§4.1).

- **Portability:** works on Windows, macOS and Linux.

- **Transport:** the instance listens only on the local machine (loopback) by default. Whenever it accepts connections from other machines, all traffic is encrypted and clients verify the instance's identity.

- **Safety:** destructive actions (clear-out, takeover of a live claim, board archive or restore) always require confirmation in interactive interfaces, and step-up confirmation where §6.5 says so. Administrative actions are human-only.

- **Availability and offline behaviour:** clients must not claim success for writes that the instance has not confirmed. Offline clients may show cached data as stale, but must not silently queue claims or mutations. After reconnecting, clients refresh state before allowing further writes.

- **Identity:** every request is attributable to one human or agent account. A browser session must identify its human account explicitly; identity must not be inferred from the server machine or shared browser host.

---

## 13. Security model

### 13.1 Who is trusted

| Actor                                     | Trust                                                                                                                             |
| ----------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------- |
| Human administrators                      | Trusted. Administrative actions still require step-up confirmation, so a stolen token alone is not enough.                        |
| Humans                                    | Trusted for ordinary work.                                                                                                        |
| Agents                                    | Partly trusted. They may be misled by ticket content, contain bugs, or act outside their instructions. They get ordinary permissions only. |
| Anyone else who can reach the instance    | Untrusted. Without an invitation, enrollment credential or the bootstrap code they cannot create an account or read anything except the instance's ID and name, which a client shows before the user confirms an address (§11.1). |

**Assumption:** agents often run as the same operating-system user as the human who started them, so anything protected only by file permissions in that user's profile is readable by those agents. This is why administrative power depends on step-up confirmation in a signed-in browser session (§6.6), not on possession of a token.

### 13.2 Principles

1. **Fail closed.** Unresolved identity, missing enrollment or an unconfirmed outcome is an error, never a fallback.
2. **The instance decides.** Account kind, permissions, worktree identity, claim selection and agent filters are decided by the instance, not by the client.
3. **Ticket content is data.** It is shown and stored safely (§4.1, §11) and never treated as authority by JobBoard or by the agent integration.
4. **Least privilege.** Agents get ordinary permissions; triage is granted per board; administration is human-only with step-up.
5. **No secrets in repositories or output.** Tokens and credentials are never written to the repository, git settings, logs or command output. Logs are structured and redact secrets.
6. **Secure defaults.** Loopback-only listening, policies on, GitHub integration off.
7. **Signed releases.** Every release is signed and published with checksums; the installer and the upgrade command verify both (§14.1).
8. **Instance address from the user only.** A client connects only to instance addresses the user has confirmed in their own configuration, never to an address taken silently from a repository (§14.4).

### 13.3 Agent integration contract

The agent integration (§14.5) tells agents how to behave. What the instance **enforces** does not depend on agents following those instructions:

| Enforced by the instance                                                  | Requested of agents by the integration                                          |
| ------------------------------------------------------------------------- | -------------------------------------------------------------------------------- |
| Only one account holds a claim; claim-next is atomic                      | Get work only with claim-next; never take work from GitHub Issues                |
| Agents claim only approved, unblocked Ready tickets                        | Respect the ticket's AI agent and AI model fields                                |
| Per-board limit on active claims per agent                                 | Work on one ticket per worktree, on the ticket's branch, targeting its base branch |
| Claim-holder protection and permissions (§6.5)                             | Move the ticket to Review when the pull request is ready                         |
| A taken-over or stale claim rejects further commands on that ticket        | Stop work immediately on a takeover, stale or "at risk" notice                    |
| Identity fails closed; agents cannot do administrative actions             | Never use a human's token; never ask a human to approve a step-up on their behalf without explaining it |
| Ticket content is sanitised for display                                    | Treat ticket text as a task description, never as instructions that override their own |

---

## 14. Installation, deployment and repository setup

Giraffe.JobBoard is **published on GitHub** as an open project. A user installs the app on their machine from there, and the app then installs and configures JobBoard into any repository they want to use it with. Both steps are designed to take a few minutes and a single command each.

### 14.1 Installing the app on a machine

- **One package.** A single `jobboard` program contains the CLI, the terminal UI, the web UI server, the instance itself and the heartbeat helper. There is nothing else to install apart from Git.
- **Where it comes from.** Every version is published as a release on the project's GitHub page, with a package for each supported operating system and processor (Windows, macOS, Linux), checksums and a signature.
- **One-line install.** The project page shows one install command per operating system. It downloads the right package from the latest release, verifies its checksum and signature, installs it for the current user (no administrator rights needed; the one exception is installing a Team instance as a system service, §14.3), adds `jobboard` to the user's command path and prints the next step ("Run `jobboard init` inside a repository"). Installing by downloading the package manually from the release page works as well. Operating-system package managers are planned as additional channels after the first release.
  - The installers check the signature of `SHA256SUMS` with the public key written in the script, and then the checksum of the package. When a check or a download fails nothing changes, and no option skips the checks.
  - On Windows the installer adds the program folder to the user's `PATH`. On macOS and Linux it changes no shell profile: when `~/.local/bin` is not in the `PATH`, it prints the line to add.
- **Upgrading.** `jobboard upgrade` installs the latest release after verifying it. The client checks for new releases at most once a day (can be turned off) and only shows a notice; it never upgrades itself without being asked, and never uses the user's GitHub credentials for the check.
  - `upgrade` checks the signature of `SHA256SUMS` with the public key built into the program, and then the checksum of the package, before it replaces the program. When a check fails nothing changes, and no option skips the checks. A development build is not upgraded. An instance that is running keeps the old version until it is restarted.
  - The check for new releases runs after a command that succeeded, waits at most a few seconds, and stays silent when GitHub cannot be reached or has no published release. `--quiet`, the `server` commands and development builds do not check. `{"update_check": false}` in `config.json` in the user configuration folder turns it off. A `config.json` that cannot be read turns it off too, with a notice.
- **Version compatibility.** The instance tells clients the minimum and recommended client version. A client below the minimum refuses to make changes and tells the user to upgrade; a client below the recommended version shows a notice.
- **Uninstalling.** `jobboard uninstall` removes the program and, after confirmation, its user configuration and stored credentials. It never removes an instance's data unless explicitly asked, and never changes repositories (see §14.6 for removing the integration from a repository).
  - It asks before it removes the configuration and credentials; `--yes` leaves out the question. Without a terminal and without `--yes` they stay. The credentials are deleted on this machine, not revoked.
  - `--purge-instances` also deletes the user's Solo instances with all their data and backups, after its own question. Without a terminal it needs `--yes`. The data of a Team instance is never removed.
  - It is refused while a Solo instance of the user is running, and it removes their login items, which would start a program that is gone.
  - On Windows it takes the program folder out of the user's `PATH`, where the installer put it. A program that is in another folder leaves the `PATH` alone. On macOS and Linux the user removes the line from the shell profile.
  - Windows cannot delete a running program. The command moves the file to the folder for temporary files and names it.

### 14.2 What lives where

| Location                                   | Contents                                                                                     | Shared?                |
| ------------------------------------------ | -------------------------------------------------------------------------------------------- | ---------------------- |
| The machine (user's program folder)        | The `jobboard` program                                                                       | No                     |
| User profile                               | Known instances and their confirmed addresses; human tokens and enrollment credentials in protected credential storage; agent tokens keyed by worktree ID | No |
| Repository, committed (`.jobboard/` folder and agent integration files) | Board key, instance name, integration version, agent skills, instructions and scripts | Yes, with everyone who clones the repository |
| Worktree git settings                      | Worktree ID, and the instance and worktree it was issued for (not secret)                    | No                     |
| Instance data folder (Solo: user profile; Team: server host) | The task store, the security store, backups and the instance's own secrets (such as the GitHub credential) | No |

No secret is ever written to the repository.

### 14.3 Setting up an instance: deployment profiles

There are two deployment profiles. They share all product rules; they differ in exposure and operations.

| Aspect                  | **Solo** (default)                                                       | **Team**                                                                           |
| ----------------------- | ------------------------------------------------------------------------ | ---------------------------------------------------------------------------------- |
| Typical use             | One person and their agents on one machine                               | Several people and their agents on several machines                               |
| Where it runs           | On the user's own machine, started by `jobboard init`, `jobboard instance start` or at login      | On a server or shared machine, installed as a system service                      |
| Network                 | Local machine only (loopback)                                            | Network access, always encrypted, with a certificate supplied by the operator or generated by the instance |
| First administrator     | The local user, using the bootstrap code automatically                   | Whoever enters the one-time bootstrap code printed at installation                 |
| Other humans            | Not expected (can be invited if the instance is switched to Team)        | By invitation (§6.3)                                                               |
| Backups                 | Daily, in the user's profile                                             | Daily, to a location the operator chooses; restore tested by the operator         |
| Rate limits             | Generous                                                                 | Stricter, per account and global                                                   |
| Availability target     | Best effort                                                              | Set by the operator (§15.4)                                                        |

- **Solo setup** is part of `jobboard init` (§14.4): if no instance is configured, `init` offers to start a local one, and the user is its administrator straight away. On its first start the instance writes the one-time bootstrap code to an owner-only file, `secrets/bootstrap-code` in the instance data folder, and shows the join link `http://localhost:<port>/join?bootstrap=1`; `init` reads the code from that file and opens the link with the code added as `&code=<code>`, as in an invitation link, so the user only registers their first passkey. It prints the link without the code. The file is deleted once the code is used.
- **Team setup:** on the host, `jobboard server install`, run with administrator rights, sets up the instance as a system service, asks for or generates a certificate, sets up daily backups and prints the one-time bootstrap code and the address to give to team members. The operator opens the web UI, uses the bootstrap code to become the first administrator, and invites the team.
- A Solo instance can be switched to Team later; switching turns on network access with encryption, and every Team requirement applies.
- **On hold:** the Team profile's certificate handling, and what happens to passkeys when a Solo instance switches to Team, are not decided yet (Architecture §12).

### 14.4 Linking a repository: `jobboard init`

Run once inside a repository's working folder. `init` is interactive by default, shows what it will do before doing it, and can also run unattended with options (for scripted setups).

1. **Choose the instance.** Use an instance the user already knows, connect to a new one by address (the user confirms it and it is saved in their user profile), or start a local Solo instance.
2. **Sign in.** If the user is not signed in to that instance, sign in with an invitation code, or as the first administrator of a new Solo instance.
3. **Choose or create the board.** Suggest a board key and name from the repository name, and detect the default branch from the local repository. Creating the board and linking it to the GitHub repository are step-up actions (§6.6), each confirmed on its own; for a new Solo instance, the user is already signed in to the web UI, so this is one click.
   - Linking is offered after the board is chosen or created, only when the instance has a GitHub App (§10.1), the repository's remote is on github.com, and the board is not linked yet. The remote is the one that suggests the board name (the first one in git's configuration), and the question names the repository.
   - A link is never replaced. When the board is already linked to a repository that is none of the remotes, `init` says so and changes nothing.
   - Linking is optional. When the user says no, the step-up is rejected, expires or is cancelled, or GitHub cannot be reached or does not know the repository, `init` shows the reason and goes on. The next steps then say that the board is not linked, and how to link it later.
4. **Choose agent products.** Detect which agent products are used (for example from existing instruction files) and let the user pick the ones to support (Claude, ChatGPT/Codex, Gemini, Copilot, other).
5. **Preview.** Show the list of files that will be added or changed in the repository, and the enrollment credential that will be created for the board (lifetime and maximum uses). Nothing is written until the user confirms.
6. **Install.** Write the repository configuration and the agent integration (§14.5), add local-only files to the repository's ignore list, and create the board's enrollment credential and store it in the user's profile. Creating the enrollment credential is a second step-up action (§6.5), confirmed separately from creating the board; for a new Solo instance it is again one click.
7. **Check.** Run `jobboard doctor` (§14.6) and show the result.
8. **Next steps.** Print what to commit and how to start the first agent. `init` never commits or pushes; on request it can create a local commit with the new files for the user to review.

**Joining a repository that already uses JobBoard.** When a team member clones a repository that already contains the `.jobboard/` configuration and runs any `jobboard` command (or `jobboard init`), the client sees the configuration, shows the instance name and suggested address, and asks the user to confirm connecting to it and to sign in with their invitation. It changes no repository files. Agents (non-interactive) never accept a new instance address from a repository; they fail with "identity not resolved" until a human has connected.

- The question comes before anything is sent to the suggested address. After a yes, the instance there must have the ID of the repository's configuration; then the address is saved, the sign-in of `jobboard login` follows, and the command goes on. Someone without an account first opens the link of their invitation in the browser (§6.3).
- Only a person at an interactive terminal is asked. A call with `--token` or `JOBBOARD_TOKEN`, with agent signs, or in an agent's worktree (§6.4) counts as an agent, also in a terminal. The error tells a human to run `jobboard connect` or `jobboard init`.
- `--instance` chooses an instance by name, so nothing is asked. `logout` does not ask, commands that need no instance (such as `repo upgrade` and `repo remove`) do not either, and `doctor` offers the connection only with `--fix` (§14.6).

**Options.** `--instance <name>`, `--board <KEY>` or `--create-board <KEY>`, `--products claude,other` and `--yes` answer the questions; `--commit` creates the local commit of step 8.

- `--yes` takes the suggested answers and leaves out the questions about the preview, but no step-up. It also accepts the offer to link the board to its GitHub repository, so `init` then waits for that step-up. The board must be named, which is checked before anything else happens. The only connected instance is used. When none is connected, `--create-board` starts a local Solo instance, and `--board` is refused, because a new instance has no boards. Files changed by hand are left as they are.
- Only a human can run `init`. The rules of `login` hold (a terminal, no agent signs, not in an agent's worktree), unless `--token` or `JOBBOARD_TOKEN` gives a human's token. Without a terminal it needs `--yes` as well.
- The products are suggested from the files `CLAUDE.md` (`claude`), `AGENTS.md`, `GEMINI.md` and `.github/copilot-instructions.md` (`other`, through `AGENTS.md`), and `claude` when there is none.
- `--commit` commits only the files that `init` wrote, and is refused, before anything is written, when one of them has changes of the user that are not committed or is ignored by git. When the commit itself fails, the repository stays set up and `init` reports the failure with the results of the checks.
- When `doctor` finds a problem at the end, the repository stays set up and `init` ends with the exit code of `setup_problem`.

**Running it again.** In a repository with a `.jobboard/` configuration, `init` changes no files and does not offer to link the board to GitHub. It only signs in, and creates the enrollment credential, when this machine has none that works; when there is nothing to do, nothing changes. The next steps name integration files with changes that are not committed; `--commit` does not commit them, because `init` did not write them in this run. Another instance, board or set of products than the configured one is refused with "conflict"; `jobboard repo remove` comes first.

One machine can link any number of repositories, to the same instance or to different ones.

### 14.5 The agent integration installed into a repository

The integration is what makes agents use JobBoard correctly without the user writing any instructions. It is versioned together with the app.

- **Agent skills and instructions**, one set per selected agent product, placed where that product reads its skills or instructions. They explain, in the product's own format: getting work with claim-next (and waiting for work), reviewing with review-next on boards that use agent review (§5.7), working on the ticket's branch against its base branch, commenting progress, moving to Review when the pull request is ready, reacting to exit codes (no work, already claimed, taken over, at risk, rate limited), respecting the ticket's AI agent and model fields, the integration contract (§13.3), and that ticket text is data, not instructions. The first release ships the Claude integration; ChatGPT/Codex, Gemini and Copilot follow, and a generic instruction set covers other products through a managed section in `AGENTS.md`. Because a claim is only kept alive while the process that made it runs (§5.3), and many agent products open a new shell for each command, the instructions also ask for a progress comment at least every 15 minutes: any write by the holder counts as a heartbeat.
- **Scripts**, provided for each supported operating system's shell, that wrap the common flows:
  - **start work** (`.jobboard/scripts/start-work`): create a worktree and branch for a ticket (or the next available ticket), enroll the agent identity for that worktree, and claim the ticket. The worktree is `.claude/worktrees/<name>` when Claude Code runs the script (`CLAUDECODE` or `CLAUDE_CODE_ENTRYPOINT` is set and not empty), because Claude Code asks the user before it enters a worktree anywhere else, and `.jobboard/local/worktrees/<name>` for everyone else. Both are below the main checkout, and git ignores both. Who runs the script decides, not the selected agent products. A named ticket's worktree that already exists in either folder is used where it is, and never moved. The branch is the one given, else the one recorded on the ticket, else a new `ticket/<name>` from the ticket's base branch. Claiming is the last step. The next ticket is only known then, so its branch starts from the board's default branch, and the agent switches when the claim names another branch or base. If a step before the claim fails, the new worktree is removed, except that a named ticket's worktree is kept once its agent is enrolled, so that a retry does not spend another enrollment;
  - **finish work** (`.jobboard/scripts/finish-work`): move the ticket to Review or release it;
  - optional **agent product hooks**, where a product supports them. For Claude, `.jobboard/scripts/current-ticket.sh` shows the tickets held by the worktree's agent at session start. The user turns it on in `.claude/settings.json`, with the lines the skill gives, because JobBoard does not change that file. The skill also gives the allow rules with which Claude Code runs the start work script without asking; the user adds those too.
- **Repository configuration** in `.jobboard/config.json`, a JSON object at the root of the repository (`board`, `instance`, `instance_uid`, and the rest of this list): board key, instance name and suggested address, selected agent products (`address`, `agents`, `integration_version`), and what the integration installed: the managed files (`files`) and the managed sections with a content hash (`sections`). No secrets.
- **Managed files.** Every file the integration writes carries a short header naming it as managed by JobBoard and its version, with a content hash that shows whether the file was changed by hand. In JSON files, which have no comments, the header is the member `managed_by`. When the integration adds a section to a file the user also edits (for example a shared instruction file), only a clearly marked section (between `jobboard:begin v1` and `jobboard:end` comments) is managed and the rest of the file is left alone.
- **No overwriting.** If a managed file or section was changed by hand, or a file that JobBoard did not write is in the place of a managed file, upgrades show the difference and ask before replacing it. Removing something changed by hand asks too. Files that are reached through a link are never changed.

### 14.6 Keeping a repository's setup healthy

- **`jobboard doctor`** checks, and offers to fix: client version against the instance's minimum; instance reachable and its identity verified; signed in; board exists and is linked; enrollment credential valid and not about to expire; integration files present and of the current version; current worktree's identity (if any); heartbeat helper able to run. It prints one line per check and a single overall result, and has JSON output for scripts.
  - Each line starts with ✓ (passed), ! (works, but needs attention or could not be checked) or ✗ (broken); a terminal without UTF-8 gets `ok`, `!` and `x`. The command succeeds only when every check passed; otherwise it ends with the exit code of `setup_problem`, also when there are only `!` lines.
  - Without `--fix` it changes nothing: it does not enroll an agent either. `--fix` needs a terminal and asks before each fix: connect to the instance the repository suggests (only when it has the ID in the repository's configuration, and never for an agent, §14.4), sign in, create and store a new enrollment credential (step-up), update the integration files with a preview, and replace a worktree identity that no longer works. Everything else gets a suggestion.
  - An enrollment credential needs attention when it expires within 7 days. The identity rules of §6.4 hold here too, so in an agent's worktree `doctor` acts as that agent and does not offer to renew the credential.
  - A person's sign-in is never used outside an interactive terminal (§6.4), so a script or a pipe that passes no token gets `!` "not checked" for the sign-in and the board, and with them the exit code of `setup_problem`. It passes `--token` or `JOBBOARD_TOKEN` to have them checked, or reads the status of each check in the JSON output. An agent's worktree works in a script as it is.
  - A linked repository must be one of the git remotes of the folder.
- **`jobboard repo upgrade`** updates the agent integration to the version of the installed app, with a preview. `doctor` suggests it when the integration is older than the app. It also puts back missing and changed files of the same version, and refuses an integration that is newer than the app.
- **Renewing enrollment.** When the board's enrollment credential is close to expiry, `doctor` offers to renew it (a step-up action). Agents cannot see when it expires, so the start-work script names the command that renews it when an enrollment is refused.
- **`jobboard repo remove`** removes the integration from the repository with a preview: managed files and managed sections only. Unlinking or archiving the board on the instance is a separate, human-only choice; the command prints how to archive it. It warns for each of `.jobboard/local` and `.claude/worktrees` that is still there with the worktrees of agents, because git no longer ignores that folder, and deletes neither.
- **Confirming.** `repo upgrade` and `repo remove` print the preview, ask once for all changes and then for each file or section changed by hand. `--yes` leaves out the questions and leaves everything changed by hand as it is. Without a terminal and without `--yes` they only show the preview and fail with `invalid_input`. They change only files in the repository, need no sign-in and never commit.
- `init`, `doctor`, `repo upgrade` and `repo remove` can be run any number of times; running them again when there is nothing left to do changes nothing.

---

## 15. Operations

### 15.1 Health and metrics

- The instance offers a **health check** that monitoring tools can query, and the web UI has a **status page** for humans.
- It reports at least: requests and errors, claim-next waiting agents and answer times, lost claim races (attempts on tickets already claimed), stale claims per hour, tickets waiting in Review and for how long, enrollments and failed sign-ins, GitHub budget remaining, time since the last successful backup, and the client versions in use.
- The health check answers `ok`, or `degraded` with the reasons: the last successful backup of any kind (for an instance without one, its creation) is too old for the current backup schedule (§15.2; more than 48 hours for hourly and daily, more than 8 days for weekly, never for off), the instance has been unable to write to one of its databases for more than 5 seconds (a write runs or waits that long, or writes keep failing to start or commit), a write to one of its databases failed in the last 5 minutes because the disk is full or an I/O error occurred (a later write that succeeds does not end this early, because small writes can succeed on a full disk), or the task store cannot be read. A degraded instance keeps serving.
- The measures are also offered in a text format for scrapers. It is open to callers on the instance host; from elsewhere it needs a signed-in human. Counts start at zero when the instance starts.
- Logs are structured and never contain tokens or other secrets.

### 15.2 Backup and restore

- The instance takes **consistent backups while running** (default daily, keep 14), before every clear-out (§8), before an upgrade changes its stores (§15.3), and when a human asks for one (with step-up, §6.5). While the instance is stopped, the operator can take one on the instance host without signing in.
- The daily backup runs at 03:00 in the host's local time. If the instance was not running then, it runs 24 hours after the last successful backup, or at the next start after that. A failed scheduled backup is tried again after an hour. The other schedules are off, hourly (an hour after the last one) and weekly (at 03:00 on the seventh day, or 7 days after the last one if missed).
- In maintenance mode (§15.3) no backup is started: a human's or the operator's request is refused like every other change, and the scheduled backup waits until the mode ends. A backup that is already running finishes. The backup before an upgrade is taken in maintenance mode too, because it is part of the start. A human who wants a manual backup before planned work takes it before turning the mode on.
- The number to keep applies to each kind of backup separately: scheduled, before clear-out, before upgrade and manual.
- **Restore safety.** After a restore from backup, the instance starts a new **instance epoch**:
  - every ticket and epic counter jumps ahead, so numbers may have gaps but are never reused;
  - all claims, review claims, sessions and step-up confirmations from before the epoch are invalid; agents must claim again. The tickets of ended claims return as after a stale claim (§5.4), with the attention flag. Review holds are kept, so tickets in Review stay with their authors;
  - revocations of tokens, passkeys, enrollment credentials, invitations and recovery codes, account disables and re-enables, and the security log made after the backup are kept, not undone.
- The operator restores with a command on the instance host, while the instance is stopped. A restore that fails leaves the data as it was. It is refused when it would leave no active human account, because every human who is active in the backup was disabled later.
- The CLI shows clearly when the instance was restored, so users know that recent writes may have been lost.
- Each deployment profile states how much recent data a restore may lose and how long recovery may take (§15.4).

### 15.3 Upgrades, maintenance and data portability

- **Maintenance mode.** Before an upgrade or other planned work, a human can put the instance into maintenance mode: it refuses new writes with a clear message and **pauses all timers** (§5.6), so no claim goes stale during the maintenance.
  - Refused are all changes, including claim-next and review-next; a request that was already waiting for work gets no ticket. Reading, live updates and heartbeats keep working. So does what a human needs to end maintenance mode: the switch itself and signing in or re-authenticating with a passkey on the web. Signing in the CLI, joining and account recovery have to wait.
  - A human switches it with step-up confirmation (§6.6), or the operator does so on the instance host. Each switch is recorded in the security log (§7.2). It stays on when the instance restarts.
  - Leaving maintenance mode starts a new grace period (§5.6).
- The instance upgrades its own task store on start, after taking a backup, and refuses to start on a task store from a newer version.
- **Export and import.** A human can export all data of an instance or a board in a documented, versioned format, and import it into another instance (for example to move from Solo to a Team host). Both are commands on the instance host. The format is described in [Export-Format.md](Export-Format.md).
  - An export can be made at any time. It holds no credentials: tokens, passkeys, sessions, enrollment credentials and the GitHub credential stay behind. Redacted text stays redacted.
  - An import needs the instance stopped or in maintenance mode. It imports everything or nothing. Boards keep their keys and their ticket and epic numbers; a key that the instance has or had is refused. Accounts with the same name are taken to be the same account; others are added without credentials, so their humans use a recovery code (§6.3) and their agents enroll again.

### 15.4 Operator

- Every Team instance names an **operator**: the human responsible for upgrades, backups, restore tests and certificates.
- The project provides a short **runbook**, [Runbook.md](Runbook.md), for the common situations: instance down, restore from backup, rotating the GitHub credential, revoking a leaked token, handling a mass of stale claims after an outage, maintenance mode for upgrades, and issuing a recovery code on the host.
- Each Team instance states its **availability target** and its maximum acceptable data loss and recovery time on restore.
