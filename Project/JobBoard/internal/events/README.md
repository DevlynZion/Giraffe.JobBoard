# internal/events

Event hub and work waiters. The hub fans committed board events out in memory to SSE subscribers and to claim-next waiters; events are also persisted, so the hub can be rebuilt from the database. The waiters hold claim-next and review-next requests that are waiting for work (long-poll, up to 90 s) and wake them one at a time when a ticket becomes available.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
