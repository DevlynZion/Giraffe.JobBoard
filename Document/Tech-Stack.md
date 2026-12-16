# Giraffe.JobBoard — Tech Stack

> **Status:** Proposed. Each decision below lists options and a recommendation. Nothing is final until the **Decision** line of a section is filled in.
> **Audience:** The project owner (to choose), then AI agents and humans who will build Giraffe.JobBoard.
> **Related:** [Design.md](Design.md) (what the product does) · [Target-Platforms.md](Target-Platforms.md) (where it runs).

---

## 1. What the tech stack must deliver

These requirements come from [Design.md](Design.md) and from the project's aim: **used by a wide range of people, lightweight, and easy to trust.**

| #   | Requirement                                                                                                     | Source           |
| --- | --------------------------------------------------------------------------------------------------------------- | ---------------- |
| R1  | **One program.** A single `jobboard` file contains the CLI, terminal UI, web UI server, instance and heartbeat helper. Nothing to install except Git. | Design §14.1     |
| R2  | **No runtime to install.** No .NET, Java, Node.js or Python runtime required on the user's machine.            | Lightweight aim  |
| R3  | **Small and quick.** Small download, fast start (CLI commands well under a second), low memory when idle.      | Design §1.1, §12 |
| R4  | **Windows and Linux**, x64 and arm64, from one codebase, built by cross-compilation in CI.                     | Target-Platforms |
| R5  | **Atomic, concurrent task store.** Atomic claim-next, revisions, idempotent request keys, consistent online backups. | Design §3.1, §5, §12, §15.2 |
| R6  | **Capacity.** 500 active agents per board, claim-next answering within 300 ms at p99; 2,000 agents per Team instance. | Design §12       |
| R7  | **Live updates** to the web UI and terminal UI, with resume from a sequence number.                            | Design §11.4     |
| R8  | **Encrypted network traffic** in the Team profile, with an operator-supplied or self-generated certificate.    | Design §12, §14.3 |
| R9  | **Web safety:** Markdown without raw HTML, a strict content security policy, secure cookies, CSRF protection.  | Design §11.3     |
| R10 | **Secrets in OS credential storage** (Windows Credential Manager, Linux Secret Service).                       | Design §14.2     |
| R11 | **Signed releases with checksums**, verified by the installer and by `jobboard upgrade`.                      | Design §13.2, §14.1 |
| R12 | **Easy to trust:** open source, few dependencies, auditable, reproducible builds, a published list of everything inside (SBOM). | Trust aim        |

---

## 2. Summary of recommendations

| Layer                            | Recommendation                                       | Main alternative                  | Your decision |
| -------------------------------- | ---------------------------------------------------- | --------------------------------- | ------------- |
| §3 Programming language          | **Go**                                               | Rust                              | ☐             |
| §4 Task store (database)         | **SQLite (embedded)**; PostgreSQL later for multi-node Team | PostgreSQL from day one     | ☐             |
| §5 Client ↔ instance API         | **HTTP/JSON API + Server-Sent Events**               | gRPC                              | ☐             |
| §6 Web UI                        | **Server-rendered HTML + htmx**, embedded in the binary | Svelte (compiled SPA)          | ☐             |
| §7 Terminal UI                   | **Bubble Tea** (Go) / Ratatui (Rust)                 | —                                 | ☐             |
| §8 Credentials and security      | OS keychain, TLS 1.3, Argon2id, WebAuthn for step-up | Passwords only                    | ☐             |
| §9 Build, release and signing    | **GoReleaser + GitHub Actions + Sigstore + Authenticode** | minisign                     | ☐             |
| §10 Testing                      | Built-in test tooling + race detector + load tests   | —                                 | ☐             |

The recommended stack, in one sentence: **a single Go binary with an embedded SQLite database, an HTTP/JSON API, a server-rendered web UI using htmx, a Bubble Tea terminal UI, released by GitHub Actions with signed, checksummed, reproducible builds.**

The sections below explain each choice so you can change any of them.

---

## 3. Programming language

This is the biggest decision; most other choices follow from it.

### Options

| Option                         | Single native binary, no runtime | Binary size (typical, all features) | Cross-compile Windows + Linux | Speed of development | Trust / safety                                  | Contributor pool |
| ------------------------------ | -------------------------------- | ----------------------------------- | ----------------------------- | -------------------- | ----------------------------------------------- | ---------------- |
| **A. Go** ⭐                   | Yes, by default                  | ~15–25 MB                           | Trivial (`GOOS`/`GOARCH`)    | Fast                 | Memory-safe; small standard library-first dependency tree; mature vulnerability scanner (`govulncheck`) | Large |
| **B. Rust**                    | Yes                              | ~8–15 MB                            | Good, needs more setup        | Slower               | Memory-safe and thread-safe at compile time; strongest correctness story | Medium, growing |
| **C. C# / .NET (Native AOT)**  | Yes, with Native AOT             | ~20–40 MB                           | Good, but each OS is best built on that OS | Fast | Memory-safe; mature; some libraries do not support Native AOT | Large |
| **D. TypeScript (Bun or Deno single-file build)** | Yes, but the runtime is bundled | ~60–110 MB | Good          | Fastest for web-heavy teams | npm dependency trees are large and a known supply-chain risk | Very large |

