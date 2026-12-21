// Package api holds the HTTP/JSON handlers for the versioned /api/v1/… endpoints, described by an
// OpenAPI document. They translate HTTP to service calls and back, and map errors to the published
// error codes. The HTTP server also lives here: plain HTTP on loopback (Solo) or TLS 1.3 on the
// network (Team), routing, request size limits, timeouts, structured access logging with redaction,
// the rate limiter (per-account and global token buckets answering "rate limited" with a retry
// time) and the idempotency guard (replays the stored result for a retried request key, or records
// the new result in the same transaction). Every /api/v1 route not registered as public first
// resolves the caller through the Authenticator (an API token, see auth/token, or the jb_session
// web session cookie, see auth/session, whose writes also need the CSRF token) and puts the
// auth.Principal in the request context; without an Authenticator those routes fail closed. Each
// API area registers its routes from init() in its own file internal/api/<area>.go and documents
// them in internal/api/openapi/<area>.yaml; the rules are in Architecture.md §5.4.
package api
