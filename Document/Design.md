# Giraffe.JobBoard — Design

> **Audience:** AI agents and humans who will build Giraffe.JobBoard.
> **Scope:** Defines the purpose, concepts, features, rules and expected behaviour of Giraffe.JobBoard. This is a standalone product design specification and does not prescribe implementation technologies.

---

## 1. Purpose

Giraffe.JobBoard is a self-hosted Kanban board that **humans and AI agents share as equals**. It replaces GitHub Issues as the day-to-day task tracker for teams that run many AI agents in parallel, because those agents quickly exhaust GitHub's API rate limits.

Every participant, human or agent, can create tickets, claim them, move them across the board, comment, and record links to pull requests. JobBoard stores all board, ticket, claim, account and activity data in its own authoritative task store. Clients on different machines connect to the same JobBoard instance; the Git repository and the JobBoard task store are separate things. GitHub is contacted only for explicitly requested integration operations, preferably in batches.

### 1.1 Goals

1. **No rate limits in normal use.** All ticket work happens against JobBoard's own store. GitHub is contacted only when a user explicitly asks.
2. **Safe for many agents at once.** Two agents can never work on the same ticket. Claims are atomic, and crashed agents are detected automatically.
3. **Lightweight** and easy to set up.
4. **Three interfaces, one behaviour.** A command line interface (for agents and humans), a terminal UI and a web UI, all enforcing the same rules.
5. **Cheap for agents.** Agent-facing commands return short, predictable, machine-readable output, and background housekeeping (heartbeats) never consumes AI tokens.
6. **Shared across machines.** Multiple users and agents on different machines connect to one JobBoard instance and operate on the same authoritative task store.
7. **Honest failure handling.** A client that cannot reach the instance must report the operation as unsuccessful or unknown; it must not pretend that an offline change or claim has been committed.

---

## 2. Core concepts

| Concept         | Meaning                                                                                                                                                    |
| --------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------- |
| **Board**       | A set of tickets and columns. Optionally linked to one GitHub repository.                                                                                  |
| **Ticket**      | A unit of work. Lives in exactly one column of one board.                                                                                                  |
| **Epic**        | A big feature that groups related tickets on one board and shows their combined progress. An epic is not a ticket: it has no column and cannot be claimed. |
| **Column**      | One of the fixed workflow stages: Backlog, Ready, In Progress, Review, Done.                                                                               |
| **Closed**      | A ticket state *outside* the columns. Closed tickets vanish from the board and live in the Archive.                                                        |
| **Account**     | An identity that performs actions. Either a **human** or an **agent**.                                                                                     |
| **Claim**       | Exclusive ownership of a ticket by one account while it is being worked on.                                                                                |
| **Heartbeat**   | A periodic, automatic "still alive" signal for a claim.                                                                                                    |
| **Stale claim** | A claim whose heartbeats stopped. The ticket goes back to Ready with an attention flag.                                                                    |
| **Activity**    | The permanent, append-only history of every change.                                                                                                        |

---

## 3. Boards

- A board has a display name and a **short key** (2–6 uppercase letters, e.g. `GJ`), used to build ticket IDs like `GJ-42`. In repo mode the key defaults to an abbreviation of the repository name. Once a board has tickets, its key becomes immutable so existing ticket IDs never change; the display name remains editable.
- Boards can be archived (hidden) and restored by a human. They cannot be deleted while they hold tickets; deletion requires the explicit clear-out process (§8) followed by board deletion.

### 3.1 Shared instance and task data

- A **JobBoard instance** is the running service and its authoritative task store. A board belongs to one instance.
- Multiple clients, including CLI, terminal UI and web UI clients on different machines, connect to the same instance. They do not maintain independent competing copies of board state.
- The Git repository may be local to a client or shared through a Git hosting service; it is not the authoritative location for JobBoard tickets, claims or activity.
- Every write is validated and committed by the JobBoard instance. Concurrency guarantees apply across all connected machines, not just processes on one host.
- If a client loses connectivity, it may display its last received data as stale/read-only, but it must not report writes as successful. It must not queue claim or ticket mutations for silent later replay. After reconnecting, it refreshes authoritative state before retrying an operation.
- If the JobBoard instance is unavailable, clients cannot create, claim or update tickets. They must show a clear connection error and must not imply that a claim is held.

---

## 4. Tickets

### 4.1 Fields

