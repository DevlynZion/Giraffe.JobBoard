// Package scheduler runs housekeeping on the instance clock: stale-claim and stale-review-claim
// detection, auto-close, idle-disable of agents, clear-out purge, retention pruning, backups and
// scheduled PR sync. One goroutine ticks the instance clock (service/instance) every second and then
// runs the due jobs one after another. Each job runs at its interval on the instance clock and works
// in small batches, each in its own short transaction; a job that reports more work runs again on
// the next tick. Jobs that respect grace do nothing before the grace deadline, and no job runs in
// maintenance mode. Errors and panics in a job are logged and never stop the other jobs, and Stop waits for the
// running job to finish.
package scheduler
