// Package session creates and checks the account-backed browser sessions humans get after signing in
// with a passkey. The cookie jb_session holds 32 random bytes in base64url form; only its SHA-256 is
// stored in web_session. The cookie is HttpOnly, SameSite=Strict, Path=/ and Secure unless the
// request reached the instance over plain HTTP on loopback from a loopback peer. A session ends 12
// hours after it was last seen or 7 days after it was created, whichever comes first, and is valid
// only in the epoch it was created in, for an active human account. The CSRF token is HMAC-SHA256
// keyed with the cookie value over the string "csrf", derived on each request and never stored.
// End signs a session out. Check tells whether a session is still valid without counting as activity: it
// changes no last-seen time and counts no failure. CreateIn creates a session inside a caller's task-store transaction, for flows that create the
// account in the same transaction.
package session
