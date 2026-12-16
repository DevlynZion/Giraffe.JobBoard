# Giraffe.JobBoard — Design

> **Audience:** AI agents and humans who will build Giraffe.JobBoard.
> **Scope:** Defines the purpose, concepts, features, rules and expected behaviour of Giraffe.JobBoard, including how it is installed and linked to a repository. This is a standalone product design specification and does not prescribe implementation technologies.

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
| **Heartbeat**            | A periodic, automatic "still alive" signal for a claim.                                                                                                    |
| **Stale claim**          | A claim whose heartbeats stopped. The ticket goes back to Ready with an attention flag.                                                                    |
| **Activity**             | The permanent, append-only history of every change.                                                                                                       |
| **Security log**         | A separate append-only record of security events (sign-ins, enrollments, tokens, step-ups, administrative actions) that clear-out never removes (§7.2).    |
| **Agent integration**    | The skills, instructions and scripts JobBoard installs into a repository so that agent products use it correctly (§14.5).                                  |

---

## 3. Boards

- A board has a display name and a **short key** (2–6 uppercase letters, e.g. `GJ`), used to build ticket IDs like `GJ-42`. In repo mode the key defaults to an abbreviation of the repository name. Once a board has tickets, its key becomes immutable so existing ticket IDs never change; the display name remains editable.
- Creating a board, changing its settings and linking it to a repository are **human-only** actions (§6.5).
- Boards can be archived (hidden) and restored by a human. They cannot be deleted while they hold tickets; deletion requires the explicit clear-out process (§8) followed by board deletion.
- **Several boards per repository.** A repository usually has one board, but a large repository (for example a monorepo) may be split into several boards, for example by area. Each board has its own Ready queue, so splitting also spreads agent contention (§12). Dependencies and epics stay within one board.
- **Board membership.** Each board has a member list. Accounts see and act only on boards they are members of. By default every human account of the instance is a member of every board; an agent account is a member of the board it was enrolled for (§6.2).

### 3.1 Shared instance and task data

- A **JobBoard instance** is the running service and its authoritative task store. A board belongs to one instance.
- Multiple clients, including CLI, terminal UI and web UI clients on different machines, connect to the same instance. They do not maintain independent competing copies of board state.
- The Git repository may be local to a client or shared through a Git hosting service; it is not the authoritative location for JobBoard tickets, claims or activity.
- Every write is validated and committed by the JobBoard instance. Concurrency guarantees apply across all connected machines, not just processes on one host.
- **All coordination state lives in the store.** Claims, review holds, heartbeat times, counters and timers are part of the authoritative task store, never only in the memory of one server process. If the instance runs on several nodes, every node gives the same answers, and housekeeping (auto-close, stale detection, idle-disable) takes effect exactly once, in small batches, whichever node performs it.
- **Instance clock.** All timed rules (stale claims, auto-close, idle-disable, clear-out ages) use the instance's own clock, never a client's.
- **Idempotent writes.** Every write carries a client-generated request key. Retrying an operation whose outcome was unknown, with the same key, returns the original result and never creates a duplicate ticket, comment or claim.
- If a client loses connectivity, it may display its last received data as stale/read-only, but it must not report writes as successful. It must not queue claim or ticket mutations for silent later replay. After reconnecting, it refreshes authoritative state before retrying an operation.
- If the JobBoard instance is unavailable, clients cannot create, claim or update tickets. They must show a clear connection error and must not imply that a claim is held.

---

## 4. Tickets

### 4.1 Fields

| Field               | Required | Notes                                                                                                                                                                                                              |
| ------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| ID                  | auto     | `<BOARDKEY>-<number>`, numbers increase per board and are never reused, including after a restore from backup (§15.2).                                                                                             |
| Title               | yes      | One line.                                                                                                                                                                                                          |
| Description         | no       | Markdown, without raw HTML.                                                                                                                                                                                        |
| Column              | auto     | Starts in Backlog. Creating a ticket directly in Ready is allowed only to accounts that may approve tickets into Ready (§4.2 r8).                                                                                   |
| Priority            | yes      | `Urgent`, `High`, `Medium` (default), `Low`. Raising a ticket to `Urgent` or `High` is limited by board policy (§6.5).                                                                                             |
| Labels              | no       | Free-form tags, created on first use per board. Added and removed one at a time.                                                                                                                                   |
| Assignee            | no       | An account. Signals *intended* owner. Different from the claim (§5).                                                                                                                                               |
| Claim holder        | auto     | Account currently holding the claim, if any.                                                                                                                                                                       |
| Author              | auto     | The account that did the work, recorded when the ticket enters Review. Holds the review hold while the ticket is in Review (§4.2 r6).                                                                               |
| Comments            | no       | Markdown without raw HTML, authored by an account, timestamped. Editable by the author; edits are recorded in history. Comments cannot be silently deleted; any supported removal must leave a visible tombstone and history entry. |
| Subtasks            | no       | A checklist of short items, each done/not done. Each item is added, checked and removed on its own.                                                                                                               |
| Branch              | no       | The git branch the work for this ticket is done on. Recorded automatically when an agent claims the ticket from a worktree (§4.7). Must be a valid Git branch name.                                                 |
| Base branch         | auto     | The branch this ticket's work merges into. Defaults to the epic's branch if the ticket is in an epic that has one, otherwise the board's default branch (usually `main`). Must be a valid Git branch name.          |
| Links               | no       | PR links, extra branch names, and other URLs. Only `http` and `https` links are accepted.                                                                                                                          |
| Dependencies        | no       | "Blocked by" other tickets on the same board.                                                                                                                                                                      |
| Epic                | no       | The epic this ticket belongs to (at most one, same board). See §4.6.                                                                                                                                               |
| AI agent            | no       | Which agent product should do this ticket (e.g. Claude, ChatGPT/Codex, Gemini, Copilot, other).                                                                                                                    |
| AI model            | no       | Which model to use (free text, e.g. `claude-opus-5-5`).                                                                                                                                                            |
| Attention flag      | auto     | Set when the ticket needs a human look (e.g. after a stale claim). Cleared manually or on next claim.                                                                                                              |
| Approved by / at    | auto     | The account and time that last approved the ticket into Ready (§4.2 r8).                                                                                                                                           |
| Revision            | auto     | Increases on every change. Used to detect conflicting text edits (§12).                                                                                                                                            |
| Created / updated   | auto     | Timestamps and accounts.                                                                                                                                                                                           |
| Done at / Closed at | auto     | Done at records the most recent transition into Done; it is cleared when the ticket leaves Done and set again if it returns. Closed at records the most recent closure and is used by auto-close and the archive.  |

**Size limits.** Every text field has a maximum size (defaults: title 200 characters, description and each comment 64 KB, 100 labels, subtasks and links per ticket). Requests over a limit are rejected with a clear error rather than truncated.

