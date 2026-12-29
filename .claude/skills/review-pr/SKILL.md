---
name: review-pr
description: Review a ticket's pull request in this repo — scope and context, behaviour and edge cases against the ticket's requirements in the PR body, automated checks and tests, architecture and naming, security and secrets, no comments in source files, docs and configs — and give a PASS or CONCERNS verdict. Runs on its own (/review-pr <PR number>) or as a sub-agent of the orchestrator. Never edits code. Use when asked to review or check a PR.
argument-hint: "<PR number>"
---

# Review PR

You read and judge; you never change the branch. Settings come from `.claude/workflow.conf`.

```bash
CFG=.claude/skills/git-workflow/scripts/workflow-config.sh
W=.claude/skills/git-workflow/scripts/worktree.sh
```

## Which mode you are in

- **Orchestrated:** your instructions start with `ORCHESTRATED` and give the PR number, branch, head sha, the `CI:` line (the `ci/local` status on that sha), the PR body and the review round. **Make no GitHub API calls** (no `gh`); `git fetch` is fine. Your final message is the **verdict** block below.
- **Standalone:** the user ran `/review-pr <P>`. Gather the facts yourself, then post the verdict on the PR:
  ```bash
  bash .claude/skills/git-workflow/scripts/board.sh budget
  gh pr view P --repo REPO --json number,title,body,headRefName,headRefOid,baseRefName,closingIssuesReferences,mergeable
  gh pr checks P --repo REPO          # look for the ci/local row: pass, fail, or missing
  git ls-remote origin <branch>       # must still be headRefOid, or the row belongs to another commit
  ```

**The PR body is your spec.** do-ticket copies the ticket's requirements into it, in a `## Ticket #N` section (summary, decided behaviour, acceptance criteria, what stays unchanged), so you don't need to read the issue. When the PR closes a ticket but that section is missing, raise it as a `scope` concern, and (standalone only) read the issue for the requirements with `gh issue view N --repo REPO --json title,body,comments`.

**A PR with no ticket** (a chore or tooling change: no `Closes #N`, no linked issue) is allowed. Its `## Why` and `## What changed` sections are the spec: review against what they promise, and use `issue: none` in the verdict. It needs no `## Ticket` section and no `Closes #N`. Every other check applies as usual.

## 1. Check out the PR read-only

```bash
RW=$(bash $W review <branch> | tail -n 1)
git -C "$RW" rev-parse HEAD                                    # must equal the head sha
git -C "$RW" diff --stat origin/MAIN_BRANCH...HEAD
git -C "$RW" diff origin/MAIN_BRANCH...HEAD
```
Read whole changed files in `$RW`, not only the diff hunks. Don't edit anything in it.

## 2. Check

Every finding is **blocking** (must be fixed before merge) or **non-blocking** (a suggestion). Give `file:line` and a concrete fix, and tag it with its check's name. Work through all eight checks.

**a. `scope`: scope and context** (blocking):
- The PR body says **what** changed and **why** and lists breaking changes (or says "None"). For a ticket's PR, it also has the `## Ticket #N` section and `Closes #N`.
- The diff does only what the ticket asks, or for a PR with no ticket, what its Why and What changed sections say: no unrelated refactors or renames, no formatting or whitespace churn in code it doesn't otherwise touch, no drive-by features or dependency bumps. Each of those is a concern; it belongs in its own ticket or PR.

**b. `behaviour`: behaviour and edge cases** (blocking):
- Each acceptance criterion and each *Decided behaviour* rule is met. Say for each how you know: the test that covers it, or the code path you traced.
- Use it as an end user would. Where it can run (a command, a flag, a config file, an endpoint), build and run it in `$RW` with good and bad input and compare with the ticket; otherwise trace the code from its entry point. Never point it at the user's real data or config.
- Failure modes: empty, missing, oversized and malformed input; missing files and permissions; disk and network errors; timeouts and cancellation; concurrent use. Errors are handled, not swallowed, and tell the user what to do.
- Auth and permissions: every new entry point checks who is calling and what they may do, as `DESIGN_DOC` requires.
- Breaking changes: changed CLI flags, config keys, file or data formats, exit codes, public APIs or stored data. Each must be asked for by the ticket, listed in the PR body, and come with a migration or upgrade path.

