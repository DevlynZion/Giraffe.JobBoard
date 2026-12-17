// Package helper is the heartbeat helper: it watches the initiating agent process (process ID and
// start time), sends jittered heartbeats on one kept-alive connection, retries with back-off, marks
// the claim "at risk" and exits when the session or claim ends.
package helper
