# Giraffe.JobBoard — Architecture

> **Status:** Decided.
> **Related:** [Design.md](Design.md) · [Tech-Stack.md](Tech-Stack.md) · [Target-Platforms.md](Target-Platforms.md) · [Database-Design.md](Database-Design.md)

This document describes, at a high level, how Giraffe.JobBoard is built: the parts of the program, how they talk to each other, and where data lives. [Design.md](Design.md) says *what* the product does; [Tech-Stack.md](Tech-Stack.md) says *which technologies* are used; this document says *how they fit together*. Section references such as "Design §5.5" point to Design.md.

---

## 1. Overview

Giraffe.JobBoard is **one Go program, `jobboard`**, that plays several roles depending on how it is started:

| Role                 | Started by                                     | What it does                                                                                     |
| -------------------- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------ |
| **Instance**         | `jobboard server …` (Team) or `jobboard init` / login item (Solo) | The authoritative service: HTTP/JSON API, web UI, live updates, timers, GitHub integration, backups. Owns the SQLite task store. |
| **CLI**              | Any other `jobboard <command>`                 | Short-lived client used by agents and humans. Talks to the instance over the API.                |
| **Terminal UI**      | `jobboard tui`                                 | Long-running full-screen client. Talks to the instance over the API and live-update stream.      |
| **Heartbeat helper** | Spawned by the CLI after a successful agent claim | Tiny background process, one per agent session, that sends heartbeats and exits when the claim ends (Design §5.3). |

Every client is a thin layer over the same API. **All business rules run in the instance**; clients never decide permissions, identity, claim selection or ordering (Design §13.2).

```
            Machine A (developer)                                  Instance host (Solo: same machine; Team: server)
 ┌─────────────────────────────────────────┐                ┌──────────────────────────────────────────────────────┐
 │  Agent (Claude, Codex, …) in worktree   │                │                    jobboard instance                  │
 │     │                                   │   HTTPS/JSON   │  ┌────────────┐  ┌─────────────┐  ┌───────────────┐  │
 │     ▼                                   │ ─────────────► │  │ HTTP layer │─►│  Services   │─►│  Store (sqlc) │  │
 │  jobboard CLI ──spawns──► heartbeat     │                │  │ API, web,  │  │ tickets,    │  │               │  │
 │     │                     helper ───────┼──heartbeats──► │  │ SSE, auth  │  │ claims, …   │  │   SQLite      │  │
 │     │                                   │                │  └─────┬──────┘  └──────┬──────┘  │  jobboard.db  │  │
 │  OS credential store (tokens)           │                │        │  live updates   │ events   │  security.db  │  │
 │                                         │                │        ◄────── Event hub ◄┘          └───────────────┘  │
 │  Browser ──── web UI + SSE ─────────────┼──────────────► │                                                      │
 │  Terminal UI ── API + SSE ──────────────┼──────────────► │  Scheduler (timers)   GitHub client ─────────────────┼──► GitHub API
 └─────────────────────────────────────────┘                └──────────────────────────────────────────────────────┘
```

---

## 2. Architectural principles

1. **One binary, no runtime.** Everything (CLI, terminal UI, web assets, templates, migrations, instance) is compiled into one static binary per platform (Tech-Stack §1).
2. **The instance is the single source of truth.** One instance process owns the task store. Clients hold no authoritative state and never queue writes for later (Design §3.1).
3. **All coordination state is in the database.** Claims, heartbeats, review holds, counters and timer deadlines are rows in SQLite, never only in process memory, so a restart loses nothing (Design §3.1).
4. **Every write is one transaction.** A write request validates, changes data, records activity and emits its live-update event inside one SQLite transaction, or does nothing at all.
5. **Single node.** An instance runs as one process on one host, with SQLite as its only database. Capacity grows by splitting work into more boards (Design §3, §12), not by adding nodes. There is no separate database server to install or operate.
6. **Layers depend downwards only.** Interfaces → services → store. Services contain the rules; the store contains only SQL; the HTTP layer contains only translation and security checks.
7. **Secure by default and fail closed** (Design §13).

---

## 3. Components

### 3.1 Instance components

| Component              | Responsibility                                                                                                                     |
| ---------------------- | ---------------------------------------------------------------------------------------------------------------------------------- |
| **HTTP server**        | Listener: plain HTTP on loopback only (Solo, the default) or TLS 1.3 on the network (Team) (§9); routing, request size limits, timeouts, structured access logging with redaction.    |
| **Authentication**     | Resolves every request to one account: API token (SHA-256 lookup), web session cookie, invitation / bootstrap / recovery / enrollment flows, WebAuthn passkeys (no passwords), CLI sign-in approval. Rate-limits failed attempts. |
| **Rate limiter**       | Per-account and global token buckets; answers "rate limited" with a retry time (Design §12).                                      |
| **Idempotency guard**  | Looks up the client's request key; replays the stored result for a retry, or records the new result in the same transaction (Design §3.1). |
| **API handlers**       | Versioned `/api/v1/…` JSON endpoints described by an OpenAPI document. Translate HTTP ⇄ service calls and map errors to the published error codes. |
| **Web UI handlers**    | Server-rendered Go templates with htmx fragments and SortableJS drag-and-drop. Same services as the API; CSRF token on every write; strict CSP. |
| **Services (domain)**  | All product rules: boards, tickets, workflow, claims, claim-next, review-next, epics, dependencies, accounts, permissions, settings, AI catalogue, clear-out, step-up, redaction. One package per area. |
| **Store**              | The only code that touches SQL. Queries generated with `sqlc`; numbered migrations embedded and applied at start. Exposes typed functions and a transaction helper. |
| **Event hub**          | In-memory fan-out of committed board events to SSE subscribers and to claim-next waiters. Events are also persisted, so the hub can be rebuilt from the database. |
| **Work waiters**       | Holds claim-next and review-next requests that are waiting for work (long-poll, up to 90 s) and wakes them one at a time when a ticket becomes available (Design §5.5, §5.7). |
| **Scheduler**          | Runs housekeeping on the instance clock: stale-claim and stale-review-claim detection, auto-close, idle-disable of agents, clear-out purge, retention pruning, backups, scheduled PR sync (Design §10.2). |
| **Instance clock**     | Keeps the "running time" that timers use, so time does not pass while the instance is down or in maintenance mode (Design §5.6). |
| **GitHub client**      | Uses the instance's own GitHub App credential. Repository linking, batched PR status sync with ETags, gateway polling, issue import, budget reserve tracking (Design §10). |
| **Markdown renderer**  | `goldmark` with raw HTML disabled and only `http`/`https` links; output cached per text revision.                                 |
| **Backup service**     | Consistent online backups of both database files, retention, restore and the new-epoch procedure (Design §15.2).                  |
| **Health and metrics** | Health endpoint and status page with the measures in Design §15.1.                                                                 |

### 3.2 Client components

