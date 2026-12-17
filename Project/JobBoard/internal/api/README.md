# internal/api

HTTP/JSON handlers for the versioned `/api/v1/…` endpoints, described by an OpenAPI document. They translate HTTP to service calls and back, and map errors to the published error codes. The HTTP server also lives here: plain HTTP on loopback (Solo) or TLS 1.3 on the network (Team), routing, request size limits, timeouts, structured access logging with redaction, the rate limiter (per-account and global token buckets answering "rate limited" with a retry time) and the idempotency guard (replays the stored result for a retried request key, or records the new result in the same transaction).

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
