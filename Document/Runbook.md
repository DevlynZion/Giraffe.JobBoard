# Giraffe.JobBoard — Operator Runbook

> **Scope:** What the operator of an instance does in the common situations, with the commands of this version.
> **Related:** [Design.md](Design.md) §15 · [Contract.md](Contract.md) (all exit codes)

| Situation | Section |
| --- | --- |
| The instance does not answer, or its health is `degraded` | [2](#2-instance-down) |
| Data is damaged or lost | [3](#3-restore-from-backup) |
| The GitHub App key must be replaced | [4](#4-rotate-the-github-credential) |
| Somebody else may have a token | [5](#5-revoke-a-leaked-token) |
| Many agents lost their claims after an outage | [6](#6-many-stale-claims-after-an-outage) |
| A new version, or other planned work | [7](#7-maintenance-mode-and-upgrades) |
| A human lost their passkeys | [8](#8-recovery-code-for-a-human) |

## 1. Before you start

**Which command needs what.**

- `jobboard server …` and `jobboard instance …` run on the instance host, as the OS user who owns the data folder. They need no JobBoard sign-in, except a backup of a running instance.
- Steps marked **(sign-in)** need a signed-in human: `jobboard connect http://localhost:7744`, then `jobboard login`, in a terminal outside an agent's worktree.
- Steps marked **(confirm)** also print a link to a page that shows exactly what will happen. The human approves it there with their passkey within 5 minutes, signed in as the same account as in the terminal.

**Not in this version yet:**

- The Team profile (`jobboard server install`). Only Solo instances run.

**Data folder.** `jobboard instance` works on the per-user Solo instances folder; `--name` chooses the instance (default: `default`). `jobboard server` uses the instance `default`, unless `--data-dir <folder>` names another. The examples below are for `default`.

| System | Data folder of `default` |
| --- | --- |
| Windows | `%LOCALAPPDATA%\jobboard\instances\default` |
| macOS | `~/Library/Application Support/jobboard/instances/default` |
| Linux | `~/.local/share/jobboard/instances/default`, or under `$XDG_DATA_HOME` when that is set |

An instance that runs with `jobboard server run --data-dir <folder>` from elsewhere is stopped with Ctrl+C or SIGTERM, and started with the same command. The `jobboard instance` commands do not find it.

**Exit codes.** 0 is success. Most failures of the host commands give 1; the message says why. Others used here: 8 no usable sign-in or token, 10 the instance does not answer, 12 forbidden, 21 maintenance mode.

## 2. Instance down

1. Look at the state:

   ```bash
   jobboard server status
   ```

   It exits with 0 for a stopped instance too. With `--json`, `data.state` is `running`, `stopped` or `not_answering`.

2. Act on it:

   | State | Do this |
   | --- | --- |
   | `stopped` ("not running") | `jobboard instance start`. It waits up to 30 seconds for an answer. |
   | `not_answering` (the data folder is in use, but nothing answers) | A start, stop, backup or restore may be under way: wait a minute and look again. Then `jobboard instance stop`. If that fails, end the process whose number is `data.pid` in `jobboard instance status --json`, and start the instance. |
   | `running`, but clients fail | `jobboard ping` on the client's machine. Exit code 10 means that it cannot reach the address it knows. |
   | The command itself fails | The message names the cause. "file is not a database" means damaged data: go to section 3. |

3. If the start fails, look at the log. On Linux, when the instance starts at sign-in (`jobboard instance enable`), its log is in the journal:

   ```bash
   journalctl --user -u jobboard-default.service
   ```

   The unit is `jobboard-<name>.service`. When `JOBBOARD_HOME` is set, a short hash follows the name; `systemctl --user list-unit-files 'jobboard-*'` shows it. An instance that was enabled with an earlier version has no log there until you run `jobboard instance enable` again and restart it.

   In every other case, run the instance in the foreground to see its log, and stop it with Ctrl+C:

   ```bash
   jobboard server run
   ```

   When another program uses the port, run `jobboard server run --port 0` once. It picks a free port and keeps it for later starts. Clients must then connect again with `jobboard connect <new address>`.

4. Check the health with `jobboard ping`, or with `curl http://localhost:7744/healthz` when this machine is not connected to the instance:

   | Reason after `degraded` | Meaning and action |
   | --- | --- |
   | `backup_overdue` | The last successful backup is too old (Design §15.1). Check the free space and access rights of the `backups` folder, then take a backup (section 7, step 2). |
   | `storage_failing` | A write failed in the last 5 minutes because the disk is full or faulty. Free space or replace the disk. |
   | `writer_stuck` | A write has taken more than 5 seconds. If it stays, run `jobboard instance stop`, then `jobboard instance start`. |
   | `store_unreadable` | The task store cannot be read. Restart the instance; if it does not start, go to section 3. |

To start the instance at every sign-in to the machine, run `jobboard instance enable` once.

After a long outage, read section 6 before you start the instance.

## 3. Restore from backup

A restore replaces the tickets and settings with those of the backup. **Everything written after the backup is lost**, except what the table below keeps.

1. Stop the instance:

   ```bash
   jobboard instance stop
   ```

2. Choose a backup. They are folders in `backups` in the data folder, named by their start in UTC and their kind, such as `20261225T030000.000Z-scheduled` (also `manual`, `pre_clearout` and `pre_upgrade`). A folder without `SHA256SUMS` is incomplete. `jobboard server status` shows the newest one the instance knows, if its data is readable.

3. Restore it, by its name or, for a backup kept elsewhere, by its path:

   ```bash
   jobboard server restore 20261225T030000.000Z-scheduled
   ```

   The command checks the files against `SHA256SUMS` first. When it fails, the data is as it was.

4. To look at the result before agents write to it, turn maintenance mode on (section 7). A restore brings back the switch as it was in the backup, so do this after the restore.

5. Start the instance and check it. `epoch` is one higher than in the backup:

   ```bash
   jobboard instance start
   jobboard server status
   ```

**What the new epoch does:**

| Thing | After the restore |
| --- | --- |
| Claims and review claims | Ended. Claimed tickets return to Ready with the attention flag (to Backlog if their approval had been dropped); agents must claim again. |
| Tickets in Review | Stay in Review with their authors. |
| Web sessions and open confirmations | Ended; people sign in to the web UI again. |
| CLI and agent tokens | Those that the backup holds keep working. Tokens, accounts and enrollment credentials made after the backup are gone. |
| Revoked credentials, disabled and re-enabled accounts, security log | Kept as they were before the restore, also when they are newer than the backup, except when `security.db` was moved out or the data folder is new (below). |
| Ticket and epic numbers | Jump ahead (for example from 4 to 101), so no number is used twice, except when `security.db` was moved out or the data folder is new (below). |

**Tell the users** the time of the backup. Work commands such as `claim` also warn about the restore, once in each worktree. An agent whose account is gone gets exit code 8: run `jobboard doctor --fix` in its worktree, in a terminal, to enroll a new account. If the enrollment credential is gone too, create a new one first with `jobboard enrollment create --save --board <KEY>` **(confirm)**.

**When the restore is refused:**

| Message | Do this |
| --- | --- |
| "the instance in this data folder is running" | Stop it first (step 1). |
| "not a complete backup" | The files are missing or changed. Use another backup. |
| "the backup belongs to another instance" | Restore into an empty folder (below). |
| "every human account that is active in this backup was disabled later" | Restore a newer backup. |
| "security.db: the database is damaged" | Move `security.db`, `security.db-wal` and `security.db-shm` out of the data folder, restore again, and follow "When `security.db` comes from the backup" below. |

**When `security.db` comes from the backup.** This happens when you moved `security.db` out of the data folder, and on a new machine. The restore then cannot know what happened after the backup:

- The security log is that of the backup.
- Credentials revoked later work again, if the backup holds them.
- Accounts disabled later are **active again, and their tokens work**. Accounts enabled later are disabled again.
- Ticket and epic numbers given out after the backup can be used again for other work.

**Decide before you start the instance.** From the start in step 2, a token that works again can read, also in maintenance mode, and from step 3 it can write too, until you revoke it or disable its account again. If you can't accept that, keep the instance stopped, or restore a backup made after the last revocation and disable.

Otherwise, after the restore:

1. Before the start, run `jobboard server maintenance on`. No token can change anything while you prepare, but reading still works.
2. Start the instance. From your own notes, list every credential revoked and every account disabled or enabled after the backup.
3. Run `jobboard server maintenance off`, because revoking and disabling are refused in maintenance mode, and repeat them all at once (section 5): `jobboard enrollment revoke <credential-id> --board <KEY>`, `jobboard token revoke <token-id> --account <name>`, `jobboard account disable <name>` and `jobboard account enable <name>`. Each needs **(confirm)**, so sign in to the web UI before you turn the mode off. They also use the token that `jobboard login` stored: check it with `jobboard whoami` first. If the restore removed it, run `jobboard login` as soon as the mode is off, because maintenance mode refuses that sign-in.
4. Tell the users that ticket numbers newer than the backup may now mean other tickets.

**New machine.** Create the default data folder of section 1, empty, and restore into it with the full path of the backup:

```bash
jobboard server restore <path of the backup>
```

`security.db` also comes from the backup here: do the steps above, which also start the instance. A backup does not hold `instance.json` or the `secrets` folder. The port is therefore 7744 again, and the GitHub App must be set again (section 4), which works only after the first start.

**Restore test.** Create another empty folder first, because a missing one fails with exit code 1. Restore into it, and do not start it:

```bash
mkdir <test folder>
jobboard server restore <path of the backup> --data-dir <test folder>
jobboard server status --data-dir <test folder>
```

The status shows the name, profile and epoch. Delete the folder afterwards: the copy has the same instance ID as the real instance.

Backups are on the same disk as the instance. Copy finished backup folders to other storage regularly.

## 4. Rotate the GitHub credential

The instance uses its own GitHub App. The same command sets and replaces the credential:

1. On GitHub, open the App's settings and generate a new private key. Keep the old key for now.
2. On the instance host:

   ```bash
   jobboard server github set-app --app-id <App ID> --installation-id <installation ID> --key-file <new key>.pem
   ```

   For an instance in another folder than the default one, add `--data-dir <folder>`. The instance must have been started once, or the command fails with exit code 2.

   All three flags are needed, also when only the key changes; the current IDs are in `instance.json` in the data folder. The instance may be running and uses the new key from its next call to GitHub, without a restart.
3. Delete the old key on GitHub. If it leaked, do this first; the instance just cannot call GitHub until step 2 is done.
4. Delete the downloaded `.pem` file. The instance keeps its own copy in `secrets/github-app.pem`.

The command checks the format of the key (exit code 13 when it is wrong), but **does not contact GitHub**, so it cannot tell whether GitHub accepts the key. No command does that yet. Linking a board to a repository, synchronising the status of pull requests and the GitHub gateway use the credential: when linking answers `github_unavailable`, or a pull request has the `last_error`, with "GitHub refuses the instance's GitHub App", GitHub rejected the credential, so check the key and both IDs and set them again. There is also no command that removes the credential; to end the access, uninstall the App on GitHub.

The App needs read access to repository metadata, pull requests, checks and commit statuses. When one is missing, the `last_error` of a pull request says "GitHub did not answer the whole question"; grant it in the App's settings and accept it for the installation.

Each change is in the security log: `jobboard security-log --event github.set_app` **(sign-in)**.

Importing GitHub Issues into a board also needs the App to have read access to issues. Without it the import answers `github_unavailable`; grant the permission in the App's settings and accept it for the installation.

## 5. Revoke a leaked token

What leaked decides the step:

| It starts with | It is | Do this |
| --- | --- | --- |
| `jbt_` | An API token of a human or an agent | Steps below |
| `jbe_` | An enrollment credential of a board | `jobboard enrollment list --board <KEY>` **(sign-in)**, then `jobboard enrollment revoke <credential-id> --board <KEY>` **(confirm)**. Agents that enrolled with it keep working, so check `jobboard account list --limit 200` for unknown ones and disable them; when it ends with `More accounts: next cursor <cursor>`, repeat it with `--cursor <cursor>`. |
| `-----BEGIN` | The GitHub App key | Section 4 |

**If you have the token itself**, it can revoke itself. This needs no sign-in or confirmation, so it is the fastest way.

1. Put the token in the environment without leaving it in the shell history. In Bash:

   ```bash
   read -rs JOBBOARD_TOKEN && export JOBBOARD_TOKEN
   ```

   In PowerShell 7: `$env:JOBBOARD_TOKEN = Read-Host -MaskInput`

2. Read `data.account` and `data.token_id`, and revoke that token:

   ```bash
   jobboard whoami --json
   jobboard token revoke <token_id>
   ```

3. Check that `jobboard whoami` now fails with exit code 8, and clear the variable: `unset JOBBOARD_TOKEN`, or in PowerShell `Remove-Item Env:JOBBOARD_TOKEN`.

If the machine does not know the instance yet, run `jobboard connect http://localhost:7744` first. In maintenance mode the revocation is refused; turn the mode off first.

**If you know only the account**, a human does it:

```bash
jobboard token list --account <name>                          # (confirm)
jobboard token revoke <token-id> --account <name>             # (confirm)
jobboard account disable <name> --reason "token leaked"       # (confirm) stops all its tokens at once
```

`jobboard logout` **(sign-in)** revokes the token that `jobboard login` stored on this machine.

**Afterwards:**

- Look at what the account did: `jobboard security-log --account <name> --since 2026-06-01` **(sign-in)**, and `jobboard history <ticket>` for a ticket. `--since` takes a date, which means midnight UTC, or an RFC 3339 time such as `2026-06-01T14:30:00Z`.
- A claim of the account stays until it goes stale. To free the ticket at once: `jobboard release <ticket>` **(sign-in)**.
- An agent has one token, made when it enrolled. To let its worktree work again, run `jobboard doctor --fix` there, in a terminal; it enrolls a new account.
- A restore does not bring a revoked token back, except when `security.db` was moved out or the data folder is new (section 3).

## 6. Many stale claims after an outage

Usually there is nothing to do. Time does not count while the instance is down, and after a start no claim goes stale during the grace period. It lasts as long as the setting `grace_period_ms` (default: the stale timeout of the instance, 30 minutes) said at the start; a later change applies from the next start or the next end of maintenance mode. Heartbeat helpers that still run reconnect by themselves in that time.

**If the agents' machines need longer**, keep the timers stopped. Turn maintenance mode on before the start, or within the grace period after it:

```bash
jobboard server maintenance on
jobboard instance start
```

Heartbeats still arrive in maintenance mode, but no agent can write or claim. When the machines are back:

```bash
jobboard server maintenance off
```

This starts a new grace period, as long as `grace_period_ms` says now.

**If claims went stale already**, their tickets are back in Ready with the attention flag, or in Backlog if their approval had been dropped.

1. List them, one board at a time (`--limit` goes up to 200):

   ```bash
   jobboard ticket list --board <KEY> --flagged              # (sign-in)
   jobboard ticket show <ticket>                             # (sign-in) the reason and the previous holder
   ```

   `curl http://localhost:7744/metrics` on the host needs no sign-in; `jobboard_stale_claims_last_hour` is the number for the whole instance since its start.

2. By default agents may take these tickets: `claim-next` offers them, and the new claim clears the flag and tells the agent about the handoff. An agent that wants to continue its own ticket claims it again with `jobboard claim <ticket>`.

3. To let a human look first, stop agents from taking flagged tickets, and allow it again afterwards:

   ```bash
   jobboard settings set allow_agent_stale_takeover false    # (confirm) add --board <KEY> for one board
   jobboard settings set allow_agent_stale_takeover true     # (confirm)
   ```

4. To clear one flag, claim the ticket as a human and release it; moving the ticket keeps the flag. There is no command that clears several at once.

   ```bash
   jobboard claim <ticket>                                   # (sign-in)
   jobboard release <ticket>                                 # (sign-in) to Ready; --to backlog for Backlog
   ```

Claims of humans never go stale. Accounts of agents that do not come back are disabled after 14 days without a call; `jobboard account cleanup --preview` **(sign-in)** lists those that are due.

## 7. Maintenance mode and upgrades

In maintenance mode the instance refuses every change (exit code 21) and pauses all timers. Reading and heartbeats still work. The switch works on a running and on a stopped instance, and stays on across restarts:

```bash
jobboard server maintenance on
jobboard server maintenance off
```

`jobboard server status` shows it. For short work that needs no stop, that is all.

**Upgrade.** Take the backup before you turn the mode on, because in maintenance mode a backup is refused.

1. Stop the instance: `jobboard instance stop`
2. Take a backup: `jobboard server backup`. A stopped instance needs no sign-in for this; a running one does **(confirm)**.
3. Turn the mode on: `jobboard server maintenance on`
4. Copy the current `jobboard` program to another folder and keep it, for the way back: `jobboard upgrade` keeps no old version. Then run `jobboard upgrade`, which checks the latest release and puts it in the place of the program. Check it with `jobboard version`.

   Do it by hand when there is no published release (exit code 2) or the program is a development build (exit code 5): rename the old program and put the new one in its place. If its path changed and the instance starts at sign-in, run `jobboard instance enable` again; it also starts the instance. On Windows, heartbeat helpers and an open terminal UI run from the same file, so overwriting it instead of renaming it can fail until they have ended.
5. Start the instance: `jobboard instance start`. If the new version changes the stores, it first takes a `pre_upgrade` backup by itself.
6. Check: `jobboard server status` and `jobboard ping`.
7. Turn the mode off: `jobboard server maintenance off`. A grace period starts, as in section 6.

Between steps 4 and 5 the other host commands can fail with "database schema is older than this jobboard version". Start the instance.

**Back to the old version.** The old program refuses upgraded stores ("this jobboard knows only up to …").

1. Stop the instance and put the copy of the old program back in its place. Do not run `jobboard upgrade` there: it would install the new version again.
2. Restore the `pre_upgrade` backup, or the one of step 2 (section 3).
3. If the message names the *security* database, move `security.db`, `security.db-wal` and `security.db-shm` out of the data folder and restore again. The security log, revocations, disabled and enabled accounts and number marks then all come from the backup: follow "When `security.db` comes from the backup" in section 3 instead of step 4. Repeat every later revocation and every later `jobboard account disable` **(confirm)**. With the `pre_upgrade` backup, only what happened after the upgrade is affected.
4. Start the instance and run `jobboard server maintenance off`: a `pre_upgrade` backup has the mode still on.

## 8. Recovery code for a human

For a human who lost all passkeys when no other human can help, typical for Solo. Make sure that you are talking to the owner of the account: whoever has the code can sign in as them.

1. On the instance host, with the instance running or stopped:

   ```bash
   jobboard server recovery-code <account>
   ```

   It prints the code and a link to the page for the new passkey. The code is shown once, works once and expires after 24 hours.
2. If maintenance mode is on, turn it off before the owner opens the link: the code can be issued in maintenance mode, but not used.
3. Give the link to the owner over a private channel. They open it on the instance host, because a Solo instance answers only there, and register a new passkey. Their old passkeys are revoked unless they choose to keep them.

It is refused with exit code 2 for an unknown account, 12 for an agent and 5 for a disabled human. Every code is recorded in the security log as `recovery.issue` and `recovery.use`.