| Field               | Required | Notes                                                                                                                                                                                                              |
| ------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| ID                  | auto     | `<BOARDKEY>-<number>`, numbers increase per board and are never reused.                                                                                                                                            |
| Title               | yes      | One line.                                                                                                                                                                                                          |
| Description         | no       | Markdown.                                                                                                                                                                                                          |
| Column              | auto     | Starts in Backlog unless specified.                                                                                                                                                                                |
| Priority            | yes      | `Urgent`, `High`, `Medium` (default), `Low`.                                                                                                                                                                       |
| Labels              | no       | Free-form tags, created on first use per board.                                                                                                                                                                    |
| Assignee            | no       | An account. Signals *intended* owner. Different from the claim (§5).                                                                                                                                               |
| Claim holder        | auto     | Account currently holding the claim, if any.                                                                                                                                                                       |
| Comments            | no       | Markdown, authored by an account, timestamped. Editable by the author; edits are recorded in history. Comments cannot be silently deleted; any supported removal must leave a visible tombstone and history entry. |
| Subtasks            | no       | A checklist of short items, each done/not done.                                                                                                                                                                    |
| Branch              | no       | The git branch the work for this ticket is done on. Recorded automatically when an agent claims the ticket from a worktree (§4.7).                                                                                 |
| Base branch         | auto     | The branch this ticket's work merges into. Defaults to the epic's branch if the ticket is in an epic that has one, otherwise the board's default branch (usually `main`).                                          |
| Links               | no       | PR links, extra branch names, and other URLs.                                                                                                                                                                      |
| Dependencies        | no       | "Blocked by" other tickets on the same board.                                                                                                                                                                      |
| Epic                | no       | The epic this ticket belongs to (at most one, same board). See §4.6.                                                                                                                                               |
| AI agent            | no       | Which agent product should do this ticket (e.g. Claude, ChatGPT/Codex, Gemini, Copilot, other).                                                                                                                    |
| AI model            | no       | Which model to use (free text, e.g. `claude-opus-5-5`).                                                                                                                                                            |
| Attention flag      | auto     | Set when the ticket needs a human look (e.g. after a stale claim). Cleared manually or on next claim.                                                                                                              |
| Created / updated   | auto     | Timestamps and accounts.                                                                                                                                                                                           |
| Done at / Closed at | auto     | Done at records the most recent transition into Done; it is cleared when the ticket leaves Done and set again if it returns. Closed at records the most recent closure and is used by auto-close and the archive.  |

**AI agent and model are instructions, not filters.** When an agent picks up or views a ticket that has them set, the CLI shows them prominently ("This ticket requests agent: Claude, model: claude-opus-5-5"). Agents are expected to respect them, for example by handing the ticket to the right tool or skipping it. When an agent lists Ready tickets, it can choose to see only tickets that request its own agent or have no request.

### 4.2 Columns and workflow

```
 Backlog ──► Ready ──► In Progress ──► Review ──► Done ──(auto, after N days)──► Closed (Archive)
    ▲          ▲            │             │         │
    └──────────┴────────────┴─────────────┴─────────┘   (moves backwards are allowed)
```

Rules:

1. **Any column to any column** is allowed, except where a rule below forbids it.
2. **Entering In Progress requires a claim** held by the account moving the ticket (§5). In the web UI and terminal UI this claim happens automatically when the user moves the card.
3. **A blocked ticket cannot enter In Progress** while any of its blockers is not Done or Closed.
4. **Moving to Done** records the time and releases the claim.
5. **Moving back to Backlog or Ready** releases the claim.
6. **Review keeps the claim.** The person or agent who did the work still holds it while the work is reviewed. (See open question Q3.)
7. **Ordering:** within a column, tickets are shown by priority (`Urgent`, `High`, `Medium`, `Low`), then by manual rank (drag order), then oldest-created first.

### 4.3 Closing and the archive

- Tickets in Done are **automatically closed** after a configurable period (default **3 days**).
- Any account can also close a ticket manually from any column, with an optional reason (e.g. "won't do", "duplicate").
- Closed tickets **disappear from the board** and appear in the **Archive** view, which is searchable.
- A closed ticket can be **reopened**, which puts it back in Backlog (or a chosen column).
- Closed tickets are **kept forever** unless a human runs the clear-out function (§8).

### 4.4 Dependencies

