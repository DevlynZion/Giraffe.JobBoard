// Package passkey runs the WebAuthn ceremonies humans sign in with, using go-webauthn. The relying
// party ID is localhost and the only accepted origin is http://localhost:<port> (Solo). A ceremony's
// state stays in memory, keyed by a random ID, for 5 minutes and can be finished once. One source
// address can hold at most 20 pending ceremonies of any kind (MaxCeremoniesPerSource) and all of them
// together 10,000 (MaxCeremonies); beyond either cap a begin answers rate_limited. Registration
// is for active human accounts only and asks for a discoverable credential with user verification;
// sign-in uses discoverable credentials and creates a web session; re-authentication checks one of
// the session account's own passkeys and records web_session.last_reauth_at for step-up. The user
// handle is the account ID in decimal ASCII. A sign count that does not increase (when either
// side is non-zero) refuses the assertion. Revoking writes revoked_credential (kind passkey) and a
// passkey.revoke event to the security store first, then sets revoked_at; renaming one writes passkey.rename the same way. Sign-ins log signin.ok or
// signin.fail and registrations log passkey.add. BeginBootstrap and FinishBootstrap make the first
// administrator with the instance's one-time bootstrap code, without a web session: begin checks the code (constant-time against its stored SHA-256) and the new account's
// name, and registers for the account ID the next insert will get; finish writes bootstrap.use and
// passkey.add to the security store first and then, in one task-store transaction, uses up the code,
// creates the human account, stores the passkey and creates the web session, refusing with conflict
// (and rolling back) if another account took that ID meanwhile. A wrong or used code answers
// forbidden, logs bootstrap.fail and counts as a failed authentication from the address; while the
// address is locked out a wrong code answers rate_limited instead. BootstrapUsed runs after success.
// BeginJoin and FinishJoin do the same for another human with an invitation code (see auth/invite),
// which also needs no web session. Their name defaults to the suggested one, their
// refusals log invite.fail, and finish writes invite.use, passkey.add and revoked_credential (kind
// invitation) to the security store as the last step before its task-store transaction commits, so a
// join that fails leaves the invitation unused. BeginRecovery and FinishRecovery register a new
// passkey for an existing human with a recovery code (see auth/recovery), also without a web
// session. Finish uses up the code, revokes the account's old passkeys unless begin was told to keep
// them, stores the new one and creates the web session in one transaction, with recovery.use,
// passkey.revoke, passkey.add and their revoked_credential rows as its last step; refusals log
// recovery.fail.
package passkey
