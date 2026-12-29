// Package events holds the event hub and the work waiters. The hub fans committed board events out
// in memory to SSE subscribers and to claim-next waiters; events are also persisted, so the hub can
// be rebuilt from the database. The waiters hold claim-next and review-next requests that are
// waiting for work (long-poll, up to 90 s) and wake them one at a time when a ticket becomes
// available: each board has a first-in, first-out line, and every newly available ticket wakes one
// waiter. A waiter that does not take its ticket keeps its place, and the ticket goes to the next one.
// A ticket sent back for changes wakes only the waiters of its author. Review-next requests stand in a
// second line per board, which a ticket joins when it enters Review or its review claim ends.
// Requests that wait for a ticket's pull requests stand in no line: a pull_request event wakes all those
// of the tickets it names, and the GitHub gateway wakes those of a board or of all boards.
package events