- A ticket can be **blocked by** one or more other tickets on the same board. The inverse ("blocks") is shown on the other ticket. Dependencies remain linked if a blocker is reopened; the dependent ticket becomes blocked again, but work already in progress is not automatically interrupted or moved.
- A blocker is satisfied when it is Done or Closed. Reopening a blocker does not automatically move or stop tickets that are already In Progress or in Review; those tickets become blocked again and cannot newly enter In Progress until the blocker is satisfied.
- Cycles are rejected when the dependency is added.
- Blocked tickets show a clear "blocked" marker and the list of unfinished blockers.
- Blocked tickets are excluded when an agent asks for the next available ticket.

### 4.5 Subtasks

Subtasks are a lightweight checklist inside the ticket, not separate tickets. If a piece of work needs its own claim, it should be its own ticket linked by a dependency. (See open question Q4.) If a piece of work is big enough to need several tickets, group them under an epic (§4.6).

### 4.6 Epics

An epic is a big feature split into tickets. It lets humans and agents see at a glance how far the feature has come.

**Fields**

| Field                      | Required | Notes                                                                                                                                                                                                              |
| -------------------------- | -------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| ID                         | auto     | `<BOARDKEY>-E<number>`, e.g. `GJ-E3`. Numbered separately from tickets, so an epic ID can never be mistaken for a ticket ID.                                                                                       |
| Title                      | yes      | One line.                                                                                                                                                                                                          |
| Description                | no       | Markdown. Usually the feature's goal and scope.                                                                                                                                                                    |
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
6. Closing an epic with unfinished tickets shows a warning ("4 of 12 tickets are not done. Close anyway?"). Closing does change its tickets to closed as well.
7. Closed epics disappear from the board's grouping and appear in the Archive. They can be reopened.
8. Deleting an epic is only possible through clear-out (§8), or while it has no tickets.
9. Epics and their tickets are always on the same board.

**Epic branches and the final merge**

A big feature is often built on its own branch, with each task on a branch of its own that merges into the feature branch. When every task is in, the feature branch merges back into the epic's configured base branch (usually `main`) in one go. JobBoard supports this directly:

```
base ◄─────────────────────────── epic/login-revamp ◄── GJ-41 branch
                (merge ticket GJ-50:               ◄── GJ-42 branch
                 final merge into base)             ◄── GJ-43 branch
```

1. Giving an epic a **branch** makes it the default base branch for tickets in the epic: their work and pull requests target the epic branch instead of the board default. Tickets added later inherit it. A ticket with an explicit manual base-branch override keeps that override. Changing or removing the epic branch updates only tickets that still inherit the epic branch; removing the epic branch returns those tickets to the board default branch.
2. JobBoard then creates one **merge ticket** in the epic, titled "Merge epic GJ-E3 into main", with branch = the epic branch and base branch = `main`. It is a normal ticket: it can be claimed by an agent or a human, commented on and linked to a pull request.
3. The merge ticket is **automatically blocked by every other ticket in the epic** that is not yet Done or Closed, including tickets added later. These blockers are maintained as epic membership changes. So it becomes available in Ready only when all the epic's tasks are finished, and `next` offers it to agents at exactly the right moment.
4. The merge ticket **counts in the epic's progress**, so an epic with a branch reaches 100 % only when the final merge is done.
5. The merge ticket cannot be moved to another epic, and an epic has at most one. It cannot be marked Done or manually closed while any of its blocking tickets remains unfinished, except through an explicitly confirmed administrative override that records the reason. Removing the epic's branch closes an unclaimed merge ticket as "no longer needed"; if it is claimed, the change is refused until the claim is released.
6. JobBoard only **records** branch names. It never creates, pushes or deletes branches, and never calls GitHub for them (§10). Whoever claims the first ticket in an epic creates the epic branch from the base branch if it does not exist yet; the claim output says which branch to start from.

**How epics are shown**

- Every ticket in an epic shows a small coloured **epic chip** with the epic's ID or short title.
- The web UI and terminal UI can **group the board by epic**: each open epic becomes a horizontal group (swimlane) across the columns, headed by its title and a **progress bar** split into the column colours, with "7 / 12 done · 58 %". Tickets without an epic are grouped last under "No epic". Groups can be collapsed.
- An **Epics view** lists all epics of a board with their progress bars, counts and flags, sorted by open first, then most recently updated. Epics with a branch show it, and the state of their merge ticket ("waiting for 4 tickets", "ready to merge", "merging", "merged").

### 4.7 Branches

