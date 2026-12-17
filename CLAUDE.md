# Agent guide

Read only the docs your task needs:

- `Document/Design.md`: what the project delivers and how it works at a high level.
- `Document/Tech-Stack.md`: the languages, frameworks and versions it uses.

## Layout

- `Project/<project>/`: source, one folder per project.
- `Build/<project>/<target>/`: build output, git-ignored. Never edit it by hand.
- `.claude/skills/`, `.claude/agents/`, `.claude/commands/`: Claude skills, subagents and commands.
- `.claude/workflow.conf`: this repo's names for the git, issue and grooming skills (repo, board, docs, test command).

# 
