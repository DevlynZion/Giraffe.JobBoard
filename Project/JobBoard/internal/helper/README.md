# internal/helper

Heartbeat helper: watches the initiating agent process (process ID and start time), sends jittered heartbeats on one kept-alive connection, retries with back-off, marks the claim "at risk" and exits when the session or claim ends.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