Every ticket records **which branch its work is on** and **which branch it merges into**.

- **Recorded automatically.** When an agent (or a human using the CLI) claims a ticket from inside a Git worktree, JobBoard records the worktree's current branch on the ticket if none is set yet. If the ticket already names a different branch, the claim still succeeds but shows a warning, so the agent can switch branches or update the ticket.
- **Shown where it matters.** Claiming and viewing a ticket show both, e.g. "Branch: feat/gj-42-login-redirect → base: epic/login-revamp", so an agent knows where to branch from and which branch its pull request must target.
- **Editable** at any time from every interface. Every change is in history.
- The board's **default branch** is detected from the linked repository when the board is created (usually `main`) and can be changed in board settings.
- A worktree may work on only one claimed ticket at a time unless the human explicitly chooses otherwise; when the same worktree is used for another ticket, JobBoard warns if its current branch conflicts with that ticket's recorded branch. Branch names are plain data. Linking a pull request is still done with a PR link; JobBoard does not try to guess PRs from branch names (that would need GitHub calls, §10).

---

## 5. Claiming

Claiming guarantees that **only one account works on a ticket at a time**.

### 5.1 Rules

1. A ticket has **zero or one** claim holder. An account may hold more than one ticket at a time; JobBoard does not impose a one-ticket-per-account limit.
2. **Agents may only claim tickets that are in Ready** and are not blocked. Claiming moves the ticket to In Progress in the same step.
3. **Humans may claim** tickets in Backlog, Ready or In Progress (In Progress only via takeover, §5.4). Claiming moves the ticket to In Progress.
4. Claiming is **atomic**. If two accounts claim the same ticket at the same moment, exactly one succeeds. The other gets a clear "already claimed by X" result and nothing changes for it.
5. The holder can **release** the claim, which returns the ticket to Ready (or a chosen column) without flags.
6. Finishing work (moving to Done) releases the claim.

### 5.2 Claiming from the web UI and terminal UI

The user never has to "claim" explicitly. Dragging a card (or using the move shortcut) into In Progress performs the claim in the background:

- **Success:** the card stays in In Progress, showing the user as holder.
- **Failure because someone else holds it:** the card is put back where it was, or updated to show the actual holder, with a short message ("Claimed by claude@feat-login 2 min ago").
- **Failure because it is blocked:** the card is put back with a message naming the blockers.

### 5.3 Heartbeats and crash detection

Agents can crash, be killed, or simply exit. JobBoard must notice without anyone spending AI tokens.

- When an agent claims a ticket, JobBoard automatically starts a **small background heartbeat helper** on the agent's machine. The helper is associated with a unique agent session created for that claim, rather than relying only on a process name. The agent does nothing extra.
- The helper sends a heartbeat at a configurable interval (default **every 10 minutes**).
- Before each heartbeat, the helper checks whether the agent session that initiated the claim is still active. The session is associated with the initiating agent process and its execution context; child processes used for the same task do not by themselves invalidate the session. If the initiating session has ended, the helper stops sending heartbeats and exits. If the helper itself crashes while the agent session remains active, no heartbeat is sent and the claim eventually becomes stale; the agent must detect this and reclaim or request human assistance rather than assume its claim remains valid.
- The helper also exits when the claim is released, the ticket is finished, or the claim is taken over.
- Any authenticated command the agent runs on that ticket (comment, update, move) also counts as a heartbeat. A temporary network disconnection does not extend the claim timeout: if JobBoard receives no heartbeat before the stale timeout, it treats the claim as stale.
- A claim becomes **stale** when no heartbeat has arrived within the configurable **stale timeout** (default **30 minutes**, must be greater than the heartbeat interval).
- Humans' claims do not use the heartbeat helper and never go stale automatically.

### 5.4 Stale claims and takeovers

When a claim goes stale:

1. The claim is removed.
2. The ticket returns to **Ready**.
3. The ticket gets the **attention flag**, visible in every interface, with the reason ("Previous claim by claude@feat-login went stale after 30 min of no heartbeat").
4. A system activity entry records what happened.

Any agent may then claim it as normal when **Allow agents to take over stale claims** is enabled. When disabled, only a human may claim a ticket with a stale-claim attention flag; a human can clear the flag or explicitly reassign the ticket. The new claim records the handoff in history ("Taken over from claude@feat-login, inactive 30 min"), and the attention flag is cleared, but the handoff remains visible on the ticket so the new agent can read the previous comments and pick up where the work stopped.