| Component                 | Responsibility                                                                                                              |
| ------------------------- | --------------------------------------------------------------------------------------------------------------------------- |
| **API client library**    | Shared Go package used by the CLI, terminal UI and heartbeat helper. Adds request keys, honours "retry after", verifies the instance's certificate fingerprint, reports version compatibility. |
| **CLI** (`cobra`)         | Human-readable and JSON output, versioned exit-code contract, output sanitising (control characters and escape sequences stripped). |
| **Terminal UI** (`bubbletea`) | Grouped ticket rows, epic grouping, keyboard shortcuts; subscribes to live updates.                                       |
| **Identity resolver**     | Decides which account a CLI call acts as, failing closed (Design §6.4): explicit token → worktree agent identity → agent signs in the environment → interactive human. |
| **Credential storage**    | Reads and writes tokens and enrollment credentials in the OS credential store via `go-keyring` (Target-Platforms §2).        |
| **Heartbeat helper**      | Watches the initiating agent process (process ID **and** start time), sends jittered heartbeats on one kept-alive connection, retries with back-off, marks the claim "at risk", exits when the session or claim ends. |
| **Repository installer**  | `init`, `doctor`, `repo upgrade`, `repo remove`: writes `.jobboard/` configuration and the managed agent-integration files (Design §14.4–14.6). |
| **Instance manager**      | Starts, stops and registers the instance as a per-user login item (Solo) or system service (Team) on each platform (Target-Platforms §2). |

### 3.3 Proposed Go package layout

```
cmd/jobboard/            main: wires roles together
internal/
  api/                   HTTP/JSON handlers, OpenAPI, error mapping
  web/                   web UI handlers, templates, static assets (embedded)
  auth/                  tokens, sessions, passkeys, CLI sign-in, step-up
  secretscan/            possible-secret detection for written text (kind and offset, never the value)
  service/               domain rules: board, ticket, claim, epic, account, authz, settings, clearout, …
  store/                 sqlc queries, migrations, transaction helper
  events/                event hub, SSE, work waiters
  scheduler/             housekeeping job runner that ticks the instance clock
  instance/              instance role: `jobboard server run` start-up order, instance.json, graceful shutdown
  github/                GitHub App client, sync, gateway, import
  backup/                backup, restore, epoch
  client/                API client library shared by CLI, TUI and helper
  cli/                   cobra commands, output formatting, exit codes
  tui/                   bubbletea terminal UI
  helper/                heartbeat helper
  repoinit/              repository integration installer and templates
  platform/              OS-specific code: services, credential store, process start time, owner-only file permissions
```

Only `store` imports the SQLite driver. Only `service` (through `store`) changes data.

The components of §3.1 and §3.2 that have no package of their own live here: the HTTP server, rate limiter and idempotency guard in `api`; the work waiters in `events`; the instance clock in `service/instance` (ticked by `scheduler`); the identity resolver in `client`; the instance manager and credential storage in `platform`. Each package describes what it holds in the package doc comment of its `doc.go`.

---

## 4. Data storage

The instance keeps its data in its **instance data folder** (Target-Platforms §2):

| File / folder     | Contents                                                                                                                         |
| ----------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| `jobboard.db`     | The **task store**: boards, tickets, epics, claims, accounts, tokens, settings, activity, live-update events. SQLite, WAL mode. |
| `security.db`     | The **security store**: security log, revocations of tokens, passkeys, enrollment credentials, invitations and recovery codes, account disables and re-enables, counter high-water marks. Kept separate so that a restore of the task store never undoes security events (Design §15.2). |
| `backups/`        | Timestamped consistent copies of both files.                                                                                     |
| `secrets/`        | The instance's own secrets: TLS key and certificate, GitHub App private key, and `bootstrap-code` until the bootstrap code is used. Owner-only file permissions; never in the database, never sent to clients. |
| `instance.json`   | Non-secret startup configuration: listen address (host and port, default `localhost:7744`), profile, data paths. Owner-only file. |

The data folder and `secrets/` are owner-only folders, and `instance.json` is an owner-only file (package `internal/platform/fsperm`). On Linux and macOS that means mode `0700` on the folders and `0600` on the file. On Windows it means a protected DACL (inheritance from the parent folder turned off) that grants full control to the current user, `SYSTEM` (`S-1-5-18`) and `BUILTIN\Administrators` (`S-1-5-32-544`) only; an administrator can take ownership anyway, and leaving them out would break backup and recovery. On Windows the folders' entries are inherited by everything created inside them later, and on Linux and macOS a `0700` folder keeps other users out of everything inside it, so `jobboard.db`, `security.db`, their `-wal` and `-shm` files, `backups/` and the files in `secrets/` are owner-only too. At every start the instance sets these permissions again: an existing data folder or `secrets/` with wider permissions is tightened, with a log line naming the path, and if the permissions cannot be set the instance does not start and the error names the path.

SQLite is opened with WAL mode, `foreign_keys=ON`, `busy_timeout`, and `synchronous=NORMAL` (FULL in the Team profile). The instance uses **one writer connection** and a small pool of reader connections: SQLite allows one writer at a time, so funnelling writes through one connection gives predictable ordering and no lock contention, and readers in WAL mode never block it.

The tables, keys and indexes are described in [Database-Design.md](Database-Design.md).

---

## 5. Request processing

### 5.1 A write request

```
Client ──► TLS ──► authenticate ──► rate limit ──► parse & size-check ──► service call
                                                                            │
          ┌─────────────────────── one SQLite write transaction ───────────┴─────────────────┐
          │ 1. idempotency: request key seen? → return stored result                         │
          │ 2. load current state, check permissions and rules (claim-holder protection, …)  │
          │ 3. apply change; bump ticket revision                                            │
          │ 4. append activity entries                                                       │
          │ 5. append board event (next board sequence number)                               │
          │ 6. store idempotency result                                                      │
          └───────────────────────────────────────────────────────────────────────────────────┘
                                                                            │ commit
                                                       event hub ◄──────────┤
                                       (SSE subscribers, claim-next waiters)│
Client ◄──────────────────────────── response (includes "acted as <account>")┘
```

Events are published to the hub **only after commit**, so no client ever sees a change that was rolled back.

The write pipeline in `internal/service/write` runs this transaction, and it is the only way services write to the task store, with one exception: `internal/service/instance` writes the instance row and its clock with its own short transactions, because that housekeeping records no activity and emits no live events. Switching maintenance mode records activity, so it goes through the pipeline (§5.4). A request key is kept per account (`idempotency_key.account_id` must name an account), so a keyed write needs an actor and a SHA-256 request hash; system writes carry no key.

### 5.2 Reads

Reads use reader connections and never take the write lock. List endpoints are bounded (default 50 rows) and use keyset paging: a page takes `limit` and `cursor` query parameters and answers `next_cursor` beside `data` when more rows follow. The ticket list reads one column after another, each open column in the order of its index, and stops when the page is full. Board views are built from indexed queries; epic progress is computed by a grouped query at read time, never stored (Design §4.6 r4).

### 5.3 Errors

Services return typed errors (`ErrAlreadyClaimed`, `ErrBlocked`, `ErrConflict`, `ErrNotEnrolled`, …). The API maps each to an HTTP status and a stable error code; the CLI maps the code to its published exit code (Design §11.1). The table lives in `internal/contract` and is published as [Contract.md](Contract.md); the sentinels live in `internal/service/errs` and `contract.CodeOf` maps any wrapped error to its code (unknown errors map to `internal`). A client that loses the response reports "outcome unknown" and may retry with the same request key.

### 5.4 The HTTP layer