### Notes on each

- **A. Go.** Built for exactly this shape of program: network services and command-line tools shipped as one static file. Goroutines make heartbeats, claim-next waiting and live updates simple. The standard library covers HTTP, TLS, JSON and embedded files, so the dependency list stays short, which matters for trust. Widely used for similar tools (GitHub CLI, Docker CLI, Gitea, Caddy), so users already trust this delivery model.
- **B. Rust.** The smallest and fastest result, and the compiler rules out data races. The cost is a slower development pace and a steeper learning curve for contributors and AI agents. A strong choice if long-term correctness matters more than speed of delivery.
- **C. .NET Native AOT.** A good choice if the team already knows C# (the name "Giraffe" is also an F# web framework, but that is not a reason to choose .NET). ASP.NET Core supports Native AOT only for a subset of features (minimal APIs; not MVC/Razor), and binaries are larger.
- **D. TypeScript.** Easiest if the team is web-first, but it fails the lightweight goal: large binaries, higher memory use, and a large npm dependency tree that is harder to audit.

### Recommendation

**Go.** It meets every requirement in §1 with the least effort and the fewest dependencies. Choose **Rust** instead if you value the smallest binary and the strongest compile-time guarantees over speed of development.

**Decision:** ☐ Go ☐ Rust ☐ C#/.NET ☐ TypeScript ☐ Other: ________

---

## 4. Task store (database)

The task store must make claim-next atomic, keep revisions and request keys, run timers from the store, and take consistent backups while running (Design §3.1, §5, §15.2).

### Options

| Option                                    | Install effort for users        | Fits Solo profile | Fits Team profile (single node) | Multi-node Team | Notes |
| ----------------------------------------- | ------------------------------- | ----------------- | ------------------------------- | --------------- | ----- |
| **A. SQLite, embedded** ⭐               | None, it is inside the binary   | Ideal             | Yes, in WAL mode with one writer | No             | Online backup API; single file is easy to back up and move. One writer at a time is enough for the capacity targets if transactions are kept short. |
| **B. PostgreSQL**                        | Must install and run a server   | Too heavy         | Yes                              | Yes            | `SELECT … FOR UPDATE SKIP LOCKED` is ideal for claim-next; `LISTEN/NOTIFY` helps live updates. |
| **C. Both: SQLite default, PostgreSQL optional** | None by default         | Ideal             | Yes                              | Yes (with PostgreSQL) | Store code is written against one interface with two implementations; tests run against both. More work. |
| **D. Embedded key-value store (bbolt, LMDB, redb)** | None                 | Yes               | Yes                              | No             | Fast, but search, filters and reporting must be written by hand. |

### Library choices for SQLite

- Go: `modernc.org/sqlite` (pure Go, **no C compiler needed**, which keeps cross-compiling simple and builds reproducible) or `mattn/go-sqlite3` (needs cgo, slightly faster).
- Rust: `rusqlite` with the bundled SQLite.
- Schema changes: numbered SQL migration files embedded in the binary and applied at start (Design §15.3: "upgrades its own task store on start").
- Queries: plain SQL with a code generator (`sqlc` in Go) instead of an ORM, so every query is visible and reviewable.

### Recommendation

**A now, C later:** start with **embedded SQLite** (WAL mode, `modernc.org/sqlite`) for both profiles. Keep all database access behind one store interface so that a **PostgreSQL** implementation can be added when a multi-node Team instance is needed (Design §3.1 allows several nodes). Validate the 500-agent claim-next target on SQLite with a load test early.

**Decision:** ☐ SQLite only ☐ SQLite now, PostgreSQL later ☐ PostgreSQL only ☐ Other: ________

---

## 5. Client ↔ instance API

The CLI, terminal UI and web UI all talk to the instance. The API carries request keys, revisions, rate-limit answers and live updates (Design §3.1, §11.4, §12).

### Options