**Human takeover of a live claim:** a human may take over a ticket that an agent currently holds, even if it is not stale. This revokes the JobBoard claim and prevents further JobBoard operations by that agent session; it cannot guarantee that an already-running external process or code-editing operation stops immediately. The agent integration should be instructed to stop as soon as it receives the takeover notice. JobBoard shows a **warning** first ("claude@feat-login is actively working on this, last heartbeat 3 min ago. Take over anyway?") and proceeds only after explicit confirmation. The agent's next command on that ticket is told the claim was taken over, and its heartbeat helper exits.

Agents cannot take over a live claim held by anyone.

---

## 6. Accounts and identity

### 6.1 Accounts

- Every action is performed by an **account**. There are two kinds: **human** and **agent**.
- Each account has a **unique name**, a display name, a kind, and one or more **API tokens**.
- No passwords and no general-purpose role system for the initial version. The token identifies the account. Human and agent account kinds have different permissions: agents can perform ordinary ticket and collaboration actions, but cannot manage other accounts, create or revoke other users' tokens, change instance-wide settings, perform clear-out, archive or restore boards, or take over a live claim. These administrative actions are human-only.
- Accounts can be disabled (their tokens stop working; history is kept). Disabled accounts can be re-enabled by a human.
- Disabled accounts are hidden from account lists, assignee pickers and filters by default, but their name still appears everywhere in history.

### 6.1.1 Automatically disabling unused agent accounts

Each agent works in its own worktree, and gets its own account there (§6.2). When the job is done, the worktree may be removed, and that account may never be used again. Left alone, these accounts pile up. JobBoard therefore **disables unused agent accounts automatically**:

1. **Worktree removed.** An agent account is disabled when the agent helper on that machine explicitly reports that its registered worktree was removed. A machine being temporarily offline or unreachable is not proof that its worktree was removed. Reason shown: "worktree removed".
2. **Idle.** An agent account that has not made any call for a configurable period (default **14 days**) is disabled. Reason shown: "unused for 14 days".
3. **Never while working.** An agent account that holds a claim is never disabled automatically. (Stale-claim handling releases the claim first; the account can be disabled on a later check.)
4. When an agent account is disabled, its tokens stop working, and tickets **assigned** to it lose that assignment (recorded in history), because nobody will ever act as that account again.
5. **Names are not reused.** A disabled agent's name stays reserved so that history remains unambiguous. A new agent registering the same name gets a suffix (`claude@feat-login-2`), as in §6.2.
6. If an agent calls JobBoard with the token of an automatically disabled account (for example, after its worktree was moved), the request is rejected with a clear disabled-account response. The CLI may then register a new account for the current worktree and retry only when it can do so without silently reusing the disabled identity. Previous comments and activity remain attributed to the old account; the new account does not inherit its history or claims.
7. Humans can also run the clean-up on demand, see a preview list of what would be disabled first, and turn the automatic behaviour off in settings. Human accounts are never disabled automatically.
8. Every automatic disable is recorded in the activity history with the system as the actor and the reason.

### 6.2 Agent identity on a shared machine

Many agents run on one machine, each in its own git worktree. JobBoard tells them apart **per worktree**:

- The first time an agent uses the CLI in a worktree, an agent account is **registered automatically**, and its token is saved in that **worktree's own git settings**, which are not shared with other worktrees.
- **Default name:** `<agent>@<worktree>`, e.g. `claude@feat-login`, `codex@fix-auth`. The agent part is detected from the environment where possible, otherwise `agent`. The worktree part is the worktree folder name.
- **Override:** setting the environment variable `JOBBOARD_AGENT` (e.g. `JOBBOARD_AGENT=claude-reviewer`) uses that name instead.
- Worktree identity is unique across the entire JobBoard instance, not merely on one machine. If a generated display name is already taken by a different worktree, a short suffix is added (`claude@feat-login-2`). The underlying worktree identity must distinguish worktrees on different machines even when their folder names match.
- An agent can see who it is at any time (a "who am I" command).

### 6.3 Human identity

- The first time a human uses the CLI for an instance, they are registered from their Git user name, and their token is stored in their **user profile**, per instance.
- The web UI must authenticate each person as a specific human account using an account-backed browser session or account token. It must never infer identity from the machine hosting the browser. Each person using the same instance must have their own identity.

### 6.4 How JobBoard decides "human or agent" for a CLI call

