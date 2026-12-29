# Giraffe.JobBoard — Export format

Format version: **1**

This is the documented, versioned format of Design §15.3. `jobboard server export [--board KEY] <folder>` writes it and `jobboard server import <folder>` reads it. An export moves data between instances and versions; it is not a backup, because it leaves out every credential and what an instance keeps only for itself. To move a whole instance with its credentials, restore a backup into an empty data folder ([Runbook.md](Runbook.md)).

An export holds all tickets, texts and account names in plain text. The history in it also names worktree IDs and their folder names, the labels of tokens and the reasons why accounts were disabled. Keep the folder private. The files are readable only by the user who made them.

## 1. The folder

One JSON Lines file per group of tables, plus `manifest.json`, which is written last: a folder without it is an export that did not finish. All files are always there, also when they are empty, and are UTF-8 without a byte order mark.

| File | Tables, in this order |
| ---- | --------------------- |
| `catalogue.jsonl` | `ai_product`, `ai_model` |
| `accounts.jsonl` | `account` |
| `texts.jsonl` | `text_blob` |
| `boards.jsonl` | `board`, `board_key_reservation`, `board_member` |
| `settings.jsonl` | `instance_setting`, `board_setting` |
| `clearouts.jsonl` | `clearout` |
| `pull-requests.jsonl` | `pull_request` |
| `tickets.jsonl` | `label`, `epic`, `ticket`, `ticket_label`, `subtask`, `ticket_link`, `dependency`, `comment` |
| `claims.jsonl` | `claim`, `review_claim` |
| `history.jsonl` | `activity` |

### 1.1 `manifest.json`

| Field | Meaning |
| ----- | ------- |
| `format` | Always `jobboard-export`. |
| `format_version` | The version at the top of this document. |
| `app_version` | The version of `jobboard` that made the export. |
| `exported_at` | When, in Unix milliseconds. |
| `scope` | `instance`, or `board` for an export with `--board`. |
| `instance` | `uid` and `name` of the instance, and `clock_itime`: its instance clock at the export, in milliseconds. |
| `boards` | The keys of the exported boards, in the order of `boards.jsonl`. |
| `last_ids` | The last ID that the source gave to a `subtask` and to a `ticket_link`, also when that item was removed since. At most 2^48. |
| `files` | For each file above, in that order: `name`, `bytes`, `sha256` (lower-case hexadecimal) and `rows`, the number of rows of each of its tables. |

### 1.2 Rows

Each line is one row: `{"table":"label","row":{"id":1,"board_id":1,"name":"area:zoo","created_at":1766400000000,"created_by":1}}`. The fields have the names and the meaning of the columns in [Database-Design.md](Database-Design.md).

- A column that is NULL is left out.
- Numbers are whole numbers. Booleans are `0` or `1`. Times are Unix milliseconds; the fields that end in `_itime` are on the instance clock of the source.
- IDs are from 1 to 2^48. `export` fails, and leaves no files, when an ID or a last ID of the instance is above that.
- SHA-256 hashes are 64 lower-case hexadecimal characters. Columns that hold JSON (`detect`, `value`, `old_value`, `new_value`) are strings with that JSON.
- Rows with an `id` are in rising order of it. IDs mean something only inside one export.
- One line is at most 16 MiB.

A change to the files, tables or fields gets a new format version. `import` reads its own version and older ones, and refuses newer ones.

## 2. What is exported

**An instance** (no `--board`): all boards, archived and deleted ones too, with their tickets (closed and cleared ones too, until they are purged), epics, history and settings; all accounts; the AI catalogue; the instance settings that were changed; and the history of the instance itself.

**A board** (`--board KEY`): that board, with its tickets, epics, history and settings, and only the accounts, catalogue entries, texts and pull requests that it refers to. Instance settings are not part of it, so a board setting that follows the instance may have another value on the target. A deleted board cannot be named.

Redacted text is gone from the instance and so from the export; the tombstone and who redacted it are exported. Texts that nothing refers to are not exported.

### 2.1 Tables left out

| Table | Why |
| ----- | --- |
| `passkey`, `api_token`, `web_session`, `invitation`, `cli_signin`, `enrollment_credential` | Credentials (or their hashes), and codes for joining and recovery. |
| `step_up` | Confirmations of the source's sessions. |
| `idempotency_key` | Holds answers to requests, which may contain a new token. |
| `worktree`, `agent_session` | Enrollments and agent processes that belong to the source's address. |
| `instance` | Identity and state of the source. The manifest has the ID, name and clock; the bootstrap code hash is never exported. |
| `github_state` | State of the source's GitHub connection. The GitHub credential is a file outside the database and is not exported either. |
| `backup` | Names files of the source. |
| `board_event` | Short-lived replay buffer of live updates. |
| `ticket_fts` | The search index; it is built again on import. |
| `schema_migration` | Describes the database, not the data. |
| `security_event`, `revoked_credential` | The security log and the revocations belong to the source, and have addresses and references to credentials. |
| `account_state`, `counter_high_water` | Written again on import, from the accounts and the board counters. |