**Possible secrets.** When written text looks like a credential (an access token or private key), JobBoard warns the author and, in the web UI and terminal UI, asks for confirmation before saving.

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
2. **Entering In Progress requires a claim** held by the account moving the ticket (§5). In the web UI and terminal UI this claim happens automatically when the user moves the card.
3. **A blocked ticket cannot enter In Progress** while any of its blockers is not Done or Closed.
4. **Moving to Done** records the time and releases the claim or review hold.
5. **Moving back to Backlog or Ready** releases the claim or review hold.
6. **Entering Review ends the claim and places a review hold.** The account that held the claim is recorded as the ticket's **author** and receives a review hold. The review hold has no heartbeat, never goes stale, and the stale-claim rules (§5.4) never move a ticket out of Review. Tickets in Review are never offered to agents asking for work. If the reviewer requests changes, the ticket moves back to In Progress: only the author or a human may claim it while the review hold exists. Who reviews is set per board by the **review model** setting (§9): `Human` (default), `Agent` or `Mixed`.
7. **Ordering:** within a column, tickets are shown by priority (`Urgent`, `High`, `Medium`, `Low`), then by manual rank (drag order), then oldest-created first.
8. **Approval into Ready.** Moving a ticket into Ready, or creating it there, approves it for agents to pick up. By default (board policy, §6.5) only humans and accounts with the triage permission may do this. The approval covers the content at that moment: if an account without approval rights later edits the title, description, AI agent or AI model of a ticket in Ready, the ticket returns to Backlog and must be approved again.
9. **Claim-holder protection.** While a ticket has a claim or a review hold, only the holder or a human may move, close or edit it, or change its dependencies. Everyone may still comment.

### 4.3 Closing and the archive

- Tickets in Done are **automatically closed** after a configurable period (default **3 days**; values in hours are allowed, and 0 means never).
- Any account can also close a ticket manually from any column, with an optional reason (e.g. "won't do", "duplicate"), subject to claim-holder protection (§4.2 r9).
- Closed tickets **disappear from the board** and appear in the **Archive** view, which is searchable.
- A closed ticket can be **reopened**, which puts it back in Backlog (or a chosen column, subject to §4.2 r8).
- Closed tickets are **kept forever** unless a human runs the clear-out function (§8).
- Auto-close follows the timer safety rules in §5.6.

### 4.4 Dependencies

- A ticket can be **blocked by** one or more other tickets on the same board. The inverse ("blocks") is shown on the other ticket. Dependencies remain linked if a blocker is reopened; the dependent ticket becomes blocked again, but work already in progress is not automatically interrupted or moved.
- A blocker is satisfied when it is Done or Closed. Reopening a blocker does not automatically move or stop tickets that are already In Progress or in Review; those tickets become blocked again and cannot newly enter In Progress until the blocker is satisfied.
- Cycles are rejected when the dependency is added.
- Removing a dependency from a ticket in Ready is limited to accounts that may approve tickets into Ready; dependencies of a claimed ticket follow claim-holder protection (§4.2 r9).
- Blocked tickets show a clear "blocked" marker and the list of unfinished blockers.
- Blocked tickets are excluded when an agent asks for work.

### 4.5 Subtasks

Subtasks are a lightweight checklist inside the ticket, not separate tickets. If a piece of work needs its own claim, it should be its own ticket linked by a dependency. (See open question Q4.) If a piece of work is big enough to need several tickets, group them under an epic (§4.6).

### 4.6 Epics

An epic is a big feature split into tickets. It lets humans and agents see at a glance how far the feature has come.

**Fields**

| Field                      | Required | Notes                                                                                                                                                                                                              |
| -------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| ID                         | auto     | `<BOARDKEY>-E<number>`, e.g. `GJ-E3`. Numbered separately from tickets, so an epic ID can never be mistaken for a ticket ID.                                                                                       |
| Title                      | yes      | One line.                                                                                                                                                                                                          |
| Description                | no       | Markdown without raw HTML. Usually the feature's goal and scope.                                                                                                                                                   |
| Colour                     | auto     | Picked from a palette on creation, editable. Used for the epic chip and swimlane.                                                                                                                                  |
| Branch                     | no       | The epic's **integration branch**, e.g. `epic/login-revamp`. When set, the epic's tickets merge into it, and the epic as a whole merges into the base branch at the end (see "Epic branches and the final merge"). |
| Base branch                | auto     | Where the epic branch merges in the end. Defaults to the board's default branch (usually `main`).                                                                                                                  |
| Merge ticket               | auto     | The ticket that performs the final merge, when the epic has a branch.                                                                                                                                              |
| State                      | auto     | `open` or `closed`.                                                                                                                                                                                                |
| Created / updated / closed | auto     | Timestamps and accounts.                                                                                                                                                                                           |

**Rules**

1. A ticket belongs to **zero or one** epic, on the same board. It can be added, moved to another epic or removed at any time; each change is recorded in history.
2. Epics have **no column and no claim**. Work is always claimed per ticket. Epics never appear as cards in a column.
3. Epics can be created empty and filled later, or tickets can be created directly inside an epic.
4. **Progress** is calculated live from the epic's tickets, never stored:
   - **Count per column** (Backlog, Ready, In Progress, Review, Done) plus Closed.
   - **Percent complete** = tickets in Done or Closed ÷ all tickets in the epic. An epic with no tickets shows "no tickets" instead of 0 %.
   - Flags summarised: how many of its tickets are blocked or have the attention flag.
5. **Finishing an epic** depends on whether it has a branch:
   - **With a branch:** the epic finishes with its final merge. It closes **automatically** when its merge ticket is closed (normally by auto-close a few days after the merge ticket reaches Done, or straight away if someone closes it).
   - **Without a branch** (each ticket merges straight into the base branch): at 100 % the epic shows **Complete**, and a human closes it.
6. Closing an epic with unfinished tickets is **human-only**. It shows a warning ("4 of 12 tickets are not done. Close anyway?") and closes its tickets as well; it is refused while any of them is claimed or in Review, until those are released.
7. Closed epics disappear from the board's grouping and appear in the Archive. They can be reopened.
8. Deleting an epic is only possible through clear-out (§8), or while it has no tickets.
9. Epics and their tickets are always on the same board.
10. Setting, changing or removing an epic's branch or base branch is **human-only**.

**Epic branches and the final merge**

A big feature is often built on its own branch, with each task on a branch of its own that merges into the feature branch. When every task is in, the feature branch merges back into the epic's configured base branch (usually `main`) in one go. JobBoard supports this directly:

```
base ◄─────────────────────────── epic/login-revamp ◄── GJ-41 branch
                (merge ticket GJ-50:               ◄── GJ-42 branch
                 final merge into base)             ◄── GJ-43 branch
```

1. Giving an epic a **branch** makes it the default base branch for tickets in the epic: their work and pull requests target the epic branch instead of the board default. Tickets added later inherit it. A ticket with an explicit manual base-branch override keeps that override. Changing or removing the epic branch updates only tickets that still inherit the epic branch; removing the epic branch returns those tickets to the board default branch.
2. JobBoard then creates one **merge ticket** in the epic, titled "Merge epic GJ-E3 into main", with branch = the epic branch and base branch = `main`. It is a normal ticket: it can be claimed by an agent or a human, commented on and linked to a pull request.
3. The merge ticket is **automatically blocked by every other ticket in the epic** that is not yet Done or Closed, including tickets added later. These blockers are maintained as epic membership changes. So it becomes available in Ready only when all the epic's tasks are finished, and is then handed to exactly one agent asking for work (§5.5).
4. The merge ticket **counts in the epic's progress**, so an epic with a branch reaches 100 % only when the final merge is done.
5. The merge ticket cannot be moved to another epic, and an epic has at most one. It cannot be marked Done or manually closed while any of its blocking tickets remains unfinished, except through a **human-only administrative override** that requires step-up confirmation (§6.6) and records the reason. Removing the epic's branch closes an unclaimed merge ticket as "no longer needed"; if it is claimed, the change is refused until the claim is released.
6. JobBoard only **records** branch names. It never creates, pushes or deletes branches, and never calls GitHub for them (§10). Whoever claims the first ticket in an epic creates the epic branch from the base branch if it does not exist yet; the claim output says which branch to start from.