1. If a token is passed explicitly or via environment variable, use it.
2. If the current worktree has an agent token stored, it is an agent.
3. If `JOBBOARD_AGENT` is set, it is an agent (register if needed).
4. Otherwise, it is the human from the user profile.

---

## 7. Activity history

- Every change is recorded: who (account), what (field, old value, new value), when, and through which interface.
- System actions (auto-close, stale claim release) are recorded with a system actor.
- History is visible on each ticket and as a board-wide activity feed.
- History is append-only. Clear-out (§8) removes the history of the tickets it removes, and records one summary entry that the clear-out happened.

---

## 8. Clear-out

- A human-triggered action that **permanently deletes closed tickets** (and their comments, links and history). Open tickets are never cleared out. (See open question Q11.)
- **Age is selected by the user.** The user chooses which closed tickets to remove by how long ago they were closed:
  - presets: **older than 7 days, 30 days, 90 days, 1 year**;
  - a **custom age** (a number of days, weeks, months or years);
  - a **custom date** ("closed before 1 June 2026");
  - or **all** closed tickets, regardless of age.
- Age is measured from when the ticket was **closed**, not when it was created, so recently finished work is never removed by mistake.
- Scope: the repository's board.
- **Closed epics** are removed too, but only if they were closed before the same cutoff and have no tickets left after the clear-out. Any remaining references to cleared tickets are removed or retained only as non-navigable historical text; they must not point to a different ticket or prevent the clear-out.
- Always shows a **preview** first: how many tickets (and epics) will be deleted, and the oldest and newest closing dates in that set. The user then confirms. There is no automatic clear-out.
- The web UI remembers the human user's last chosen age as the default for next time.

---

## 9. Settings

Editable in a **Settings panel** in the web UI, and through the CLI. Settings exist at instance level, and some can be overridden per board.

| Setting                                              | Default                                       | Scope           |
| ---------------------------------------------------- | --------------------------------------------- | --------------- |
| Auto-close Done tickets after                        | 3 days (0 = never)                            | Instance, board |
| Heartbeat interval                                   | 10 minutes                                    | Instance        |
| Stale claim timeout                                  | 30 minutes                                    | Instance, board |
| Allow agents to claim tickets with stale-claim flags | On                                            | Instance, board |
| Default priority for new tickets                     | Medium                                        | Board           |
| Board key, name, linked repo                         | —                                             | Board           |
| Default branch                                       | Detected from the repository (usually `main`) | Board           |
| Known AI agents and models (suggestions list)        | Claude, ChatGPT/Codex, Gemini, Copilot        | Instance        |
| Automatically disable unused agent accounts          | On                                            | Instance        |
| Disable agent accounts unused for                    | 14 days                                       | Instance        |

---

## 10. GitHub integration

GitHub is an optional integration, not the task store. JobBoard remains usable for ordinary ticket, claim, epic and activity operations without contacting GitHub.

- **Repository linking:** a board may be linked to one GitHub repository. Linking records the repository identity and the board's default branch. A board may also exist without a linked repository.
- **Pull request links:** users and agents may attach one or more PR URLs to a ticket manually. JobBoard does not infer PRs from branch names.
- **PR status synchronisation:** status is retrieved only when a user explicitly requests a sync, or through a separately enabled and clearly configured sync schedule. Normal ticket operations must not trigger GitHub API calls.
- **Batching:** when multiple PRs need synchronisation, JobBoard batches requests where the GitHub API permits it and avoids repeatedly fetching unchanged data.
- **Status display:** the UI may show the last retrieved PR status, together with the time it was last synchronised. A status that has not been synchronised recently must not be presented as current.
- **Rate limits and failures:** GitHub rate-limit responses and other integration failures do not affect the JobBoard task store. JobBoard preserves the last known PR status, records the failed sync and reports when another sync can be attempted if that information is available.
- **Branch handling:** JobBoard records branch names and intended base branches only. It does not create, push, merge or delete Git branches, and it does not perform GitHub pull-request merges.

---

## 11. Interfaces

All three interfaces use the same business rules. The CLI provides the full set of ticket, epic, claim, collaboration and administrative operations, except for interactions that inherently require a graphical presentation. Any operation available only in the web or terminal UI must also have an equivalent CLI command where practical.

### 11.1 Command line interface (CLI)

The primary interface for agents, and a full interface for humans.

