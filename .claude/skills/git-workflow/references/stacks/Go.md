# Running Go unit tests from an agent

Read when `UNIT_TEST_NOTES` points here. `UNIT_TEST_COMMAND` runs `go test ./...` from the module root (the folder with `go.mod`) in your worktree.

- **Against your worktree.** An IDE or a `go run` the user has open uses the main checkout. Run the command from your worktree's module root; `init` adds the `cd` when the module sits in a subfolder.
- **One test or a group:** `UNIT_TEST_ONE` adds `-run "{name}"`, a regex over test names. Anchor it to avoid matching others (`-run '^TestClaimNext$'`); subtests use `/` (`-run '^TestClaimNext$/wait'`). Limit it to one package (`./internal/store/...`) to make it faster.
- **Exit codes:** 0 = all passed; 1 = a test failed, or a package didn't compile (the compile error prints first; fix it before reading test results). Lines start `ok`, `FAIL` or `?` per package.
- **"No test files" still passes.** A package with no tests prints `?  <pkg>  [no test files]`. Check that `ok` lines show tests ran, and report "no tests" rather than "passed".
- **Cached ≠ rerun.** An unchanged package prints `ok ... (cached)` and doesn't run again. To force a fresh run (e.g. to prove a regression test fails on the old code), add `-count=1`.
- **`-race` needs cgo and a C compiler.** With `CGO_ENABLED=0` or no `gcc` (common on Windows), `go test -race` fails with "-race requires cgo". `ci.sh` (`CI_LOCAL_COMMAND`) checks first: it runs the tests with `-race` when `go env CGO_ENABLED` is 1 and the compiler `go env CC` names is found. Otherwise it runs them without `-race` and prints `race: skipped, no C compiler`. That isn't a failure; say the race check was skipped. To get a C compiler on Windows, install [MSYS2](https://www.msys2.org/) and run `pacman -S mingw-w64-ucrt-x86_64-gcc` in its shell, then put its `ucrt64/bin` folder (e.g. `C:\msys64\ucrt64\bin`) on `PATH`. `go env CGO_ENABLED` then prints 1.
- **Machine-readable results:** add `-json` and redirect to `{results}` if you need to parse them (`go test -json ./... > "{results}"`). The plain output already names each failure.
- **Fuzz tests:** plain `go test` runs only each fuzz test's seed corpus, which is part of the gate. Don't run `-fuzz` as the gate; it runs until stopped.
- **Timing:** the first run on a machine downloads modules into the module cache (`go env GOMODCACHE`), which every worktree shares, so later runs and new worktrees are fast. No `WORKTREE_SEED` is needed.
- **Side effects:** test binaries, coverage and profile files (`*.test`, `coverage.*`, `*.prof`) should be git-ignored. If they show in `git status`, add them to `.gitignore` in a separate change; never stage them.
