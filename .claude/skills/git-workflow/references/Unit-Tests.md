# Unit tests by stack

Read when `UNIT_TEST_COMMAND` is empty or doesn't fit the project. The skills don't assume a language, framework or tool: the unit test gate is whatever `.claude/workflow.conf` says. `workflow-config.sh init` fills it from the stack table in `scripts/workflow-config.sh` (`detect_unit_tests`), and this page is the same table for people. Keep the two in step.

Find the stack that matches the project, then set `UNIT_TEST_STACK`, `UNIT_TEST_COMMAND`, `UNIT_TEST_ONE` and `UNIT_TEST_NOTES` (and `WORKTREE_SEED`, `WORKTREE_SEED_EXCLUDE`, `SIDE_EFFECT_PATHS` if the stack needs them) in `.claude/workflow.conf`.

Placeholders: `{worktree}` = your worktree's absolute path, `{results}` = a results file in your scratchpad, `{name}` = a test or group name. If the project sits in a subfolder (e.g. `Project/<name>/`), `init` prefixes `cd "{worktree}/Project/<name>" && `, or points the command at that folder.

| Stack | Marker file (first match wins) | `UNIT_TEST_COMMAND` | `UNIT_TEST_ONE` | Notes |
|---|---|---|---|---|
| Unity (Test Framework, EditMode) | `ProjectSettings/ProjectVersion.txt` | `unity test "{worktree}/<unity project>" --mode EditMode --output "{results}" --non-interactive` | add `--filter "{name}"` | `stacks/Unity.md` |
| .NET (MSTest, xUnit, NUnit) | `*.sln`, `*.slnx`, `*.csproj`, `*.fsproj` | `dotnet test "{worktree}/<solution>" --logger "trx;LogFileName={results}"` | add `--filter "FullyQualifiedName~{name}"` | `stacks/DotNet.md` |
| Go | `go.mod` | `go test ./...` | `go test ./... -run "{name}"` | `stacks/Go.md` |
| Rust | `Cargo.toml` | `cargo test` | `cargo test "{name}"` | |
| Android (Gradle, JVM unit tests) | as Gradle, plus `com.android.application` or `com.android.library` in a build file | `./gradlew testDebugUnitTest` | `./gradlew testDebugUnitTest --tests "{name}"` | `stacks/Gradle.md` |
| Java/Kotlin (Gradle) | `gradlew`, `settings.gradle(.kts)`, `build.gradle(.kts)` | `./gradlew test` | `./gradlew test --tests "{name}"` | `stacks/Gradle.md` |
| Java (Maven) | `mvnw`, else `pom.xml` | `./mvnw test` / `mvn test` | add `-Dtest="{name}"` | |
| Deno | `deno.json(c)` | `deno test` | `deno test --filter "{name}"` | |
| Node.js | `pnpm-lock.yaml` / `yarn.lock` / `bun.lock(b)` / `package.json` | `pnpm test` / `yarn test` / `bun run test` / `npm test` | add `-t "{name}"` (npm: `npm test -- -t "{name}"`; Jest/Vitest) | |
| Python (pytest) | `uv.lock` / `poetry.lock` / `pyproject.toml`, `setup.py`, `setup.cfg`, `requirements.txt`, `pytest.ini`, `tox.ini` | `uv run pytest` / `poetry run pytest` / `python -m pytest` | add `-k "{name}"` | |
| Ruby | `Gemfile` (RSpec if it mentions `rspec`) | `bundle exec rspec` / `bundle exec rake test` | `-e "{name}"` / `TESTOPTS="--name=/{name}/"` | |
| PHP (PHPUnit) | `composer.json` | `vendor/bin/phpunit` | add `--filter "{name}"` | |
| Elixir (ExUnit) | `mix.exs` | `mix test` | `mix test "{name}"` (a file or `file:line`) | |
| Flutter / Dart | `pubspec.yaml` (Flutter if it uses `sdk: flutter`) | `flutter test` / `dart test` | add `--plain-name "{name}"` | |
| Swift (SwiftPM) | `Package.swift` | `swift test` | add `--filter "{name}"` | |
| C/C++ (CMake, CTest) | `CMakeLists.txt` | `cmake -S . -B build && cmake --build build && ctest --test-dir build --output-on-failure` | add `-R "{name}"` | |

## Rules for every stack

- **The project's own docs win.** If `TECH_STACK_DOC` or the README names a test command (a script, a Makefile target, a test project), use that, even when the table detects something else.
- **Unit tests only.** The gate is the fast suite that runs without a browser, device, emulator, server or network. End-to-end, UI, load and instrumented suites aren't the gate unless `TECH_STACK_DOC` says so.
- **A fresh worktree may lack dependencies.** Ignored folders (`node_modules/`, virtual environments, `vendor/`, local SDK paths) aren't in a new worktree. Install them with the project's usual command (e.g. `npm ci`, `uv sync`, `bundle install`) before the first run, or list them in `WORKTREE_SEED` to copy them from the main checkout.
- **"No tests" is not "passed".** Many runners exit 0 when they find nothing to run. Check the output shows tests ran, and report "no tests" rather than "passed".
- **Cached results aren't a rerun.** Some runners skip unchanged tests (Go, Gradle, Nx, Turborepo). To prove a regression test fails on the old code, force a fresh run (the stack notes say how).
- **No unit tests yet?** Say so to the user and propose adding the stack's usual test setup. Don't invent a gate that passes trivially.

## Adding a stack

Add a row to the table in `detect_unit_tests` (`scripts/workflow-config.sh`) and here. No code changes are needed: a row holds the marker globs, an optional regex the build files must match, both commands, a notes file, and the seed, seed-exclude and side-effect settings. If the stack has quirks agents keep tripping on (exit codes, caching, an open IDE or editor clashing with the run, slow first runs), add `stacks/<Stack>.md` and name it in the row's notes column.
