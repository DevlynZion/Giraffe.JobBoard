// Package token issues, revokes and checks API tokens. A token is jbt_ followed by the base62 form
// of 32 random bytes (43 characters); only its SHA-256 is stored, with its last 4 characters as a
// hint. Revoking writes revoked_credential and a token.revoke event in security.db first, then sets
// revoked_at in the task store. Authenticate looks a token up by its hash and rejects it when it is
// malformed, unknown, revoked or expired (identity_not_resolved) or when its account is disabled
// (account_disabled); every rejection is counted per source for the rate limiter. A token the
// client says came from the environment never gets administrative scope; this is defence in depth,
// because the client reports the source itself, and step-up confirmation stays the real guard for
// administrative actions. The token's last use, client version and the account's last activity are
// written at most once per minute per token. Like service/instance, this package writes its own
// short task-store transactions instead of going through service/write: these rows record no
// activity and emit no live events, and revocation must commit in security.db first.
package token
