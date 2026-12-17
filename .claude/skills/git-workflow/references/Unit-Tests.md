# Unit tests by stack

Read when `UNIT_TEST_COMMAND` is empty or doesn't fit the project. `workflow-config.sh init` uses this same table (keep the two in step). Find the stack that matches the project, then set `UNIT_TEST_STACK`, `UNIT_TEST_COMMAND`, `UNIT_TEST_ONE` and `UNIT_TEST_NOTES` in `.claude/workflow.conf`.

Placeholders: `{worktree}` = your worktree's absolute path, `{results}` = a results file in your scratchpad, `{name}` = a test or group name. If the project sits in a subfolder (e.g. `Project/<name>/`), prefix `cd "{worktree}/Project/<name>" && `, or point the command at it as in the Unity and .NET rows.

| Stack | Marker file | `UNIT_TEST_COMMAND` | `UNIT_TEST_ONE` | Notes |
|---|---|---|---|---|
| Unity (Test Framework, EditMode) | `ProjectSettings/ProjectVersion.txt` | `unity test "{worktree}/<unity project>" --mode EditMode --output "{results}" --non-interactive` | add `--filter "{name}"` | `Unit-Tests-Unity.md` |
| .NET / Visual Studio (MSTest, xUnit, NUnit) | `*.sln`, `*.slnx`, `*.csproj` | `dotnet test "{worktree}/<solution>" --logger "trx;LogFileName={results}"` | add `--filter "FullyQualifiedName~{name}"` | `Unit-Tests-DotNet.md` |
| Node.js | `package.json` | `npm test` | `npm test -- -t "{name}"` (Jest/Vitest) | |
| Rust | `Cargo.toml` | `cargo test` | `cargo test "{name}"` | |
| Go | `go.mod` | `go test ./...` | `go test ./... -run "{name}"` | |
| Python (pytest) | `pyproject.toml` | `python -m pytest` | `python -m pytest -k "{name}"` | |
| Java (Maven) | `pom.xml` | `mvn test` | `mvn test -Dtest="{name}"` | |
| Java/Kotlin (Gradle) | `gradlew`, `settings.gradle(.kts)`, `build.gradle(.kts)` | `./gradlew test` | `./gradlew test --tests "{name}"` | `Unit-Tests-Gradle.md` |
| Android (Gradle, JVM unit tests) | as Gradle, plus `com.android.application` or `com.android.library` in a build file | `./gradlew testDebugUnitTest` | `./gradlew testDebugUnitTest --tests "{name}"` | `Unit-Tests-Gradle.md` |

- **The project's own docs win.** If `TECH_STACK_DOC` or the README names a test command (a script, a Makefile target, a test project), use that.
- **No unit tests yet?** Say so to the user and propose adding the stack's usual test project. Don't invent a gate that passes trivially.
- **A new stack?** Add a row here and in `detect_unit_tests` in `scripts/workflow-config.sh`. If it has quirks agents keep tripping on, add `Unit-Tests-<Stack>.md` and point `UNIT_TEST_NOTES` at it.
