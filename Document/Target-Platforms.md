# Giraffe.JobBoard — Target Platforms

> **Status:** Draft.
> **Audience:** AI agents and humans who build, test and release Giraffe.JobBoard, and users who want to know whether it runs on their machine.
> **Related:** [Design.md](Design.md) (what the product does) · [Tech-Stack.md](Tech-Stack.md) (how it is built).

---

## 1. Summary

Giraffe.JobBoard targets **Windows** and **Linux**, on **x64** and **arm64** processors.

The aim is for the program to work for a wide range of people, to be lightweight and to be easy to trust. On every platform this means:

- **One file.** A single `jobboard` program with nothing else to install apart from Git (Design §14.1).
- **No administrator rights** for a normal (Solo) install.
- **No runtime to install** (no .NET, Java, Node.js or Python).
- **Signed and checksummed** downloads that the installer verifies.
- **The same behaviour everywhere.** All business rules are enforced by the instance, so every platform behaves the same way.

> **Scope note.** Design.md §12 lists Windows, macOS and Linux for portability. **macOS is not a target for the first release.** The code should stay portable (no Windows-only or Linux-only logic outside the platform layer, §8) so macOS can be added later without redesign. Design.md §12 and §14.1 should be updated to match once this document is accepted.

---

## 2. Support tiers

| Tier       | Meaning                                                                                                  |
| ---------- | -------------------------------------------------------------------------------------------------------- |
| **Tier 1** | Built and fully tested in CI on every change. Released with every version. Bugs block a release.        |
| **Tier 2** | Built and released with every version. Smoke-tested (starts, `doctor` passes) but not fully tested in CI. Bugs are fixed on a best-effort basis. |
| **Not supported** | No release package. May work if built from source, but is not tested.                            |

---

## 3. Windows

### 3.1 Versions and processors

| Platform                                        | x64        | arm64      | Profiles      |
| ----------------------------------------------- | ---------- | ---------- | ------------- |
| Windows 11 (supported releases)                 | **Tier 1** | **Tier 2** | Solo, Team    |
| Windows 10 22H2                                 | Tier 2     | —          | Solo, Team    |
| Windows Server 2022, 2025                       | **Tier 1** | —          | Team host     |
| Windows Server 2019                             | Tier 2     | —          | Team host     |
| Windows 32-bit (x86), Windows 8.1 and older     | Not supported | —       | —             |

Windows 10 reached the end of mainstream support in October 2025, so it is Tier 2: it keeps working while the toolchain supports it, but it is not a testing priority.

### 3.2 Shells and terminals

| Environment                           | Support                                                                    |
| ------------------------------------- | -------------------------------------------------------------------------- |
| Windows Terminal                      | **Tier 1**, full colour and terminal UI                                    |
| PowerShell 7+                         | **Tier 1**, CLI and agent scripts                                          |
| Windows PowerShell 5.1                | **Tier 1** for the installer and agent scripts (it is on every Windows machine) |
| Command Prompt (`cmd.exe`)            | Tier 2, CLI works; terminal UI uses reduced colours where needed           |
| Git Bash                              | Tier 2, CLI and the POSIX agent scripts                                    |
| VS Code / JetBrains integrated terminal | Tier 2                                                                   |

Agent integration scripts (Design §14.5) are provided as **PowerShell** (`.ps1`) on Windows. They must work in both Windows PowerShell 5.1 and PowerShell 7.

### 3.3 WSL

**WSL 2** counts as Linux: use the Linux package inside WSL. A Windows client can connect to an instance running inside WSL (and the other way round) through the loopback address, which WSL 2 forwards by default.

### 3.4 Install locations (per user, no admin rights)

