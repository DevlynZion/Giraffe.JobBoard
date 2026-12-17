# internal/auth

Authentication: resolves every request to one account through an API token (SHA-256 lookup), a web session cookie, the invitation, bootstrap, recovery and enrollment flows, WebAuthn passkeys (no passwords) or CLI sign-in approval. Also step-up confirmation. Rate-limits failed attempts.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
