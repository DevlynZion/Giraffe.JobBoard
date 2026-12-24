// Package enroll creates agent accounts, which exist only through enrollment (Design §6.2,
// Database-Design §5.7-§5.8). Create, List and Revoke manage a board's enrollment credentials and are
// for human accounts with administrative scope; Create and Revoke also need step-up confirmation,
// consumed in the same transaction as the change. A credential is scoped to one board that is not
// archived, expires on the wall clock and works a limited number of times; the lifetime and the
// maximum come from the settings enrollment_lifetime_ms and enrollment_max_uses unless the caller
// gives them, within the same bounds. Its secret is jbe_ and 26 base32 characters, stored only as a
// SHA-256 and returned once: a request repeated with the same request key gets the credential without
// it. Revoke commits revoked_credential and enrollment.revoke in security.db just before its
// task-store transaction commits. Enroll needs no account, only the secret, and is limited per source
// address. In one transaction it checks the credential, counts one use, creates the agent account
// (named <agent>@<worktree folder>, or as asked, with a suffix when the name is taken or looks like
// another account's), makes it a member of that board only, stores the worktree with a random
// worktree ID and issues its API token; the enroll security event commits last before it. A refused
// credential is not_enrolled and counts as a failed authentication attempt; while the source is locked
// out it is rate_limited, and a valid credential still works. Every call to Enroll makes a new
// worktree identity: no function issues another token for an existing one. Check tells whoever has a
// secret its board, status, expiry and uses without counting a use; an unknown secret, or one whose
// board is archived or deleted, is refused and counted as Enroll does.
package enroll
