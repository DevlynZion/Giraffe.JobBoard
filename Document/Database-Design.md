# Giraffe.JobBoard — Database Design

> **Status:** Decided.
> **Related:** [Design.md](Design.md) · [Architecture.md](Architecture.md) · [Tech-Stack.md](Tech-Stack.md) · [Target-Platforms.md](Target-Platforms.md)

This document describes the structure of Giraffe.JobBoard's database: the files, tables, columns, keys, indexes and the rules the schema enforces. The database is **SQLite**, embedded in the instance through `modernc.org/sqlite` (Tech-Stack §1). SQLite is the only database the project targets. Section references such as "Design §5.5" point to Design.md.

---

## 1. Database files

An instance has two SQLite databases in its data folder (Architecture §4):

| File          | Purpose                                                                                                     | Restored from backup? |
| ------------- | ----------------------------------------------------------------------------------------------------------- | --------------------- |
| `jobboard.db` | **Task store.** Everything the product works with: instance state, settings, AI catalogue, accounts, credential hashes and passkey public keys, boards, tickets, epics, claims, activity, live-update events, GitHub cache. | Yes |
| `security.db` | **Security store.** The security log, plus the security facts that must survive a restore of the task store: revocations of tokens, passkeys, enrollment credentials, invitations and recovery codes; account disables and re-enables; ticket and epic number high-water marks. It holds no secrets, only hashes and identifiers. | No: it is kept as is, and re-applied to a restored task store (§9.4) |

Both are opened with:

```sql
PRAGMA journal_mode = WAL;
PRAGMA foreign_keys = ON;
PRAGMA busy_timeout = 5000;
PRAGMA synchronous = NORMAL;   -- FULL in the Team profile
```

---

## 2. Conventions

| Topic            | Convention                                                                                                                       |
| ---------------- | -------------------------------------------------------------------------------------------------------------------------------- |
| Table style      | `STRICT` tables, singular `snake_case` names.                                                                                    |
| Primary keys     | `id INTEGER PRIMARY KEY` (SQLite row ID). Public identifiers (ticket `GJ-42`, epic `GJ-E3`, worktree ID) are separate columns. Exception: `subtask` and `ticket_link` use `INTEGER PRIMARY KEY AUTOINCREMENT` (migration `0007`), because clients change and delete their rows by this ID: without it SQLite gives the ID of a removed newest row to the next one, so a stale or repeated request could hit the wrong item. A restore from backup goes back to the numbering of the backup. An export carries both counters, so an import does not use such an ID again either ([Export-Format.md](Export-Format.md)). |
| Wall-clock times | `INTEGER`, Unix time in **milliseconds UTC**, columns named `*_at`. Used for display, auditing and credential expiry.            |
| Instance-clock times | `INTEGER`, milliseconds of instance **running time** (Architecture §7), columns named `*_itime`. Used by every timed rule (stale claims, auto-close, idle-disable, clear-out grace). |
| Booleans         | `INTEGER` `0`/`1` with `CHECK (x IN (0,1))`.                                                                                     |
| Enumerations     | `TEXT` with a `CHECK (x IN (…))` list.                                                                                           |
| Secrets          | Never stored. Only a SHA-256 hash (`*_hash BLOB`). There are no passwords: humans sign in with passkeys (Architecture §6.5). The CSRF token is derived from the session cookie on each request and not stored. |
| Actors           | `*_by INTEGER REFERENCES account(id)`. `NULL` means the **system** (auto-close, stale release, idle-disable).                    |
| Deletion         | Rows are deleted only by: clear-out purge (§8.2); retention pruning (§8.3); removal of list items (labels, subtasks, links, dependencies); removal of a board's own setting value (§4.3); the end of a claim, review hold or review claim (release, Done, stale, takeover, restore); and deleting an epic that has no tickets (Design §4.6 r8). Boards are never deleted: deleting a board sets `deleted_at` and keeps the row, so its key is never reused (Design §3). AI catalogue entries are retired, never deleted. |
| Text size limits | Enforced by the service layer (Design §4.1) and backed by `CHECK` constraints on the main text columns: ticket and epic `title` 1–200 characters; subtask `text` 1–500 characters; `text_blob.content` (descriptions and comments) at most 65,536 bytes. |
| Foreign-key actions | Default `NO ACTION`. Rows owned by a ticket (`ticket_label`, `subtask`, `ticket_link`, `comment`, `dependency`, `claim`, `review_claim`, `agent_session`, `activity`) use `ON DELETE CASCADE`, so clear-out purge deletes a ticket in one statement. References to rows that retention prunes or that may be deleted use `ON DELETE SET NULL`: `web_session`, `step_up`, `backup`, `invitation` and `agent_session` references, an epic's `merge_ticket_id` and `activity.epic_id`. |

---

## 3. Entity overview

```mermaid
erDiagram
    ACCOUNT ||--o{ API_TOKEN : has
    ACCOUNT ||--o{ WEB_SESSION : has
    ACCOUNT ||--o| WORKTREE : "agent of"
    BOARD ||--o{ BOARD_MEMBER : has
    ACCOUNT ||--o{ BOARD_MEMBER : "is"
    BOARD ||--o{ ENROLLMENT_CREDENTIAL : has
    BOARD ||--o{ TICKET : contains
    BOARD ||--o{ EPIC : contains
    BOARD ||--o{ LABEL : defines
    EPIC ||--o{ TICKET : groups
    TICKET ||--o| CLAIM : "held by"
    CLAIM }o--|| ACCOUNT : holder
    CLAIM ||--o| AGENT_SESSION : "kept alive by"
    TICKET ||--o| REVIEW_CLAIM : "reviewed under"
    REVIEW_CLAIM ||--o| AGENT_SESSION : "kept alive by"
    AI_PRODUCT ||--o{ AI_MODEL : offers
    AI_PRODUCT ||--o{ TICKET : "requested by"
    AI_MODEL ||--o{ TICKET : "requested by"
    TICKET ||--o{ COMMENT : has
    TICKET ||--o{ SUBTASK : has
    TICKET ||--o{ TICKET_LINK : has
    TICKET ||--o{ TICKET_LABEL : tagged
    LABEL ||--o{ TICKET_LABEL : tags
    TICKET ||--o{ DEPENDENCY : "blocked by"
    TICKET_LINK }o--o| PULL_REQUEST : "points to"
    BOARD ||--o{ ACTIVITY : records
    BOARD ||--o{ BOARD_EVENT : streams
    BOARD ||--o{ CLEAROUT : "cleared by"
```

The tables fall into these groups:

| Group                     | Tables                                                                                                   |
| ------------------------- | -------------------------------------------------------------------------------------------------------- |
| Instance and settings     | `schema_migration`, `instance`, `instance_setting`, `board_setting`                                      |
| AI catalogue              | `ai_product`, `ai_model`                                                                                 |
| Identity and access       | `account`, `passkey`, `api_token`, `web_session`, `invitation`, `cli_signin`, `enrollment_credential`, `worktree`, `step_up` |
| Boards and work           | `board`, `board_key_reservation`, `board_member`, `epic`, `ticket`, `label`, `ticket_label`, `subtask`, `ticket_link`, `dependency`, `comment` |
| Claiming                  | `claim`, `review_claim`, `agent_session`                                                                 |
| History and live updates  | `text_blob`, `activity`, `board_event`, `idempotency_key`                                                |
| Clear-out                 | `clearout`                                                                                               |
| GitHub                    | `pull_request`, `github_state`                                                                           |
| Operations                | `backup`                                                                                                 |
| Security store            | `security_event`, `revoked_credential`, `account_state`, `counter_high_water` (in `security.db`)        |

---

## 4. Instance and settings

### 4.1 `schema_migration`

| Column       | Type    | Notes                                   |
| ------------ | ------- | --------------------------------------- |
| `version`    | INTEGER | PK. Number of the applied migration.    |
| `applied_at` | INTEGER | Wall clock.                             |
| `app_version`| TEXT    | Version of `jobboard` that applied it.  |

The instance refuses to start when the highest `version` is newer than the migrations it contains (Design §15.3).

### 4.2 `instance`

A single row (`id = 1`) holding instance-wide state.

| Column                  | Type    | Notes                                                                                     |
| ----------------------- | ------- | ----------------------------------------------------------------------------------------- |
| `id`                    | INTEGER | PK, `CHECK (id = 1)`.                                                                     |
| `instance_uid`          | TEXT    | Random UUID identifying this instance to clients.                                         |
| `name`                  | TEXT    | Display name.                                                                             |
| `profile`               | TEXT    | `solo` \| `team`.                                                                         |
| `epoch`                 | INTEGER | Starts at 1; increases after every restore from backup (Design §15.2).                    |
| `clock_itime`           | INTEGER | Current instance running time, advanced by the scheduler tick.                            |
| `clock_saved_at`        | INTEGER | Wall-clock time of the last tick, used to detect downtime.                                |
| `grace_until_itime`     | INTEGER | No stale detection, auto-close or idle-disable before this instance time (Design §5.6).   |
| `maintenance`           | INTEGER | Boolean. While set, writes are refused and the clock does not advance.                    |
| `bootstrap_code_hash`   | BLOB    | Hash of the one-time bootstrap code; `NULL` once used.                                    |
| `bootstrap_used_at`     | INTEGER | Wall clock.                                                                               |
| `created_at`            | INTEGER |                                                                                           |
| `restored_at`           | INTEGER | Wall clock of the last restore from backup (§9.4); `NULL` if there was none. Added by migration `0006`. |

### 4.3 `instance_setting` and `board_setting`

Settings from Design §9 are stored as key–value pairs. Resolution order: board setting → instance setting → built-in default.

| Table              | Columns                                                                 | Key                    |
| ------------------ | ----------------------------------------------------------------------- | ---------------------- |
| `instance_setting` | `key TEXT`, `value TEXT` (JSON), `updated_at`, `updated_by`             | PK `key`               |
| `board_setting`    | `board_id`, `key TEXT`, `value TEXT` (JSON), `updated_at`, `updated_by` | PK `(board_id, key)`   |

