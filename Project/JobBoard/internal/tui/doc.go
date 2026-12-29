// Package tui is the bubbletea terminal UI (Design §11.2, §11.4): a full-screen board whose ticket rows
// are grouped under collapsible columns, with a detail pane for one ticket. Run opens the board's event
// stream first and reads the board after it, so no change falls between the two. A change reloads only
// the columns it can touch: the ticket's own old and new column, or every shown column when it can
// alter which tickets are blocked. The open ticket is read again when a change names it, a ticket it is
// related to, its epic or the board, or arrives while it is being read. Done is read when it is first
// unfolded. Changes are collected for a quarter of a second, and loads start at least a second apart. A
// lost connection (client.Error.ConnectionLost) keeps the last data on screen under a stale banner,
// blocks writes and reconnects after a random delay of at most 4 s that grows to at most 60 s; writes
// are allowed again only after the board and the open ticket were read anew. A refusal of the board or
// its stream, or an ended sign-in, stops the retries and says why. A refusal of one ticket shows only
// in the detail pane. All text from the instance is sanitised when it arrives.
//
// The shortcuts of actions.go run one write at a time through save. A move is drawn at once (shift) and
// put back when it is refused; moving into In Progress claims the ticket. A text is a draft: it is typed
// in a prompt or written in the program EDITOR names, and a refusal opens a dialog that keeps it. The
// dialog confirms a possible secret, or shows the saved text after a revision conflict. A write whose
// outcome is unknown is retried with the same request key. A write that needs step-up confirmation shows
// the link, waits for the decision and is then sent again. After every write the columns and the open
// ticket it touches are read again.
//
// The groups of model hold the tickets by column, whatever the grouping: find gives a place in them. The
// cursor points into sections, which are those groups or, while the board is grouped by epic (epics.go),
// one group per open epic built from them. Change the groups inside rearrange, which keeps the cursor on
// its ticket. While grouped by epic, a change that can alter an epic's progress reads the epics again.
package tui
