// Package invite manages the one-time invitations other humans join with (Design §6.3,
// Database-Design §5.5). Create, List and Revoke are for human accounts with administrative scope;
// Create and Revoke also need step-up confirmation, consumed in the same transaction as the change.
// Create makes a random code, stores only its SHA-256 and returns the code and its join link once: a
// request repeated with the same request key gets the invitation again without them, because the code
// is stored nowhere. An invitation works once, for 7 days on the wall clock. The suggested name is
// optional and only a suggestion; it must be a free account name when it is given. Every change
// commits its security-store record (invite.create, or revoked_credential with invite.revoke) just
// before its own task-store transaction commits, so a revoked code stays recorded even if the task
// store is lost or restored. Open and Use are for the joining flow in auth/passkey: Open finds the
// invitation of a code and refuses a wrong, used, revoked or expired one (Refused tells those errors
// from others), and Use marks it used by the new account inside the caller's transaction. Recovery
// codes share the table but are never listed, revoked or accepted here.
package invite