- **Human-friendly by default, machine-friendly on request.** Every command supports a JSON output option. Output is concise: a ticket list prints one line per ticket.
- **Exit codes are meaningful** (e.g. distinct codes for "not found", "already claimed", "blocked", "conflict"), so agents can branch without parsing text.
- **Key commands (behavioural list; exact syntax is an implementation detail):**
  - Board: show board, create the repository's board, board settings.
  - Tickets: create, show, edit, move, close, reopen, list/search (filter by column, label, priority, assignee, holder, agent, blocked, flagged, epic).
  - Epics: create, show (with progress and its tickets), list (with progress bars), edit, add/remove tickets, close, reopen.
  - Work: **next** (list the best available Ready tickets for me, optionally within one epic), **claim**, **release**, **heartbeat** (manual), **takeover**.
  - Collaboration: comment, subtasks add/check, link PR/branch, add/remove dependency.
  - Identity: who am I, register agent.
  - GitHub: link/unlink repository, attach PR URLs, sync PR status on demand.
  - Accounts: list (disabled hidden unless asked), create human account, create/revoke tokens, disable, enable, clean up unused agents (with preview). Agent accounts may inspect their own identity but cannot administer other accounts.
  - Boards: archive and restore boards (human-only).
  - Admin: settings get/set, archive list, clear-out (with age selection), start web UI, start terminal UI. Administrative commands are human-only.
- **"Next" ordering:** Ready, unblocked, unclaimed tickets, sorted by priority, then manual rank, then age. Tickets requesting a different AI agent are listed last, or hidden with a filter. The agent then claims one; if it loses the race, it simply tries the next.

### 11.2 Terminal UI

A full-screen, keyboard-driven interface in the terminal.

- Tickets are shown as **rows**, grouped under collapsible headings **Backlog, Ready, In Progress, Review, Done** (in that order).
- Each row shows: ID, priority marker, title, epic chip, labels, holder or assignee, flags (blocked, attention, PR status and last-synchronised time).
- **Group by epic** (toggle): groups become epics instead of columns, each headed by a text progress bar (`GJ-E3 Login revamp  [██████░░░░] 7/12 58%`), with the ticket's column shown on each row. "No epic" comes last.
- **Navigation:** arrow keys move between rows and groups; Enter opens a ticket detail pane; Esc goes back.
- **Shortcuts** (single keys, shown in a help bar), for example: `n` new, `e` edit, `m` move (then pick column), `[` / `]` move left/right one column, `c` comment, `a` assign, `p` priority, `x` close, `/` filter, `r` refresh, `?` help, `q` quit.
- Moving a ticket into In Progress claims it automatically, with the same success/failure behaviour as the web UI.
- Updates from other users and agents appear live.

### 11.3 Web UI

The richest interface, intended for humans.

- **Board view:** five columns, cards draggable between and within columns. Cards show ID, title, priority, epic chip, labels, holder avatar/name, blocked and attention markers, PR status badge and last-synchronised time, requested AI agent/model.
- **Group by epic:** a toggle on the board turns each open epic into a collapsible swimlane across the five columns, headed by the epic title, colour and a segmented progress bar ("7 / 12 done · 58 %"). Dragging a card between columns works as usual; dragging it into another swimlane moves it to that epic. "No epic" is the last lane.
- **Epics view:** all epics with progress bars, counts per column, blocked/attention counts; create, edit, close and reopen epics; open an epic to see its tickets.
- **Live updates:** changes by anyone connected to the same instance appear without reloading. If the connection is lost, the UI indicates that displayed data may be stale and disables writes until reconnection.
- **Ticket detail:** all fields, Markdown description, comments, subtasks, links, dependencies (with quick navigation), full history, and actions (claim, release, take over, close).
- **Filters and search:** by text, label, priority, assignee/holder, agent kind, blocked, flagged.
- **Archive view:** closed tickets, searchable, with reopen.
- **Activity feed:** recent changes across the board.
- **Accounts page:** list accounts (disabled ones behind a "show disabled" toggle, with reason and date), create human accounts, create/revoke tokens, disable and re-enable accounts (human-only administration), and a **"Clean up unused agents"** action that previews the list before disabling.
- **Settings panel:** all settings in §9, plus clear-out (with the age selector from §8).
- **Take-over warning dialog** as described in §5.4.

---

## 12. Behavioural requirements