| Item                         | Location                                                          |
| ---------------------------- | ----------------------------------------------------------------- |
| Program                      | `%LOCALAPPDATA%\Programs\jobboard\jobboard.exe`, added to the user `PATH` |
| User configuration           | `%APPDATA%\jobboard\`                                             |
| Credentials (tokens)         | **Windows Credential Manager**                                    |
| Solo instance data and backups | `%LOCALAPPDATA%\jobboard\instances\<name>\`                     |
| Team instance data           | `%ProgramData%\jobboard\` (system service, administrator install) |

### 3.5 Running in the background

| Need                               | Mechanism                                                                    |
| ---------------------------------- | ---------------------------------------------------------------------------- |
| Solo instance started at sign-in   | A per-user **Scheduled Task** at log-on (no admin rights)                    |
| Team instance                      | A **Windows Service** installed by `jobboard server install` (admin rights)  |
| Heartbeat helper                   | A background process started by the client; no console window shown         |

### 3.6 Windows-specific trust requirements

- `jobboard.exe` is **Authenticode-signed**, so SmartScreen and antivirus products recognise the publisher and do not block or warn on a normal install (see [Tech-Stack.md](Tech-Stack.md) §9).
- The install command is a short, readable PowerShell script that verifies the checksum and signature before installing. It never asks for administrator rights for a Solo install.
- File paths: long paths (over 260 characters) and paths with spaces or non-English characters must work. Line endings in files written to repositories follow the repository's Git settings.
- Planned extra channels after the first release: **winget** and **Scoop**.

---

## 4. Linux

### 4.1 Distributions and processors

The release is a **statically linked binary** that does not depend on the system's C library version, so it runs on any reasonably recent distribution. The distributions below are the ones that are tested.

| Distribution                                    | x64        | arm64      | Profiles      |
| ----------------------------------------------- | ---------- | ---------- | ------------- |
| Ubuntu LTS (two most recent, e.g. 24.04, 26.04) | **Tier 1** | **Tier 1** | Solo, Team    |
| Debian stable (12, 13)                          | **Tier 1** | Tier 2     | Solo, Team    |
| Red Hat Enterprise Linux 9, 10 and compatibles (Rocky, AlmaLinux) | Tier 2 | Tier 2 | Team host |
| Fedora (current release)                        | Tier 2     | Tier 2     | Solo, Team    |
| Arch Linux, openSUSE, Linux Mint and others     | Tier 2 (static binary works; not tested) | Tier 2 | Solo, Team |
| Alpine Linux (musl)                             | Tier 2     | Tier 2     | Team host, containers |
| Raspberry Pi OS 64-bit                          | —          | Tier 2     | Solo, small Team |
| 32-bit Linux (x86, armv7)                       | Not supported | —       | —             |

Minimum kernel: Linux 4.18 or later (the minimum of the Go toolchain is lower; this is the oldest tested).

### 4.2 Shells and terminals

| Environment                                   | Support                                         |
| --------------------------------------------- | ----------------------------------------------- |
| bash, zsh                                     | **Tier 1**, CLI and agent scripts               |
| fish, other POSIX shells (`sh`, `dash`)       | Tier 2, agent scripts are written in POSIX `sh` |
| Common terminals (GNOME Terminal, Konsole, Alacritty, kitty, tmux, screen, SSH sessions) | **Tier 1** for the terminal UI |

Agent integration scripts (Design §14.5) are provided as **POSIX shell** (`.sh`) scripts and must not depend on bash-only features.

### 4.3 Install locations (per user, no root)

Locations follow the **XDG Base Directory** convention.

| Item                         | Location                                                              |
| ---------------------------- | --------------------------------------------------------------------- |
| Program                      | `~/.local/bin/jobboard` (added to `PATH` if missing)                  |
| User configuration           | `$XDG_CONFIG_HOME/jobboard/` (default `~/.config/jobboard/`)          |
| Credentials (tokens)         | **Secret Service** (GNOME Keyring, KWallet). On headless machines without it: a file readable only by the user (mode `0600`), with a notice from `jobboard doctor` |
| Solo instance data and backups | `$XDG_DATA_HOME/jobboard/instances/<name>/` (default `~/.local/share/jobboard/…`) |
| Team instance data           | `/var/lib/jobboard/`, configuration in `/etc/jobboard/`               |

### 4.4 Running in the background

| Need                               | Mechanism                                                                    |
| ---------------------------------- | ---------------------------------------------------------------------------- |
| Solo instance started at sign-in   | A **systemd user service** (`systemctl --user`); no root needed              |
| Team instance                      | A **systemd system service** with its own unprivileged `jobboard` user and hardening options (`ProtectSystem`, `NoNewPrivileges`, etc.), installed by `jobboard server install` |
| Systems without systemd            | `jobboard server start` runs in the foreground so any service manager (OpenRC, runit, a container) can supervise it |
| Containers                         | An official container image for Team hosts, offered in addition to the binary |

### 4.5 Linux-specific trust requirements

- The install command is a short, readable POSIX shell script that verifies the checksum and signature before installing. It never asks for `sudo` for a Solo install.
- The binary is static, so the same file runs on every listed distribution.
- Planned extra channels after the first release: `.deb` and `.rpm` packages and a signed APT/DNF repository.

---

## 5. Web UI: browsers

The web UI runs in the browser of any machine that can reach the instance, including machines that are not themselves a target platform (for example a Mac or a tablet viewing a Team instance).

| Browser                                         | Support                            |
| ----------------------------------------------- | ---------------------------------- |
| Microsoft Edge, Google Chrome, Mozilla Firefox — the two latest stable versions | **Tier 1** |
| Safari — the two latest versions                | Tier 2                             |
| Firefox ESR                                     | Tier 2                             |
| Internet Explorer, legacy Edge                  | Not supported                      |

The web UI must be usable with a keyboard only and with a screen reader, and work at widths from a small laptop (1280 px) upwards. Phone-sized layouts are not a first-release goal.

---

## 6. Mixed environments

A Team instance is shared across machines, so mixed setups must work:

- Windows and Linux clients connected to the same instance, on any combination of Tier 1 platforms.
- A Team instance on Linux with Windows clients, and the other way round.
- Repositories cloned on both Windows and Linux: files written by `jobboard init` (Design §14.5) include **both** the PowerShell and the POSIX shell scripts, so the same committed repository works on both.
- Paths, worktree IDs and repository configuration in `.jobboard/` use forward slashes and contain no platform-specific absolute paths.

---

## 7. Resource expectations

These are targets for a typical install, to keep the program lightweight. They are checked in CI on Tier 1 platforms.

| Measure                                        | Target                         |
| ---------------------------------------------- | ------------------------------ |
| Download size (compressed)                     | Under 15 MB                    |
| Installed size                                 | Under 40 MB                    |
| CLI command start time                         | Under 50 ms before network     |
| Solo instance, idle memory                     | Under 50 MB                    |
| Heartbeat helper, memory                       | Under 15 MB per process        |
| Disk for a Solo instance (typical, with 14 backups) | Under 500 MB              |
| Minimum machine for a Solo instance            | 2 CPU cores, 2 GB RAM          |
| Team host for the capacity targets (Design §12) | Stated with the load-test results before the first release |

---

## 8. Building for portability

Rules for contributors, so the product stays the same on every platform:

1. **One codebase.** Platform-specific code (credential storage, service install, background start, file locations) lives only in a small platform layer with one implementation per OS.
2. **Cross-compiled releases.** Every platform is built in CI from the same source. Prefer dependencies that need no C compiler, so cross-compiling stays simple and builds stay reproducible (see [Tech-Stack.md](Tech-Stack.md) §4 and §9).
3. **Paths:** always use the language's path functions; never hard-code `/` or `\` separators in file-system paths.
4. **Text:** files are read and written as UTF-8; terminal output handles Windows and Unix line endings.
5. **CI matrix:** every pull request runs the full test suite on **Windows (x64)** and **Linux (x64)** runners, and builds all release targets. Release candidates also run on **Linux arm64** and smoke-test the Tier 2 targets.

---

## 9. Release packages

Every release on GitHub contains:

| File                                         | Platform                 |
| -------------------------------------------- | ------------------------ |
| `jobboard_<version>_windows_amd64.zip`       | Windows x64              |
| `jobboard_<version>_windows_arm64.zip`       | Windows arm64            |
| `jobboard_<version>_linux_amd64.tar.gz`      | Linux x64                |
| `jobboard_<version>_linux_arm64.tar.gz`      | Linux arm64              |
| `SHA256SUMS`, signatures, SBOM, build provenance | All                  |
| `install.ps1`, `install.sh`                  | Windows, Linux installers |
