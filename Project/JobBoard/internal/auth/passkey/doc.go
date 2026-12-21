// Package passkey runs the WebAuthn ceremonies humans sign in with, using go-webauthn. The relying
// party ID is localhost and the only accepted origin is http://localhost:<port> (Solo). A ceremony's
// state stays in memory, keyed by a random ID, for 5 minutes and can be finished once. Registration
// is for active human accounts only and asks for a discoverable credential with user verification;
// sign-in uses discoverable credentials and creates a web session; re-authentication checks one of
// the session account's own passkeys and records web_session.last_reauth_at for step-up. The user
// handle is the account ID as 8 big-endian bytes. A sign count that does not increase (when either
// side is non-zero) refuses the assertion. Revoking writes revoked_credential (kind passkey) and a
// passkey.revoke event to the security store first, then sets revoked_at. Sign-ins log signin.ok or
// signin.fail and registrations log passkey.add.
package passkey