Keys are a fixed list known to the service layer (for example `auto_close_after_ms`, `stale_timeout_ms`, `heartbeat_interval_ms`, `max_active_claims_per_agent`, `review_model`, `policy_agents_approve_ready`, `policy_agents_raise_priority`). Cross-setting rules, such as "stale timeout ≥ 4 heartbeat intervals", are checked by the service layer for every combination of instance and board values before a change is saved.

Values are JSON: integers for counts and for durations (milliseconds), `true`/`false` for switches, strings for choices. The service rejects unknown keys, wrong JSON types, out-of-range values and keys set at a level they do not allow, with `invalid_input`. Settings that are not key–value pairs live elsewhere: the deployment profile in `instance`, board key, name, repository and default branch in `board`, the AI catalogue in its own tables, the GitHub credential in `instance.json` and the instance's `secrets/` folder (Architecture §4), and the client update check in the client.

| Key                            | Kind     | Levels          | Default                     | Allowed values                           |
| ------------------------------ | -------- | --------------- | --------------------------- | ---------------------------------------- |
| `auto_close_after_ms`          | duration | instance, board | 3 days                      | 0 (never) to 100 years                   |
| `heartbeat_interval_ms`        | duration | instance        | 5 minutes                   | 10 seconds to 100 years                  |
| `stale_timeout_ms`             | duration | instance, board | 30 minutes                  | 40 seconds to 100 years, ≥ 4 × heartbeat |
| `grace_period_ms`              | duration | instance        | instance `stale_timeout_ms` | 0 to 100 years                           |
| `allow_agent_stale_takeover`   | boolean  | instance, board | `true`                      |                                          |
| `max_active_claims_per_agent`  | integer  | instance, board | 1                           | 1–100                                    |
| `review_model`                 | string   | board           | `human`                     | `human`, `agent`, `mixed`                |
| `policy_agents_approve_ready`  | boolean  | board           | `false`                     |                                          |
| `policy_agents_raise_priority` | boolean  | board           | `false`                     |                                          |
| `default_priority`             | string   | board           | `medium`                    | `urgent`, `high`, `medium`, `low`        |
| `agent_idle_disable`           | boolean  | instance        | `true`                      |                                          |
| `agent_idle_after_ms`          | duration | instance        | 14 days                     | 1 day to 100 years                       |
| `enrollment_lifetime_ms`       | duration | instance        | 30 days                     | 1 minute to 100 years                    |
| `enrollment_max_uses`          | integer  | instance        | 50                          | ≥ 1                                      |
| `next_preview_size`            | integer  | instance        | 5                           | 1–100                                    |
| `claim_next_max_wait_ms`       | duration | instance        | 90 seconds                  | 0 to 100 years                           |
| `list_default_limit`           | integer  | instance        | 50                          | 1–1000 (a page never exceeds 200)        |
| `rate_limit_per_account`       | integer  | instance        | Solo 3000, Team 600         | ≥ 1 (requests per minute)                |
| `rate_limit_global`            | integer  | instance        | Solo 30000, Team 120000     | ≥ 1 (requests per minute)                |
| `clearout_grace_ms`            | duration | instance        | 7 days                      | 0 to 100 years                           |
| `security_log_retention_ms`    | duration | instance        | 365 days                    | 1 day to 100 years                       |
| `backup_schedule`              | string   | instance        | `daily`                     | `off`, `hourly`, `daily`, `weekly`       |
| `backup_keep`                  | integer  | instance        | 14                          | ≥ 1                                      |
| `pr_sync_interval_ms`          | duration | instance, board | 0 (off)                     | 0 (off) or 15 minutes to 100 years       |
| `github_budget_reserve_pct`    | integer  | instance        | 20                          | 0–100                                    |
| `github_gateway_mode`          | string   | instance        | `off`                       | `off`, `polling`                         |

The stale-timeout rule is checked at instance level and for every board that overrides a setting (boards marked deleted are skipped); a change that breaks it anywhere is rejected and the error names the board.

