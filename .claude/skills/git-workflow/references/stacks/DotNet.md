# Running .NET / Visual Studio unit tests from an agent

Read when `UNIT_TEST_NOTES` points here. `UNIT_TEST_COMMAND` runs `dotnet test` on your worktree's solution: the same MSTest, xUnit or NUnit tests Visual Studio's Test Explorer runs.

- **Against your worktree.** Visual Studio, if open, shows the main checkout, so Test Explorer there runs the wrong code. Run `dotnet test` on the solution path inside your worktree, and don't ask the user to close Visual Studio.
- **One test or a group:** `UNIT_TEST_ONE` adds `--filter "FullyQualifiedName~{name}"` (a class, namespace or method name). Other filters: `Name=`, `TestCategory=`, combined with `|` and `&`.
- **Exit codes:** 0 = all passed, 1 = a test failed or the build failed. The console shows the totals and each failure; the `.trx` file at `{results}` has the full detail. A build error stops the run before any test; fix it first.
- **Timing:** the first run in a new worktree restores NuGet packages and builds everything, so allow several minutes. Later runs are incremental.
- **No test project?** `dotnet test` finds nothing to run and still exits 0. Check the output says tests ran, and report "no tests" rather than "passed".
- **.NET Framework (non-SDK) test projects** that `dotnet test` can't run: use `vstest.console.exe` from the Visual Studio install (`"<VS>/Common7/IDE/Extensions/TestPlatform/vstest.console.exe" <test.dll>`) after building with `msbuild`. Put that in `UNIT_TEST_COMMAND`.
- **Side effects:** `bin/`, `obj/`, `TestResults/` and `.vs/` should be git-ignored. If they show in `git status`, add them to `.gitignore` in a separate change; never stage them.