| Option                                   | Simplicity | Works from browser | Debuggable with curl | Live updates                    |
| ---------------------------------------- | ---------- | ------------------ | -------------------- | ------------------------------- |
| **A. HTTP/JSON + Server-Sent Events (SSE)** ⭐ | High   | Yes, natively      | Yes                  | SSE: one-way stream with built-in resume (`Last-Event-ID`) that maps directly to the per-board sequence numbers |
| **B. HTTP/JSON + WebSockets**            | Medium     | Yes                | Partly               | Two-way; resume must be built by hand |
| **C. gRPC (+ gRPC-Web for the browser)** | Lower      | Needs a proxy layer | No                  | Streaming built in               |
| **D. ConnectRPC**                        | Medium     | Yes                | Yes                  | Server streaming                 |

### Recommendation

**A.** A versioned HTTP/JSON API (`/api/v1/…`) described by an **OpenAPI** file, with SSE for live updates. It is the easiest to understand, test and audit, it works in every browser without extra layers, and SSE resume fits the design's numbered change stream. Long-polling is used for `claim-next --wait`.

**Decision:** ☐ HTTP/JSON + SSE ☐ HTTP/JSON + WebSockets ☐ gRPC ☐ ConnectRPC ☐ Other: ________

---

## 6. Web UI

The web UI is embedded in the binary and served by the instance. It needs a drag-and-drop board, live updates, and a strict content security policy (Design §11.3).

### Options

| Option                                         | Build tooling needed  | JavaScript shipped | npm dependencies | Rich interactions (drag-and-drop swimlanes) | Strict CSP |
| ---------------------------------------------- | --------------------- | ------------------ | ---------------- | ------------------------------------------- | ---------- |
| **A. Server-rendered HTML + htmx** ⭐          | None (Go templates)  | ~15 KB + small scripts | None (vendored files) | Good, with a small drag-and-drop library (e.g. SortableJS) | Easy |
| **B. Svelte / SvelteKit (static build)**       | Node.js at build time only | ~30–80 KB    | Moderate         | Very good                                   | Easy       |
| **C. React (Vite)**                            | Node.js at build time only | ~150 KB+     | Large            | Very good                                   | Possible   |
| **D. Vue (Vite)**                              | Node.js at build time only | ~80 KB+      | Moderate         | Very good                                   | Possible   |

### Notes

- **A** keeps the whole project in one language with no JavaScript build chain, so a contributor can audit the UI by reading templates. The rendering, escaping and Markdown sanitising all happen on the server in one place, which makes the safety rules in Design §11.3 easier to guarantee.
- **B** is the best choice if the web UI becomes much more interactive than the design describes; Svelte compiles away most of its framework, so the output stays small.
- **C/D** are capable but heavier than this product needs.
- Styling for any option: plain CSS with custom properties (no CSS framework), vendored into the binary.
- Markdown: rendered on the server with raw HTML disabled (Go: `goldmark`; Rust: `comrak`) and only `http`/`https` links allowed.

### Recommendation

**A: server-rendered HTML + htmx**, with SortableJS for drag-and-drop and SSE for live updates. Move to **B (Svelte)** only if A proves too limiting.

**Decision:** ☐ HTML + htmx ☐ Svelte ☐ React ☐ Vue ☐ Other: ________

---

## 7. Terminal UI and CLI libraries

These follow from the language choice.

| Concern              | Go (recommended)                                  | Rust                         | C#/.NET                       |
| -------------------- | ------------------------------------------------- | ---------------------------- | ----------------------------- |
| Command parsing      | `cobra` or the smaller `urfave/cli` / standard `flag` | `clap`                   | `System.CommandLine`          |
| Terminal UI          | `bubbletea` + `lipgloss` + `bubbles`              | `ratatui` + `crossterm`      | `Terminal.Gui`, `Spectre.Console` |
| Windows terminal support | Yes (Windows Terminal, PowerShell, cmd)       | Yes                          | Yes                           |

Both Bubble Tea and Ratatui support Windows and Linux terminals, colour detection and keyboard input. The CLI must strip control and escape characters from user text before printing (Design §11).

**Decision:** ☐ As per language recommendation ☐ Other: ________

---

## 8. Credentials, identity and transport security

| Concern                         | Recommendation                                                                                       | Alternative |
| ------------------------------- | ---------------------------------------------------------------------------------------------------- | ----------- |
| Client secrets (tokens)         | **OS credential storage**: Windows Credential Manager, Linux Secret Service (GNOME Keyring / KWallet). Go: `zalando/go-keyring`; Rust: `keyring`. Fallback for headless Linux: file readable only by the user, with a warning from `doctor`. | Encrypted file only |
| Token format                    | Random 256-bit opaque tokens; the instance stores only a hash (SHA-256). Prefixed (e.g. `jbt_…`) so secret scanners can detect leaks. | JWT (not recommended: harder to revoke) |
| Human sign-in                   | Invitation code, then a password hashed with **Argon2id**, plus optional **passkeys (WebAuthn)**     | Passwords only |
| Step-up confirmation (§6.6)     | Re-authentication in the web session; **passkey/WebAuthn** where available, password otherwise       | — |
| Transport (Team profile)        | **TLS 1.3** from the standard library; operator certificate or a self-generated one with its fingerprint shown for clients to confirm (trust on first use) | Automatic certificates via ACME (useful for public hostnames) |
| Web session cookies             | `HttpOnly`, `Secure` (except loopback), `SameSite=Strict`; CSRF token on every state-changing request | — |
| Logging                         | Structured logs (Go: `log/slog`; Rust: `tracing`) with secret redaction                               | — |