Every duration is capped at 100 years of 365 days (3,153,600,000,000 ms), so no value overflows a 64-bit nanosecond duration and the stale-timeout rule cannot wrap. Reading or writing a board setting for a board that does not exist or is marked deleted gives `not_found`. A change is saved through the write pipeline and appends one `setting.set` activity entry (`board_id` `NULL` for instance settings, `field` = key, old and new value as JSON, old `NULL` when the level had no value yet, new `NULL` when a board's own value is removed, which deletes its row).

### 4.4 AI catalogue: `ai_product` and `ai_model`

The single list of AI agent products and models used by the whole app (Design §4.8).

| Table        | Columns                                                                                                                                       | Keys                         |
| ------------ | --------------------------------------------------------------------------------------------------------------------------------------------- | ---------------------------- |
| `ai_product` | `id`, `product_key TEXT` (e.g. `claude`, `codex`, `other`), `display_name`, `detect TEXT` (JSON: environment signs used to detect it), `source` (`builtin` \| `custom`), `state` (`current` \| `retired`), `updated_at`, `updated_by` | `UNIQUE (product_key)` |
| `ai_model`   | `id`, `product_id` FK `ai_product`, `model_key TEXT` (e.g. `claude-opus-5-5`), `display_name`, `source`, `state`, `updated_at`, `updated_by` | `UNIQUE (product_id, model_key)` |

At every start, the built-in catalogue shipped in the binary is merged: missing `builtin` rows are inserted and existing `builtin` rows updated; `custom` rows and anything not in the built-in list are left alone. Humans add `custom` rows and retire entries through settings. Rows are never deleted, because tickets, accounts and history reference them.

- `detect` is a JSON object with optional lists `env` (variable names), `env_prefixes` (variable name prefixes) and `processes` (process names), or `NULL` when a product has no signs. A sign matches when the variable is set to a non-empty value. Each list holds at most 32 signs of 1 to 100 bytes. The object is at most 2,048 bytes, so a step-up confirmation can show it in full.
- The merge updates `display_name`, `detect` and `state` of `builtin` rows, and writes a row only when one of them differs, so a merge with no changes leaves `updated_at` alone. A built-in entry the release marks retired is retired; a release never sets a retired row back to `current`, so a human's retirement of a built-in entry survives upgrades. A human edit of a `builtin` row's display name or signs is replaced by the release's values at the next start.
- A built-in model whose product row is `custom` (a human added the product before a release knew it) is still inserted under that product as a `builtin` model; the product row itself is not changed.

---

## 5. Identity and access

### 5.1 `account`

| Column               | Type    | Notes                                                                                                   |
| -------------------- | ------- | ------------------------------------------------------------------------------------------------------- |
| `id`                 | INTEGER | PK.                                                                                                     |
| `name`               | TEXT    | Unique, e.g. `alice`, `claude@feat-login`. Never reused, also after disabling (Design §6.1.1 r4).       |
| `name_skeleton`      | TEXT    | Unique. Normalised form (case-folded, confusable characters mapped) used to reject look-alike names.    |
| `display_name`       | TEXT    |                                                                                                         |
| `kind`               | TEXT    | `human` \| `agent`. Set by the instance at enrollment; never changed.                                   |
| `agent_product_id`   | INTEGER | Agents only: FK `ai_product`, the detected product.                                                     |
| `state`              | TEXT    | `active` \| `disabled`.                                                                                 |
| `disabled_at`        | INTEGER |                                                                                                         |
| `disabled_by`        | INTEGER | `NULL` = system (automatic disable).                                                                    |
| `disabled_reason`    | TEXT    | e.g. `unused for 14 days`, or the reason a human gave.                                                  |
| `last_active_itime`  | INTEGER | Last authenticated call, on the instance clock; drives idle-disable. Creating or re-enabling the account also sets it, so its idle time starts then. |
| `last_active_at`     | INTEGER | Last authenticated call, wall clock, for display.                                                       |
| `enrolled_via`       | INTEGER | FK `enrollment_credential(id)` for agents; `NULL` for humans.                                           |
| `invited_via`        | INTEGER | FK `invitation(id)` for humans; `NULL` for the bootstrap administrator and agents.                     |
| `created_at`, `created_by` | INTEGER |                                                                                                   |

Indexes: `UNIQUE(name)`, `UNIQUE(name_skeleton)`, `(kind, state, last_active_itime)` for idle-disable.

### 5.2 `passkey`

| Column                       | Type    | Notes                                                          |
| ---------------------------- | ------- | -------------------------------------------------------------- |
| `id`                         | INTEGER | PK.                                                            |
| `account_id`                 | INTEGER | FK `account`; human accounts only (trigger).                   |
| `credential_id`              | BLOB    | `UNIQUE`. WebAuthn credential ID.                              |
| `public_key`                 | BLOB    | COSE public key.                                               |
| `sign_count`                 | INTEGER | WebAuthn signature counter.                                    |
| `flags`                      | INTEGER | WebAuthn authenticator flags byte from the last ceremony (0–255; added by `0003_passkey_flags.sql`). Kept so the backup-eligible flag can be checked on every sign-in. |
| `name`                       | TEXT    | e.g. `MacBook Touch ID`.                                       |
| `created_at`, `last_used_at` | INTEGER |                                                                |
| `revoked_at`, `revoked_by`   | INTEGER | Removed passkeys stop working; the row is kept for the record. Also copied to `security.db` → `revoked_credential`. |

The WebAuthn user handle of a passkey is the account ID in decimal ASCII, so a discoverable sign-in finds the account without another column. A sign-in or re-authentication is refused when the authenticator's sign count does not increase (unless both the stored and the presented count are 0, as with authenticators that keep no counter).

There is no password table: passkeys are the only way a human signs in (Architecture §6.5).

### 5.3 `api_token`

| Column                 | Type    | Notes                                                                                   |
| ---------------------- | ------- | --------------------------------------------------------------------------------------- |
| `id`                   | INTEGER | PK. This ID, never the secret, appears in activity and the security log.                |
| `account_id`           | INTEGER | FK `account`.                                                                           |
| `token_hash`           | BLOB    | `UNIQUE`. SHA-256 of the full `jbt_…` token.                                            |
| `hint`                 | TEXT    | Last 4 characters, for recognising the token in lists.                                  |
| `label`                | TEXT    | e.g. `cli on laptop`, `worktree w_8f3k…`.                                               |
| `created_at`, `created_by` | INTEGER |                                                                                     |
| `expires_at`           | INTEGER | Optional.                                                                               |
| `revoked_at`, `revoked_by` | INTEGER | Also copied to `security.db` → `revoked_credential`.                                |
| `last_used_at`         | INTEGER |                                                                                         |
| `last_client_version`  | TEXT    | For the "client versions in use" metric (Design §15.1).                                 |

Lookup is by `token_hash`; the account's `state` and the token's `revoked_at` are checked on every request.

### 5.4 `web_session`

| Column                         | Type    | Notes                                                            |
| ------------------------------ | ------- | ---------------------------------------------------------------- |
| `id`                           | INTEGER | PK.                                                              |
| `account_id`                   | INTEGER | FK; human accounts only.                                         |
| `session_hash`                 | BLOB    | `UNIQUE`. SHA-256 of the cookie value. The CSRF token is derived from the cookie value on each request, so no CSRF secret is stored. |
| `epoch`                        | INTEGER | Sessions from an older epoch are invalid (Design §15.2).         |
| `created_at`, `expires_at`, `last_seen_at`, `revoked_at` | INTEGER |                                         |
| `last_reauth_at`               | INTEGER | Last passkey check; used by step-up.                             |
| `source_ip`, `user_agent`      | TEXT    | For the security log.                                            |

### 5.5 `invitation`

`id` PK, `kind TEXT` (`invite` \| `recovery`), `code_hash BLOB UNIQUE`, `suggested_name TEXT`, `account_id` (the account to recover; `recovery` only), `created_at`, `created_by` (`NULL` when issued on the host with `jobboard server recovery-code`), `expires_at`, `used_at`, `used_by_account_id`, `revoked_at`, `revoked_by`. Single use. Revoking or using a code is also copied to `security.db` → `revoked_credential`, so a restore cannot make it usable again. An `invite` code expires after 7 days; it creates a human account and registers its first passkey; a `recovery` code expires after 24 hours; it registers a new passkey, and by default revokes the old ones, for an existing human account (Architecture §6.5).

### 5.6 `cli_signin`

A pending CLI or terminal UI sign-in, approved in a signed-in browser session (Architecture §6.5).

| Column                     | Type    | Notes                                                                          |
| -------------------------- | ------- | ------------------------------------------------------------------------------ |
| `id`                       | INTEGER | PK.                                                                            |
| `public_id`                | TEXT    | `UNIQUE`. Random ID used in the approval link.                                 |
| `poll_secret_hash`         | BLOB    | Hash of a secret only the requesting CLI holds; needed to collect the token.   |
| `user_code`                | TEXT    | Short code shown both in the terminal and on the approval page.                |
| `client_label`             | TEXT    | e.g. host name and client version, shown on the approval page.                 |
| `status`                   | TEXT    | `pending` \| `approved` \| `rejected` \| `collected` \| `expired`.             |
| `created_at`, `expires_at` | INTEGER | 10 minutes apart.                                                              |
| `approved_by`              | INTEGER | FK `account` (human).                                                          |
| `approved_session_id`      | INTEGER | FK `web_session`.                                                              |
| `token_id`                 | INTEGER | FK `api_token` issued when the CLI collects it.                                |

### 5.7 `enrollment_credential`

| Column                     | Type    | Notes                                                    |
| -------------------------- | ------- | -------------------------------------------------------- |
| `id`                       | INTEGER | PK.                                                      |
| `board_id`                 | INTEGER | FK `board`. Board-scoped (Design §6.2).                  |
| `secret_hash`              | BLOB    | `UNIQUE`. SHA-256 of the full `jbe_…` secret.            |
| `created_at`, `created_by` | INTEGER | `created_by` is a human.                                 |
| `expires_at`               | INTEGER | Default 30 days after creation.                          |
| `max_uses`                 | INTEGER | Default 50.                                              |
| `use_count`                | INTEGER | Increased in the enrollment transaction; `CHECK (use_count <= max_uses)`. |
| `revoked_at`, `revoked_by` | INTEGER | Also copied to `security.db` → `revoked_credential`.     |

### 5.8 `worktree`

One row per enrolled agent worktree (Design §6.2).

| Column                 | Type    | Notes                                                                               |
| ---------------------- | ------- | ----------------------------------------------------------------------------------- |
| `id`                   | INTEGER | PK.                                                                                 |
| `worktree_uid`         | TEXT    | `UNIQUE`. The worktree ID (`w_` and 16 lower-case base32 characters) issued by the instance and saved in the worktree's git config. |
| `account_id`           | INTEGER | `UNIQUE` FK `account`. One agent account per worktree.                              |
| `board_id`             | INTEGER | FK `board`. The board it was enrolled for.                                          |
| `folder_name`          | TEXT    | Worktree folder name at enrollment.                                                 |
| `enrolled_at`          | INTEGER |                                                                                     |

JobBoard does not track whether the worktree still exists; an unused worktree's account is disabled by the idle rule (Design §6.1.1 r1).

### 5.9 `step_up`

A pending administrative action awaiting human confirmation (Design §6.6, Architecture §6.4).

| Column                     | Type    | Notes                                                                         |
| -------------------------- | ------- | ----------------------------------------------------------------------------- |
| `id`                       | INTEGER | PK.                                                                           |
| `public_id`                | TEXT    | `UNIQUE`. Random ID used in the confirmation link.                            |
| `requested_by`             | INTEGER | FK `account` (human).                                                         |
| `requested_via_token_id`   | INTEGER | FK `api_token`, or `NULL` when requested in the web UI.                       |
| `action`                   | TEXT    | e.g. `board.create`, `clearout.run`, `token.revoke`.                          |
| `params`                   | TEXT    | Canonical JSON of the exact parameters. The action must match it exactly.     |
| `description`              | TEXT    | The text shown to the human ("Clear out 412 closed tickets on board GJ, …").  |
| `status`                   | TEXT    | `pending` \| `approved` \| `rejected` \| `used` \| `expired`.                 |
| `epoch`                    | INTEGER |                                                                               |
| `created_at`, `expires_at` | INTEGER | A few minutes apart.                                                          |
| `decided_at`               | INTEGER |                                                                               |
| `decided_session_id`       | INTEGER | FK `web_session`. Must belong to `requested_by`.                              |
| `used_at`                  | INTEGER | Set in the same transaction that performs the action.                         |

---

## 6. Boards and work

### 6.1 `board`

| Column                     | Type    | Notes                                                                                                 |
| -------------------------- | ------- | ----------------------------------------------------------------------------------------------------- |
| `id`                       | INTEGER | PK.                                                                                                   |
| `key`                      | TEXT    | `UNIQUE`, `CHECK (key NOT GLOB '*[^A-Z]*' AND length(key) BETWEEN 2 AND 6)`. Immutable once the board has had a ticket (trigger on `next_ticket_number > 1`). Never reused: deleted boards keep their row, and every key a board has had is kept in `board_key_reservation` (§6.1.1). |
| `name`                     | TEXT    | Editable display name.                                                                                |
| `default_branch`           | TEXT    | Usually `main`.                                                                                       |
| `repo_host`                | TEXT    | `github.com` when linked, else `NULL`.                                                                |
| `repo_owner`, `repo_name`  | TEXT    | Linked repository.                                                                                    |
| `repo_github_id`           | INTEGER | GitHub's numeric repository ID, stable across renames.                                                |
| `next_ticket_number`       | INTEGER | Next ticket number. Only increases; jumps ahead after a restore (§9).                                 |
| `next_epic_number`         | INTEGER | Next epic number. Same rules.                                                                         |
| `event_seq`                | INTEGER | Last live-update sequence number issued for this board.                                               |
| `last_pr_sync_at`          | INTEGER | Last sync, failed ones included. For the per-board minimum interval and the schedule (Design §10.2). |
| `archived_at`, `archived_by` | INTEGER | Archived boards are hidden.                                                                         |
| `deleted_at`, `deleted_by` | INTEGER | Set when the board is deleted after clear-out (Design §3). The row stays so the key stays reserved.   |
| `created_at`, `created_by`, `updated_at`, `updated_by` | INTEGER |                                                                        |

### 6.1.1 `board_key_reservation`

| Column        | Type    | Notes                                                                                   |
| ------------- | ------- | --------------------------------------------------------------------------------------- |
| `key`         | TEXT    | PK. Every key any board has ever had, including the former keys of renamed boards.     |
| `board_id`    | INTEGER | FK `board`. The board that had the key.                                                 |
| `reserved_at` | INTEGER | When the board took the key.                                                            |

Added by migration `0002`, which also reserves the keys of existing boards. Triggers keep it complete: inserting a board or changing its key adds a row, and both are refused when the key is reserved by another board, so a key is never reused even when a board was renamed before its first ticket (epic IDs and the `.jobboard/` repository configuration carry the key too). A board may go back to one of its own former keys. Because a restored task store loses reservations made after its backup, the board service also refuses any key with a `counter_high_water` row in `security.db`, which survives a restore.

### 6.2 `board_member`

| Column                     | Type    | Notes                                                         |
| -------------------------- | ------- | ------------------------------------------------------------- |
| `board_id`, `account_id`   | INTEGER | PK `(board_id, account_id)`.                                  |
| `triage`                   | INTEGER | Boolean. Agents only (Design §6.5). Granting and revoking are step-up actions. |
| `added_at`, `added_by`     | INTEGER |                                                               |

Every human account gets a row for every board (when the board is created and when the human joins). An agent gets a row for the board it enrolled for.

### 6.3 `epic`

| Column                        | Type    | Notes                                                                       |
| ----------------------------- | ------- | --------------------------------------------------------------------------- |
| `id`                          | INTEGER | PK.                                                                         |
| `board_id`                    | INTEGER | FK.                                                                         |
| `number`                      | INTEGER | `UNIQUE (board_id, number)`. Shown as `<KEY>-E<number>`.                    |
| `title`                       | TEXT    | ≤ 200 characters.                                                           |
| `description_blob`            | BLOB    | FK `text_blob(hash)`; Markdown.                                             |
| `colour`                      | TEXT    | One of `blue`, `orange`, `green`, `red`, `purple`, `teal`, `pink`, `yellow`, `indigo`, `lime`, `brown`, `cyan`; by default the next one in turn, by the epic's number. |
| `branch`                      | TEXT    | Integration branch, optional.                                               |
| `base_branch`                 | TEXT    | Set with `branch`; `NULL` without one, which reads as the board's default branch. |
| `merge_ticket_id`             | INTEGER | FK `ticket`, `UNIQUE`. Set when the epic has a branch; cleared with it.     |
| `state`                       | TEXT    | `open` \| `closed`.                                                         |
| `revision`                    | INTEGER | For text edit conflicts.                                                    |
| `closed_at`, `closed_by`      | INTEGER |                                                                             |
| `clearout_id`                 | INTEGER | FK `clearout`. Hidden while set (Design §8 grace period).                   |
| `created_at`, `created_by`, `updated_at`, `updated_by` | INTEGER |                                                    |

Epic progress is **not stored**; it is computed from `ticket` with a grouped query (§11.3; Design §4.6 r4). `revision` rises with an edit, a change of branch, a close or a reopen; adding or removing a ticket sets only `updated_at` and `updated_by`. The epics list pages by `(state, updated_at, id)`, open epics first and the latest update first. Deleting an epic without tickets also voids the stored `idempotency_key` responses that name it, because a later redaction of its history can no longer find them by its ID.

### 6.4 `ticket`

| Column                     | Type    | Notes                                                                                                        |
| -------------------------- | ------- | ------------------------------------------------------------------------------------------------------------ |
| `id`                       | INTEGER | PK.                                                                                                          |
| `board_id`                 | INTEGER | FK.                                                                                                          |
| `number`                   | INTEGER | `UNIQUE (board_id, number)`. Shown as `<KEY>-<number>`.                                                      |
| `title`                    | TEXT    | ≤ 200 characters.                                                                                            |
| `description_blob`         | BLOB    | FK `text_blob(hash)`; Markdown without raw HTML; `NULL` if empty.                                            |
| `stage`                    | TEXT    | The board column: `backlog` \| `ready` \| `in_progress` \| `review` \| `done`. Kept when the ticket is closed, so a reopen knows where it was. |
| `closed`                   | INTEGER | Boolean. Closed tickets are in the Archive, not on the board.                                                |
| `close_reason`             | TEXT    | e.g. `won't do`, `duplicate`, `no longer needed`, `auto-closed`.                                             |
| `priority`                 | INTEGER | `0` Urgent, `1` High, `2` Medium, `3` Low. Numeric so it sorts directly.                                     |
| `rank`                     | TEXT    | Manual drag order within the stage, as a fractional index string (base-62, made by `internal/rank`, byte-wise order under BINARY collation), so reordering changes one row only. |
| `assignee_id`              | INTEGER | FK `account`; intended owner.                                                                                |
| `author_id`                | INTEGER | FK `account`; set to the claim holder when a claimed ticket enters Review (Design §4.2 r6).                  |
| `epic_id`                  | INTEGER | FK `epic`; same board (trigger).                                                                             |
| `is_merge_ticket`          | INTEGER | Boolean. The epic's final-merge ticket (Design §4.6). Cleared when the epic's branch is removed.             |
| `branch`                   | TEXT    | Branch the work is on; validated as a Git branch name by the service layer.                                  |
| `base_branch`              | TEXT    | Branch it merges into.                                                                                       |
| `base_branch_source`       | TEXT    | `board` \| `epic` \| `manual`. Lets an epic branch change update only tickets that inherit it (Design §4.6). A merge ticket's is `manual`. |
| `ai_product_id`            | INTEGER | FK `ai_product`; requested agent product.                                                                    |
| `ai_model_id`              | INTEGER | FK `ai_model`; requested model, which must belong to `ai_product_id` (trigger).                              |
| `review_entered_at`        | INTEGER | Wall clock; when the ticket last entered Review. Orders review-next (Design §5.7).                           |
| `agent_approved_at`, `agent_approved_by` | INTEGER | Agent review approval under the `Mixed` review model; cleared when the ticket leaves Review.  |
| `unfinished_blockers`      | INTEGER | Count of blockers not Done or Closed. Kept up to date in the same transaction as every change that affects it, so "is blocked" is a column test, not a join (§6.9). |
| `attention`                | INTEGER | Boolean attention flag.                                                                                      |
| `attention_reason`         | TEXT    | e.g. stale-claim message.                                                                                    |
| `approved_at`, `approved_by` | INTEGER | Last approval into Ready. Cleared when an account without approval rights changes the title, description, AI agent or model of an open ticket in In Progress or Review (Design §4.2 r8). |
| `revision`                 | INTEGER | Increases on every change; text edits must name the current revision (Design §12).                          |
| `done_at`                  | INTEGER | Wall clock; cleared when leaving Done.                                                                       |
| `done_itime`               | INTEGER | Instance clock; drives auto-close.                                                                           |
| `closed_at`, `closed_by`   | INTEGER | Most recent closure; drives the archive and clear-out age. Kept with `close_reason` when the ticket is reopened, until the next closure. |
| `clearout_id`              | INTEGER | FK `clearout`. Hidden while set.                                                                             |
| `created_at`, `created_by`, `updated_at`, `updated_by` | INTEGER |                                                                                   |

Main indexes:

```sql
-- claim-next and `next`: Ready, unblocked, open, not hidden, in "next" order
CREATE INDEX ticket_next ON ticket (board_id, priority, rank, created_at)
  WHERE stage = 'ready' AND closed = 0 AND unfinished_blockers = 0 AND clearout_id IS NULL;

-- board view per column
CREATE INDEX ticket_board ON ticket (board_id, stage, priority, rank, created_at)
  WHERE closed = 0 AND clearout_id IS NULL;

-- auto-close
CREATE INDEX ticket_done ON ticket (done_itime) WHERE stage = 'done' AND closed = 0;

-- archive and clear-out
CREATE INDEX ticket_closed ON ticket (board_id, closed_at) WHERE closed = 1;

-- clear-out: undo, purge and the foreign keys it follows (migration 0005)
CREATE INDEX ticket_clearout ON ticket (clearout_id) WHERE clearout_id IS NOT NULL;
CREATE INDEX ticket_description ON ticket (description_blob) WHERE description_blob IS NOT NULL;

-- epic progress
CREATE INDEX ticket_epic ON ticket (epic_id, stage, closed) WHERE epic_id IS NOT NULL;

-- review-next
CREATE INDEX ticket_review ON ticket (board_id, priority, review_entered_at)
  WHERE stage = 'review' AND closed = 0 AND clearout_id IS NULL;
```

A full-text index (`ticket_fts`, SQLite FTS5 over title, description and comments) serves search and the Archive view.

`ticket_fts` is a **contentless** FTS5 table (`content = ''`, `contentless_delete = 1`, `unicode61` tokenizer with diacritics removed) whose `rowid` is `ticket.id`, with the columns `title`, `description` and `comments`. It stores only the index, not a second copy of the text, so a search returns ticket IDs and the caller reads the text from `ticket`, `text_blob` and `comment`. It is kept in sync **by triggers** in the migration, not by the service layer: inserting a ticket, changing its `title` or `description_blob`, and inserting or deleting a comment or changing its `body_blob`, `removed_at` or `redacted_at` rebuild that ticket's row (the comments column holds every comment that is neither removed nor redacted, joined by newlines); deleting a ticket deletes its row. Hidden (cleared-out) tickets stay in the index until purge; searches filter them with `clearout_id IS NULL`.

Replacing or deleting a row only marks its old index entry as deleted: searches no longer find it, but its words stay in `ticket_fts_data`, and so in every new backup, until FTS5 merges the segments that hold them. A redaction therefore also runs `INSERT INTO ticket_fts (ticket_fts) VALUES ('optimize')` in the same transaction, which rewrites the index without them.

The ticket list pages on `(priority, rank, created_at, id)` within one `stage` at a time, which `ticket_board` returns in order; closed tickets, listed only when asked for, come last, found through `ticket_closed` and sorted. The archive pages on `(closed_at, id)` through `ticket_closed`. Both take the same filters. Search text is never passed to FTS5 as query syntax: every word becomes a quoted phrase, and all of them must match.

### 6.5 `label` and `ticket_label`

| Table          | Columns                                                                       | Keys                                  |
| -------------- | ----------------------------------------------------------------------------- | ------------------------------------- |
| `label`        | `id`, `board_id`, `name TEXT COLLATE NOCASE`, `created_at`, `created_by`      | `UNIQUE (board_id, name)`             |
| `ticket_label` | `ticket_id`, `label_id`, `added_at`, `added_by`                               | PK `(ticket_id, label_id)`            |

Labels are created on first use and stay on the board, as suggestions, when no ticket has them any more. Names are trimmed, hold no control characters and are unique per board ignoring the case of A–Z (`NOCASE`); a label keeps the spelling it was created with. No new label can be named `.` or `..`, because browsers drop those path segments and could not remove it. Each add or remove is its own row change, so concurrent edits to different labels never conflict (Design §12).

### 6.6 `subtask`

`id` PK (`AUTOINCREMENT`; the ID of a removed subtask is never reused, on any ticket), `ticket_id` FK, `text TEXT` (1–500 characters), `done INTEGER`, `position TEXT` (fractional index, made by `internal/rank` like `ticket.rank`), `created_at`, `created_by`, `updated_at`, `updated_by`. At most 100 per ticket. The text is trimmed and holds no control characters. Each add, change or remove is its own row change, so concurrent edits to different subtasks never conflict (Design §12); it raises the ticket's `revision` and writes activity for the field `subtasks` with the item before and after.

### 6.7 `ticket_link`

| Column            | Type    | Notes                                                              |
| ----------------- | ------- | ------------------------------------------------------------------ |
| `id`              | INTEGER | PK (`AUTOINCREMENT`). The ID of a removed link is never reused, on any ticket. |
| `ticket_id`       | INTEGER | FK.                                                                |
| `kind`            | TEXT    | `pr` \| `branch` \| `issue` \| `url`.                              |
| `value`           | TEXT    | URL (`http`/`https` only) or branch name.                          |
| `pull_request_id` | INTEGER | FK `pull_request` when `kind = 'pr'`.                              |
| `created_at`, `created_by` | INTEGER |                                                           |

At most 100 per ticket. `UNIQUE (ticket_id, kind, value)`, compared exactly: adding a link the ticket already has changes nothing. A `pr` value is always `https://github.com/<owner>/<repo>/pull/<number>`, and owner, repo and number are parsed from it when it is read. Adding a link never contacts GitHub. When the URL names the repository the board is linked to, ignoring case, adding it also finds or creates the `pull_request` row and sets `pull_request_id`; otherwise it stays `NULL`. The PR sync does the same for links that are older than the board's repository link. Each add or remove is its own row change, so concurrent changes to different links never conflict (Design §12); it raises the ticket's `revision` and writes activity for the field `links` with the link before or after. `issue` links point back to imported GitHub Issues (Design §10.4).

### 6.8 `comment`

| Column                      | Type    | Notes                                                                |
| --------------------------- | ------- | -------------------------------------------------------------------- |
| `id`                        | INTEGER | PK.                                                                  |
| `ticket_id`                 | INTEGER | FK.                                                                  |
| `account_id`                | INTEGER | Author.                                                              |
| `body_blob`                 | BLOB    | FK `text_blob(hash)`; Markdown, ≤ 64 KB.                             |
| `revision`                  | INTEGER | Edits must name the current revision.                                |
| `created_at`, `edited_at`   | INTEGER |                                                                      |
| `removed_at`, `removed_by`  | INTEGER | A removed comment stays as a visible tombstone.                      |
| `redacted_at`, `redacted_by`, `redaction_reason` | INTEGER, INTEGER, TEXT | See §7.4.                |

Index `(ticket_id, created_at)`.

Adding, editing or removing a comment does not change the ticket's `revision` or `updated_at`, so a comment never makes a title or description edit stale. Editing and removing raise the comment's own `revision`. Each writes activity (`comment.add`, `comment.edit`, `comment.remove`) with the comment's ID and body hash as `{"id": 7, "body": {"blob": "<hash>"}}`, and a `comment` board event that carries `ticket_id`. A removed comment is listed with `removed_at` and the remover but without its body; the body stays in `text_blob` for the history entry.

Redacting a comment points `body_blob` at a blob with the tombstone text ("redacted by alice, reason: leaked token"), sets `redacted_at`, `redacted_by` and `redaction_reason`, and raises the comment's `revision`. It also redacts every activity entry of that comment (§7.4), so no earlier version stays. A redacted comment is listed with the tombstone as its body, also when it was removed before, and can no longer be edited or redacted again.

### 6.9 `dependency`

| Column                      | Type    | Notes                                                                       |
| --------------------------- | ------- | --------------------------------------------------------------------------- |
| `ticket_id`                 | INTEGER | The blocked ticket.                                                         |
| `blocker_id`                | INTEGER | The ticket it is blocked by.                                                |
| `board_id`                  | INTEGER | Both tickets must be on this board (trigger).                               |
| `automatic`                 | INTEGER | Boolean. Maintained by the epic for its merge ticket (Design §4.6).         |
| `created_at`, `created_by`  | INTEGER |                                                                             |

PK `(ticket_id, blocker_id)`, `CHECK (ticket_id <> blocker_id)`, index `(blocker_id)` for the "blocks" view.

**Automatic dependencies.** An epic's merge ticket has one on every other ticket of the epic, also on finished ones: they do not count in `unfinished_blockers`, count again when they are reopened, and stay visible to the cycle check. A row that was added by hand becomes automatic when its blocker joins the epic. The row goes when the blocker leaves the epic, and all of them go when the epic's branch is removed.

**Cycle check.** Before inserting, the service runs a recursive query from `blocker_id` along existing dependencies; if it reaches `ticket_id`, the change is rejected with `conflict`.

**`ticket.unfinished_blockers`** is maintained by the service layer in the same transaction when: a dependency is added or removed; a blocker enters or leaves Done; a blocker is closed or reopened; a blocker is hidden or restored by clear-out. Each time it is **recounted** from the dependencies by one query, not stepped up or down, so it cannot drift: for the ticket whose dependency changed, and for every ticket that the changed blocker blocks.

---

## 7. Claiming, history and live updates

### 7.1 `claim`

Holds both active claims and review holds. Its primary key is the ticket, so **a ticket can never have more than one holder**.

| Column                  | Type    | Notes                                                                                |
| ----------------------- | ------- | ------------------------------------------------------------------------------------ |
| `ticket_id`             | INTEGER | PK, FK `ticket`.                                                                     |
| `board_id`              | INTEGER | FK; for per-board counts.                                                            |
| `account_id`            | INTEGER | Holder.                                                                              |
| `kind`                  | TEXT    | `claim` (In Progress) \| `review_hold` (Review; no heartbeat, never stale).          |
| `agent_session_id`      | INTEGER | FK `agent_session`; agents' claims only.                                             |
| `epoch`                 | INTEGER | Claims from an older epoch are invalid (Design §15.2).                               |
| `claimed_at`            | INTEGER | Wall clock; set anew when a claim becomes a review hold or a review hold a claim.    |
| `last_seen_itime`       | INTEGER | Last heartbeat or write, instance clock. `NULL` for human claims and review holds. When a review hold of an agent author turns back into a claim (changes requested, Design §4.2 r6), it is set to that moment, with `agent_session_id` `NULL`, so the claim goes stale if the author never picks it up. |
| `last_seen_at`          | INTEGER | Same, wall clock, for display ("last heartbeat 3 min ago").                          |
| `taken_over_from`       | INTEGER | FK `account`; set when this claim replaced a stale or live claim.                    |

Indexes: `(account_id, board_id, kind)` for the per-board limit on active claims per agent; `(last_seen_itime) WHERE kind = 'claim' AND last_seen_itime IS NOT NULL` for stale detection.

The per-board limit counts the agent's rows with `kind = 'claim'` plus its `review_claim` rows. Review holds do not count (Design §4.7).

Heartbeats update only `last_seen_itime` and `last_seen_at`. They write no activity and no event (Design §5.3).

**`review_claim`.** An agent reviewer's exclusive right to review one ticket in Review (Design §5.7). It is a separate table because the ticket's author keeps its review hold in `claim` at the same time.

| Column              | Type    | Notes                                                        |
| ------------------- | ------- | ------------------------------------------------------------ |
| `ticket_id`         | INTEGER | PK, FK `ticket`. At most one reviewer per ticket.            |
| `board_id`          | INTEGER | FK.                                                          |
| `account_id`        | INTEGER | Reviewer (agent). Never the ticket's author (service check). |
| `agent_session_id`  | INTEGER | FK `agent_session`.                                          |
| `epoch`             | INTEGER | Removed on restore (§9.4).                                   |
| `claimed_at`        | INTEGER | Wall clock.                                                  |
| `last_seen_itime`, `last_seen_at` | INTEGER | Heartbeats, as for `claim`.                    |

Index `(last_seen_itime)` for stale detection and `(account_id, board_id)` for the claim limit.

### 7.2 `agent_session`

One row per agent claim or review claim, so that the agent's next call can be told *why* it ended.

| Column                  | Type    | Notes                                                                        |
| ----------------------- | ------- | ---------------------------------------------------------------------------- |
| `id`                    | INTEGER | PK.                                                                          |
| `public_id`             | TEXT    | `UNIQUE`; given to the CLI and heartbeat helper.                             |
| `account_id`            | INTEGER | FK.                                                                          |
| `ticket_id`             | INTEGER | FK.                                                                          |
| `kind`                  | TEXT    | `claim` \| `review`.                                                         |
| `process_id`            | INTEGER | Initiating agent process, reported by the CLI.                               |
| `process_started_at`    | INTEGER | Its start time, so a reused process ID is not mistaken for it.               |
| `started_at`            | INTEGER |                                                                              |
| `ended_at`              | INTEGER |                                                                              |
| `end_reason`            | TEXT    | `released` \| `review` \| `done` \| `approved` \| `changes_requested` \| `stale` \| `taken_over` \| `session_ended` \| `epoch`. |

When a ticket leaves its column or is closed, the session of a claim ends with `released` (also when closed), `review` or `done`; that of a review claim with `approved` (Done, or an agent's approval under `Mixed`, where the ticket stays), `changes_requested`, `taken_over` (a human claimed the ticket from Review) or `released`. A claim released by the stale job ends its session with `stale` (§11.2). `session_ended` is set when the heartbeat helper reports that the agent process ended; the claim row stays and goes stale, and the session keeps this reason when the claim ends later. A human takeover of a live claim ends its session with `taken_over`. When a flagged ticket is claimed and the latest of its `claim.acquire`, `claim.takeover`, `claim.release`, `claim.stale` and `review.request_changes` entries is `claim.stale`, the claim is taken over from the account of its latest `claim.acquire`. The inactive time shown is the stale timeout plus the time since the `claim.stale` entry. The initiating process is recorded only with both `process_id` and `process_started_at`.

Ended sessions are pruned after 30 days (§8.3).

### 7.3 `text_blob`

Content-addressed store for long text (descriptions, comments), so history never keeps repeated full copies of unchanged text (Design §7.1).

| Column     | Type    | Notes                          |
| ---------- | ------- | ------------------------------ |
| `hash`     | BLOB    | PK. SHA-256 of `content`.      |
| `content`  | TEXT    |                                |
| `created_at` | INTEGER |                              |

A new version of a description is one new blob; activity entries reference old and new blobs by hash. Blobs no longer referenced by any row are removed by clear-out purge and redaction. A blob counts as referenced while a `ticket`, `epic` or `comment` points at it or an `activity` value holds `"blob":"<hash>"`.

Redacting a description names the version by its hash. Every activity entry of that ticket or epic that refers to the version is redacted; when it is the current one, `description_blob` points at the tombstone's blob and the ticket or epic gets a new `revision`, so an edit based on the old text conflicts.

### 7.4 `activity`

The append-only history of every change (Design §7.1).

| Column              | Type    | Notes                                                                                           |
| ------------------- | ------- | ----------------------------------------------------------------------------------------------- |
| `id`                | INTEGER | PK; increases with time.                                                                        |
| `board_id`          | INTEGER | FK; `NULL` for instance-level entries (accounts, invitations, instance settings, AI catalogue). |
| `ticket_id`         | INTEGER | FK, `NULL` for board-level or epic-level entries.                                               |
| `epic_id`           | INTEGER | FK, optional. A ticket moved from one epic to another has one entry, with the new epic here and both epic IDs in `old_value` and `new_value`. |
| `at`                | INTEGER | Wall clock.                                                                                     |
| `actor_id`          | INTEGER | FK `account`; `NULL` = system.                                                                  |
| `interface`         | TEXT    | `cli` \| `tui` \| `web` \| `api` \| `helper` \| `system`.                                       |
| `token_id`          | INTEGER | FK `api_token`, if a token was used.                                                            |
| `session_id`        | INTEGER | FK `web_session`, if a web session was used.                                                    |
| `action`            | TEXT    | e.g. `ticket.create`, `ticket.move`, `claim.acquire`, `claim.stale`, `comment.edit`.            |
| `field`             | TEXT    | Changed field, if any.                                                                          |
| `old_value`, `new_value` | TEXT | JSON. For long text, `{"blob": "<hash>"}`.                                                    |
| `message`           | TEXT    | Human-readable summary, e.g. "Taken over from claude@feat-login, inactive 30 min".              |
| `redacted_at`, `redacted_by` | INTEGER | Values replaced by a tombstone when redacted.                                          |

Indexes: `(ticket_id, id)` for ticket history; `(board_id, id)` for the activity feed (instance-level entries have `board_id IS NULL`); `(session_id)` where it is not `NULL`, so that pruning a web session (§8.3) does not read the whole history; `(epic_id)` where it is not `NULL`, for the same reason when an epic is deleted, and for epic history, which it gives in ID order.

The application never updates or deletes activity rows, except for redaction (values replaced, row kept) and clear-out purge of cleared tickets (§8.2). A trigger (`activity_append_only`) rejects any other `UPDATE`: an update may change `old_value`, `new_value`, `message`, `redacted_at` and `redacted_by` only when it sets `redacted_at` on a row not yet redacted, and may otherwise only set `epic_id` or `session_id` to `NULL`. That last case is the `ON DELETE SET NULL` action when an empty epic is deleted (Design §4.6 r8) or a web session is pruned (§8.3); without it the history that refers to them would block those deletes.

Redaction replaces `old_value` and `new_value` (where not `NULL`) with the tombstone as a JSON string and `message` with the same text. The whole entry is replaced, also when only part of it held the content (a `ticket.create` entry holds the title too), because a row can be redacted only once. Each redaction adds an entry with the action `redact`, whose `field` is `comment`, `description` or `activity`. In the same transaction it removes the short-lived copies: board events up to the newest redacted entry (§7.5) are deleted, so a client resuming from before them refreshes, and stored responses about the ticket or epic, or of the requests that wrote the entries (§7.6), are voided. It also compacts the full-text index (§6.4), because `ticket_fts` keeps the words of a replaced row.

### 7.5 `board_event`

The ordered stream of changes used for live updates and SSE resume (Architecture §6.3).

| Column       | Type    | Notes                                                                             |
| ------------ | ------- | --------------------------------------------------------------------------------- |
| `board_id`   | INTEGER | PK part.                                                                          |
| `seq`        | INTEGER | PK part. Taken from `board.event_seq + 1` in the same transaction.                |
| `at`         | INTEGER |                                                                                   |
| `entity`     | TEXT    | `ticket` \| `epic` \| `board` \| `comment` \| `claim` \| `pull_request`.          |
| `entity_id`  | INTEGER |                                                                                   |
| `change`     | TEXT    | JSON: the changed fields only.                                                    |

PK `(board_id, seq)`. Events older than the retention window (default 24 hours or 100,000 events per board, whichever is smaller) are pruned; a client resuming from before the window refreshes once.

### 7.6 `idempotency_key`

| Column          | Type    | Notes                                                           |
| --------------- | ------- | --------------------------------------------------------------- |
| `account_id`    | INTEGER | PK part.                                                        |
| `request_key`   | TEXT    | PK part. Client-generated.                                      |
| `request_hash`  | BLOB    | SHA-256 of method, path and body, each separated by a zero byte; a reused key with a different request is rejected. |
| `status`        | INTEGER | Stored HTTP status.                                             |
| `response`      | TEXT    | Stored JSON response.                                           |
| `created_at`    | INTEGER | Pruned after 24 hours.                                          |

A redaction voids a row by setting `response` to `null` and `request_hash` to 32 zero bytes. The key stays taken, so a retry of the old request is refused as a reused key instead of being answered with the redacted content or run again.

---

## 8. Clear-out and retention

### 8.1 `clearout`

| Column                      | Type    | Notes                                                                           |
| --------------------------- | ------- | ------------------------------------------------------------------------------- |
| `id`                        | INTEGER | PK.                                                                             |
| `board_id`                  | INTEGER | FK.                                                                             |
| `closed_before_at`          | INTEGER | Cutoff on `ticket.closed_at`; `NULL` = all closed tickets.                      |
| `step_up_id`                | INTEGER | FK `step_up`.                                                                   |
| `backup_id`                 | INTEGER | FK `backup`: the one at most 24 hours old that the clear-out relied on, taken for it if there was none. |
| `ticket_count`, `epic_count`| INTEGER | From the confirmed preview.                                                     |
| `created_at`, `created_by`  | INTEGER |                                                                                 |
| `purge_after_itime`         | INTEGER | End of the grace period (default 7 days of running time).                       |
| `undone_at`, `undone_by`    | INTEGER | Undo clears `clearout_id` on the hidden rows.                                   |
| `purged_at`                 | INTEGER | Set when rows were permanently deleted.                                         |

### 8.2 Clear-out lifecycle

1. **Hide.** In one transaction, set `clearout_id` on the closed tickets with `closed_at` before the cutoff and on the closed epics that were closed before it and whose tickets are all in this clear-out, update `unfinished_blockers` of dependants, and write one summary activity entry.
2. **Undo** (while the instance clock is before `purge_after_itime`, and every hidden ticket and epic is still there; otherwise the purge has started and undo is refused): clear `clearout_id` again and recount the same dependants. A merge ticket whose epic got another one meanwhile comes back as an ordinary ticket. The counts in the row stay.
3. **Purge** (scheduler, after `purge_after_itime`), in small batches: delete the hidden tickets with their comments, subtasks, links, labels, dependencies, claims and activity; delete hidden epics; delete unreferenced `text_blob` rows; compact `ticket_fts`; set `purged_at`. An epic's own history (entries without a ticket) stays with `epic_id` set to `NULL`, and so do the texts it refers to. References from remaining tickets' activity are left as plain text and no longer link anywhere. The security log is never touched.

The scheduler job `clearout-purge` (every 10 minutes, `internal/service/clearout`) deletes at most 200 tickets of each due clear-out per run and runs again on the next tick until all are gone. It waits for the start-up grace period, like every timed rule. Migration `0005` indexes what the purge looks up: `ticket` and `epic` by `clearout_id`, `ticket` and `comment` by text, `subtask` and `agent_session` by `ticket_id`, and `activity` by `epic_id`. Copies in `board_event` and `idempotency_key` go with their own 24-hour retention.

### 8.3 Retention

| Data                         | Kept                                         |
| ---------------------------- | -------------------------------------------- |
| Tickets, epics, activity     | Forever, until clear-out                     |
| `board_event`                | 24 hours / 100,000 per board                 |
| `idempotency_key`            | 24 hours                                     |
| Ended `agent_session`        | 30 days                                      |
| Expired `web_session`, `step_up`, `invitation`, `cli_signin` | 30 days after expiry |
| `security_event`             | Security log retention setting (default 1 year) |
| `backup` rows and files      | The newest `backup_keep` (default 14) of each kind; failed ones are counted apart |

The scheduler job `retention` (every 10 minutes, `internal/service/retention`) prunes these rows, except backups, in batches of at most 1,000 rows per transaction, and runs again on the next tick while a batch was full. These are not timed product rules, so ages use the wall clock and the job does not wait for the grace period. A row exactly at its limit is kept.

- **`board_event`** rows go oldest first and without a gap: everything up to the newest event older than 24 hours, and everything beyond the newest 100,000 of the board, whichever keeps fewer. Sequence numbers have no gaps, so a client resuming from before the window refreshes, and so does one whose missed events are pruned while they are being replayed (Architecture §6.3).
- **An ended `agent_session`** that a claim or review claim still names is kept until that claim ends, because a claim without a session counts as work sent back to its author, which claim-next hands out again (Architecture §6.1). A session ended as `taken_over` is also kept until the claim that took the ticket over ends, because it is what identifies the earlier holder.
- **Expired rows** are pruned whatever their state (used, revoked, rejected or never used). References to them become `NULL`; the restore facts in `security.db` (§10.2) stay.

---

## 9. GitHub and operations

### 9.1 `pull_request`

Cached PR status (Design §10.2). A row is created when a ticket links the PR, before anything is known about it: until `synced_at` is set, `state` is a placeholder (`open`) and the other status columns mean nothing.

| Column                 | Type    | Notes                                                                  |
| ---------------------- | ------- | ---------------------------------------------------------------------- |
| `id`                   | INTEGER | PK.                                                                    |
| `repo_github_id`       | INTEGER | Repository the PR belongs to. One row per PR, even when several boards share the repository; boards reach it through `ticket_link`. |
| `number`               | INTEGER | `UNIQUE (repo_github_id, number)`.                                     |
| `url`                  | TEXT    |                                                                        |
| `state`                | TEXT    | `open` \| `closed` \| `merged`.                                        |
| `draft`                | INTEGER | Boolean.                                                               |
| `review_decision`      | TEXT    | e.g. `approved`, `changes_requested`, `review_required`.               |
| `checks_status`        | TEXT    | Combined check status: `pending` \| `success` \| `failure` \| `none`.  |
| `head_ref`, `base_ref` | TEXT    |                                                                        |
| `head_from_fork`       | INTEGER | Boolean. Fork PRs never change tickets (Design §10.3).                 |
| `github_updated_at`    | INTEGER | When GitHub last changed it.                                           |
| `synced_at`            | INTEGER | When JobBoard last fetched it. Shown with the status.                  |
| `etag`                 | TEXT    | For conditional requests. The PR sync and the gateway use GraphQL, which has none, and leave it `NULL`. |
| `last_error`, `retry_after_at` | TEXT, INTEGER | Why the newest sync failed and, after a rate limit, when GitHub accepts the next call. Both are `NULL` after a successful one. |

### 9.2 `github_state`

Single row: `rate_limit`, `rate_remaining`, `rate_reset_at`, `retry_after_at`, `last_scheduled_sync_at`, `gateway_cursor`. Used for the budget reserve (Design §9). The `rate_*` columns come from GitHub's last answers and `retry_after_at` from its last secondary rate limit, before which no call is made (Architecture §6.5). `gateway_cursor` is not used by polling and stays `NULL`. The GitHub credential itself is **not** in the database (Architecture §4).

### 9.3 `backup`

`id`, `kind` (`scheduled` \| `pre_clearout` \| `pre_upgrade` \| `manual`), `path`, `started_at`, `finished_at`, `size_bytes`, `sha256`, `schema_version`, `epoch`, `error`.

Backups are taken while running with `VACUUM INTO` (a consistent, compacted copy) for both database files, on their own connections, so neither readers nor writers wait. `jobboard.db` is copied first: the security store is always written first, so the later copy of `security.db` holds every security fact the copied task store relies on. The `pre_upgrade` backup is made the same way before the instance serves; a plain file copy would miss what is still in the `-wal` file.

- **Folder.** `path` is the folder `<backups>/<started_at in UTC, e.g. 20261223T030000.123Z>-<kind>/` with `jobboard.db`, `security.db` and `SHA256SUMS`, all owner-only (Architecture §4). `SHA256SUMS` has the SHA-256 of each database file in the format of `sha256sum` and is written last, so a folder without it is incomplete. A folder with both `jobboard.db` and `SHA256SUMS` is a backup and is never opened as a data folder, because opening the stores can change their files, and the backup would then no longer match its sums. That also holds for a copied or renamed backup; `jobboard server restore` is the way to use one (§9.4).
- **Columns.** `size_bytes` is the size of both database files together, `sha256` the SHA-256 of the `SHA256SUMS` file, `schema_version` the task store's version in the backup, and `epoch` the instance epoch. `finished_at` is `NULL` while the backup is being taken; a failed backup has `finished_at` and `error`, no `size_bytes` and `sha256`, and no folder.
- **Order.** The row is inserted in one short transaction, then the files are written, then the row is finished in another. At start the instance settles unfinished rows: if the folder is complete and matches its checksums the row is finished, otherwise the folder is removed and the row fails. A backup's own copy of the task store holds its row unfinished, so this also completes it after a restore. An unfinished row stays as it is when its folder cannot be read at that moment, and is checked again at the next start. The row of a `pre_upgrade` backup is inserted after the migrations: every start that gets that far adds the rows of all complete `pre_upgrade` folders that have none, also from starts that failed, if their checksums and `instance_uid` match. Their `schema_version` and `epoch` are read from the copy.
- **Retention** runs after each backup, for its kind. The newest are those with the latest `started_at`, not the highest `id`, because an older `pre_upgrade` backup can get its row late; a `started_at` in the future, left by a clock that was ahead, counts as the oldest. The backup just taken always counts as the newest, even if the clock was set back while it was taken. The files are removed first (`SHA256SUMS` before the others), then the row. Only folders with a backup's name inside the current backups folder are ever removed, so a copied or moved instance never deletes another's backups, and after an operator changes the folder the backups in the old one are theirs to remove. One case is not covered: a Team data folder copied together with its `instance.json` names the same absolute `paths.backups` and has the same `instance_uid`, so both instances would prune the same backups. Give the copy its own folder before starting it.

### 9.4 Restore and the new epoch

`jobboard server restore <backup>` replaces `jobboard.db` with the copy in a backup while the instance is stopped. The current `security.db` stays; the backup's copy is used only when the data folder has none. Before the copy takes the place of the current file, this happens in it in one transaction:

1. Increases `instance.epoch`. Claims, review claims, agent sessions, web sessions, step-ups and approved but uncollected CLI sign-ins with an older epoch become invalid. Claims of kind `claim` are removed and their tickets returned to Ready with the attention flag (to Backlog when their approval was dropped, as for a stale claim, Design §5.4); review claims are removed and their tickets stay in Review. Review holds are kept (their `epoch` is updated), so tickets in Review stay with their authors (Design §15.2).
2. Re-applies from `security.db`: every token, passkey, enrollment credential, invitation and recovery code in `revoked_credential` is revoked, and every account is set to the state recorded in `account_state` (disabled or re-enabled). A state recorded before the account was created belongs to an earlier account of that name, lost in a restore, and is skipped. The restore is refused if this leaves no active human although the backup has one.
3. Sets each board's `next_ticket_number` and `next_epic_number` to above the high-water mark in `counter_high_water`, so numbers are never reused.
4. Sets `restored_at`, writes activity (`instance.restore`) and, last, the security event `restore` with the backup's name and the new epoch, and shows the restore to clients (Design §15.2).

The steps on disk: check the backup against its `SHA256SUMS`; refuse a backup with another `instance_uid` than the current task store; copy it into the folder `restoring/` in the data folder; migrate it and run the transaction above there; fold the write-ahead logs into both files, which fails while anything has the current one open; remove what is left of the current log; rename the copy into place. Until that rename the current task store is untouched, so a failed or interrupted restore can simply be run again. A damaged current `jobboard.db` does not stop a restore; a damaged `security.db` does. Backups taken after the restored one keep their folders, but the restored task store has no rows for them, except `pre_upgrade` ones (§9.3): they are not listed or pruned, and are the operator's to remove.

---

## 10. Security store (`security.db`)

### 10.1 `security_event`

| Column        | Type    | Notes                                                                                           |
| ------------- | ------- | ----------------------------------------------------------------------------------------------- |
| `id`          | INTEGER | PK.                                                                                             |
| `at`          | INTEGER | Wall clock.                                                                                     |
| `event`       | TEXT    | e.g. `signin.ok`, `signin.fail`, `cli_signin.approve`, `passkey.add`, `passkey.rename`, `passkey.revoke`, `recovery.issue`, `recovery.use`, `recovery.fail`, `invite.create`, `invite.use`, `invite.revoke`, `invite.fail`, `enrollment.create`, `enrollment.revoke`, `enroll`, `token.create`, `token.revoke`, `triage.grant`, `triage.revoke`, `policy.change`, `github.set_app`, `stepup.approve`, `account.disable`, `account.enable`, `takeover`, `merge.override`, `backup.create`, `clearout`, `clearout.undo`, `board.delete`, `redact`, `restore`, `import`, `maintenance.on`, `maintenance.off`. |
| `account_id`  | INTEGER | Account involved (no foreign key: the security store must stand on its own).                    |
| `account_name`| TEXT    | Copied, so the entry stays readable even after a restore of the task store.                     |
| `token_id`, `session_id` | INTEGER | Identifiers only, never secrets.                                                    |
| `interface`   | TEXT    |                                                                                                 |
| `source_ip`   | TEXT    |                                                                                                 |
| `board_key`   | TEXT    | Optional.                                                                                       |
| `details`     | TEXT    | JSON.                                                                                           |

Index `(at)`. Append-only; pruned only by the retention setting. Clear-out never touches it.

### 10.2 Restore facts

| Table                | Columns                                                       | Purpose                                                   |
| -------------------- | ------------------------------------------------------------- | --------------------------------------------------------- |
| `revoked_credential` | `kind` (`token` \| `passkey` \| `enrollment` \| `invitation`), `ref BLOB` (token, enrollment or invitation `*_hash`; passkey `credential_id`), `revoked_at` — PK `(kind, ref)` | Re-revoke credentials after a restore. Invitations cover both invitation and recovery codes, and used codes are recorded too. |
| `account_state`      | `account_name` PK, `state` (`active` \| `disabled`), `changed_at`, `reason` | The latest disable or re-enable of each account, re-applied after a restore. Written on every disable and re-enable. |
| `counter_high_water` | `board_key`, `kind` (`ticket` \| `epic`), `high_water` — PK `(board_key, kind)` | Never reuse ticket or epic numbers. |

`counter_high_water` is updated in **blocks** of 100 numbers when a board's counter passes the recorded mark, so the security store is written rarely. The mark is always a multiple of 100: the first number (1) records 100; numbers up to and including the mark write nothing; a number past it records the next multiple of 100 at or above it (101 records 200, 450 records 500). `store.Security.EnsureHighWater` applies this rule and returns the mark in effect.

Writes that touch both files (for example revoking a token or passkey, or disabling an account) are made in the security store first, then in the task store. If the instance stops between the two, the next start completes the change: every start repeats §9.4 step 2 before it accepts requests. A change made inside a caller's task-store transaction, such as revoking a token or an invitation or using a recovery code, instead calls `Store.SecurityWrite` as the last step before that transaction commits, so the security store still commits first. Otherwise services use `Store.WriteSecurityThenTask(ctx, security, task)`: it commits the security transaction, and only then runs the task transaction; if the security write fails, the task write is not attempted. For example, revoking a passkey records `RecordRevoked(passkey, credential ID, now)` and appends a `passkey.revoke` event in the security function, then marks the passkey revoked in the task function.

All security-store writes go through `store.Security` (`AppendEvent`, `RecordRevoked`, `RecordAccountState`, `EnsureHighWater`, and `PruneEvents` for retention). `RecordRevoked` is idempotent: recording the same `(kind, ref)` again keeps the first `revoked_at`. `RecordAccountState` keeps only the latest state of each account. Security events have no update function, and only retention pruning (§8.3) deletes them.

---

## 11. Key queries

### 11.1 claim-next

Run inside one write transaction (Architecture §6.1). SQLite allows a single writer at a time, so no other claim can run between the select and the insert.

```sql
SELECT t.id, t.number,
       (t.ai_product_id IS NOT NULL AND t.ai_product_id <> :agent_product_id) AS for_other_agent
FROM ticket AS t INDEXED BY ticket_next
WHERE t.board_id = :board_id
  AND t.stage = 'ready' AND t.closed = 0
  AND t.unfinished_blockers = 0 AND t.clearout_id IS NULL
  AND NOT EXISTS (SELECT 1 FROM claim c WHERE c.ticket_id = t.id)
  AND (:epic_id IS NULL OR t.epic_id = :epic_id)
  AND (:only_mine = 0 OR t.ai_product_id IS NULL OR t.ai_product_id = :agent_product_id)
  AND (t.attention = 0 OR :may_take_over_stale = 1)
ORDER BY for_other_agent,                    -- other agents' tickets last
         t.priority, t.rank, t.created_at
LIMIT :max_rows;                            -- 1 for claim-next
```

`INDEXED BY ticket_next` is required. The first `ORDER BY` term is an expression, so no index gives the order, and without `ANALYZE` statistics SQLite then prefers `ticket_board` (two equality columns, `board_id` and `stage`), although `ticket_next` holds only claimable rows. `INDEXED BY` also makes the query fail to prepare if `ticket_next` ever stops matching it.

`:agent_product_id` is 0, which no product has, when the account has no known agent product: `NULL` would make the first `ORDER BY` term `NULL` for tickets that request an agent and so sort them first. The preview `next` runs the same query with its row limit in a read transaction.

Before this query, claim-next looks for a claim of the agent with `kind = 'claim'` and `agent_session_id IS NULL` (a ticket sent back for changes, Design §5.5); if there is one, it returns that ticket with a new agent session instead. It looks only at open tickets in In Progress on the board, in "next" order, ignores the filters, and never does this for humans, whose claims have no session. The claim keeps its `claimed_at`; `last_seen_itime` is set to now, the branch is recorded if the ticket has none, and activity `claim.resume` is written.

Then, still in the same transaction: check the agent's active-claim count (claims plus review claims) against the board limit, insert `agent_session` and `claim`, update the ticket (`stage = 'in_progress'`, branch, attention cleared, `revision + 1`), append `activity` and `board_event`, and store the idempotency result.

### 11.2 Stale claims

```sql
SELECT c.ticket_id FROM claim c
JOIN ticket t ON t.id = c.ticket_id
JOIN instance i ON i.id = 1
LEFT JOIN board_setting bs ON bs.board_id = t.board_id AND bs.key = 'stale_timeout_ms'
LEFT JOIN instance_setting s ON s.key = 'stale_timeout_ms'
WHERE c.kind = 'claim' AND c.last_seen_itime IS NOT NULL
  AND c.last_seen_itime < :now_itime - COALESCE(bs.value, s.value, :default_timeout_ms)
  AND :now_itime >= i.grace_until_itime AND i.maintenance = 0
  AND t.stage = 'in_progress' AND t.closed = 0 AND t.clearout_id IS NULL
ORDER BY c.last_seen_itime, c.ticket_id
LIMIT 100;
```

The joins resolve the stale timeout of each board. Each result is released in its own short transaction, which first runs the query again for that ticket: delete the claim, end its session with `stale`, move the ticket to the bottom of Ready (of Backlog when `approved_at` is `NULL`, Design §4.2 r8) with the attention flag, and write one `claim.stale` activity entry of the system, a `ticket` and a `claim` board event. The minutes in the attention reason are whole minutes since the last heartbeat on the instance clock, at least 1. The same query runs on `review_claim`; a stale review claim is deleted, its session ends with `stale`, one `review.stale` activity entry of the system and a `claim` board event are written, and its ticket stays in Review unchanged.

### 11.4 review-next

```sql
SELECT t.id, t.number
FROM ticket AS t INDEXED BY ticket_review
JOIN claim AS h ON h.ticket_id = t.id AND h.kind = 'review_hold'
WHERE t.board_id = :board_id
  AND t.stage = 'review' AND t.closed = 0 AND t.clearout_id IS NULL
  AND h.account_id <> :reviewer_id                                   -- never one's own ticket
  AND NOT EXISTS (SELECT 1 FROM review_claim r WHERE r.ticket_id = t.id)
  AND (:review_model = 'agent' OR t.agent_approved_at IS NULL)       -- Mixed: not yet agent-approved
ORDER BY t.priority, t.review_entered_at, t.id
LIMIT 1;
```

The active-claim limit is checked before this query, as in claim-next, so an agent at its limit never waits. Then, in the same transaction: insert `agent_session` (`kind = 'review'`) and `review_claim`, append `activity` (`review.claim`) and `board_event` (entity `claim`, with `review_claim` in the change), and store the idempotency result. The ticket row does not change. The join on the review hold leaves out tickets nobody holds, such as one moved to Review without a claim or reopened into it: humans review those.

### 11.3 Epic progress

```sql
SELECT epic_id, stage, closed, count(*) AS tickets,
       sum(closed = 0 AND unfinished_blockers > 0) AS blocked,
       sum(closed = 0 AND attention = 1) AS flagged
FROM ticket
WHERE epic_id IN (:epic_ids) AND clearout_id IS NULL
GROUP BY epic_id, stage, closed;
```

One query covers a whole page of the epics list. Closed tickets count in the progress but not as blocked or flagged.

### 11.5 Auto-close

```sql
SELECT t.id FROM ticket AS t INDEXED BY ticket_done
JOIN board b ON b.id = t.board_id
JOIN instance i ON i.id = 1
LEFT JOIN board_setting bs ON bs.board_id = t.board_id AND bs.key = 'auto_close_after_ms'
LEFT JOIN instance_setting s ON s.key = 'auto_close_after_ms'
WHERE t.stage = 'done' AND t.closed = 0 AND t.clearout_id IS NULL AND b.deleted_at IS NULL
  AND COALESCE(bs.value, s.value, :default_after_ms) > 0             -- 0 means never
  AND t.done_itime <= :now_itime - COALESCE(bs.value, s.value, :default_after_ms)
  AND :now_itime >= i.grace_until_itime AND i.maintenance = 0
ORDER BY t.done_itime, t.id
LIMIT 100;
```

The scheduler job `auto-close` runs it every minute. Each result is closed in its own short transaction, which first runs the query again for that ticket: `close_reason` is `auto-closed`, `closed_by` is `NULL` (the system), and closing a merge ticket closes its epic (Design §4.6 r5).

### 11.6 Unused agent accounts

```sql
SELECT a.* FROM account AS a INDEXED BY account_idle
WHERE a.kind = 'agent' AND a.state = 'active'
  AND a.last_active_itime <= :now_itime - :agent_idle_after_ms
  AND NOT EXISTS (SELECT 1 FROM claim c WHERE c.account_id = a.id)         -- claims and review holds
  AND NOT EXISTS (SELECT 1 FROM review_claim r WHERE r.account_id = a.id)
ORDER BY a.last_active_itime, a.id
LIMIT 100;
```

The scheduler job `idle-agents` runs it every hour while `agent_idle_disable` is on, not before the grace deadline and not in maintenance mode. Each result is disabled in its own short transaction, which first checks the settings and the same conditions again for that account by ID: `disabled_reason` is `unused for <n> days` (the setting in whole days) and `disabled_by` is `NULL` (the system). The clean-up a human runs (Architecture §6.5) uses the same query and check.

---

## 12. Migrations and portability

- Migrations are numbered SQL files (`0001_init.sql`, `0002_…`) embedded in the binary and applied in order at start, each in its own transaction, after an automatic `pre_upgrade` backup. Migrations only move forward; downgrades are done by restoring the backup.
- Each database has its own sequence: `internal/store/migrations/task/` for `jobboard.db` and `internal/store/migrations/security/` for `security.db`. Numbers start at `0001` and never repeat. The `schema_migration` table (§4.1) is not part of any migration: the store creates it in both databases before it reads the applied version, from `internal/store/schema/schema_migration.sql`.
- Queries are written in plain SQL and compiled to typed Go code with `sqlc`. All SQL lives in the `store` package (Architecture §3.3): queries in `internal/store/queries/*.sql`, generated code in `internal/store/db` (committed), regenerated with `go generate ./internal/store/...`.
- **Export / import** (Design §15.3) uses a documented, versioned JSON Lines format — one file per table group, with a manifest — not raw database files, so data can move between instances and versions safely. [Export-Format.md](Export-Format.md) describes it. `internal/store/portable.go` lists every table and column that is exported or left out, and a test fails when a new one is in neither list. The statements for these tables are built from that constant list and not by `sqlc`, so a column is named in one place; no text from an export becomes part of a statement.
