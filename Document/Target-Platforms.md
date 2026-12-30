# Giraffe.JobBoard — Target Platforms

> **Status:** Decided.
> **Related:** [Design.md](Design.md) · [Tech-Stack.md](Tech-Stack.md) · [Architecture.md](Architecture.md) · [Database-Design.md](Database-Design.md)

Giraffe.JobBoard targets **Windows, macOS and Linux**. On every platform it is one signed `jobboard` program, installed per user without admin rights, with nothing else to install apart from Git. The one exception is installing a Team instance as a system service, which needs admin rights on the host.

**Tier 1:** the full test suite runs before every release, and on every change for the platforms in the pull-request matrix (§5); bugs block a release. **Tier 2:** built and smoke-tested with every release.

---

## 1. Operating systems

| Platform                                   | x64        | arm64      |
| ------------------------------------------ | ---------- | ---------- |
| Windows 11                                 | **Tier 1** | Tier 2     |
| Windows Server 2022, 2025 (Team host)      | **Tier 1** | —          |
| macOS 14 Sonoma and later                  | Tier 2     | **Tier 1** |
| Ubuntu LTS (two latest), Debian stable     | **Tier 1** | **Tier 1** |
| RHEL 9+ and compatibles, Fedora, other distributions (static binary) | Tier 2 | Tier 2 |

Windows 10 and older, and 32-bit systems, are not supported. WSL 2 uses the Linux package.

## 2. Per-platform details

| Concern                  | Windows                                        | macOS                                              | Linux                                           |
| ------------------------ | ---------------------------------------------- | -------------------------------------------------- | ----------------------------------------------- |
| Program                  | `%LOCALAPPDATA%\Programs\jobboard\jobboard.exe` | `~/.local/bin/jobboard`                           | `~/.local/bin/jobboard`                         |
| User configuration       | `%APPDATA%\jobboard\`                          | `~/Library/Application Support/jobboard/`          | `~/.config/jobboard/` (XDG)                     |
| Credentials              | Windows Credential Manager                     | macOS Keychain                                     | Secret Service; `0600` file on headless machines |
| Solo instance data       | `%LOCALAPPDATA%\jobboard\instances\`           | `~/Library/Application Support/jobboard/instances/` | `~/.local/share/jobboard/instances/`           |
| Solo start at sign-in    | Per-user Scheduled Task (`schtasks`)           | LaunchAgent in `~/Library/LaunchAgents/`          | systemd user unit in `~/.config/systemd/user/`  |
| Team service             | Windows Service, data in `%ProgramData%\jobboard\` | launchd LaunchDaemon, data in `/Library/Application Support/jobboard/` | systemd service (own user, hardened), data in `/var/lib/jobboard/` |
| Agent scripts            | PowerShell (5.1 and 7+)                        | POSIX `sh`                                         | POSIX `sh`                                      |
| Terminals (Tier 1)       | Windows Terminal, PowerShell                   | Terminal, iTerm2                                   | Common terminals, tmux, SSH                     |
| Code signing             | Authenticode                                   | Developer ID + notarization                        | cosign signature                                |
| Later install channels   | winget, Scoop                                  | Homebrew                                           | `.deb`, `.rpm`                                  |

On Linux, a set and absolute `XDG_CONFIG_HOME` or `XDG_DATA_HOME` replaces `~/.config` or `~/.local/share`. When the `JOBBOARD_HOME` environment variable is set (for tests and portable use), every location lives under it instead: user configuration in `$JOBBOARD_HOME`, Solo instance data in `$JOBBOARD_HOME/instances/`, the program at `$JOBBOARD_HOME/bin/jobboard` (`jobboard.exe` on Windows) and Team service data in `$JOBBOARD_HOME/team/`. Credentials stay in the credential store of the operating system. One package, `internal/platform/paths`, resolves all of these.

Repositories set up by `jobboard init` contain both PowerShell and POSIX scripts, so the same repository works on every platform.

On Linux, when no Secret Service answers on the session bus (headless machines, SSH sessions without a desktop), clients keep their credentials in `~/.config/jobboard/credentials.json` (under `$XDG_CONFIG_HOME` when set), written with mode `0600` in a `0700` folder (an existing folder is tightened to `0700`). A symlink, a file owned by another user or a file whose mode allows group or other access is refused, never read. Parallel clients share the file through a lock on `credentials.json.lock`. The client prints a notice the first time it creates that file.

## 3. Web UI browsers

Tier 1: the two latest versions of **Edge, Chrome, Firefox and Safari**. Keyboard- and screen-reader-accessible, from 1280 px wide.

The Playwright tests cover Chromium in every pull request, and Firefox and WebKit with `ci.sh --e2e-all` before a release ([Tech-Stack.md](Tech-Stack.md) §4).

## 4. Resource targets

| Measure                        | Target            |
| ------------------------------ | ----------------- |
| Download (compressed)          | < 15 MB           |
| CLI start before network       | < 50 ms           |
| Solo instance idle memory      | < 50 MB           |
| Heartbeat helper memory        | < 15 MB           |
| Minimum Solo machine           | 2 cores, 2 GB RAM |

## 5. CI and releases

- Every pull request runs the local CI script `Project/JobBoard/ci.sh` on the developer's OS: the full test suite, the web UI tests in Chromium, lint, vulnerability check, and a build of all release targets. It posts a `ci/local` commit status, which the merge gate requires.
- GitHub Actions is not used. `ci.sh` tests only the OS it runs on; for the other targets it checks that they build.
- Before every release, `ci.sh --e2e-all` is run by hand on each other Tier 1 platform for which a machine or VM is available (Windows x64 and Windows Server, macOS arm64, Linux x64 and arm64). The release notes name the Tier 1 platforms that were not tested.
- Releases are built, signed and uploaded by `Project/JobBoard/release.sh` on the maintainer's machine, as [Releasing.md](Releasing.md) describes.
- Each release contains `jobboard_<version>_<os>_<arch>` archives for `windows`, `darwin` and `linux` on `amd64` and `arm64`, each with the program, `LICENSE` and `THIRD-PARTY-NOTICES.txt`, plus `SHA256SUMS`, their signature, an SBOM, `install.ps1` and `install.sh`.
