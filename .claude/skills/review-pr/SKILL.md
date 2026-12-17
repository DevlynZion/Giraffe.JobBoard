---
name: review-pr
description: Review a ticket's pull request in this repo — security vulnerabilities, no comments in source files, changed documents still accurate and consistent, acceptance criteria met, tests pass — and give a PASS or CONCERNS verdict. Runs on its own (/review-pr <PR number>) or as a sub-agent of the orchestrator. Never edits code. Use when asked to review or check a PR.
argument-hint: "<PR number>"
---

# Review PR

You read and judge; you never change the branch. Settings come from `.claude/workflow.conf`.

```bash
CFG=.claude/skills/git-workflow/scripts/workflow-config.sh
W=.claude/skills/git-workflow/scripts/worktree.sh
```

## Which mode you are in

- **Orchestrated:** your instructions start with `ORCHESTRATED` and give the PR number, branch, head sha, the ticket's text and the review round. **Make no GitHub API calls** (no `gh`); `git fetch` is fine. Your final message is the **verdict** block below.
- **Standalone:** the user ran `/review-pr <P>`. Gather the facts yourself, then post the verdict on the PR:
  ```bash
  bash .claude/skills/git-workflow/scripts/board.sh budget
  gh pr view P --repo REPO --json number,title,body,headRefName,headRefOid,baseRefName,closingIssuesReferences,mergeable
  gh issue view <N from closingIssuesReferences> --repo REPO --json title,body,comments
  ```

## 1. Check out the PR read-only

```bash
RW=$(bash $W review <branch> | tail -n 1)
git -C "$RW" rev-parse HEAD                                    # must equal the head sha
git -C "$RW" diff --stat origin/MAIN_BRANCH...HEAD
git -C "$RW" diff origin/MAIN_BRANCH...HEAD
```
Read whole changed files in `$RW`, not only the diff hunks. Don't edit anything in it.

## 2. Check

Every finding is **blocking** (must be fixed before merge) or **non-blocking** (a suggestion). Give `file:line` and a concrete fix.

**a. Security vulnerabilities** (blocking): injection (SQL, shell, path, template), path traversal, missing or wrong authentication and authorization checks, secrets or tokens in code, config or tests, unsafe deserialization, unvalidated input reaching files, processes, network or the database, missing size limits, weak crypto or randomness, leaking sensitive data in logs or errors, races on shared state, unsafe HTML or Markdown rendering, new dependencies that are unmaintained or have known vulnerabilities. Check against the security rules in `DESIGN_DOC` and `Document/Architecture.md`.

**b. No comments in source files** (blocking): every changed source file under `NO_COMMENT_PATHS` must have **no comments at all**, including ones that were already there: line, block and doc comments, commented-out code. Only machine-read directives may stay (`#!`, `//go:build`, `//go:embed`, `//go:generate`, `#pragma` and the like). The one exception: a file named `doc.go` may hold one package doc comment, a `// Package <name> …` paragraph directly above the `package` clause, and nothing else commented. Doc comments on exported identifiers stay banned. Markdown and data files are not source. A quick scan to find candidates, which skips the leading `// ` lines of a `doc.go` (then read them: `://` in a URL string is not a comment, and check a `doc.go` comment is the one `// Package <name> …` paragraph):
```bash
git -C "$RW" diff --name-only origin/MAIN_BRANCH...HEAD -- <NO_COMMENT_PATHS> \
  | while read -r f; do [ -f "$RW/$f" ] || continue
      case "$f" in doc.go|*/doc.go) awk '/^package /{p=1} !p && /^\/\/ /{print ""; next} {print}' "$RW/$f" ;; *) cat "$RW/$f" ;; esac \
        | grep -nHE --label="$f" '//|/\*|\*/|^[[:space:]]*#|<!--|^[[:space:]]*--'
    done
```

**c. Changed documents are valid** (blocking when wrong): for every changed `.md` (especially `Document/`): it matches what the code now does; it doesn't contradict `DESIGN_DOC`, `TECH_STACK_DOC` or other `Document/` files; paths, commands, names and links it mentions exist; and if the code changes a design rule, `DESIGN_DOC` was updated in this PR. A doc change with no code reason, or one that quietly rewrites a decided rule, is a concern.

**d. The ticket is done** (blocking): each acceptance criterion is met; nothing outside the ticket's scope crept in; every rule added has a unit test; a bug fix has a regression test.

**e. Tests** (blocking when failing): if `UNIT_TEST_COMMAND` is set, run it in `$RW` (git-workflow step 4) and report the counts. If it is empty, say "no unit test gate is configured yet" (not a concern by itself, unless the ticket was meant to add it).

**f. Hygiene** (blocking): no secrets, no `Build/` output, no editor or side-effect files, no debug output left in; the PR body has `Closes #N`; the branch has no conflict with `MAIN_BRANCH` (`git -C "$RW" merge-tree --write-tree origin/MAIN_BRANCH HEAD` exits 0).

**g. Quality** (non-blocking unless it's a bug): correctness, error handling, naming, duplication, fit with the surrounding code and `TECH_STACK_DOC`.

On round 2 and later, check first that each earlier concern is fixed or rightly rebutted, then review the new changes.

## 3. Verdict

**PASS** only if there are no blocking findings. Then remove the review worktree: `bash $W unreview <branch>`.

```
REVIEW-PR VERDICT
pr: #<P>
issue: #<N>
round: <k>
sha: <head sha reviewed>
verdict: PASS | CONCERNS
tests: <counts | "no unit test gate is configured yet" | failures>
blocking:
1. [security|comments|docs|ticket|tests|hygiene] file:line — problem. Fix: ...
non-blocking:
1. file:line — suggestion
summary: <one or two sentences>
```

- **Orchestrated:** that block is your final message, and nothing after it.
- **Standalone:** post it as a PR comment (you can't approve your own PR on GitHub, so a comment is the record), with this marker as its last line so do-ticket can find it:
  ```
  <!-- review-pr verdict:PASS sha:<head sha> -->
  ```
  (`verdict:CONCERNS` when it fails.) `gh pr comment P --repo REPO --body-file <scratchpad>/review.md`. Then tell the user: on PASS, "run `/do-ticket finish N`"; on CONCERNS, "run `/do-ticket fix N`".

## Hard rules

- Never edit, commit, push, merge or close anything.
- Review the exact head sha you were given; if the branch moved, say so and review the new head.
- Don't pass a PR with a blocking finding, however small.
