// Package clearout permanently removes the closed tickets of one board that were closed before a chosen
// moment (Design §8, Database-Design §8.1, §8.2). A Choice is an age (7d, 6w, 3mo, 1y), a date or time,
// or all; Resolve turns it into a Cutoff in whole seconds, rounded down, and only what was closed before
// it is selected. A closed epic goes with them when it was closed before the cutoff too and all its
// tickets are in the same clear-out; one whose tickets another clear-out still hides stays, because that
// clear-out can be undone. Everything here is for humans with administrative scope. Preview counts and
// changes nothing. Run takes the absolute cutoff and the counts the human saw: other counts, or nothing
// to remove, are a conflict. With step-up confirmation (clearout.run, described by the preview's text) it
// makes sure of a backup of at most 24 hours old before its transaction, then hides the rows by setting
// their clearout_id, recounts the unfinished blockers of dependants, and writes one activity entry, one
// board event and the security event clearout. Undo (clearout.undo, with step-up) brings everything back
// until the grace period, clearout_grace_ms of instance running time, is over; Recent lists the last runs
// of a board with the time left to undo them. Run and Undo read the instance
// clock before their transaction, because its tick waits for the writer while it holds the clock lock. Purger is the housekeeping
// job after that: at most PurgeBatch tickets of each clear-out per run, which take their comments,
// subtasks, links, labels, dependencies, claims and activity along, then the epics, whose own history
// stays without them, then the texts nothing refers to any more, and last it compacts the search index
// and marks the clear-out as purged. An interrupted purge continues at the next run.
package clearout
