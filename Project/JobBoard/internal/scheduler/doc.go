// Package scheduler holds the scheduler and the instance clock. The scheduler runs housekeeping on
// the instance clock: stale-claim and stale-review-claim detection, auto-close, idle-disable of
// agents, clear-out purge, retention pruning, backups and scheduled PR sync. The instance clock
// keeps the "running time" that timers use, so time does not pass while the instance is down or in
// maintenance mode.
package scheduler