**Decision:** ☐ As recommended ☐ Changes: ________

---

## 9. Build, release, signing and supply-chain trust

This is where "easy to trust" is earned. Users should be able to check that the binary they download was built from the public source code, by the public CI, and has not been tampered with.

| Concern                          | Recommendation                                                                                          |
| -------------------------------- | ------------------------------------------------------------------------------------------------------- |
| CI/CD                            | **GitHub Actions**, with actions pinned to commit hashes and minimal token permissions                 |
| Release packaging                | **GoReleaser** (Go) or **cargo-dist** (Rust): builds every platform, archives, checksums, release notes |
| Checksums                        | `SHA256SUMS` file attached to every release                                                             |
| Signatures                       | **Sigstore cosign** keyless signing (identity is the GitHub Actions workflow, no long-lived key to leak), plus **GitHub artifact attestations** (SLSA build provenance). Alternative: `minisign` with a published public key, which is simpler for users to verify offline. |
| Windows code signing             | **Authenticode** signing of `jobboard.exe` so Windows SmartScreen and antivirus do not warn users. Free options for open-source projects exist (e.g. SignPath Foundation); paid: Azure Trusted Signing. Strongly recommended for a wide audience. |
| Reproducible builds              | Pure-Go build (`CGO_ENABLED=0`, `-trimpath`, fixed build time) so anyone can rebuild and compare checksums |
| SBOM                             | Software bill of materials (CycloneDX or SPDX) published with every release, generated by `syft`       |
| Dependency and vulnerability scanning | `govulncheck` / `cargo audit`, GitHub Dependabot, and **OpenSSF Scorecard** for a public trust score |
| Installer scripts                | `install.ps1` (Windows) and `install.sh` (Linux): short, readable, verify checksum and signature before installing, no admin rights |
| Dependency policy                | Prefer the standard library; every new third-party dependency needs a short written reason in its pull request |

**Decision:** ☐ As recommended ☐ Use minisign instead of cosign ☐ Changes: ________

---

## 10. Testing and quality

| Concern                  | Recommendation                                                                                        |
| ------------------------ | ----------------------------------------------------------------------------------------------------- |
| Unit and integration tests | The language's built-in test tooling (`go test` / `cargo test`)                                    |
| Concurrency safety       | Go race detector (`go test -race`) in CI; concurrent claim tests against a real store                 |
| Load tests (Design §12)  | `k6` or a custom Go load generator: 500 agents per board, burst start, instance restart, 30-minute outage with no lost claims |
| Web UI tests             | **Playwright** end-to-end tests (development only; not shipped)                                        |
| Platform matrix          | Every pull request runs tests on Windows and Linux CI runners (see [Target-Platforms.md](Target-Platforms.md)) |
| Static analysis          | `golangci-lint` / `clippy`; CodeQL for security                                                        |
| Fuzzing                  | Built-in fuzzing for the Markdown sanitiser, CLI output sanitiser and API input parsing                |

**Decision:** ☐ As recommended ☐ Changes: ________

---

## 11. Options considered and not recommended

| Option                                          | Why not                                                                                  |
| ----------------------------------------------- | ---------------------------------------------------------------------------------------- |
| Electron or Tauri desktop app                   | The design asks for a CLI, a terminal UI and a browser web UI from one program; a desktop shell adds size without adding a needed interface. |
| Docker as the main way to install               | Adds a large prerequisite and hurts the "one install, one command" goal. A container image can be offered **in addition** for Team hosts. |
| Java / Kotlin (JVM), Python                     | Need a runtime or large bundled runtime; slower start for frequent CLI calls by agents.   |
| ORMs that hide SQL                              | Atomic claim logic must be explicit and reviewable.                                       |
| A heavy CSS/JS framework (Bootstrap, Tailwind build chain, React component kits) | Adds weight and dependencies the UI does not need.                 |

---

## 12. Recording the decision

When you have chosen, fill in the **Decision** lines above and the "Your decision" column in §2, change **Status** at the top to **Decided**, and note the date. Changes to a decided stack should be made by updating this document in a pull request, with the reason.
