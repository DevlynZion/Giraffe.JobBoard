# Giraffe.JobBoard
Giraffe.JobBoard: a self-hosted Kanban board for humans and AI agents, with CLI, terminal and web UIs, and no GitHub rate limits.

## Install

These commands install the latest release for your user, without administrator rights. They work once the releases of this project are public.

Windows, in PowerShell 5.1 or 7:

```powershell
irm https://github.com/DevlynZion/Giraffe.JobBoard/releases/latest/download/install.ps1 | iex
```

macOS and Linux:

```sh
curl -fsSL https://github.com/DevlynZion/Giraffe.JobBoard/releases/latest/download/install.sh | sh
```

The script checks the signature of the release and the checksum of the download before it changes anything. `install.sh` needs `openssl` for that.

| | Program | `PATH` |
| --- | --- | --- |
| Windows | `%LOCALAPPDATA%\Programs\jobboard\jobboard.exe` | The script adds the folder to your user `PATH` |
| macOS, Linux | `~/.local/bin/jobboard` | The script prints the line to add when the folder is not in your `PATH` |

Then run `jobboard init` inside a repository.

`jobboard upgrade` installs a newer release. `jobboard uninstall` removes the program and, on Windows, takes its folder out of your `PATH`. On macOS and Linux, delete the line you added to your shell profile yourself.

## License

Giraffe.JobBoard is under the [MIT License](LICENSE). The licences of the software built into the program are in [THIRD-PARTY-NOTICES.txt](THIRD-PARTY-NOTICES.txt).
