// Package identity decides which account a CLI call acts as (Design §6.4) and fails closed. The first
// rule that applies wins: a token given by option or environment variable; the agent identity of the
// current git worktree; agent signs in the environment, which enroll an agent for the worktree; the
// signed-in human, only in an interactive terminal. An agent never falls back to the human.
//
// The worktree ID and the instance that issued it are kept in the worktree's own git settings
// (jobboard.worktreeId and jobboard.instanceUid), the tokens in the credential store. Settings that
// all worktrees share are never used. Because "git worktree add" copies the settings of the worktree it
// runs in, jobboard.issuedFor names the worktree an ID was issued for, and a copy elsewhere is ignored.
package identity
