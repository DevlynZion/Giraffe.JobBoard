// Package helper is the heartbeat helper: it watches the initiating agent process (process ID and
// start time), sends jittered heartbeats on one kept-alive connection, retries with back-off, marks
// the claim "at risk" and exits when the session or claim ends. SpawnHelper starts it as a detached
// process after an agent's claim, Run is that process, and AtRisk lists the marks for the CLI. SelfTest
// starts the program in the same way with --selftest, where CheckEnvironment tries what a helper needs. The
// files it keeps, one set per agent session, are in the sessions folder of the user configuration.
package helper
