// Package api holds the HTTP/JSON handlers for the versioned /api/v1/… endpoints, described by an
// OpenAPI document. They translate HTTP to service calls and back, and map errors to the published
// error codes. The HTTP server also lives here: plain HTTP on loopback (Solo) or TLS 1.3 on the
// network (Team), routing, request size limits, timeouts, structured access logging with redaction,
// the rate limiter (per-account and global token buckets answering "rate limited" with a retry
// time) and the idempotency guard (replays the stored result for a retried request key, or records
// the new result in the same transaction).
//
// Each API area lives in its own file, internal/api/<area>.go, which adds its routes with
// func init() { Register(func(r *Router) { … }) } and so touches no shared file, and documents them
// in its own OpenAPI fragment, internal/api/openapi/<area>.yaml. A fragment holds only paths and
// components; base.yaml holds the rest. The fragments are merged into /api/v1/openapi.json when the
// handler is built, a path or component defined twice is refused, and a test fails for any
// registered /api/v1 route without a documented operation. Routes use net/http patterns. POST, PUT,
// PATCH and DELETE are writes: they need an Idempotency-Key header and are refused with
// client_too_old when the Jobboard-Client-Version header names a version below the minimum (a missing
// or unparseable version is let through). Every response carries the minimum and recommended client
// versions. Bodies are limited to 1 MiB (too_large). Long polls and event streams register with
// LongPoll and EventStream, which lift the server's read and write deadlines for that request only.
// Solo listens on 127.0.0.1 and ::1 (the latter when the machine has IPv6); any other address is
// refused, because network listening needs the Team profile, which is on hold. The access log and
// every other log line go through a redacting slog handler that removes Authorization and cookie
// values and every jbt_ token.
package api