**How epics are shown**

- Every ticket in an epic shows a small coloured **epic chip** with the epic's ID or short title.
- The web UI and terminal UI can **group the board by epic**: each open epic becomes a horizontal group (swimlane) across the columns, headed by its title and a **progress bar** split into the column colours, with "7 / 12 done · 58 %". Tickets without an epic are grouped last under "No epic". Groups can be collapsed.
- An **Epics view** lists all epics of a board with their progress bars, counts and flags, sorted by open first, then most recently updated. Epics with a branch show it, and the state of their merge ticket ("waiting for 4 tickets", "ready to merge", "merging", "merged").

### 4.7 Branches

Every ticket records **which branch its work is on** and **which branch it merges into**.

- **Recorded automatically.** When an agent (or a human using the CLI) claims a ticket from inside a Git worktree, JobBoard records the worktree's current branch on the ticket if none is set yet. If the ticket already names a different branch, the claim still succeeds but shows a warning, so the agent can switch branches or update the ticket.
- **Shown where it matters.** Claiming and viewing a ticket show both, e.g. "Branch: feat/gj-42-login-redirect → base: epic/login-revamp", so an agent knows where to branch from and which branch its pull request must target.
- **Validated.** The instance rejects branch and base-branch values that are not valid Git branch names.
- **Editable** from every interface. The branch may be changed by the claim holder or a human; the base branch only by a human or the claim holder. Every change is in history.
- The board's **default branch** is detected from the linked repository when the board is created (usually `main`) and can be changed in board settings by a human.
- **One claim per worktree.** Because each worktree has its own agent account (§6.2), the instance enforces a per-board limit on active claims per agent account (default **1**, setting in §9). When the same worktree is used for another ticket, JobBoard warns if its current branch conflicts with that ticket's recorded branch.
- Branch names are plain data. Linking a pull request is done with a PR link, or automatically by the GitHub gateway when it is enabled (§10.3); the CLI never guesses PRs from branch names by calling GitHub.

---

## 5. Claiming

Claiming guarantees that **only one account works on a ticket at a time**.

### 5.1 Rules

1. A ticket has **zero or one** claim holder. Humans may hold any number of claims; agent accounts are limited by the per-board active-claim limit (§4.7, §9).
2. **Agents may only claim tickets that are in Ready** and are not blocked. Claiming moves the ticket to In Progress in the same step. Agents normally get work with **claim-next** (§5.5), which picks and claims in one step.
3. **Humans may claim** tickets in Backlog, Ready or In Progress (In Progress only via takeover, §5.4). Claiming moves the ticket to In Progress.
4. Claiming is **atomic**. If two accounts claim the same ticket at the same moment, exactly one succeeds. The other gets a clear "already claimed by X" result and nothing changes for it.
5. The holder can **release** the claim, which returns the ticket to Ready (or a chosen column) without flags.
6. Moving the ticket to Review ends the claim and places a review hold (§4.2 r6). Moving it to Done releases the claim.

### 5.2 Claiming from the web UI and terminal UI

The user never has to "claim" explicitly. Dragging a card (or using the move shortcut) into In Progress performs the claim in the background:

- **Success:** the card stays in In Progress, showing the user as holder.
- **Failure because someone else holds it:** the card is put back where it was, or updated to show the actual holder, with a short message ("Claimed by claude@feat-login 2 min ago").
- **Failure because it is blocked:** the card is put back with a message naming the blockers.

### 5.3 Heartbeats and crash detection

Agents can crash, be killed, or simply exit. JobBoard must notice without anyone spending AI tokens.

- When an agent claims a ticket, JobBoard automatically starts a **small background heartbeat helper** on the agent's machine. There is **one helper per agent session**, never a shared per-machine service holding several agents' credentials. The helper is associated with a unique agent session created for that claim, rather than relying only on a process name; it identifies the initiating process by both its process ID and its start time, so a reused process ID is never mistaken for the original agent. The agent does nothing extra.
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
2. The ticket returns to **Ready**.
3. The ticket gets the **attention flag**, visible in every interface, with the reason ("Previous claim by claude@feat-login went stale after 30 min of no heartbeat").
4. A system activity entry records what happened.

Tickets in Review have no claim, so they never go stale (§4.2 r6).

Any agent may then claim it as normal when **Allow agents to take over stale claims** is enabled (§9). When disabled, only a human may claim a ticket with a stale-claim attention flag; a human can clear the flag or explicitly reassign the ticket. The new claim records the handoff in history ("Taken over from claude@feat-login, inactive 30 min"), and the attention flag is cleared, but the handoff remains visible on the ticket so the new agent can read the previous comments and pick up where the work stopped.

**Human takeover of a live claim:** a human may take over a ticket that an agent currently holds, even if it is not stale. This revokes the JobBoard claim and prevents further JobBoard operations by that agent session; it cannot guarantee that an already-running external process or code-editing operation stops immediately. The agent integration instructs agents to stop as soon as they receive the takeover notice. JobBoard shows a **warning** first ("claude@feat-login is actively working on this, last heartbeat 3 min ago. Take over anyway?") and proceeds only after explicit confirmation. The agent's next command on that ticket is told the claim was taken over, and its heartbeat helper exits.

Agents cannot take over a live claim held by anyone.

### 5.5 Getting work: claim-next

Agents do not pick a ticket from a list and then claim it, because many agents reading the same list would race for the same ticket. Instead:

