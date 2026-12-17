# Running Unity unit tests from an agent

Read when `UNIT_TEST_NOTES` points here. `UNIT_TEST_COMMAND` runs the EditMode suite (Unity Test Framework) headless with the `unity` CLI against your worktree's Unity project.

- **Headless, against your worktree.** The Editor the user has open shows the main checkout, not your branch, so `unity cmd run_tests` / `unity recompile` there test the wrong code. Don't use them, and don't ask the user to close their Editor.
- **One test or a group:** `UNIT_TEST_ONE` adds `--filter "{name}"`. Use a different `{results}` file from the full run.
- **Exit codes:** 0 = pass, 8 = tests failed. Read the totals and each failure's name and message from the results XML. Compile errors also fail the run and show in its output.
- **Exit code 6** means an Editor has *your worktree's* project open (usually the user playtesting it). Run the tests in that Editor instead: `unity cmd run_tests editor --project-path "{worktree}/<unity project>" --timeout 300 --result-only`, and read `Summary` (Total / Passed / Failed) in the JSON. Right after a recompile the first call often fails with "socket hang up" while the Editor reloads; retry a couple of times.
- **Timing:** with the `Library` seeded by `worktree.sh new`, the first run in a worktree takes about 2 minutes (scripts recompile for the new folder); later runs take about 20 s. Without the seed, the first run re-imports the whole project and takes much longer. Use a 600000 ms timeout.
- **Side effects:** Unity rewrites `UserSettings/*`, the `.sln`/`.slnx` and some `ProjectSettings/*.asset` files on every run. `SIDE_EFFECT_PATHS` lists them; never stage them.
- **No player builds** (WebGL etc.) to test a change; the user builds. If a change might break a build or push the download over budget, say so.
- `unity status` shows connected Editors; `unity cmd --query <term> --detail full` shows a command's parameters.
