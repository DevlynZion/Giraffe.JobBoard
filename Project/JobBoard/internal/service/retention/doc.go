// Package retention deletes short-lived rows that have outlived their use, so the databases stay
// small (Database-Design §8.3). Run is the housekeeping job retention: it deletes at most Batch rows
// per table in one transaction each, per board for board events, and reports more work while any batch
// was full. Ages are measured on the wall clock, because these are not timed product rules, and a row
// exactly at its limit is kept. Board events always go oldest first with no gap, so a client that
// resumes from before the window, or whose missed events are pruned while it resumes, is told to
// refresh. An ended agent session is kept while a claim still names it, or while the claim that took
// its ticket over is live. Security events follow the
// security_log_retention_ms setting, read on every run. A failing table does not stop the others.
// Pruning records no activity and sends no events.
package retention