- **Routes.** `internal/api` uses the standard `net/http` method and path patterns, with no router dependency. Each area has its own file `internal/api/<area>.go` that registers its routes from `func init() { Register(func(r *Router) { … }) }`, so parallel work touches no shared file. Each area documents its routes in `internal/api/openapi/<area>.yaml` (only `paths` and `components`; `base.yaml` holds the rest). The fragments are merged into `GET /api/v1/openapi.json` when the handler is built; a path operation or component defined twice is refused, and a unit test fails for any registered `/api/v1` route without a documented operation.
- **Envelopes.** Reads answer `{"data": …}`, writes `{"data": …, "acted_as": "<account>"}`, errors `{"error": {"code", "message", "details"}}` with the status from the contract table (§5.3). An `internal` error never shows its message to the client; it is logged instead. Every other error's message, including any context a service wrapped around it, is sent to the client as is, so services keep their wrap messages client-safe (no paths, SQL or secrets). A retry time is also sent as `Retry-After`.
- **Unknown paths and methods.** Any request under `/api/v1/` that matches no route, including a registered path called with a method it does not have, gets the JSON `not_found` error; the contract has no method-not-allowed code. Outside `/api/v1/` (`/healthz`) the standard `net/http` answers apply (plain-text 404 and 405 with `Allow`).
- **Authentication.** Every `/api/v1` route needs an API token (`Authorization: Bearer jbt_…`) unless it is registered as public (`Router.PublicGet`; today only `GET /api/v1/openapi.json`); `/healthz` is outside `/api/v1` and public. The check runs before the write checks below. The handler gets an `api.Authenticator` from `api.Options`; without one every protected route answers `identity_not_resolved` (fail closed). `api.NewTokenAuthenticator` wraps `auth/token.Service`: the token is looked up by its SHA-256, and a missing, malformed, unknown, revoked or expired token gets `identity_not_resolved` (401) while a token of a disabled account gets `account_disabled` (403). The resolved `auth.Principal{AccountID, Kind, Name, TokenID, Scope}` is put in the request context; handlers and the event hub read it with `auth.PrincipalFrom(ctx)` (or `api.PrincipalFrom(r)`). The client names how it got the token in `Jobboard-Token-Source: env|store|flag`; `env`, a missing or an unknown value gives `Scope=no_admin` (Design §6.4 r1). The client reports this itself, so it is defence in depth only; step-up confirmation stays the real guard for administrative actions. Every rejected token (not a request without one, and not a store failure) is reported per source address to the `auth.FailureRecorder` (the rate limiter in a running server). A token's `last_used_at` and `last_client_version` and its account's `last_active_itime`/`last_active_at` are written at most once per minute per token.
- **Rate limits (Design §12).** `api.RateLimiter` keeps in-memory token buckets, one per account and one for the instance; they are not coordination state, so a restart simply refills them. Every protected `/api/v1` request takes one token from its account's bucket and one from the global bucket, after authentication and before the write checks; heartbeats and event-stream connects count like any request, and a long poll costs one token however long it waits. A request is let through only when both buckets have a token, so a global refusal costs the account nothing. Starting values per profile: Solo 50 requests/s per account (burst 100) and 500/s global; Team 10/s per account (burst 30) and 2,000/s global (`api.ProfileRateLimits`). The `rate_limit_per_account` and `rate_limit_global` settings (requests per minute; their defaults are the same rates) override them through `RateLimits.WithPerMinute`, which scales the burst with the rate. `api.Options.RateLimiter` passes the limiter in; without one the server uses the Solo values. `instance.Run` builds it at start from the instance profile and the two settings, and sets the same limiter as the token service's failure recorder; a settings change takes effect at the next start. `RateLimiter.AllowSignIn` limits starting CLI sign-ins, which needs no credential, to 10 a minute per source address (§6.5), and `RateLimiter.AllowEnrollment` limits enrollments, which need no account, to 30 a minute per source address (§6.6). The limiter is also the `auth.FailureRecorder` for rejected tokens: 10 failures from one source address within a minute lock that address out for 1 minute, and each further lockout doubles (2, 4, 8 minutes) up to 15 minutes; after 15 quiet minutes past the last lockout it starts again at 1 minute. A locked-out address still has its token checked: a valid token goes through to the account and global buckets as usual, while a failed attempt (unknown, revoked or expired token, disabled account, or no or malformed `Authorization`) gets `rate_limited` for the rest of the lockout instead of its 401 or 403, so a guesser learns nothing. Failures during a lockout neither extend it nor count towards the next one. There is no loopback exemption. Every refusal is `rate_limited` (429) with `Retry-After` in whole seconds and `details.retry_after_ms` (and `details.retry_after_seconds`).
- **Writes.** POST, PUT, PATCH and DELETE need an `Idempotency-Key` header (at most 128 printable ASCII characters, otherwise `invalid_input`).
- **Maintenance mode (Design §15.3)** (`internal/service/instance/maintenance.go`, `internal/api/maintenance.go`, `internal/cli/server_maintenance.go`). While `instance.maintenance` is 1, every write route answers `maintenance` (503), after authentication and before the write checks. The flag is read from the database for each write, so a switch on the host counts at once. Reads and event streams are not checked. The writes that still pass are listed in `maintenanceWrites`: the heartbeat (harmless, and it keeps helpers calm), the switch itself, and passkey `login` and `reauth` (`begin` and `finish`), without which a human could not confirm the step-up that turns the mode off. A route that approves step-ups must be added there too. Everything else is refused, CLI sign-in, joining, recovery and token revocation included: a web session is enough to switch, and the host command needs no sign-in. A claim-next or review-next that was already waiting checks the flag before each new try. `GET /api/v1/instance` answers `{name, profile, maintenance}` to any signed-in account. `POST /api/v1/instance/maintenance {on}` is for humans with step-up (action `instance.maintenance`, parameter `on`); a mode already set is a `conflict`. `jobboard server maintenance on|off` writes to the data folder directly, whether or not the instance runs, and does nothing when the mode is already set. Both write activity and the security event `maintenance.on` or `maintenance.off`.
- **Version compatibility (Design §14.1).** Every response carries `Jobboard-Min-Client-Version` and `Jobboard-Recommended-Client-Version`. A write whose `Jobboard-Client-Version` is below the minimum gets `client_too_old`. Only the `major.minor.patch` core is compared; a missing or unparseable version (a development build) is let through.
- **Limits.** Request bodies are limited to 1 MiB (`too_large`), headers to 64 KiB. Default timeouts: 10 s to read headers, 30 s to read the request and to write the response, 120 s idle. Long polls (up to 90 s) and event streams register as such and lift the read and write deadlines for that request only, through `http.ResponseController`.
- **Listener (§9).** Solo binds `127.0.0.1` and `::1` on the same port (`::1` only when the machine has IPv6). Any other address is refused: network listening needs the Team profile, which is on hold.
- **Logs (§10).** The access log and every other log line pass through a redacting `slog` handler that replaces Authorization and cookie values and every `jbt_…` token and `jbe_…` enrollment credential, in the message and in all attributes.

---

## 6. Key flows

### 6.1 claim-next

