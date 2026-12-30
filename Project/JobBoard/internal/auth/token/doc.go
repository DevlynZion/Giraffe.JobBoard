// Package token issues, revokes and checks API tokens. A token is jbt_ followed by the base62 form
// of 32 random bytes (43 characters); only its SHA-256 is stored, with its last 4 characters as a
// hint. IssueIn and RevokeIn work inside a caller's task-store transaction; Issue and Revoke open
// their own. Revoking sets revoked_at, then commits revoked_credential and a token.revoke event in
// security.db as its last step before the task-store transaction commits, so a caller puts RevokeIn
// last; if either store fails the token is never left marked revoked in the task store alone.
// Authenticate looks a token up by its hash and rejects it when it is malformed, unknown, revoked or
// expired (identity_not_resolved) or when its account is disabled (account_disabled); every
// rejection is counted per source for the rate limiter. A token the client says came from the
// environment never gets administrative scope; this is defence in depth, because the client reports
// the source itself, and step-up confirmation stays the real guard for administrative actions. The
// token's last use, client version and the account's last activity are written at most once per
// minute per token. Check tells by ID whether a token is still valid; it writes nothing and counts no
// failure, so an open event stream can use it. Like service/instance, this package writes its own short task-store
// transactions, when no caller gives it one, instead of going through service/write: these rows
// record no activity and emit no live events. service/account.Tokens is the audited way in for
// callers.
package token
