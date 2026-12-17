// Package auth resolves every request to one account through an API token (SHA-256 lookup), a web
// session cookie, the invitation, bootstrap, recovery and enrollment flows, WebAuthn passkeys (no
// passwords) or CLI sign-in approval. It also does step-up confirmation and rate-limits failed
// attempts.
package auth