1. The CLI calls `POST /api/v1/boards/{key}/claim-next` with its filters and a wait time.
2. In one write transaction the service selects the first Ready, unblocked, unclaimed ticket in "next" order, creates the claim and agent session, moves the ticket to In Progress, records the branch from the worktree, and writes activity and an event. Because SQLite runs one write transaction at a time, two agents can never receive the same ticket.
3. If nothing qualifies and the caller asked to wait, the request is parked in the **work waiters** for that board. When a commit makes a ticket available (approval into Ready, blocker finished, claim released or stale), they wake **one** waiter per newly available ticket, which retries step 2. This hands a batch of new tickets out one each, with no burst of failed claims.
4. On timeout the API answers "no work"; the CLI exits with the "no work" code.
5. On success the response carries the ticket, its branch and base branch, the agent session ID and the heartbeat interval. The CLI starts the heartbeat helper and exits.

**Work waiters** (`events.Waiters`, `internal/events/waiters.go`). A claim-next with `wait_ms` joins its board's first-in, first-out line before its first try, so no ticket slips through between the try and the wait, and waits at most the smaller of `wait_ms` and the instance setting `claim_next_max_wait_ms`. After each commit on a board with waiters, the waiters look at the ticket and claim events. The tickets whose column, closed state, blockers, priority, AI agent, epic, attention flag or claim changed, and the tickets blocked by one that moved or closed, are announced when the database says they are Ready, unblocked and unclaimed. Each announced ticket wakes the first waiter in line that has not tried since. A waiter that gets nothing, because its filters do not match or another caller was faster, keeps its place in line and its remaining time, and the ticket goes to the next one. When two woken waiters take each other's tickets, nobody else is woken. A ticket sent back for changes (Design §4.2 r6) stays claimed, so it is not announced to the line: it wakes only the waiting requests of its author, wherever they stand in it. Before it tries again, the request checks that its account, token or web session is still valid. A timeout or a client that disconnects leaves the line and passes its wake-up on. The line lives in memory only: after a restart clients ask again.

Before step 2, claim-next checks whether the agent holds a claim that was sent back to it for changes and has no active agent session (Design §4.2 r6, §5.5). If so, it returns that ticket first and starts a new session. This is `internal/service/claim/next.go`, with `internal/api/claim_next.go`. The read-only preview, `GET /api/v1/boards/{key}/next`, answers compact ticket rows in the same order, returned work included.

