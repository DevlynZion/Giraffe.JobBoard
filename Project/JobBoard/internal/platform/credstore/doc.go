// Package credstore keeps client secrets (account tokens and enrollment credentials) in the OS
// credential store, never in repository files or git config (Target-Platforms §2, Design §6.2,
// §14.2). Every secret is stored under the service name "jobboard" (Service) and a key:
//
//   - instance/<instance_uid>/human: the human's CLI token for an instance (HumanKey).
//   - instance/<instance_uid>/enroll/<board_key>: a board's enrollment credential (EnrollKey).
//   - worktree/<worktree_uid>: the agent token of an enrolled worktree (WorktreeKey).
//
// Open picks the backend: go-keyring (Windows Credential Manager, macOS Keychain, Linux Secret
// Service). On Linux without a reachable Secret Service it falls back to a FileStore at
// <user config dir>/jobboard/credentials.json (normally ~/.config/jobboard/credentials.json),
// written with mode 0600; a file whose mode allows group or other access is refused with
// ErrInsecureFile. The first time the fallback creates that file it prints a notice saying so.
// Memory is an in-memory Store for tests.
package credstore
