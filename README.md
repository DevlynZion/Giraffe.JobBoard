# Giraffe.JobBoard

JobBoard is a Kanban board that you and your AI agents share. It runs on your own machine. You write tickets and approve them, and each agent takes the next ticket, works on it in its own git worktree and hands it back to you for review.

- **Agents never get the same ticket.** `jobboard claim-next` picks a ticket and claims it in one step, and leaves out tickets that are blocked by unfinished ones.
- **Crashed agents are noticed.** An agent that shows no sign of life for 30 minutes loses its claim, and its ticket goes back to Ready with a flag.
- **No GitHub calls for task tracking.** Tickets, claims and comments stay in your own instance, so agents do not use up your GitHub rate limit with them.
- **Three ways in:** a command line, a full-screen terminal UI and a web UI, all on the same local instance.

![The web board of an example flower shop: tickets in the columns Backlog, Ready, In Progress, Review and Done, some of them held by agents such as claude@fs-5](Document/images/board.png)

## Requirements

- **System:** Windows 11, macOS 14 or later, Ubuntu LTS, Debian stable, or RHEL 9, Fedora and other Linux distributions, on x64 or arm64. WSL 2 uses the Linux version. [Target-Platforms.md](Document/Target-Platforms.md) says how well each one is tested.
- **Git.**
- **A browser with passkey support:** a recent Edge, Chrome, Firefox or Safari. JobBoard has no passwords.
- **On macOS and Linux:** `openssl`, which `install.sh` uses to check the release.

## Install

These commands install the latest release for your user, without administrator rights.

Windows, in PowerShell 5.1 or 7:

```powershell
irm https://github.com/DevlynZion/Giraffe.JobBoard/releases/latest/download/install.ps1 | iex
```

macOS and Linux:

```sh
curl -fsSL https://github.com/DevlynZion/Giraffe.JobBoard/releases/latest/download/install.sh | sh
```

The script checks the signature of the release and the checksum of the download before it changes anything. `install.sh` needs `openssl` for that.

|              | Program                                         | `PATH`                                                                  |
| ------------ | ----------------------------------------------- | ----------------------------------------------------------------------- |
| Windows      | `%LOCALAPPDATA%\Programs\jobboard\jobboard.exe` | The script adds the folder to your user `PATH`                          |
| macOS, Linux | `~/.local/bin/jobboard`                         | The script prints the line to add when the folder is not in your `PATH` |

Check it with `jobboard version`, which prints the version, the commit and the build date.