### 2.2 Columns left out

| Columns | Why |
| ------- | --- |
| `ai_product`, `ai_model`: `updated_by` | Would pull accounts into the export of a board. |
| `account`: `enrolled_via`, `invited_via` | Refer to credentials. |
| `account`: `name_skeleton`; `ticket`: `unfinished_blockers` | Computed again on import. |
| `account`: `last_active_itime` | Starts at the target's clock, so nobody is idle at once. |
| `board`: `event_seq`, `last_pr_sync_at`; `pull_request`: `etag`, `last_error`, `retry_after_at` | State of live updates and of the GitHub sync. |
| `clearout`: `step_up_id`, `backup_id`; `activity`: `token_id`, `session_id` | Refer to tables that are left out. |
| `claim`, `review_claim`: `agent_session_id`, `epoch` | The session is left out; the epoch is the target's. |

A test compares both lists with the database, so a new table or column must be added to the format or to a list here.

### 2.3 Exported columns

| Table | Columns |
| ----- | ------- |
| `ai_product` | `id`, `product_key`, `display_name`, `detect`, `source`, `state`, `updated_at` |
| `ai_model` | `id`, `product_id`, `model_key`, `display_name`, `source`, `state`, `updated_at` |
| `account` | `id`, `name`, `display_name`, `kind`, `agent_product_id`, `state`, `disabled_at`, `disabled_by`, `disabled_reason`, `last_active_at`, `created_at`, `created_by` |
| `text_blob` | `hash`, `content`, `created_at` |
| `board` | `id`, `key`, `name`, `default_branch`, `repo_host`, `repo_owner`, `repo_name`, `repo_github_id`, `next_ticket_number`, `next_epic_number`, `archived_at`, `archived_by`, `deleted_at`, `deleted_by`, `created_at`, `created_by`, `updated_at`, `updated_by` |
| `board_key_reservation` | `key`, `board_id`, `reserved_at` |
| `board_member` | `board_id`, `account_id`, `triage`, `added_at`, `added_by` |
| `instance_setting` | `key`, `value`, `updated_at`, `updated_by` |
| `board_setting` | `board_id`, `key`, `value`, `updated_at`, `updated_by` |
| `clearout` | `id`, `board_id`, `closed_before_at`, `ticket_count`, `epic_count`, `created_at`, `created_by`, `purge_after_itime`, `undone_at`, `undone_by`, `purged_at` |
| `pull_request` | `id`, `repo_github_id`, `number`, `url`, `state`, `draft`, `review_decision`, `checks_status`, `head_ref`, `base_ref`, `head_from_fork`, `github_updated_at`, `synced_at` |
| `label` | `id`, `board_id`, `name`, `created_at`, `created_by` |
| `epic` | `id`, `board_id`, `number`, `title`, `description_blob`, `colour`, `branch`, `base_branch`, `merge_ticket_id`, `state`, `revision`, `closed_at`, `closed_by`, `clearout_id`, `created_at`, `created_by`, `updated_at`, `updated_by` |
| `ticket` | `id`, `board_id`, `number`, `title`, `description_blob`, `stage`, `closed`, `close_reason`, `priority`, `rank`, `assignee_id`, `author_id`, `epic_id`, `is_merge_ticket`, `branch`, `base_branch`, `base_branch_source`, `ai_product_id`, `ai_model_id`, `review_entered_at`, `agent_approved_at`, `agent_approved_by`, `attention`, `attention_reason`, `approved_at`, `approved_by`, `revision`, `done_at`, `done_itime`, `closed_at`, `closed_by`, `clearout_id`, `created_at`, `created_by`, `updated_at`, `updated_by` |
| `ticket_label` | `ticket_id`, `label_id`, `added_at`, `added_by` |
| `subtask` | `id`, `ticket_id`, `text`, `done`, `position`, `created_at`, `created_by`, `updated_at`, `updated_by` |
| `ticket_link` | `id`, `ticket_id`, `kind`, `value`, `pull_request_id`, `created_at`, `created_by` |
| `dependency` | `ticket_id`, `blocker_id`, `board_id`, `automatic`, `created_at`, `created_by` |
| `comment` | `id`, `ticket_id`, `account_id`, `body_blob`, `revision`, `created_at`, `edited_at`, `removed_at`, `removed_by`, `redacted_at`, `redacted_by`, `redaction_reason` |
| `claim` | `ticket_id`, `board_id`, `account_id`, `kind`, `claimed_at`, `last_seen_itime`, `last_seen_at`, `taken_over_from` |
| `review_claim` | `ticket_id`, `board_id`, `account_id`, `claimed_at`, `last_seen_itime`, `last_seen_at` |
| `activity` | `id`, `board_id`, `ticket_id`, `epic_id`, `at`, `actor_id`, `interface`, `action`, `field`, `old_value`, `new_value`, `message`, `redacted_at`, `redacted_by` |