**c. `checks`: automated checks and tests** (blocking when failing or missing):
- **Reuse the posted result:** when `ci/local` is `success` on the exact head sha under review, do **not** run `CI_LOCAL_COMMAND` or the full `UNIT_TEST_COMMAND`. The full gate already ran on that commit, and running it again only loads the machine. Write `reused: ci/local success on <sha>` in the `checks:` line.
  - Orchestrated: the prompt's `CI: ci/local <success|failure|missing> on <sha>` line says so. The sha must equal the head you checked out.
  - Standalone: `gh pr checks P` shows `ci/local` as `pass`. It reports on the PR's current head, so read `headRefOid` again after it: it must equal `git -C "$RW" rev-parse HEAD`.
  - Status missing, `failure`, or on another sha: run the full checks yourself, as the next two points say.
- **Always run targeted tests**, reused result or not: the changed packages (`go test ./internal/<pkg>/...` or the stack's equivalent), your own probes for (b), and proof that a bug fix's regression test fails without the fix (try it in a scratch copy, never by editing `$RW`).
- **Unit tests (no result to reuse):** if `UNIT_TEST_COMMAND` is set, run it in `$RW` (git-workflow step 4) and report the counts. If it is empty, say "no unit test gate is configured yet" (not a concern by itself, unless the ticket was meant to add it).
- **Formatter, linter, vet, vulnerability and build checks (no result to reuse):** run `CI_LOCAL_COMMAND` in `$RW` (`{worktree}` = `$RW`), **without** `--post-status`. You stay read-only and never post a status. Run it in the background: only one run at a time is allowed per clone, so it may wait up to 30 minutes for another agent's run. If it gives up waiting, nothing was tested: run it again. It runs gofmt, go vet, the Playwright tests of the web UI in Chromium (`e2e`), the Go tests (`-race` when a C compiler is found), golangci-lint, govulncheck and the release cross-build, and prints PASS, FAIL or SKIP for each step. Report each step's result in the `checks:` line. A FAIL is blocking, including a missing or wrong-version tool, which fails with its install command. The one exception is the `e2e` step's npm packages, which every worktree needs of its own: before the run, install them in `$RW/Project/JobBoard/e2e` with the command that the step prints (`npm ci && npx playwright install --no-remove --only-shell chromium`). Packages missing in a fresh review worktree are not a finding against the PR: install them and run again. A race SKIP for lack of a C compiler is not a concern; say so. If `CI_LOCAL_COMMAND` is empty, run what `TECH_STACK_DOC` names instead and say so.
- **CI:** standalone, `gh pr checks P` must not show `ci/local` as `fail`. A failure is blocking: name the failed steps its description lists. A missing `ci/local` status is not a concern for the review: say so in the verdict; do-ticket and the orchestrator post it and wait for `ci/local` `success` on the head before merging. Orchestrated, the prompt's `CI:` line is all you see of CI: the orchestrator reads it before the review and again before merging.
- **Tests were added or updated:** every new or changed rule has a unit test, the edge cases from (b) included; a bug fix has a regression test that fails on the old code; an integration test where the change crosses a boundary (files, processes, network, the database) that tests in that area already cover. A test that asserts nothing, or only restates the code, doesn't count.

**d. `architecture`: architecture and naming** (blocking when it breaks a rule in `DESIGN_DOC` or `TECH_STACK_DOC` or duplicates an existing helper; otherwise non-blocking):
- It fits the codebase: the package layout, layering, error handling and patterns of the code around it, and the libraries `TECH_STACK_DOC` chose. No new dependency where the standard library or an existing one does the job.
- No duplication: before accepting a new helper, search for an existing one (`git -C "$RW" grep`).
- Clear names for packages, types, functions, variables, flags and config keys, in the style already used. With no comments allowed, names carry the meaning: one that needs a comment to be understood is a concern.
- Correctness and error handling problems you notice here are bugs: blocking, under `behaviour`.

**e. `security`: security and secrets** (blocking):
- **Secrets:** hardcoded credentials, API keys, tokens, passwords or private keys anywhere in the diff, tests and fixtures included; secrets written to logs, errors or output. Scan for candidates, then read each hit:
  ```bash
  git -C "$RW" diff origin/MAIN_BRANCH...HEAD | grep -nE '^\+' \
    | grep -niE 'api[_-]?key|secret|token|passw(or)?d|credential|private[_-]?key|BEGIN [A-Z ]*PRIVATE KEY|gh[pousr]_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}'
  ```
- **Unsafe queries and input:** SQL built by string concatenation instead of parameters; shell, path and template injection; path traversal; unvalidated input reaching files, processes, network or the database; missing size limits; unsafe deserialization; unsafe HTML or Markdown rendering.
- **Overly broad permissions:** file or folder modes wider than needed (`0777`, or a secret readable by others), CI workflow `permissions:` wider than the job needs, wide token or OAuth scopes, listening on all interfaces when localhost would do, needing admin rights.
- **Also:** missing or wrong authentication and authorization, weak crypto or randomness, sensitive data in logs or errors, races on shared state, new dependencies that are unmaintained or have known vulnerabilities, CI actions not pinned to a commit sha.
- Check against the security rules in `DESIGN_DOC` and `Document/Architecture.md`.

**f. `comments`: no comments in source files** (blocking): every changed source file under `NO_COMMENT_PATHS` must have **no comments at all**, including ones that were already there: line, block and doc comments, commented-out code. Only machine-read directives may stay (`#!`, `//go:build`, `//go:embed`, `//go:generate`, `#pragma` and the like). The one exception: a file named `doc.go` may hold one package doc comment, a `// Package <name> …` paragraph directly above the `package` clause, and nothing else commented. Doc comments on exported identifiers stay banned. Markdown and data files are not source. A quick scan to find candidates, which skips the leading `// ` lines of a `doc.go` (then read them: `://` in a URL string is not a comment, and check a `doc.go` comment is the one `// Package <name> …` paragraph):
```bash
git -C "$RW" diff --name-only origin/MAIN_BRANCH...HEAD -- <NO_COMMENT_PATHS> \
  | while read -r f; do [ -f "$RW/$f" ] || continue
      case "$f" in doc.go|*/doc.go) awk '/^package /{p=1} !p && /^\/\/ /{print ""; next} {print}' "$RW/$f" ;; *) cat "$RW/$f" ;; esac \
        | grep -nHE --label="$f" '//|/\*|\*/|^[[:space:]]*#|<!--|^[[:space:]]*--'
    done
```

**g. `docs`: docs and configs** (blocking when wrong or missing):
- **Changed documents are valid:** every changed `.md` (especially `Document/`) matches what the code now does; it doesn't contradict `DESIGN_DOC`, `TECH_STACK_DOC` or other `Document/` files; the paths, commands, names and links it mentions exist. A doc change with no code reason, or one that quietly rewrites a decided rule, is a concern.
- **Docs follow behaviour:** when the change alters what a user sees or does, the docs that describe it changed in this PR: `DESIGN_DOC` when a design rule changes, READMEs, usage and help text, API docs and examples, flag and config key references.
- **Configs follow behaviour:** a new or changed setting, environment variable or file format comes with its default, an updated example (`.env.example`, sample config) and a migration for existing data or config; CI workflows and `.claude/workflow.conf` changed when the build, test or lint commands did.

**h. `hygiene`** (blocking): no `Build/` output, no editor or side-effect files, no debug output or leftover test scaffolding; the branch has no conflict with `MAIN_BRANCH` (`git -C "$RW" merge-tree --write-tree origin/MAIN_BRANCH HEAD` exits 0).

On round 2 and later, check first that each earlier concern is fixed or rightly rebutted, then review the new changes.

## 3. Verdict

**PASS** only if there are no blocking findings. Then remove the review worktree: `bash $W unreview <branch>`.

```
REVIEW-PR VERDICT
pr: #<P>
issue: #<N> | none
round: <k>
sha: <head sha reviewed>
verdict: PASS | CONCERNS
tests: <targeted tests run and their results, plus unit test counts when you ran the full suite | "no unit test gate is configured yet" | failures>
checks: <"reused: ci/local success on <sha>" | ci.sh step results: gofmt, go vet, e2e, go test (race run or skipped), golangci-lint, govulncheck, cross-build>
ci: <ci/local success on <sha> | ci/local missing | ci/local failure: steps>
criteria:
1. <acceptance criterion> — met: <test name or traced path> | not met: <why>
blocking:
1. [scope|behaviour|checks|architecture|security|comments|docs|hygiene] file:line — problem. Fix: ...
non-blocking:
1. [<check>] file:line — suggestion
summary: <one or two sentences>
```

- **Orchestrated:** that block is your final message, and nothing after it.
- **Standalone:** post it as a PR comment (you can't approve your own PR on GitHub, so a comment is the record), with this marker as its last line so do-ticket can find it:
  ```
  <!-- review-pr verdict:PASS sha:<head sha> -->
  ```
  (`verdict:CONCERNS` when it fails.) `gh pr comment P --repo REPO --body-file <scratchpad>/review.md`. Then tell the user: on PASS, "run `/do-ticket finish N`"; on CONCERNS, "run `/do-ticket fix N`". For a PR with no ticket, there is no do-ticket to run: on PASS, say it is ready to merge once `ci/local` is `success` on its head; on CONCERNS, list what the author must fix.

## Hard rules

- Never edit, commit, push, merge or close anything.
- Review the exact head sha you were given; if the branch moved, say so and review the new head.
- Don't pass a PR with a blocking finding, however small.