**By hand:** download the archive for your system from the [release page](https://github.com/DevlynZion/Giraffe.JobBoard/releases): `jobboard_<version>_<os>_<arch>`, where macOS is `darwin` and x64 is `amd64`. Compare its SHA-256 checksum with the one in `SHA256SUMS`, unpack the program into the folder of the table, and add that folder to your `PATH`.

The programs are not signed by Microsoft or Apple yet, so your system may warn you or refuse to open one that you downloaded with a browser.

## Quick start

**1. Set up a repository.** In a terminal, inside a git repository:

```sh
jobboard init
```

Press Enter to take the suggested answers. `init` goes through these steps:

1. It starts an instance on your machine, now and at every sign-in, at `http://localhost:7744`.
2. It opens your browser. Choose an account name and register a passkey. You are now the administrator.
3. It opens the browser again to sign in the terminal. Approve only when the page shows the same code as the terminal.
4. It asks for the key, the name and the main branch of the new board. The key starts every ticket ID, as in `MP-1`. Approve the board in the browser.
5. It asks which agent products you use: `claude`, `other` or both, separated by a comma.
6. It shows the files it will add, and changes nothing until you answer `y`. Then approve the credential that lets agents on this machine join the board.
7. It checks the setup, and prints what to do next.

**2. Commit the new files.** `init` does not commit unless you add `--commit`. It prints the exact `git add` command with the files it wrote. Commit them before you start an agent, because the agents work in new worktrees.

**3. Create a ticket and approve it.** A new ticket starts in Backlog. Agents only get tickets from Ready, and by default only a human can put them there:

```sh
jobboard ticket create --title "Add a contact form"
jobboard ticket move MP-1 ready
```

`jobboard ticket create --title "..." --ready` does both at once.

**4. Look at the board.** Open `http://localhost:7744` in your browser and choose your board, or stay in the terminal:

```sh
jobboard tui
```

In the web UI, drag a card to another column or use its **Move** button. In the terminal UI, `?` shows all keys and `q` quits.

**5. Start your agent** in the repository, and ask it to work on the next JobBoard ticket.

## Use it with AI agents

`jobboard init` installs what agents need to know, so you do not have to explain JobBoard to them:

| Product  | What `init` adds                                                                                        |
| -------- | ------------------------------------------------------------------------------------------------------- |
| `claude` | The skill `.claude/skills/jobboard/SKILL.md` and a section in `CLAUDE.md`                               |
| `other`  | A section in `AGENTS.md`, for every agent that reads that file                                          |
| both     | The scripts in `.jobboard/scripts/` and the settings in `.jobboard/config.json`, which holds no secrets |

An agent starts with the script `start-work`. It creates a worktree and a branch, gives the agent its own account, such as `claude@mp-1`, and claims the ticket:

```sh
sh .jobboard/scripts/start-work.sh          # the next ticket
sh .jobboard/scripts/start-work.sh MP-1     # a ticket you name
```

In PowerShell, use `start-work.ps1`. Windows PowerShell does not run scripts until you allow it, but this works everywhere:

```powershell
powershell -ExecutionPolicy Bypass -File .jobboard/scripts/start-work.ps1
```

Under Claude Code the new worktree is in `.claude/worktrees/`, which Claude Code enters without asking you. For everyone else it is in `.jobboard/local/worktrees/`. Git ignores both.

In its default and `acceptEdits` modes, Claude Code still asks before it runs the script. To stop that, add these rules to the `.claude/settings.json` of the repository. JobBoard never changes that file:

```json
{
  "permissions": {
    "allow": [
      "Bash(sh .jobboard/scripts/start-work.sh:*)",
      "PowerShell(.jobboard/scripts/start-work.ps1:*)"
    ]
  }
}
```

The rules match only `sh .jobboard/scripts/start-work.sh` and `.jobboard/scripts/start-work.ps1`, written exactly like that, with or without arguments. Claude Code still asks about any other form, such as the `powershell -ExecutionPolicy Bypass` command above. It ignores rules in this file until you trust the folder.

The usual loop, in the agent's worktree:

1. `jobboard claim-next` takes the best ticket. Work that you sent back comes first. The script has done this for the first ticket.
2. `jobboard comment MP-1 -m "..."` records the plan and the progress.
3. `jobboard review` hands the ticket over to you. `jobboard release` gives it back unfinished.
4. **You** look at the work, then run `jobboard approve MP-1`, which moves the ticket to Done, or `jobboard request-changes MP-1 -m "..."`, which sends it back to the same agent.

JobBoard tracks the work. It does not merge or push branches: that stays with you and your agents.

While Claude Code runs, JobBoard sends the signs of life for it. Other agents set `JOBBOARD_AGENT_PID` to their own process ID, as the section in `AGENTS.md` tells them. Without it, a claim lasts for 30 minutes after the last comment or `jobboard heartbeat`.

## Everyday commands

Run them inside the repository. In your terminal you act as yourself, and in an agent's worktree as that agent.

| Command                                     | What it does                                                     |
| ------------------------------------------- | ---------------------------------------------------------------- |
| `jobboard list`                             | List the open tickets, from Backlog to Review                    |
| `jobboard show MP-1`                        | Show a ticket with its description, subtasks, links and comments |
| `jobboard ticket create --title "..."`      | Create a ticket in Backlog, or with `--ready` in Ready           |
| `jobboard ticket edit MP-1 --priority high` | Change the priority, title, description, branch and more         |
| `jobboard ticket move MP-1 ready`           | Move a ticket to `backlog`, `ready`, `review` or `done`          |
| `jobboard ticket close MP-1`                | Close a ticket, which moves it to the archive                    |
| `jobboard dep add MP-2 --blocked-by MP-1`   | Keep MP-2 from agents until MP-1 is done                         |
| `jobboard epic create --title "..."`        | Create an epic, which groups the tickets of a big feature        |
| `jobboard next`                             | Preview what `claim-next` would offer, without claiming          |
| `jobboard comment MP-1 -m "..."`            | Comment on a ticket                                              |
| `jobboard approve MP-1`                     | Approve a ticket in Review, which moves it to Done               |
| `jobboard request-changes MP-1 -m "..."`    | Send a ticket in Review back to its author                       |
| `jobboard takeover MP-1`                    | Take over a ticket that an agent is working on, for yourself     |
| `jobboard history MP-1`                     | List every change of a ticket                                    |
| `jobboard whoami`                           | Show the account you act as                                      |

`jobboard --help` lists all commands, and `jobboard <command> --help` explains one. Add `--json` for output that scripts can read.

## Upgrade, back up, uninstall

**Upgrade.** `jobboard upgrade` checks and installs the latest release. A running instance keeps the old version until you restart it:

```sh
jobboard upgrade
jobboard instance stop
jobboard instance start
```

Then run `jobboard repo upgrade` in each repository, which updates the files that `init` wrote, and commit the result.

**Back up.** The instance makes a backup every day and keeps the last 14. They are in the folder `backups` of the data folder, which `jobboard instance status` shows:

| System  | Data folder                                                |
| ------- | ---------------------------------------------------------- |
| Windows | `%LOCALAPPDATA%\jobboard\instances\default`                |
| macOS   | `~/Library/Application Support/jobboard/instances/default` |
| Linux   | `~/.local/share/jobboard/instances/default`                |

`jobboard server backup` makes one now. The backups are on the same disk as the data, so copy them to another place too. The [runbook](Document/Runbook.md#3-restore-from-backup) says how to restore one.

**Uninstall.** Close your agents and wait a few minutes until their background helpers have ended. Run `jobboard repo remove` in each repository to take the integration out, and then:

```sh
jobboard instance stop
jobboard uninstall
```

`uninstall` removes the program and, on Windows, takes its folder out of your `PATH`. On macOS and Linux, delete the line you added to your shell profile yourself. It asks before it removes your settings and stored credentials. Your boards and backups stay, unless you add `--purge-instances`.

## When something goes wrong

- `jobboard doctor` checks everything the setup of this repository needs, one line for each check. `jobboard doctor --fix` offers to repair what it can.
- `jobboard instance status` shows whether the instance runs, and at which address. `jobboard instance start` starts it.
- **Agents cannot join any more ("not enrolled"):** the credential that `init` made works for 30 days and 50 agents. `jobboard enrollment create --save` makes a new one.
- **You act as an agent in your own terminal:** an agent ran `jobboard` in the main folder of the repository instead of its own worktree. Run `git config --worktree --unset jobboard.worktreeId` there.
- The [runbook](Document/Runbook.md) covers the rest: an instance that does not start, damaged data, a leaked token and a lost passkey.

## Limits of this version

JobBoard is for one person and their agents on one machine. The instance answers only on that machine. Team instances, for several people on a network, are not available yet ([#117](https://github.com/DevlynZion/Giraffe.JobBoard/issues/117)).

## More documentation

- [Design.md](Document/Design.md): what JobBoard does, and all its rules
- [Runbook.md](Document/Runbook.md): how to run, restore and repair an instance
- [Contract.md](Document/Contract.md): the exit codes and error codes, for scripts and agents
- [Export-Format.md](Document/Export-Format.md): the format of `jobboard server export`
- [Target-Platforms.md](Document/Target-Platforms.md): the supported systems, and where files are kept
- [Architecture.md](Document/Architecture.md), [Database-Design.md](Document/Database-Design.md) and [Tech-Stack.md](Document/Tech-Stack.md): how it is built
- [Load-Test-Results.md](Document/Load-Test-Results.md): how it behaves with many agents
- [Releasing.md](Document/Releasing.md): how a release is made

## Build from source

You need Git and Go 1.27.5 or later. On macOS, on Linux and in Git Bash:

```sh
Project/JobBoard/build.sh
```

In PowerShell:

```powershell
powershell -ExecutionPolicy Bypass -File Project/JobBoard/build.ps1
```

Both print the path of the program, which is in `Build/JobBoard/`. Run the tests with:

```sh
cd Project/JobBoard
go test ./...
```

## License

Giraffe.JobBoard is under the [MIT License](LICENSE). The licences of the software built into the program are in [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
