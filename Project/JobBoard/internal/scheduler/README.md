# internal/scheduler

Scheduler and instance clock. The scheduler runs housekeeping on the instance clock: stale-claim and stale-review-claim detection, auto-close, idle-disable of agents, clear-out purge, retention pruning, backups and scheduled PR sync. The instance clock keeps the "running time" that timers use, so time does not pass while the instance is down or in maintenance mode.

Source: `Document/Architecture.md` §3.1, §3.2 and §3.3.
