// Package recovery issues the one-time codes a human who lost their passkeys registers a new one
// with (Design §6.3, Architecture §6.5). The codes share the invitation table (kind recovery,
// Database-Design §5.5), work once and expire after 24 hours on the wall clock; only their SHA-256 is
// stored. Issue is for another human account with administrative scope and needs step-up
// confirmation; nobody can issue a code for their own account that way. IssueOnHost is for the
// operator on the instance host: it needs no account and stores no creator, because access to the
// data folder is the permission. Both are for active human accounts only, answer the code once and
// commit recovery.issue to the security store just before their task-store transaction commits. Open
// and Use are for the recovery flow in auth/passkey: Open finds the account of a code and refuses a
// wrong, used, revoked or expired one (Refused tells those errors from others), and Use marks it used
// inside the caller's transaction.
package recovery