## 3. Import

The target must be stopped or in maintenance mode, must have been started once, and must have none of the board keys. The import is one transaction: when anything is refused, nothing changes.

### 3.1 Checks

The folder is treated as untrusted. Import opens only `manifest.json` and the files of section 1, and only when they are regular files inside the folder; names in the manifest are compared, never opened. Before it writes anything, it checks the format version and the size and SHA-256 of every file. While it reads the rows, it refuses unknown tables and fields, IDs that do not rise or are out of range, references to rows that are not there, and names, titles, links, branches, colours, positions and settings that the instance would not accept from a client. Every text must match its hash, dependencies may not form a circle, and an item may not refer to another board.

The checksums find damage and careless edits. They do not prove who made the export: import only exports that you trust, because the history and authors in it are taken over as they are.

### 3.2 What is refused, and what is matched

- **Board keys** stay as they are. A key that the target uses or ever used, also as a former key or for a deleted board, is refused; so an export can be imported only once.
- **Ticket and epic numbers** stay as they are, and the next numbers go on from there. The high-water marks in the security store are raised to them.
- **Accounts** with a name that the target has are taken to be the same account, and the target's stays as it is. The name must be the same and of the same kind (human or agent); a name that only looks like an existing one is refused. Other accounts are added, disabled ones as disabled. An account that the target's security store remembers as disabled is added as disabled, whatever the export says about it. Tickets that are assigned to a disabled agent lose that assignment, as when an agent is disabled (Design §6.1.1).
- **AI products and models** are matched by key, **pull requests** by repository and number, and texts by hash. The target's entry stays as it is.
- **Instance settings** are taken over only where the target has no value of its own. The command names those it took over.

### 3.3 What changes on the way

- IDs move up by the highest ID the target has in that table, so their order stays. IDs inside history entries (of comments, subtasks, links, clear-outs and other entries) move too; the messages of history entries keep their text. The IDs of tokens, enrollment credentials and catalogue entries in history entries keep the source's numbers: they mean nothing on the target, where another token, credential or entry may have the same number.
- The IDs of removed subtasks and links are not used again (Database-Design §6.6 and §6.7): the target goes on after the highest of `last_ids` and the IDs in the rows and the history, moved like the others.
- Times on the instance clock are moved to the target's clock, so a ticket that was Done for two days still is.
- Claims, review holds and review claims stay with their holders. They have no agent session, so the claim of an agent that does not come back, or whose account is disabled on the target, goes stale by the normal rule (Design §5.4), and its ticket returns to Ready.
- Every human of the target becomes a member of the imported boards, and every added human a member of all boards, also of those that the target had before. The command says so. An agent that the target already has does not get triage permission from an export.
- The import is recorded in the history of the instance (`instance.import`) and in the security log (`import`), with the boards, accounts and instance settings.

### 3.4 After an import

Added accounts have no credentials. A human gets in with a code from `jobboard server recovery-code <account>`; agents enroll again. When the target was in maintenance mode, turn it off.

### 3.5 A crash during an import, and importing again

Take a backup of the target before an import, and before you turn maintenance mode on, because no backup is made in that mode.

The two databases commit one after the other: `security.db` first, then `jobboard.db`. When the process or the machine stops exactly between the two, no board, account or ticket is imported, but `security.db` already has the high-water marks of the board keys, the `import` event and the disabled accounts of the export. Nothing is lost or half visible, and the instance works as before. But its keys now count as used, so importing the same export again answers `conflict`, "the board key … is or was used on this instance", although `jobboard board list` does not show the board.

The same happens when you restore the backup after an import that succeeded, because a restore keeps the marks in `security.db`.

To import again, choose one:

- **Restore both databases from the backup made before the import.** Stop the instance, move `security.db`, `security.db-wal` and `security.db-shm` out of the data folder, restore the backup, and import again. What `security.db` recorded after that backup, such as revoked tokens and disabled accounts, is then gone and must be repeated: follow "When `security.db` comes from the backup" in section 3 of [Runbook.md](Runbook.md).
- **Import into another instance**, for example a new one.

Without such a backup, only the second way is left. Nothing removes a high-water mark, because the marks are what keeps a ticket number from being used twice.