- **Concurrency:** dozens of agents and humans issuing commands simultaneously from multiple machines against one JobBoard instance must never corrupt data or lose committed updates. The instance is authoritative for all writes. Simultaneous edits to the same ticket field use last-write-wins semantics, but every accepted write is recorded in history with its actor and timestamp. Claims are never last-write-wins: claim acquisition, release and takeover are atomic across the instance. Clients must receive a conflict or connection error when an operation cannot be confirmed.

- **Responsiveness:** common CLI commands complete in well under a second when the JobBoard instance is reachable over a normal local network; remote-network latency is additional.

- **Portability:** works on Windows, macOS and Linux.

- **Safety:** destructive actions (clear-out, takeover of a live claim, board archive or restore where applicable) always require confirmation in interactive interfaces, and an explicit confirmation flag in the CLI. Administrative actions are human-only.

- **Availability and offline behaviour:** clients must not claim success for writes that the instance has not confirmed. Offline clients may show cached data as stale, but must not silently queue claims or mutations. After reconnecting, clients refresh state before allowing further writes.

- **Identity:** every request is attributable to one human or agent account. A browser session must identify its human account explicitly; identity must not be inferred from the server machine or shared browser host.

---

## 13. Open questions (sensible defaults chosen; confirm or change)

Rows marked **Decided** have been confirmed. Other rows are proposed defaults that still require confirmation. This table records product decisions; it does not refer to another document.

| #   | Question                                                                               | Default chosen in this design                                                                                                                                                                                                                                                                                      |
| --- | -------------------------------------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ |
| Q1  | CLI command name                                                                       | `jobboard`                                                                                                                                                                                                                                                                                                           |
| Q2  | Stale claim timeout default                                                            | 30 minutes (3 missed heartbeats)                                                                                                                                                                                                                                                                                   |
| Q3  | Does the claim stay through Review, or is the ticket released for a reviewer to claim? | Claim stays; reviewers comment but don't need a claim                                                                                                                                                                                                                                                              |
| Q4  | Subtasks: checklist items or child tickets?                                            | Checklist items                                                                                                                                                                                                                                                                                                    |
| Q5  | Can dependencies cross boards?                                                         | No, same board only                                                                                                                                                                                                                                                                                                |
| Q6  | Should an agent be told to stop when a human takes over its ticket?                    | Yes, its next command on that ticket fails with "taken over"                                                                                                                                                                                                                                                       |
| Q7  | How is a human authenticated in the web UI?                                            | Each human uses an individual account-backed browser session or account token; the exact sign-in experience remains to be chosen.                                                                                                                                                                                  |
| Q8  | Can an agent claim tickets outside Ready if a human asks it to?                        | No; a human must move the ticket to Ready first                                                                                                                                                                                                                                                                    |
| Q9  | Do humans' claims ever expire?                                                         | No                                                                                                                                                                                                                                                                                                                 |
| Q10 | How does an epic finish?                                                               | **Decided:** tickets record their branch and base branch (§4.7). An epic may have its own branch; then its tickets merge into it and a merge ticket performs the final merge into the board default branch, closing the epic automatically (§4.6). Epics without a branch show "Complete" and a human closes them. |
| Q11 | Should clear-out also remove *open* tickets older than the selected age?               | **Decided:** no; only closed tickets, measured from the closing date                                                                                                                                                                                                                                               |
| Q12 | Default idle period before an unused agent account is disabled                         | **Decided:** 14 days, configurable (setting "Disable agent accounts unused for"); a registered worktree that no longer exists is eligible for immediate disabling                                                                                                                                                  |
| Q13 | Can epics span boards?                                                                 | **Decided:** no, same board only (like dependencies)                                                                                                                                                                                                                                                               |
| Q14 | Should the merge ticket be created automatically when an epic gets a branch?           | Yes, one per epic, blocked by all the epic's other tickets                                                                                                                                                                                                                                                         |
| Q15 | What uniquely identifies an agent worktree across different machines?                  | A stable per-worktree identity that is unique within the JobBoard instance; the exact mechanism is an implementation decision.                                                                                                                                                                                       |
| Q16 | What happens if the heartbeat helper stops but the agent session is still running?     | The claim becomes stale after the configured timeout. The agent must detect the lost claim and must not assume it still owns the ticket.                                                                                                                                                                           |
| Q17 | Can a human close a merge ticket before all blockers are complete?                     | No, except through an explicit administrative override that requires confirmation and records a reason.                                                                                                                                                                                                            |