- **claim-next** picks the best available ticket for the calling agent **and claims it in one atomic step**. Two agents calling it at the same moment always receive different tickets. The choice follows the "next" ordering: Ready, unblocked, unclaimed tickets on the agent's board, by priority, then manual rank, then age. The instance applies the agent's filters itself: optionally one epic, and optionally only tickets requesting the agent's own AI agent or none. Tickets requesting a different AI agent are offered last, or never with the filter.
- **Waiting for work.** claim-next accepts a bounded wait (up to 90 seconds by default). If no ticket is available, the instance holds the request until one becomes available or the wait ends. When the wait ends without work, the command returns a distinct **"no work"** exit code. Waiting costs no AI tokens and does not poll.
- **next** remains as a **read-only preview** of what claim-next would offer, returning a small number of tickets (default **5**). It never reserves anything.
- When several tickets become Ready at once (for example a batch approved by a human, or an epic's merge ticket), waiting agents receive them one each, without a burst of failed claims.

### 5.6 Timer safety

Every timed rule (stale claims, auto-close, idle-disable of agent accounts) must survive outages of the instance itself:

- Time counts only while the instance is running and reachable by clients. If the instance or its host was down, suspended or in maintenance mode (§15.3), timers resume where they stopped rather than expiring all at once.
- After the instance starts again, a **grace period** (default: equal to the stale timeout) passes before any claim can be declared stale, so that helpers have time to reconnect and send heartbeats. The same grace period applies to auto-close and idle-disable.
- Day-based periods are measured as elapsed time on the instance clock, so time zones and daylight saving changes have no effect. Times are displayed in each viewer's own time zone.

---

## 6. Accounts and identity

### 6.1 Accounts

- Every action is performed by an **account**. There are two kinds: **human** and **agent**. The **instance** decides an account's kind when it is enrolled; a client cannot choose or change it.
- Each account has a **unique name**, a display name, a kind, and one or more **API tokens**.
- No passwords and no general-purpose role system for the initial version. The permissions of each kind are defined in §6.5. Agents can perform ordinary ticket and collaboration actions; humans can additionally perform administrative actions, which require step-up confirmation (§6.6). A human can grant an agent account the **triage** permission on a board.
- **Tokens.** Tokens are random with at least 128 bits of strength and carry a recognisable prefix (so secret scanners can detect leaked tokens). The instance stores only a one-way, fast-to-check derivative of each token, never the token itself. Tokens can be revoked individually; agent tokens stop working when their account is disabled. Repeated authentication failures from one source are rate-limited.
- Accounts can be disabled (their tokens stop working; history is kept). Disabled accounts can be re-enabled by a human.
- Disabled accounts are hidden from account lists, assignee pickers and filters by default, but their name still appears everywhere in history. Every account name is shown with its kind (human or agent) and names that look confusingly similar to an existing name are rejected at enrollment.

### 6.1.1 Automatically disabling unused agent accounts

Each agent works in its own worktree, and gets its own account there (§6.2). When the job is done, the worktree may be removed, and that account may never be used again. Left alone, these accounts pile up. JobBoard therefore **disables unused agent accounts automatically**:

1. **Worktree removed.** An agent account is disabled when the agent helper on that machine, authenticated as that same agent account, reports that its registered worktree was removed. A machine being temporarily offline or unreachable is not proof that its worktree was removed. Reason shown: "worktree removed".
2. **Idle.** An agent account that has not made any call for a configurable period (default **14 days**) is disabled. Reason shown: "unused for 14 days". Idle time counts only while the instance is running (§5.6), so a long shutdown never disables every agent at once.
3. **Never while working.** An agent account that holds a claim or a review hold is never disabled automatically. (Stale-claim handling releases the claim first; the account can be disabled on a later check.)
4. When an agent account is disabled, its tokens stop working, and tickets **assigned** to it lose that assignment (recorded in history), because nobody will ever act as that account again.
5. **Names are not reused.** A disabled agent's name stays reserved so that history remains unambiguous. A new agent enrolling with the same name gets a suffix (`claude@feat-login-2`), as in §6.2.
6. If an agent calls JobBoard with the token of an automatically disabled account (for example, after its worktree was moved), the request is rejected with a clear disabled-account response. The CLI may then enroll a new account for the current worktree, using a valid enrollment credential (§6.2), and retry. It never re-activates or reuses the disabled identity. Previous comments and activity remain attributed to the old account; the new account does not inherit its history or claims.
7. Humans can also run the clean-up on demand, see a preview list of what would be disabled first, and turn the automatic behaviour off in settings. Human accounts are never disabled automatically.
8. Every automatic disable is recorded in the activity history with the system as the actor and the reason.

### 6.2 Agent identity and enrollment

Many agents run on one machine, each in its own git worktree. JobBoard tells them apart **per worktree**, and creates agent accounts only through **enrollment**:

- **Enrollment credentials.** A human issues an enrollment credential for one board (the repository setup in §14.4 does this once, with the human's confirmation). It is **board-scoped**, **expires** (default 30 days), has a **maximum number of uses** (default 50), can be **revoked**, and can create only agent accounts. Enrollment is rate-limited. The credential is stored in the human's user profile, never in the repository.
- **First use in a worktree.** The first time an agent uses the CLI in a worktree with no agent identity, the CLI enrolls an agent account for that worktree with the enrollment credential. The instance issues a **worktree ID** and the agent token. If no valid enrollment credential is available, the command fails with a clear "not enrolled" error and exit code; it never falls back to another identity (§6.4).
- **Where things are kept.** The worktree ID is not secret and is saved in that **worktree's own git settings**, which are not shared with other worktrees. The agent token is kept in the user's protected credential storage, keyed by worktree ID, and never in git settings, files in the repository, or command output.
- **Default name:** `<agent>@<worktree>`, e.g. `claude@feat-login`, `codex@fix-auth`. The agent part is detected from the environment where possible, otherwise `agent`. The worktree part is the worktree folder name.
- **Override:** setting the environment variable `JOBBOARD_AGENT` (e.g. `JOBBOARD_AGENT=claude-reviewer`) chooses the name used at enrollment. It never changes the identity of a worktree that is already enrolled.
- Worktree identity is unique across the entire JobBoard instance, not merely on one machine, because the instance issues the worktree ID. If a generated display name is already taken by a different worktree, a short suffix is added (`claude@feat-login-2`).
- The instance never issues a second token for an existing worktree identity on request; a worktree whose token is lost enrolls a new account.
- An agent can see who it is at any time (a "who am I" command).

### 6.3 Human identity

- **First administrator.** When a new instance starts for the first time, it creates a **one-time bootstrap code**. Whoever uses it becomes the first human administrator; the code then stops working. In the Solo profile, the local setup uses the code automatically (§14.3).
- **Other humans** join only by **invitation** from an existing human, completed with a one-time invitation code or link. There is no self-registration, and a human account is never created automatically from a Git user name or any other client-side information.
- After signing in from the CLI, the human's token is stored in their **user profile**, per instance, in the user's protected credential storage.
- The web UI authenticates each person as a specific human account using an account-backed browser session. It never infers identity from the machine hosting the browser. Each person using the same instance has their own identity.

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
| Claim (claim-next or a named Ready ticket), release, move own claimed ticket               | yes             | yes               | yes                 |
| Approve into Ready, create in Ready, raise priority to `Urgent` or `High`                  | policy (off)    | yes               | yes                 |
| Move, close or edit a ticket claimed or held by someone else (§4.2 r9)                    | no              | no                | yes                 |
| Close an epic with unfinished tickets; set or change an epic's branch                     | no              | no                | yes                 |
| Take over a live claim (§5.4)                                                             | no              | no                | yes, with warning   |
| Sync PR status on demand (§10.2)                                                          | throttled       | throttled         | throttled           |
| Create boards; change board settings, policies and linked repository                      | no              | no                | yes, with step-up   |
| Manage accounts, invitations, enrollment credentials, tokens of others, triage permission | no              | no                | yes, with step-up   |
| Archive or restore boards; clear-out; merge-ticket override; instance settings            | no              | no                | yes, with step-up   |

A human can turn a policy off for a board (for example to let all agents approve tickets into Ready on a single-person board); the change is itself a step-up action and is recorded in the security log.

### 6.6 Step-up confirmation

Administrative and destructive actions (marked "with step-up" in §6.5) require a **step-up confirmation**:

- The CLI or terminal UI requests the action. The instance replies with a confirmation link that opens the web UI, where the signed-in human sees **exactly** what will happen (for example "Clear out 412 closed tickets on board GJ, closed before 1 June 2026") and approves or rejects it.
- The confirmation is valid once, for that action only, for a few minutes.
- Because it requires a signed-in human browser session, an agent with access to the same OS account cannot complete it on its own, even if it can read files in the human's profile.
- Command-line confirmation options (such as a "yes" flag) only skip interactive prompts; they never replace step-up confirmation.

---

## 7. Activity history and security log

### 7.1 Activity history

- Every change is recorded: who (account), what (field, old value, new value), when, through which interface, and the token and session used (by identifier, never the secret).
- System actions (auto-close, stale claim release) are recorded with a system actor.
- History is visible on each ticket and as a board-wide activity feed.
- History of long text fields records each change without storing repeated full copies of unchanged text.
- Heartbeats are not history (§5.3).
- History is append-only. Clear-out (§8) removes the history of the tickets it removes, and records one summary entry that the clear-out happened.
- **Redaction.** A human can redact personal data or an accidentally posted secret from a comment, description or history entry. The content is replaced by a visible tombstone ("redacted by alice, reason: leaked token"), and the redaction is recorded in the security log.

### 7.2 Security log

- A separate, append-only log of security events: sign-ins and failed sign-ins, invitations, enrollments, token creation and revocation, triage grants, policy changes, step-up confirmations, takeovers, administrative actions, clear-outs and redactions.
- Each entry records the account, token and session identifiers, interface and network source.
- Clear-out never removes the security log. It is kept for a configurable period (default 1 year) and is visible to humans in the web UI.

---

## 8. Clear-out

- A human-triggered action that **permanently deletes closed tickets** (and their comments, links and history). Open tickets are never cleared out. (See open question Q11.) It requires step-up confirmation (§6.6).
- **Age is selected by the user.** The user chooses which closed tickets to remove by how long ago they were closed:
  - presets: **older than 7 days, 30 days, 90 days, 1 year**;
  - a **custom age** (a number of days, weeks, months or years);
  - a **custom date** ("closed before 1 June 2026");
  - or **all** closed tickets, regardless of age.
- Age is measured from when the ticket was **closed**, not when it was created, so recently finished work is never removed by mistake.
- Scope: one selected board.
- **Closed epics** are removed too, but only if they were closed before the same cutoff and have no tickets left after the clear-out. Any remaining references to cleared tickets are removed or retained only as non-navigable historical text; they must not point to a different ticket or prevent the clear-out.
- Always shows a **preview** first: how many tickets (and epics) will be deleted, and the oldest and newest closing dates in that set. The user then confirms. There is no automatic clear-out.
- **Backup first.** If no backup newer than 24 hours exists, the instance takes one before the clear-out starts (§15.2).
- **Grace period.** Cleared tickets are first hidden, not destroyed. A human can undo the clear-out during a grace period (default **7 days**); after it, the data is permanently deleted.
- Clear-out never removes the security log (§7.2).
- The web UI remembers the human user's last chosen age as the default for next time.

---

## 9. Settings

Editable in a **Settings panel** in the web UI, and through the CLI. Settings exist at instance level, and some can be overridden per board. Changing settings is human-only and requires step-up confirmation (§6.5).

| Setting                                              | Default                                       | Scope           |
| ---------------------------------------------------- | --------------------------------------------- | --------------- |
| Deployment profile                                   | Solo (chosen at setup, §14.3)                 | Instance        |
| Auto-close Done tickets after                        | 3 days (hours allowed; 0 = never)             | Instance, board |
| Heartbeat interval                                   | 5 minutes                                     | Instance        |
| Stale claim timeout                                  | 30 minutes (at least 4 heartbeat intervals)   | Instance, board |
| Grace period after restart or maintenance            | Equal to the stale claim timeout              | Instance        |
| Allow agents to take over stale claims               | On                                            | Instance, board |
| Maximum active claims per agent account              | 1                                             | Instance, board |
| Review model                                         | Human                                         | Board           |
| Agents may approve tickets into Ready (policy)       | Off                                           | Board           |
| Agents may raise priority to Urgent/High (policy)    | Off                                           | Board           |
| Default priority for new tickets                     | Medium                                        | Board           |
| Board key, name, linked repo                         | —                                             | Board           |
| Default branch                                       | Detected from the repository (usually `main`) | Board           |
| Known AI agents and models (suggestions list)        | Claude, ChatGPT/Codex, Gemini, Copilot        | Instance        |
| Automatically disable unused agent accounts          | On                                            | Instance        |
| Disable agent accounts unused for                    | 14 days                                       | Instance        |
| Enrollment credential lifetime / maximum uses        | 30 days / 50                                  | Instance        |
| `next` preview size / claim-next maximum wait        | 5 tickets / 90 seconds                        | Instance        |
| `list` default row limit                             | 50                                            | Instance        |
| Request rate limit per account                       | Set per profile (§14.3)                       | Instance        |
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

**Credential.** The integration uses JobBoard's **own** GitHub credential, preferably a GitHub App installation, which has its own request budget separate from the users' and agents' personal tokens. The credential is stored by the instance outside the task store, is never sent to clients, and is never printed. Its permissions are limited to reading repository metadata and pull requests (and receiving webhooks, if enabled).

### 10.2 Pull requests

- **Repository linking:** a board may be linked to one GitHub repository. Linking records the repository identity and the board's default branch. A board may also exist without a linked repository.
- **Pull request links:** users and agents may attach one or more PR URLs to a ticket manually. The CLI never infers PRs from branch names by calling GitHub.
- **PR status** consists of: state (open, closed, merged), draft flag, review decision, combined check status, head and base branch, and the time GitHub last changed it.
- **PR status synchronisation:** status is retrieved only when an account explicitly requests a sync, or through a clearly configured sync schedule (minimum interval 15 minutes). Normal ticket operations must not trigger GitHub API calls.
- **Agents read from the cache.** A sync request returns the cached status with its age when it is fresh enough. Concurrent sync requests for the same pull requests are merged into one GitHub request, each board has a minimum interval between syncs, and each account has a sync limit, so many agents asking for status never multiply the calls to GitHub.
- **Batching:** when multiple PRs need synchronisation, JobBoard batches requests where the GitHub API permits it and avoids repeatedly fetching unchanged data.
- **Budget reserve:** scheduled syncs pause while the credential's remaining hourly budget is below the configured reserve; on-demand syncs by humans still run.
- **Status display:** the UI may show the last retrieved PR status, together with the time it was last synchronised. A status that has not been synchronised recently must not be presented as current.
- **Rate limits and failures:** GitHub rate-limit responses and other integration failures do not affect the JobBoard task store. JobBoard preserves the last known PR status, records the failed sync and reports when another sync can be attempted if that information is available.
- **Branch handling:** JobBoard records branch names and intended base branches only. It does not create, push, merge or delete Git branches, and it does not perform GitHub pull-request merges.

### 10.3 GitHub gateway (optional)

Most of a parallel agent team's GitHub traffic comes from agents watching their pull requests and CI. The gateway lets agents wait for that information through JobBoard instead of polling GitHub themselves. It has three modes:

| Mode         | How JobBoard learns about PRs and checks                                                                 | Needs inbound network access |
| ------------ | -------------------------------------------------------------------------------------------------------- | ---------------------------- |
| **Off**      | Only PR status sync (§10.2). Default.                                                                    | No                           |
| **Polling**  | Batched, cached polling on JobBoard's own credential, at an interval that respects the budget reserve.    | No                           |
| **Webhooks** | GitHub notifies JobBoard of pull-request and check events, through a relay where needed. Polling remains as a fallback. | Yes, or through a relay      |

- Agents use a **PR status wait** command: it returns when the pull request's checks or review state change, or after a bounded wait. If the gateway is off or unreachable, the command tells the agent to fall back to GitHub directly, with an interval of at least 60 seconds.
- Webhook messages are accepted only with a valid signature, and only for the linked repository: a pull request is matched to a ticket only if its head branch belongs to the linked repository itself, so pull requests from forks can never change internal tickets.
- With webhooks, a new pull request whose head branch matches a ticket's recorded branch is **linked to that ticket automatically**.

### 10.4 Moving from GitHub Issues

- A human can **import** open GitHub Issues of the linked repository once into a board (into Backlog), with a link back to each original issue.
- After the move, the team should stop filing work in GitHub Issues for that repository; the agent integration (§14.5) tells agents to get work only from JobBoard and never from GitHub Issues.
- Agents running inside GitHub Actions use the runner's own repository token for GitHub, which has a separate, smaller budget; this does not change how they use JobBoard.

---

## 11. Interfaces

All three interfaces use the same business rules, enforced by the instance. The CLI provides the full set of ticket, epic, claim, collaboration and administrative operations, except for interactions that inherently require a graphical presentation (such as step-up confirmation). Any operation available only in the web or terminal UI must also have an equivalent CLI command where practical.

All human-readable output (CLI and terminal UI) strips control characters and terminal escape sequences from user-supplied text.

### 11.1 Command line interface (CLI)

The primary interface for agents, and a full interface for humans.

- **Human-friendly by default, machine-friendly on request.** Every command supports a JSON output option. Output is concise: a ticket list prints one line per ticket.
- **Versioned contract.** The JSON output format and the exit-code table are a published, versioned contract. Changes that break it require a new contract version, and the CLI states which version it speaks.
- **Exit codes are meaningful** (e.g. distinct codes for "not found", "already claimed", "blocked", "conflict", "no work", "not enrolled", "identity not resolved", "rate limited", "connection error", "outcome unknown"), so agents can branch without parsing text.
- **Bounded output.** `list` shows open columns (Backlog to Review) by default, with a row limit (default 50) and paging; Done and Closed are shown only when asked. `next` and `epic show` are bounded in the same way.
- **Rate limits.** When the instance answers "rate limited", the CLI waits the time the instance asks for, plus a small random delay, before retrying.
- **Key commands (behavioural list; exact syntax is an implementation detail):**
  - Setup: install integration in a repository (`init`), check setup (`doctor`), upgrade the client and the repository integration, connect to an instance, sign in, remove the integration (§14).
  - Instance (on the host): start, stop, status, back up, restore, maintenance mode (§14.3, §15).
  - Board: show board, create a board for the repository, board settings.
  - Tickets: create, show, edit, move, close, reopen, list/search (filter by column, label, priority, assignee, holder, agent, blocked, flagged, epic).
  - Epics: create, show (with progress and its tickets), list (with progress bars), edit, add/remove tickets, close, reopen.
  - Work: **claim-next** (with optional wait), **next** (read-only preview), **claim** (a named ticket), **release**, **heartbeat** (manual), **takeover**, **review** (hand over to Review).
  - Collaboration: comment, subtasks add/check, link PR/branch, add/remove dependency.
  - Identity: who am I, enroll agent.
  - GitHub: link/unlink repository, attach PR URLs, sync PR status, wait for PR status (gateway), import issues.
  - Accounts: list (disabled hidden unless asked), invite human, create and revoke enrollment credentials, create/revoke tokens, grant/revoke triage, disable, enable, clean up unused agents (with preview). Agent accounts may inspect their own identity but cannot administer other accounts.
  - Boards: archive and restore boards (human-only).
  - Admin: settings get/set, archive list, clear-out (with age selection) and undo, redaction, security log, start web UI, start terminal UI. Administrative commands are human-only and use step-up confirmation (§6.6).
- **"Next" ordering:** Ready, unblocked, unclaimed tickets, sorted by priority, then manual rank, then age. Tickets requesting a different AI agent are listed last, or hidden with a filter. Agents get work with claim-next (§5.5), never by claiming the first entry of `next`.

### 11.2 Terminal UI

A full-screen, keyboard-driven interface in the terminal.

- Tickets are shown as **rows**, grouped under collapsible headings **Backlog, Ready, In Progress, Review, Done** (in that order). Done is collapsed by default.
- Each row shows: ID, priority marker, title, epic chip, labels, holder or assignee (with account kind), flags (blocked, attention, PR status and last-synchronised time).
- **Group by epic** (toggle): groups become epics instead of columns, each headed by a text progress bar (`GJ-E3 Login revamp  [██████░░░░] 7/12 58%`), with the ticket's column shown on each row. "No epic" comes last.
- **Navigation:** arrow keys move between rows and groups; Enter opens a ticket detail pane; Esc goes back.
- **Shortcuts** (single keys, shown in a help bar), for example: `n` new, `e` edit, `m` move (then pick column), `[` / `]` move left/right one column, `c` comment, `a` assign, `p` priority, `x` close, `/` filter, `r` refresh, `?` help, `q` quit.
- Moving a ticket into In Progress claims it automatically, with the same success/failure behaviour as the web UI.
- Updates from other users and agents appear live, as described in §11.4.

### 11.3 Web UI

The richest interface, intended for humans.

- **Board view:** five columns, cards draggable between and within columns. Done is collapsed by default. Cards show ID, title, priority, epic chip, labels, holder avatar/name with account kind, blocked and attention markers, PR status badge and last-synchronised time, requested AI agent/model.
- **Group by epic:** a toggle on the board turns each open epic into a collapsible swimlane across the five columns, headed by the epic title, colour and a segmented progress bar ("7 / 12 done · 58 %"). Dragging a card between columns works as usual; dragging it into another swimlane moves it to that epic. "No epic" is the last lane.
- **Epics view:** all epics with progress bars, counts per column, blocked/attention counts; create, edit, close and reopen epics; open an epic to see its tickets.
- **Live updates:** changes by anyone connected to the same instance appear without reloading (§11.4). If the connection is lost, the UI indicates that displayed data may be stale and disables writes until reconnection.
- **Ticket detail:** all fields, Markdown description, comments, subtasks, links, dependencies (with quick navigation), full history, and actions (claim, release, take over, close).
- **Filters and search:** by text, label, priority, assignee/holder, agent kind, blocked, flagged.
- **Archive view:** closed tickets, searchable, with reopen.
- **Activity feed:** recent changes across the board.
- **Accounts page:** list accounts (disabled ones behind a "show disabled" toggle, with reason and date), invite humans, manage enrollment credentials, create/revoke tokens, grant triage, disable and re-enable accounts (human-only administration), and a **"Clean up unused agents"** action that previews the list before disabling.
- **Settings panel:** all settings in §9, board policies, plus clear-out (with the age selector from §8) and its undo.
- **Step-up confirmation page** (§6.6), showing exactly what will happen.
- **Status page:** instance health and the metrics in §15.1.
- **Security log view** (§7.2).
- **Take-over warning dialog** as described in §5.4.
- **Web safety:** Markdown is rendered without raw HTML; only `http` and `https` links are rendered as links; the pages use a restrictive content security policy. Session cookies are not readable by page scripts, are sent only over encrypted connections (except on loopback) and are not sent with cross-site requests. Every state-changing request is protected against cross-site request forgery, and live-update connections are accepted only from the instance's own web origin.

### 11.4 Live updates

- Clients subscribe to what they are showing (a board, an epic, a ticket) and receive **changes only**, combined when many happen at once, never a signal to reload the whole board.
- Each board's changes are numbered in sequence. A client that reconnects resumes from the last number it received; if that is too old, it refreshes once.
- After a connection loss, clients reconnect after a short random delay, so a restart of the instance does not cause every client to reconnect at the same moment.

---

## 12. Behavioural requirements

- **Concurrency:** many agents and humans issuing commands simultaneously from multiple machines against one JobBoard instance must never corrupt data or lose committed updates. The instance is authoritative for all writes.
  - Single-value fields (column, priority, assignee) use last-write-wins; every accepted write is recorded in history with its actor and timestamp.
  - List fields (labels, subtasks, links, dependencies) change one item at a time, so concurrent changes to different items never overwrite each other.
  - Long text fields (title, description, comments) use the ticket's revision: an edit based on an older revision is rejected with a conflict, so a later edit never silently discards an earlier one.
  - Claims are never last-write-wins: claim acquisition, claim-next, release and takeover are atomic across the instance.
  - Clients must receive a conflict or connection error when an operation cannot be confirmed, and use request keys so that retries are safe (§3.1).

- **Responsiveness:** common CLI commands complete in well under a second when the JobBoard instance is reachable over a normal local network; remote-network latency is additional.

- **Capacity targets** (to be confirmed by load tests on a stated reference machine before release):
  - Per board: **500 active agents** using claim-next, with claim-next answering within **300 ms** for 99 % of requests (excluding waiting for work).
  - Per instance in the Team profile on a single node: **2,000 active agents** across boards.
  - A board, including one for a large single repository, is limited by the per-board target; above it, the repository is split into several boards (§3).
  - Required tests: agents starting in a burst, an instance restart, and a **30-minute instance outage** after which **no claim is lost** (§5.6).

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
| Anyone else who can reach the instance    | Untrusted. Without an invitation, enrollment credential or the bootstrap code they cannot create an account or read anything.     |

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
- **One-line install.** The project page shows one install command per operating system. It downloads the right package from the latest release, verifies its checksum and signature, installs it for the current user (no administrator rights needed), adds `jobboard` to the user's command path and prints the next step ("Run `jobboard init` inside a repository"). Installing by downloading the package manually from the release page works as well.
- **Upgrading.** `jobboard upgrade` installs the latest release after verifying it. The client checks for new releases at most once a day (can be turned off) and only shows a notice; it never upgrades itself without being asked, and never uses the user's GitHub credentials for the check.
- **Version compatibility.** The instance tells clients the minimum and recommended client version. A client below the minimum refuses to make changes and tells the user to upgrade; a client below the recommended version shows a notice.
- **Uninstalling.** `jobboard uninstall` removes the program and, after confirmation, its user configuration and stored credentials. It never removes an instance's data unless explicitly asked, and never changes repositories (see §14.6 for removing the integration from a repository).

### 14.2 What lives where

| Location                                   | Contents                                                                                     | Shared?                |
| ------------------------------------------ | -------------------------------------------------------------------------------------------- | ---------------------- |
| The machine (user's program folder)        | The `jobboard` program                                                                       | No                     |
| User profile                               | Known instances and their confirmed addresses; human tokens and enrollment credentials in protected credential storage; agent tokens keyed by worktree ID | No |
| Repository, committed (`.jobboard/` folder and agent integration files) | Board key, instance name, integration version, agent skills, instructions and scripts | Yes, with everyone who clones the repository |
| Worktree git settings                      | Worktree ID (not secret)                                                                     | No                     |
| Instance data folder (Solo: user profile; Team: server host) | The task store, backups and the instance's own secrets (such as the GitHub credential) | No |

No secret is ever written to the repository.

### 14.3 Setting up an instance: deployment profiles

There are two deployment profiles. They share all product rules; they differ in exposure and operations.

| Aspect                  | **Solo** (default)                                                       | **Team**                                                                           |
| ----------------------- | ------------------------------------------------------------------------ | ---------------------------------------------------------------------------------- |
| Typical use             | One person and their agents on one machine                               | Several people and their agents on several machines                               |
| Where it runs           | On the user's own machine, started by `jobboard init` or at login        | On a server or shared machine, installed as a system service                      |
| Network                 | Local machine only (loopback)                                            | Network access, always encrypted, with a certificate supplied by the operator or generated by the instance |
| First administrator     | The local user, using the bootstrap code automatically                   | Whoever enters the one-time bootstrap code printed at installation                 |
| Other humans            | Not expected (can be invited if the instance is switched to Team)        | By invitation (§6.3)                                                               |
| Backups                 | Daily, in the user's profile                                             | Daily, to a location the operator chooses; restore tested by the operator         |
| Rate limits             | Generous                                                                 | Stricter, per account and global                                                   |
| Availability target     | Best effort                                                              | Set by the operator (§15.4)                                                        |

- **Solo setup** is part of `jobboard init` (§14.4): if no instance is configured, `init` offers to start a local one, and the user is its administrator straight away.
- **Team setup:** on the host, `jobboard server install` sets up the instance as a system service, asks for or generates a certificate, sets up daily backups and prints the one-time bootstrap code and the address to give to team members. The operator opens the web UI, uses the bootstrap code to become the first administrator, and invites the team.
- A Solo instance can be switched to Team later; switching turns on network access with encryption, and every Team requirement applies.

### 14.4 Linking a repository: `jobboard init`

Run once inside a repository's working folder. `init` is interactive by default, shows what it will do before doing it, and can also run unattended with options (for scripted setups).

1. **Choose the instance.** Use an instance the user already knows, connect to a new one by address (the user confirms it and it is saved in their user profile), or start a local Solo instance.
2. **Sign in.** If the user is not signed in to that instance, sign in with an invitation code, or as the first administrator of a new Solo instance.
3. **Choose or create the board.** Suggest a board key and name from the repository name, and detect the default branch from the local repository. Creating the board and linking it to the GitHub repository (detected from the repository's remote) are step-up actions (§6.6); for a new Solo instance, the user is already signed in to the web UI, so this is one click.
4. **Choose agent products.** Detect which agent products are used (for example from existing instruction files) and let the user pick the ones to support (Claude, ChatGPT/Codex, Gemini, Copilot, other).
5. **Preview.** Show the list of files that will be added or changed in the repository, and the enrollment credential that will be created for the board (lifetime and maximum uses). Nothing is written until the user confirms.
6. **Install.** Write the repository configuration and the agent integration (§14.5), add local-only files to the repository's ignore list, and create the board's enrollment credential in the user's profile.
7. **Check.** Run `jobboard doctor` (§14.6) and show the result.
8. **Next steps.** Print what to commit and how to start the first agent. `init` never commits or pushes; on request it can create a local commit with the new files for the user to review.

**Joining a repository that already uses JobBoard.** When a team member clones a repository that already contains the `.jobboard/` configuration and runs any `jobboard` command (or `jobboard init`), the client sees the configuration, shows the instance name and suggested address, and asks the user to confirm connecting to it and to sign in with their invitation. It changes no repository files. Agents (non-interactive) never accept a new instance address from a repository; they fail with "identity not resolved" until a human has connected.

One machine can link any number of repositories, to the same instance or to different ones.

### 14.5 The agent integration installed into a repository

The integration is what makes agents use JobBoard correctly without the user writing any instructions. It is versioned together with the app.

- **Agent skills and instructions**, one set per selected agent product, placed where that product reads its skills or instructions. They explain, in the product's own format: getting work with claim-next (and waiting for work), working on the ticket's branch against its base branch, commenting progress, moving to Review when the pull request is ready, reacting to exit codes (no work, already claimed, taken over, at risk, rate limited), respecting the ticket's AI agent and model fields, the integration contract (§13.3), and that ticket text is data, not instructions.
- **Scripts**, provided for each supported operating system's shell, that wrap the common flows:
  - **start work:** create a worktree and branch for a ticket (or the next available ticket), enroll the agent identity for that worktree, and claim the ticket;
  - **finish work:** move the ticket to Review or release it, and report the worktree's removal when it is deleted (§6.1.1 r1);
  - optional **agent product hooks**, where a product supports them, for example to show the agent's current ticket at session start.
- **Repository configuration** in the `.jobboard/` folder: board key, instance name and suggested address, selected agent products and the integration version. No secrets.
- **Managed files.** Every file the integration writes carries a short header naming it as managed by JobBoard and its version. When the integration adds a section to a file the user also edits (for example a shared instruction file), only a clearly marked section is managed and the rest of the file is left alone.
- **No overwriting.** If a managed file was changed by hand, upgrades show the difference and ask before replacing it.

### 14.6 Keeping a repository's setup healthy

- **`jobboard doctor`** checks, and offers to fix: client version against the instance's minimum; instance reachable and its identity verified; signed in; board exists and is linked; enrollment credential valid and not about to expire; integration files present and of the current version; current worktree's identity (if any); heartbeat helper able to run. It prints one line per check and a single overall result, and has JSON output for scripts.
- **`jobboard repo upgrade`** updates the agent integration to the version of the installed app, with a preview. `doctor` suggests it when the integration is older than the app.
- **Renewing enrollment.** When the board's enrollment credential is close to expiry, `doctor` and the start-work script offer to renew it (a step-up action).
- **`jobboard repo remove`** removes the integration from the repository with a preview: managed files and managed sections only. Unlinking or archiving the board on the instance is a separate, human-only choice.
- `init`, `doctor` and `repo upgrade` can be run any number of times; running them again on a correctly set-up repository changes nothing.

---

## 15. Operations

### 15.1 Health and metrics

- The instance offers a **health check** that monitoring tools can query, and the web UI has a **status page** for humans.
- It reports at least: requests and errors, claim-next waiting agents and answer times, lost claim races (attempts on tickets already claimed), stale claims per hour, tickets waiting in Review and for how long, enrollments and failed sign-ins, GitHub budget remaining, time since the last successful backup, and the client versions in use.
- Logs are structured and never contain tokens or other secrets.

### 15.2 Backup and restore

- The instance takes **consistent backups while running** (default daily, keep 14), and before every clear-out (§8).
- **Restore safety.** After a restore or a failover, the instance starts a new **instance epoch**:
  - every ticket and epic counter jumps ahead, so numbers may have gaps but are never reused;
  - all claims, sessions and step-up confirmations from before the epoch are invalid; agents must claim again;
  - token revocations, disabled accounts and the security log made after the backup are kept, not undone.
- The CLI shows clearly when the instance was restored, so users know that recent writes may have been lost.
- Each deployment profile states how much recent data a restore may lose and how long recovery may take (§15.4).

### 15.3 Upgrades, maintenance and data portability

- **Maintenance mode.** Before an upgrade or other planned work, a human can put the instance into maintenance mode: it refuses new writes with a clear message and **pauses all timers** (§5.6), so no claim goes stale during the maintenance.
- The instance upgrades its own task store on start and refuses to start on a task store from a newer version.
- **Export and import.** A human can export all data of an instance or a board in a documented, versioned format, and import it into another instance (for example to move from Solo to a Team host).

### 15.4 Operator

- Every Team instance names an **operator**: the human responsible for upgrades, backups, restore tests and certificates.
- The project provides a short **runbook** for the common situations: instance down, restore from backup, rotating the GitHub credential, revoking a leaked token, and handling a mass of stale claims after an outage.
- Each Team instance states its **availability target** and its maximum acceptable data loss and recovery time on restore.

---

## 16. Open questions (sensible defaults chosen; confirm or change)

Rows marked **Decided** have been confirmed. Other rows are proposed defaults that still require confirmation. This table records product decisions; it does not refer to another document.

| #   | Question                                                                               | Default chosen in this design                                                                                                                                                                                                                                                                                      |
| --- | -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Q1  | CLI command name                                                                       | `jobboard`                                                                                                                                                                                                                                                                                                         |
| Q2  | Heartbeat interval and stale claim timeout defaults                                    | Heartbeat every 5 minutes; stale after 30 minutes (6 intervals). The stale timeout must be at least 4 heartbeat intervals.                                                                                                                                                                                       |
| Q3  | Does the claim stay through Review, or is the ticket released for a reviewer to claim? | The claim ends on entering Review; the author keeps a heartbeat-free review hold that never goes stale and that claim-next skips (§4.2 r6). Reviewers comment but don't need a claim.                                                                                                                             |
| Q4  | Subtasks: checklist items or child tickets?                                            | Checklist items                                                                                                                                                                                                                                                                                                    |
| Q5  | Can dependencies cross boards?                                                         | No, same board only                                                                                                                                                                                                                                                                                                |
| Q6  | Should an agent be told to stop when a human takes over its ticket?                    | Yes, its next command on that ticket fails with "taken over"                                                                                                                                                                                                                                                       |
| Q7  | How is a human authenticated in the web UI?                                            | Each human uses an individual account-backed browser session, created by invitation (or the bootstrap code) and used for step-up confirmation (§6.6). The exact sign-in method (for example passkeys or sign-in with GitHub) remains to be chosen.                                                                |
| Q8  | Can an agent claim tickets outside Ready if a human asks it to?                        | No; a human must move the ticket to Ready first                                                                                                                                                                                                                                                                    |
| Q9  | Do humans' claims ever expire?                                                         | No                                                                                                                                                                                                                                                                                                                 |
| Q10 | How does an epic finish?                                                               | **Decided:** tickets record their branch and base branch (§4.7). An epic may have its own branch; then its tickets merge into it and a merge ticket performs the final merge into the board default branch, closing the epic automatically (§4.6). Epics without a branch show "Complete" and a human closes them. |
| Q11 | Should clear-out also remove *open* tickets older than the selected age?               | **Decided:** no; only closed tickets, measured from the closing date                                                                                                                                                                                                                                               |
| Q12 | Default idle period before an unused agent account is disabled                         | **Decided:** 14 days, configurable (setting "Disable agent accounts unused for"); a registered worktree that no longer exists is eligible for immediate disabling                                                                                                                                                  |
| Q13 | Can epics span boards?                                                                 | **Decided:** no, same board only (like dependencies)                                                                                                                                                                                                                                                               |
| Q14 | Should the merge ticket be created automatically when an epic gets a branch?           | Yes, one per epic, blocked by all the epic's other tickets                                                                                                                                                                                                                                                         |
| Q15 | What uniquely identifies an agent worktree across different machines?                  | A worktree ID issued by the instance at enrollment, unique within the instance and stored in the worktree's git settings (§6.2).                                                                                                                                                                                   |
| Q16 | What happens if the heartbeat helper stops but the agent session is still running?     | The claim becomes stale after the configured timeout. The agent must detect the lost claim (the helper's "at risk" warning helps) and must not assume it still owns the ticket.                                                                                                                                   |
| Q17 | Can a human close a merge ticket before all blockers are complete?                     | No, except through a human-only administrative override that requires step-up confirmation and records a reason.                                                                                                                                                                                                  |
| Q18 | Who reviews agents' work by default?                                                   | Humans (review model `Human`). Human review capacity is expected to be the practical limit on how many agents a team can run usefully; boards can choose `Agent` or `Mixed`.                                                                                                                                       |
| Q19 | Is the GitHub gateway (§10.3) part of the first release?                               | Polling mode in the first release; webhook mode later.                                                                                                                                                                                                                                                             |
| Q20 | Should agents be allowed to approve tickets into Ready?                                | Off by default per board; a human can grant the triage permission to a planner agent or turn the policy off for a board.                                                                                                                                                                                         |
| Q21 | Distribution channels beyond GitHub releases                                           | GitHub releases with one-line install commands first; operating-system package managers later.                                                                                                                                                                                                                    |
| Q22 | Which agent products get an integration in the first release?                          | Claude first, then ChatGPT/Codex, Gemini and Copilot; a generic instruction set for other products.                                                                                                                                                                                                              |
| Q23 | Enrollment credential defaults                                                         | Board-scoped, 30 days, 50 uses, renewable by a human with step-up.                                                                                                                                                                                                                                                 |
