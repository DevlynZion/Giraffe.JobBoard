# Agent guide

Read only the docs your task needs:

- `Document/Design.md`: what the project delivers and how it works at a high level.
- `Document/Tech-Stack.md`: the languages, frameworks and versions it uses.

## Layout

- `Project/<project>/`: source, one folder per project.
- `Build/<project>/<target>/`: build output, git-ignored. Never edit it by hand.
- `.claude/skills/`, `.claude/agents/`, `.claude/commands/`: Claude skills, subagents and commands.
- `.claude/workflow.conf`: this repo's settings for the workflow skills (repo, board, docs, test command, agent and usage limits).

## Working the board

- `git-workflow`: every change happens in your own worktree and branch, never in the main checkout.
- `/do-ticket [N]`, `/do-ticket fix N`, `/do-ticket finish N`: claim and implement one Ready ticket, address review concerns, merge.
- `/review-pr P`: review a ticket's PR and post a PASS or CONCERNS verdict.
- `/orchestrator [max tickets]`: run do-ticket and review-pr agents in parallel under the limits in `.claude/workflow.conf`.
- `backlog-grooming`: make cards Ready and keep them in pick-up order.
- `Project/JobBoard/ci.sh` is the CI gate: do-ticket runs it with `--post-status` to post a `ci/local` status on the pushed head, and a PR merges only with `ci/local` success on its head.