**A named ticket** (`internal/service/claim`, `internal/api/claims.go`). `POST /api/v1/tickets/{id}/claim` takes the optional branch and agent process, applies the same rules in the same single write transaction and answers the ticket, session ID, heartbeat interval and warnings (`branch_mismatch`). A refused claim is `already_claimed` (holder and since when), `blocked` (the blockers' numbers), `claim_limit`, `conflict` (wrong column, or closed) or `forbidden` (attention flag, when agents may not take over stale claims). `POST /api/v1/tickets/{id}/release` ends the claim. The claim service hooks into the ticket service: any move out of a column and any closing ends the holds on the ticket in the same transaction, except that a move into Review turns the claim into the author's review hold, and every ticket write by the holder refreshes the claim's last-seen time.

**Takeover** (`internal/service/claim/takeover.go`). `POST /api/v1/tickets/{id}/takeover` with `{"confirm": true}` replaces an agent's live claim with the calling human's in one write transaction, ends the agent session as `taken_over`, and writes activity, an event and the security event `takeover`. Without `confirm` nothing changes and the answer is `conflict` with the text to show in `details.warning`, plus the holder and since when. An agent gets `forbidden`; a ticket without an agent's live claim in In Progress is a `conflict` without a warning. The ticket service checks for a takeover where every ticket write opens its ticket: until the new claim ends (handing the ticket over to Review ends it, also when it comes back for changes), any write by the old agent on that ticket (comment, edit, move, release, claim) is `taken_over`, with the new holder and since when. Other agents get the usual hold answers. Automatic changes to an epic's merge ticket, when the old agent adds or removes another ticket of that epic, are not refused.

**review-next** (`POST /api/v1/boards/{key}/review-next`) works the same way on tickets in Review: it selects one in review order, creates a **review claim** and agent session in one write transaction, and parks in the work waiters when nothing qualifies (Design §5.7). Reviewers wait in a line of their own per board, under the same maximum wait: a ticket is announced there when it enters Review or its review claim ends, unless `Mixed` review already has the agent's approval. The `Human` review model answers `review_not_enabled`, and a human caller gets `forbidden`. This is `internal/service/review/next.go`, with `internal/api/review_next.go`. Approve and request-changes end the review claim and move the ticket in one transaction; an agent's approval under `Mixed` ends the review claim and records `agent_approved_by` and `agent_approved_at`, and the ticket stays in Review.

**Hand-over, approve, request changes** (`internal/service/review`, `internal/api/reviews.go`). `POST /api/v1/tickets/{id}/review` hands claimed work over to Review, `POST /api/v1/tickets/{id}/approve` moves it to Done and `POST /api/v1/tickets/{id}/request-changes` with a `comment` sends it back to its author (Design §4.2 r6, §5.7). Each is one write transaction. A ticket in the wrong column is a `conflict`, its author gets `forbidden`, and unfinished blockers (`blocked`) stop a return to In Progress and the approval of a merge ticket.

### 6.2 Heartbeats and stale claims

- The helper sends `POST /api/v1/sessions/{id}/heartbeat`. The instance updates only the last-seen time of the session's claim or review claim (no activity, no event) and answers the heartbeat interval and the board's stale timeout. Any authenticated write by the agent on the ticket also refreshes it. The request key is not stored, so a repeated heartbeat is judged against the current state.
- The scheduler checks, in small batches, for claims whose last heartbeat is older than the stale timeout **on the instance clock** and whose grace period has passed. This is the job `stale-claims`: every 30 seconds, up to 100 claims and 100 review claims a run (`internal/service/claim`, registered in `internal/instance`). Each stale claim is checked again and released in its own transaction, so a heartbeat that arrives first keeps the claim: ticket back to Ready (Backlog without an approval, Design §5.4), attention flag set, system activity `claim.stale`, event, waiters woken. A stale review claim is released the same way, but the ticket stays in Review without a flag, and the activity is `review.stale`.
- A takeover or stale release ends the agent session. The next heartbeat with that session ID gets `taken_over` or `stale`, and `not_found` when the session ended for any other reason; `details.end_reason` names the reason (Database-Design §7.2), and the helper exits.
- `GET /api/v1/sessions/{id}` tells whether the session is active, its ticket, when it was last seen and why it ended. The helper asks after a gap.
- When the agent process ends, the helper sends `POST /api/v1/sessions/{id}/end` with the reason `session_ended`. This ends only the session: the claim stays and goes stale unless someone ends it first. The ticket does not change, so no activity or event is written. A session that already ended keeps its reason.
- A session can be used only by the account it was started for; others get `forbidden`.

### 6.3 Live updates

- Web UI and terminal UI open `GET /api/v1/boards/{key}/events` (Server-Sent Events) for what they show.
- Each message's SSE `id` is a board sequence number (see **Messages** for which messages carry one). On reconnect the client sends `Last-Event-ID`; the instance replays persisted events after it, or tells the client to refresh once if the number is older than the retained window, or if events it still has to send are pruned during the replay (`events.ErrPruned`: the next sequence number is missing).
- Events are coalesced over a short window (about 100 ms) when many happen at once. Clients reconnect with random jitter.
- **Messages.** A change is sent as `event: change` with data `{"seq", "at", "entity", "entity_id", "change"}`; when changes to one entity are coalesced, the message carries the latest `seq` and the merged changed fields (the latest value of each field wins). The messages of one coalesced batch (a live window, or one replay page) go out in `seq` order, and only the last of them carries an `id`: the highest `seq` in the batch. A client cut off part-way through a batch therefore resumes from the previous batch's `id` and gets the whole batch again; resending merged fields is harmless, so a reconnect may repeat changes but never skips one. A refresh is `event: refresh` with the board's current sequence number as `id` and data `{"seq": …}`, so the next reconnect resumes from there. A `Last-Event-ID` that is not a number, is negative or is above the board's current sequence number (for example after a restore) is treated like one that is too old. The stream opens with `retry:` set to a random 1–5 s and sends a `: keep-alive` comment every 25 s.
- **Filters.** `?ticket=<KEY>-<n>` or `?epic=<KEY>-E<n>` (not both) limit the stream to that entity's own events and to events whose `change` names it in a top-level `ticket_id` or `epic_id` field (a comment, claim or pull request event of the ticket, a ticket joining the epic). Services that emit events about something belonging to a ticket or epic include that field: every `ticket` and `claim` event of a ticket in an epic has its `epic_id`, so an epic's stream shows its tickets being claimed, moved and closed. A `comment` event names only its ticket. The `blocked` count is the exception: when a blocker outside the epic is finished or reopened, the epic's stream gets no event, and a client sees the new count when it next reads the epic. A ticket that leaves an epic sends one more event with the `epic_id` of the epic it left; `epic` in the same change is the epic it is in now, or `null`.
- **Hub.** `internal/events.Hub` is the write pipeline's `AfterCommit` listener. It hands each event to the matching subscribers' buffered channels without blocking; a subscriber whose buffer is full is dropped (its channel is closed, its stream ends) and resumes with `Last-Event-ID`. A stream subscribes before it reads the board's current sequence number, and skips live events at or below that number (the one it replayed up to, fixed for the life of the stream), so nothing is lost or sent twice between replay and live. Writers publish after their commit, outside the writer lock, so two concurrent writes can reach the hub out of `seq` order; the hub keeps a per-board next-expected `seq` and holds an early event until the missing ones arrive, then delivers them in order. If a missing `seq` has not arrived within 1 s the held events are released anyway (and a warning logged), and an event that arrives after its successors is still delivered, never dropped. The order is seeded from the board's current sequence number when a stream opens. Coalescing happens on the stream's own goroutine, off the write path.
- **Access.** The stream needs an authenticated account that is a member of the board; a non-member gets `not_found`, like a board that does not exist. A request with an `Origin` header is accepted only when it is one of the instance's own origins (for Solo: `http://127.0.0.1:<port>`, `http://[::1]:<port>`, `http://localhost:<port>`), otherwise `forbidden`.

### 6.4 Step-up confirmation

1. A CLI, terminal UI or web request for an administrative action creates a pending **step-up** record holding the exact action and its parameters, and returns a confirmation link.
2. The human opens the link in a signed-in web session, sees the exact description, and approves with passkey re-authentication.
3. The original client polls or long-polls the step-up record; once approved it calls the action again with the step-up ID. The service checks that the step-up is approved, unused, unexpired, from the current epoch and matches the action and parameters exactly, marks it used and performs the action in the same transaction.

How it is built (`internal/service/stepup`, `internal/api/stepups.go`):

- **Request.** `stepup.Request(principal, action, params, description)` is for human accounts only (an agent gets `forbidden`). It stores the parameters as canonical JSON (keys sorted, no spaces, numbers as written), the current `instance.epoch`, the requesting token and `expires_at = now + 5 min` on the wall clock, and returns a random public ID (26 base32 characters) and the confirmation link `<instance origin>/step-up/<id>`. The approval page itself is a separate piece of the web UI.
- **API flow.** An administrative endpoint called without the `Jobboard-Step-Up` header calls `stepup.Demand`, which records the step-up and answers `step_up_required` with `details.step_up_id` and `details.url`. `GET /api/v1/step-ups/{id}` long-polls up to 60 s and answers as soon as the step-up is approved, rejected, used or expired (a pending or approved one past its expiry or from an older epoch reads as `expired`); only the requester can read it, anyone else gets `not_found`. The client then repeats the original call unchanged with `Jobboard-Step-Up: <id>`.
- **Decision.** `Approve` / `Reject(publicID, webSessionID)` need a pending, unexpired step-up of the current epoch (otherwise `conflict`) and a web session that belongs to the requester, is live, of the current epoch, of an active human account and re-authenticated with a passkey within the last 5 minutes (`web_session.last_reauth_at`); otherwise `forbidden` (`account_disabled` for a disabled account). The decision is written to the security log first (`stepup.approve` or `stepup.reject`, with the session, the requesting token and the step-up ID and action), then to the record.
- **Use.** `Consume(w, publicID, action, params)` runs inside the action's own write-pipeline transaction and checks status `approved`, unused, unexpired, same epoch, same requester (`Meta.ActorID`), exact action and canonical parameters, then sets `used_at`. Any mismatch is `step_up_required` and uses nothing; if the action fails afterwards the transaction rolls back and the step-up stays approved and unused. `stepup.Confirm` runs the whole flow, from the checks and the demand to the use and the change, for the board, settings and catalogue services.
- **Triage and policies.** `PUT` and `DELETE /api/v1/boards/{key}/members/{account}/triage` grant and revoke an agent member's triage permission, with step-up (actions `triage.grant` and `triage.revoke`, parameters the board key and account name). A human member is `invalid_input`, an account that is not a member `not_found`, and a change already in place a `conflict`. The settings service writes `policy.change` (key, old and new value) when the effective value of a `policy_*` board setting changes. These events commit to the security log as the last step before the task-store transaction commits, so no change is made without its event.
- **Settings** (`internal/service/settings/admin.go`, `internal/api/settings.go`). `GET /api/v1/settings` lists the instance-level settings for any signed-in account, and `GET /api/v1/boards/{key}/settings` every setting in force on a board for its members, agents included; each has its `key`, `value` and `source` (`board`, `instance` or `default`). `PUT /api/v1/settings/{setting}` and `PUT /api/v1/boards/{key}/settings/{setting}` with `{value}` change one, and `DELETE /api/v1/boards/{key}/settings/{setting}` removes the board's own value (`conflict` when it has none). Changes are for humans with step-up: action `settings.set`, parameters the board key (board settings only), the setting key and the value, `null` for a removal. A value the settings service refuses is `invalid_input` before any step-up is asked for. A change on a board emits a `board` event with the field `setting.<key>`; `policy.change` carries the token, web session and network source of the request.
- **AI catalogue** (`internal/service/catalogue/admin.go`, `internal/api/catalogue.go`). `POST /api/v1/catalogue/products`, `PATCH …/products/{product}` and `POST …/products/{product}/retire` add, edit and retire a product, and the same calls under `…/products/{product}/models` a model; entries are named by key. They are for humans with step-up (actions `catalogue.product.add`, `.edit`, `.retire` and `catalogue.model.add`, `.edit`, `.retire`) and are recorded in history. Retiring an entry twice is a `conflict`, and an edit that changes nothing `invalid_input`.
- A `--yes` style client flag only skips the client's own prompts; it never replaces step-up confirmation (Design §6.6).

### 6.5 Human sign-in (no passwords)

Humans sign in with **passkeys** only; JobBoard stores no passwords.

- **Joining.** The invitation code (or, for the first administrator, the bootstrap code) opens a web page where the human registers their first passkey. That creates the account and a web session. More passkeys, for other devices, can be added from a signed-in session.
- **CLI and terminal UI.** `jobboard login` creates a pending sign-in request and prints a link. The human opens it in a signed-in browser session, checks that the short code matches the one in the terminal, and approves with their passkey. The waiting CLI then receives a token and stores it in the OS credential store.
- **Lost passkeys.** Another human issues a one-time **recovery code** for the account (a step-up action); with it the owner registers a new passkey. When there is no other human (typical for Solo), the operator runs `jobboard server recovery-code <account>` on the instance host, which needs access to the instance data folder. Every recovery is recorded in the security log.

How it is built (`internal/auth/passkey`, `internal/auth/session`, `internal/api/webauthn.go`):

- **Library and relying party.** `github.com/go-webauthn/webauthn`. The relying party ID is `localhost` and the only accepted origin is `http://localhost:<port>` (Solo; §9: passkeys do not accept IP addresses). Registration asks for a discoverable credential with user verification required and no attestation; sign-in uses discoverable credentials with user verification required.
- **Ceremonies.** `BeginRegistration` / `FinishRegistration`, `BeginLogin` / `FinishLogin`, `BeginReauth` / `Reauth`. Registration, revocation and re-authentication take the caller's `Principal` and refuse one without a web session (`forbidden`): a bearer token alone can never add a passkey, because a passkey signs in to a web session that can approve step-up actions. The first passkey of a new human comes from the joining flow (invitation or bootstrap code), not from these endpoints. Each begin keeps the ceremony state in memory, keyed by a random ID, for 5 minutes; a ceremony can be finished once, only as the kind it was begun as, and (for registration and re-authentication) only by the same account and web session. Passkeys are for active human accounts only; an agent gets `forbidden`. A sign count that does not increase, a revoked passkey, a wrong origin or missing user verification refuses the ceremony (`identity_not_resolved`); a disabled account gets `account_disabled`.
- **Web session.** A successful sign-in creates a `web_session` (current epoch, `source_ip`, `user_agent`, `last_reauth_at` = sign-in time) and sets the cookie `jb_session` (32 random bytes, base64url; only its SHA-256 is stored): `HttpOnly`, `SameSite=Strict`, `Path=/`, `Secure` unless the request came over plain HTTP to a loopback host from a loopback address (both the `Host` header and the peer address must be loopback). It ends 12 hours after it was last seen or 7 days after sign-in, whichever is first, and when the instance epoch changes. `Reauth` sets `last_reauth_at`, which step-up approval checks (§6.4).
- **Authentication and CSRF.** The API accepts the cookie as well as a bearer token and produces the same `Principal` (with `SessionID` set, full scope); when both are sent the token is used. Every request other than GET and HEAD authenticated by the cookie must carry `X-CSRF-Token` (or the form field `csrf_token`, for URL-encoded forms) equal to base64url(HMAC-SHA256(key = cookie value, "csrf")), derived per request and never stored; otherwise `forbidden`. The sign-in answer carries the token for the page.
- **Endpoints.** `POST /api/v1/webauthn/login/begin` and `/login/finish` need no credential; `/register/begin`, `/register/finish`, `/reauth/begin`, `/reauth/finish`, `GET /passkeys` and `DELETE /passkeys/{id}` need a signed-in caller; registering, revoking and re-authenticating need the web session cookie, so a bearer token gets `forbidden` there. The sign-in, joining and passkey pages come with the web UI.
- **First administrator (bootstrap).** `POST /api/v1/bootstrap/begin {code, name, display_name}` needs no credential. It checks the code against the stored `instance.bootstrap_code_hash` (SHA-256, constant-time) and the new account's name and display name (account rules, no clash), and answers the registration options for the account ID the next account insert will get (the user handle). `POST /api/v1/bootstrap/finish {ceremony_id, name, credential}` writes `bootstrap.use` and `passkey.add` to the security store first, then in one task-store transaction sets `bootstrap_code_hash = NULL` and `bootstrap_used_at`, creates the human account (a member of every board), stores the passkey and creates the web session, and sets the `jb_session` cookie like a sign-in (201). If another account took the predicted ID meanwhile it answers `conflict` and rolls back, leaving the code unused. A wrong code, or one already used, answers `forbidden`, logs `bootstrap.fail` and counts towards the failed-authentication lockout; while the address is locked out a wrong code answers `rate_limited` and the right code still works, as with tokens. This, joining by invitation and recovery are the only ways to register a passkey without a web session. In Solo, the instance writes the code to `secrets/bootstrap-code` on first start and removes the file once the code is used; the local setup reads it from there and opens `http://localhost:<port>/join?bootstrap=1`.
- **Other humans (invitation)** (`internal/auth/invite`, `internal/api/invitations.go`). `POST /api/v1/invitations {suggested_name}` and `DELETE /api/v1/invitations/{id}` are for humans, with step-up (actions `invite.create` and `invite.revoke`); `GET /api/v1/invitations` lists them (`pending`, `used`, `expired` or `revoked`) for humans with administrative scope, without step-up. Creating one answers a random code and the join link `http://localhost:<port>/join?code=…` once: only the hash is stored, so a request replayed by its idempotency key gets the invitation without them. A code works once, for 7 days on the wall clock. `POST /api/v1/join/begin {code, name, display_name}` and `/join/finish {ceremony_id, name, credential}` need no credential and work like the bootstrap ones: the name defaults to the suggested one and must pass the account name and look-alike rules, and finishing creates the account (a member of every board, `invited_via` set), its passkey and its web session and marks the invitation used in one transaction. A wrong, used, revoked or expired code answers `forbidden`, logs `invite.fail` and counts towards the lockout as a wrong bootstrap code does. If another account was created meanwhile it answers `conflict` and the invitation stays unused. Using and revoking commit their security-store records (`revoked_credential` of kind `invitation` and the events) as the last step before the task-store transaction commits.
- **CLI and terminal UI sign-in** (`internal/auth/clisignin`, `internal/api/clisignin.go`). `POST /api/v1/cli-signins {client_label}` needs no credential and answers `{public_id, user_code, poll_secret, approve_url, expires_in}`: an 8-letter code such as `BCDF-GHJK` (consonants only, so nothing is ambiguous or spells a word), the link `http://localhost:<port>/cli-signin/<public_id>` and a secret of which only the SHA-256 is stored. The label is 1–200 printable characters on one line. At most 10 can be started a minute from one address (each also takes a token from the global bucket); a sign-in expires after 10 minutes on the wall clock. `POST /cli-signins/{public_id}/approve` and `/reject` need the web session cookie, its CSRF token and a passkey re-authentication within the last 5 minutes (the session rule of §6.4); a bearer token gets `forbidden`, and one already decided or expired is a `conflict`. The approval page reads the label and code with `clisignin.Get`. `POST /cli-signins/{public_id}/collect {poll_secret}` needs no other credential, long-polls up to 60 s and answers `status` `pending` (call again), `rejected`, `expired` or, once approved, `collected` with an API token of the approver, labelled with the client label. The token is answered once: collecting again is a `conflict`, and if the answer was lost the human signs in again. An unknown ID and a wrong secret both answer `forbidden` and count towards the failed-authentication lockout; the right secret still works during a lockout. An approval from an older epoch reads as `expired`.
- **Lost passkeys (recovery)** (`internal/auth/recovery`, `internal/api/recovery.go`, `internal/cli/server_recovery.go`). `POST /api/v1/recovery-codes {account}` is for humans, with step-up (action `recovery.issue`), and only for another active human's account: your own is `forbidden`. It answers a random code and the link `http://localhost:<port>/recover?code=…` once; as with invitations, only the hash is stored and a replayed request gets neither. `jobboard server recovery-code <account> [--data-dir DIR]` does the same on the instance host without an account or step-up, for any active human: it opens the stores directly, also while the instance runs, writes in one short transaction and prints the code and link. It never creates a data folder or migrates a store. A code works once, for 24 hours on the wall clock. `POST /api/v1/recover/begin {code, revoke_old_passkeys}` and `/recover/finish {ceremony_id, name, credential}` need no credential; finishing marks the code used, revokes the account's old passkeys (unless `revoke_old_passkeys` was `false`; the default is `true`), stores the new passkey and creates the web session in one transaction, with the security-store records (`revoked_credential` for the code and each old passkey, and the events) committed as its last step. Web sessions that were already open stay open. A wrong, used, revoked or expired code answers `forbidden`, logs `recovery.fail` and counts towards the lockout like a wrong invitation code.
- **Token management** (`internal/service/account/tokens.go`, `internal/api/tokens.go`). `GET /api/v1/tokens` lists the caller's own tokens that are not revoked (ID, label, hint, created, last used, expiry) and `DELETE /api/v1/tokens/{id}` revokes one of them, for humans and agents, without step-up. `POST /api/v1/tokens {label, expires_at}` creates a token for the calling human, with step-up (action `token.create`); the token is answered once, and a replayed request gets the answer without it. `GET /api/v1/accounts/{name}/tokens` and `DELETE /api/v1/accounts/{name}/tokens/{id}` do the same for another account, for humans with step-up (`token.list`, used up by one listing, and `token.revoke`); with the caller's own name they need none. Another account's token is `not_found` and an already revoked one a `conflict`. Revoking commits `revoked_credential` and the `token.revoke` event as the last step before the task-store transaction commits. `GET /api/v1/whoami` answers the account, kind, keys of the active boards it is a member of, worktree ID (`worktree_uid`, agents) and token ID (absent for a web session).
- **Cleaning up unused agents** (`internal/service/account/idle.go`, `internal/api/account_cleanup.go`; Design §6.1.1). `GET /api/v1/accounts/cleanup-preview` lists the agent accounts that qualify as unused, longest unused first and at most 100 (`more` says that others follow), for humans with administrative scope, without step-up. `POST /api/v1/accounts/cleanup {account_ids}` disables exactly the listed IDs that still qualify, in one transaction, for humans with step-up (action `account.cleanup`, bound to the IDs); the others are answered as `skipped`, and when none qualifies it is a `conflict`. Both also work while `agent_idle_disable` is off, and during the grace period, because a human confirms the list. The `idle-agents` job and the clean-up commit `account_state` and an `account.disable` event per account to the security store before the task-store transaction commits; for the clean-up the event carries the human's name, token, session and source IP.
- **Security log.** `signin.ok`, `signin.fail` (with the reason and ceremony), `passkey.add`, `passkey.revoke`, `bootstrap.use`, `bootstrap.fail`, `invite.create`, `invite.use`, `invite.revoke`, `invite.fail`, `recovery.issue`, `recovery.use`, `recovery.fail`, `cli_signin.approve`, `token.revoke` and, when a token is created or collected by the CLI, `token.create`. Revoking a passkey writes `revoked_credential` (kind `passkey`) and the event to the security store first, then sets `revoked_at`. Failed sign-ins count towards the per-address failed-authentication lockout.
- **Reading the security log** (`internal/service/securitylog`, `internal/api/securitylog.go`). `GET /api/v1/security-log?event=&account=&board=&since=&cursor=&limit=` lists the events of the whole instance, newest first, for humans with administrative scope, without step-up (`authz.ViewSecurityLog`); an agent gets `forbidden`. All filters must match what the entry recorded: `event` and `account` exactly, `board` in any letter case, `since` an RFC 3339 time, inclusive. An unknown value gives an empty list, not an error, because the log outlives accounts and boards. Pages are keyed by time and ID (default 50, at most 200 entries), so new entries never shift later pages. An entry shows the ID, time, event, account name, token and session IDs, interface, source IP, board key and details; fields it did not record are left out.

### 6.6 Enrollment of an agent worktree

The CLI, finding no identity for the current worktree, calls `POST /api/v1/enroll` with the board's enrollment credential and the detected agent name. The instance checks the credential (board, expiry, uses, revocation, rate limit), creates the agent account, a worktree ID and a token, and returns them once. The CLI saves the worktree ID in the worktree's git config and the token in the OS credential store.

How it is built (`internal/service/enroll`, `internal/api/enrollments.go`):

- **Credentials.** `POST /api/v1/boards/{key}/enrollment-credentials {lifetime_seconds, max_uses}` and `DELETE …/enrollment-credentials/{id}` are for humans, with step-up (actions `enrollment.create` and `enrollment.revoke`); `GET …/enrollment-credentials` lists them (`active`, `exhausted`, `expired` or `revoked`) for humans with administrative scope, without step-up. The defaults come from `enrollment_lifetime_ms` and `enrollment_max_uses`, and given values keep to those settings' bounds. The secret is `jbe_` and 26 base32 characters (130 random bits); only its SHA-256 is stored, so it is answered once and a request replayed by its idempotency key gets the record without it. An archived board gets no new credentials (`conflict`). Revoking commits `revoked_credential` (kind `enrollment`) and its event to the security store as the last step before the task-store transaction commits.
- **Enrolling.** `POST /api/v1/enroll {credential, agent_name, product_key, worktree_folder}` needs no other credential and answers `{account, worktree_uid, token}`. The board is the credential's own. One transaction counts the use, creates the agent account (`enrolled_via` and the product set), makes it a member of that board only, stores the `worktree` row and issues the token, so concurrent enrollments never exceed the maximum and a refused one counts no use. The worktree ID is `w_` and 16 lower-case base32 characters. `worktree_folder` is a folder name, never a path.
- **Name.** `agent_name` (the CLI passes `JOBBOARD_AGENT`) is used as given and must follow the account name rules. Otherwise the name is `<product_key or agent>@<worktree_folder>`, where characters a name cannot hold become `-` and a long name is cut. A name that another account has, or that looks like another account's, gets the first free suffix (`-2`, `-3`, …), so an agent never gets a look-alike name.
- **Refusals.** An unknown, revoked, expired or used-up credential, and one whose board is archived or deleted, answers `not_enrolled` and counts towards the failed-authentication lockout; while the address is locked out it answers `rate_limited` and a valid credential still works. At most 30 enrollments a minute can be tried from one address (each also takes a token from the global bucket).
- **No second token.** Every call makes a new account and worktree ID, also when it is repeated with the same idempotency key; if the answer was lost, the CLI enrolls again. The security log gets `enroll` with the new account, its token's ID, the worktree ID and the credential's ID.

---

## 7. Time and timers

- **Wall clock** (UTC) is stored for display and auditing.
- **Instance clock** ("running time") is a counter that advances only while the instance is running and not in maintenance mode. The scheduler advances it on a fixed tick and persists it, so after a restart it continues from where it stopped. The tick is 1 second; each tick adds the wall time since the previous tick, capped at two tick intervals, so downtime, host suspend or a wall clock jumping forward never counts and a wall clock going back adds nothing. The timed rules (stale claims, auto-close, idle-disable, clear-out grace) compare instance-clock values, which gives the outage safety in Design §5.6 without special cases. Expiry of credentials (enrollment credentials, invitations, sessions, step-ups) uses the wall clock, so that a long outage never extends them.
- A **grace deadline** on the instance clock is recorded at start and, using the `grace_period_ms` setting, in the transaction that leaves maintenance mode; stale detection, auto-close and idle-disable do nothing before it.
- Housekeeping runs in small batches, each in its own short transaction, so it never blocks client writes for long.
- Job intervals are measured on the instance clock, so every housekeeping job, including those that ignore grace such as retention pruning (`retention`, every 10 minutes, Database-Design §8.3), backups and PR sync, pauses while the instance is in maintenance mode. No job runs then, not even one that is due for the first time after a restart or has work left. Each tick reads the maintenance flag and the grace deadline from the database, so the scheduler follows a switch made by another process within one tick.

---

## 8. Security architecture

| Area                    | How it is built                                                                                                                  |
| ----------------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| Transport               | Loopback-only HTTP by default (Solo); TLS 1.3 when listening on the network (Team). Clients pin the certificate fingerprint the user confirmed. |
| Tokens                  | 256-bit random, `jbt_` prefix; only SHA-256 hashes stored; looked up by hash in constant time; revocation checked on every request. |
| Web sessions            | Random session ID (hash stored), `HttpOnly`/`Secure`/`SameSite=Strict` cookie, CSRF token per session derived from the session cookie on each request (never stored), strict CSP, SSE accepted only from the instance's own origin. |
| Authorisation           | One permission check function per action in the service layer, using account kind, board membership, triage flag, board policies and claim holder (Design §6.5). Interfaces cannot bypass it. `service/authz.Can(ctx, principal, action, target)` holds the matrix as one table, a row per Design §6.5 row, and services call it before acting. |
| Step-up                 | Pending action records bound to account, action, parameters, epoch and expiry; approvable only from a web session (§6.4).        |
| Untrusted content       | Size limits on input; Markdown without raw HTML; link scheme allow-list; control characters stripped from terminal output; possible-secret detection on write. |
| Secrets at rest         | Instance secrets in owner-only files outside the database; client secrets in the OS credential store; nothing secret in repositories, git config, logs or output. |
| Audit                   | Activity history in the task store; security log in the separate security store (§4).                                            |

---

## 9. Deployment

| Aspect          | Solo                                                          | Team                                                                       |
| --------------- | ------------------------------------------------------------- | -------------------------------------------------------------------------- |
| Process         | User-level login item (Scheduled Task, LaunchAgent, systemd user service) | System service (Windows Service, LaunchDaemon, systemd unit with its own user and hardening) |
| Listener        | `127.0.0.1` / `::1`, plain HTTP on loopback; the web UI is opened as `http://localhost:<port>`, because passkeys do not accept an IP address | Network interface, TLS 1.3 (certificate details on hold, §12) |
| Data folder     | User profile                                                  | `%ProgramData%`, `/Library/Application Support`, `/var/lib`                 |
| Backups         | Daily into the data folder                                    | Daily to an operator-chosen location                                       |
| Scale           | One person and their agents                                   | Up to 2,000 active agents on a single node (Design §12)                    |

Both profiles run the same binary and the same code paths; the profile changes only listener, defaults and rate limits. Moving from Solo to Team on another host uses export and import (Design §15.3).

Upgrades: the new binary applies pending migrations at start inside a transaction after taking a backup, and refuses to start on a database whose schema is newer than it knows.

Starting the instance: `jobboard server run [--data-dir DIR] [--port N] [--profile solo]` runs it in the foreground (the Solo login item and the Team service run the same `instance.Run`). The data folder defaults to `default` inside the per-user Solo instances folder (Target-Platforms §2). Start-up order: create the data folder and `secrets/` with owner-only permissions (§4); read and write `instance.json`; open both stores and apply migrations; create or load the instance row, printing the one-time bootstrap code to standard output and writing it to the owner-only file `secrets/bootstrap-code` on the first start only (the file is removed when the code is used, and at start once it has been used); attach the event hub to the write pipeline; merge the built-in AI catalogue; start the instance clock and the scheduler; start HTTP (the event stream accepts browser origins `localhost`, `127.0.0.1` and `::1` on the configured port; with port `0` it accepts no browser origin) and, while the bootstrap code is unused, print the join link `http://localhost:<port>/join?bootstrap=1`. The port comes from `--port`, else `instance.json`, else 7744; port `0` picks a free port and writes it back to `instance.json`. On SIGINT or SIGTERM (Ctrl+C on Windows) the instance stops accepting connections, lets in-flight requests finish for up to 10 seconds, stops the scheduler and closes the stores. The Team profile is refused while it is on hold (§12).

---

## 10. Observability

- `log/slog` structured logs (JSON in Team, text in Solo) with a redaction handler that removes tokens and secrets.
- `GET /healthz` for monitoring tools; `GET /metrics` in a plain text format for scrapers; a status page in the web UI.
- Metrics listed in Design §15.1, gathered in memory and, where they must survive restarts (time of last backup), read from the database.

---

## 11. Constraints and decisions

| Decision                                        | Reason                                                                                                      |
| ----------------------------------------------- | ----------------------------------------------------------------------------------------------------------- |
| SQLite is the only database                     | No database server to install or run; one file to back up; fast enough for the per-board and per-instance targets in Design §12 with a single writer. |
| Single-node instance                            | Matches SQLite and keeps coordination simple: atomic claims come from serialised write transactions.        |
| Separate `security.db`                          | A restore of the task store must not undo credential revocations, account disables or the security log (Design §15.2). |
| Server-rendered web UI with htmx                | No JavaScript build chain; small, auditable assets embedded in the binary.                                  |
| Long-polling for claim-next, SSE for live views | Work over plain HTTP through proxies; no WebSocket infrastructure needed.                                   |
| Instance clock for timers                       | Outages and maintenance never cause a flood of stale claims or auto-closes (Design §5.6).                   |
| Rules only in the service layer                 | CLI, terminal UI and web UI behave identically (Design §1.1 goal 4).                                        |

---

## 12. Open decisions (on hold)

The **Team profile's network setup** is on hold and will be revisited before Team is built. Solo is not affected. Questions to settle:

1. **Certificates.** Passkeys work only on a host name with a certificate the browsers trust, so a self-generated certificate is not enough for passkey sign-in. Options: an operator-supplied certificate (for example from the company), a reverse proxy that obtains certificates automatically, or a private-network service that issues them.
2. **Certificate checking by clients.** If Team requires a browser-trusted certificate, clients can validate it the normal way and certificate fingerprint pinning can be dropped.
3. **Switching Solo to Team.** Passkeys are bound to the host name, so passkeys registered on `localhost` stop working after the switch; users would register new ones, for example with recovery codes.

Until these are settled, statements elsewhere about Team transport (TLS 1.3, self-generated certificates, fingerprint confirmation) are provisional.
