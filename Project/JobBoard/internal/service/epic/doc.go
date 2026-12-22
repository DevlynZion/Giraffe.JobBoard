// Package epic groups the tickets of one board into big features (Design §4.6; Database-Design §6.3,
// §11.3). An epic has no column and no claim. Every call needs board membership; an epic of any other
// board, or one hidden by clear-out, is not_found. An epic's ID is <KEY>-E<number>, numbered per board
// apart from tickets by the board's next_epic_number, with its own counter_high_water mark in
// security.db raised before the task store is written, so a number is never used twice. Create takes a
// title (one line, 1 to 200 characters), an optional Markdown description and an optional colour;
// without one the epic gets the next colour of the fixed Palette in turn, by its number. Edit changes
// title, description and colour: the first two need the epic's current revision, or the edit is a
// conflict naming it; the colour is last-write-wins. Text that secretscan flags is refused as
// possible_secret unless confirmed. SetTicketEpic adds a ticket to an epic of its own board, moves it
// to another or removes it. Progress is counted from the tickets on every read and never stored:
// tickets per column, closed ones apart, the share that is Done or Closed as a whole percent rounded
// down (none without tickets), and how many that are not closed are blocked or have the attention flag.
// Close is open to every member once all tickets are closed. Before that it needs
// authz.CloseEpicWithOpenTickets, is a conflict while an open ticket is claimed or in Review, and is a
// conflict with the warning to show until the caller confirms it; it then closes the remaining tickets
// in the same transaction. Reopen opens the epic only, not its tickets, and keeps closed_at and
// closed_by of the last closure. Delete works only on an epic no ticket belongs to. It returns the epic
// without its description and voids the stored responses that name the epic, because a later redaction
// can no longer find them by its ID. List pages a board's epics, open ones first, then the most
// recently updated: an edit, a close, a reopen or a change of its tickets' membership updates an epic,
// work on its tickets does not.
// SetBranch is human-only and sets, changes or removes the epic's integration branch and the branch it
// merges into, by default the board's default branch. Tickets whose base branch is not manual follow the
// epic branch, and return to the board's default branch when it is removed. The first branch creates the
// epic's one merge ticket, in Ready when the epic has unfinished tickets and in Backlog otherwise; a
// change updates it; removal closes it as "no longer needed", makes it an ordinary ticket and is a
// conflict while it is claimed or in Review. A closed epic keeps its branch. The state of the merge ticket
// (waiting for a number of tickets, ready, merging, merged) is derived on every read. OverrideMerge moves
// a blocked merge ticket to Done or closes it. It needs authz.MergeTicketOverride, a reason, and a step-up
// for the exact ticket, outcome, reason and list of unfinished blockers, and writes the security event
// merge.override with them just before the transaction commits. Each write is one write-pipeline transaction with an epic activity
// entry and an epic board event; one that alters nothing writes nothing.
package epic
