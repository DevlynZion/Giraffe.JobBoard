// Package ticket creates tickets and reads them back (Design §4.1, §4.2 r7-r8; Database-Design
// §6.4, §7.3, §10.2). Create needs board membership (a board the caller is not a member of is
// not_found) and takes a title (one line, 1 to 200 characters), an optional Markdown description (at
// most 64 KB, stored once in text_blob by its SHA-256), a priority (urgent, high, medium or low; the
// board's default_priority when left out) and a column, Backlog unless Ready is asked for. Creating
// in Ready needs authz.CreateInReady (a human, an agent with the triage permission, or any agent when
// policy_agents_approve_ready is on) and records approved_by and approved_at. Asking for urgent or
// high above the board's default priority needs authz.RaisePriority (policy_agents_raise_priority
// for plain agents). A title or description that secretscan flags is refused as possible_secret
// unless the request confirms it. The number is the board's next_ticket_number, which then
// increases; before the task-store transaction Create raises the ticket counter_high_water mark in
// security.db, in blocks of 100, whenever the number passes it, so a restored task store never
// hands out a number again; if the counter moves before the transaction runs, Create starts over. A
// new ticket goes to the end of its column (rank.Between(last, "")), takes the board's default
// branch as its base branch and is written in one write-pipeline transaction with a ticket.create
// activity entry and a ticket board event; a keyed retry replays the stored ticket. Show reads a
// ticket by its ID, <KEY>-<number> in any letter case, for members of its board only (others and
// cleared-out tickets are not_found), with every field of Design §4.1 and the derived ones: claim
// or review hold, review claim, epic, AI agent and model, labels, links, subtasks, comment count,
// blockers and the tickets it blocks, and with the first page of its comments. Edit changes the
// fields a patch names, in one write-pipeline
// transaction (Design §4.1, §4.2 r8-r9, §4.7, §4.8, §12): title and description need the ticket's
// current revision, or the edit is a conflict naming it; priority, assignee, AI agent and model,
// branch and base branch are last-write-wins. Raising to urgent or high needs
// authz.RaisePriority; the assignee must be an active board member; AI agent and model must be
// catalogue entries, the model of that agent, and not retired unless unchanged; the branch and base
// branch need the claim holder or a human, and a set base branch becomes manual. authz.EditTicket
// keeps a held ticket to its holder and humans. When an account without authz.ApproveIntoReady
// changes the title, description, AI agent or model of a ticket in Ready, it returns to the end of
// Backlog with a ticket.move entry; on an open ticket in In Progress or Review such a change stays there
// but clears approved_at and approved_by, with a ticket.edit entry for approved_by. Each changed field gets a ticket.edit entry with its old and new
// value (the description by blob hash), the revision rises once, and one ticket board event lists
// the new values; an edit that changes nothing writes nothing. AddLabel and RemoveLabel change one
// label at a time (Design §4.1, §12; Database-Design §6.5) under authz.EditTicket and without a
// revision, so changes to different labels never conflict. A label name is trimmed, 1 to 50
// characters without control characters, not "." or ".." when added, and matched per board ignoring
// ASCII case; AddLabel creates the board label on first use, allows 100 labels per ticket and does
// nothing when the ticket has the label, and otherwise scans the name for secrets like a
// title; RemoveLabel scans nothing and is not_found when the ticket does not have the label. Each change raises the revision and writes a
// ticket.edit entry for the field labels, with the name as its new or old value, and a ticket board
// event with the ticket's full label list. ListLabels returns a board's labels by name, including
// those no ticket has any more. AddSubtask, SetSubtaskDone, EditSubtask, MoveSubtask and RemoveSubtask
// change one checklist item at a time (Design §4.5, §12; Database-Design §6.6) under authz.EditTicket
// and without a revision. A text is trimmed, one line of 1 to 200 characters, and scanned for secrets
// like a title; a ticket has at most 100 subtasks, ordered by rank.Between keys, and a new one goes to
// the bottom unless a position is named. Each change raises the revision and writes a ticket.edit entry
// for the field subtasks, with the item before and after, and a ticket board event with the full list;
// one that alters nothing writes nothing. AddLink and RemoveLink change one link at a time (Design
// §4.1, §10.2; Database-Design §6.7) under authz.EditTicket and without a revision, and never call
// GitHub; a pr of the repository the board is linked to gets its pull_request row. A link is a pr
// (https://github.com/<owner>/<repo>/pull/<number> only, parsed into PullRequest), a branch (a valid
// Git branch name), or an issue or url (http or https, without a user name or password),
// scanned for secrets like a title; a ticket has at most 100.
// Adding a kind and
// value the ticket already has returns the existing link and writes nothing. Each change raises the
// revision and writes a ticket.edit entry for the field links, with the link as its new or old value,
// and a ticket board event with the full list. Move takes a ticket to any column a rule does not
// forbid (Design §4.2 r1, r4, r5, r7, r8), in one write-pipeline transaction, under authz.MoveTicket:
// entering Ready needs authz.ApproveIntoReady and records the approval, entering In Progress is
// refused because it needs a claim, and a closed ticket is a conflict. Review to Done follows the
// same rules as any move, whatever the board's review model, and does not check that a review took
// place. An agent with only the review claim may move the ticket to Done and nowhere else: otherwise
// it finishes with Approve or a request for changes. Entering Done sets done_at (wall clock) and
// done_itime (instance clock, read before the transaction because the clock's own tick waits for the
// writer while it holds the clock lock), leaving it clears both, and either recounts
// unfinished_blockers of the tickets it blocks. Entering Review sets review_entered_at and records
// the claim holder, if any, as the author; leaving it clears agent_approved_at and agent_approved_by.
// The position (before or after an open ticket of the target column, top or bottom) becomes a
// rank.Between key among all tickets of the column; no position means the bottom of a new column or
// the same place in the current one. Hooks added with OnLeave run in the move transaction whenever a
// ticket leaves its column, before it is updated. A move writes one ticket.move entry (field column,
// or rank for a reorder) and one ticket board event.
// Close takes a ticket off the board from any column (Design §4.3) under authz.CloseTicket. It runs
// the OnLeave hooks with Leave.Closed set and To equal to From, keeps the column, records closed_at,
// closed_by and the optional reason (one line, at most 200 characters, checked by secretscan) and
// clears the agent review approval. Reopen puts a closed ticket at the bottom of Backlog, or of
// another column under the rules of Move: Ready needs authz.ApproveIntoReady and records the approval,
// In Progress is refused, and Done from a ticket closed in Review needs authz.ApproveReview under the
// board's review model (a human under mixed), which a move does not. It sets
// done_at and done_itime anew when it enters Done and clears them otherwise; closed_at, closed_by and
// the reason keep the most recent closure. Closing a closed ticket or reopening an open one is a
// conflict. Both recount unfinished_blockers of the tickets it blocks and write one activity entry
// (ticket.close with field close_reason, ticket.reopen with field column) and one ticket board event.
// ArchiveList returns a board's closed tickets, newest closed first, in keyset pages of 50 (at most
// 200) with an opaque cursor over closed_at and the ticket's row ID. List returns compact rows of a
// board's tickets (Design §11.1, §11.3; Database-Design §6.4) by column, priority, rank and creation
// time: Backlog to Review unless the filter names columns, where closed stands for all closed tickets
// and comes last. Its pages hold list_default_limit tickets unless a limit is given, at most 200, with
// an opaque cursor over that order. Each row names the ticket's linked pull requests with the status
// last fetched from GitHub and when, or without a status when none was fetched, and its Place, the values it is
// ordered by within its column. ListOpen returns the same rows for up to 200 tickets named by number, leaving
// out those that are closed, cleared out or unknown, or do not match a Filter without columns. List and ArchiveList take the same Filter, whose parts must all
// match: columns, label, priority, assignee, holder of the claim or review hold, requested AI agent,
// blocked, flagged, epic, and text, of which every word must occur in the title, description or
// comments; NoOpenEpic, which only the web board uses, keeps the tickets without an epic and those whose
// epic is closed. An unknown account, AI agent or epic is invalid_input. AddComment, EditComment and
// RemoveComment change one comment (Design §4.1, §12; Database-Design §6.8) under authz.Comment, so
// every board member may comment, also on a held or closed ticket. A body is Markdown of at most 64 KB,
// not blank, stored in text_blob and checked by secretscan. Only the author edits, naming the comment's
// current revision or the edit is a conflict naming it; the author or a human removes, which leaves a
// tombstone without the body. Each change writes one comment.add, comment.edit or comment.remove entry
// with the body's blob hash and one comment board event that names the ticket; it leaves the ticket's
// own revision and updated_at alone, so a comment never makes a title or description edit stale. A
// comment write by the claim holder or the agent holding the review claim calls the ClaimToucher set
// with TouchClaims in the same transaction, with the instance clock read before it; so does every other
// write to the ticket by that account. ListComments pages
// a ticket's comments, oldest first, tombstones included, with the same limits and cursor form as the
// archive. History pages a ticket's activity (Design §7.1; Database-Design §7.4), newest first, with the
// same limits, for members of its board; a redacted entry shows its tombstone. AddDependency and RemoveDependency change one blocker at a time (Design §4.4;
// Database-Design §6.9) under authz.ChangeDependencies and without a revision. A blocker is another
// ticket of the same board that is not itself blocked by this one, directly or through others (a cycle
// is a conflict); adding one the ticket has changes nothing. Removing one from an open ticket in Ready
// also needs authz.ApproveIntoReady, and an automatic dependency is never removed by hand. Each change
// raises the blocked ticket's revision and writes a ticket.edit entry for the field blocked_by, with
// the blocker's ID as its new or old value, and a ticket board event with all its blockers' IDs.
// unfinished_blockers is always recounted, never stepped up or down: for the ticket whose dependency
// changed, and through OnStageChange for the tickets a ticket blocks. Every transaction that takes a
// ticket into or out of Done, closes it or reopens it calls OnStageChange after the update. Open gives the
// claim service one ticket inside its own transaction: StartWork moves it to the bottom of In Progress,
// the only way in, runs the OnLeave hooks, records the branch if none is set and clears the attention
// flag; ClearAttention clears it for a human without a claim, with a ticket.edit entry for the field
// attention; StopWork moves it from In Progress to Ready, Backlog or Done like a move, but for a caller
// who may not approve it goes into Ready only with the approval it still has. ReturnStale moves a ticket
// whose claim went stale to the bottom of Ready, or of Backlog when an edit dropped its approval, with the
// attention flag and its reason, and leaves the activity to the claim service. For the review service, HandOver
// and Approve move like Move, CanRequestChanges checks the caller and the column, and ReturnForChanges and
// ReturnWithoutAuthor take a ticket out of Review to In Progress, or to Ready with the attention flag (Backlog
// when it has no approval and the caller may not give one), with one review.request_changes entry. A ticket is in at most one epic
// of its own board (Design §4.6; Database-Design §6.3): Create takes one, and SetEpic adds the ticket to
// an epic, moves it to another or removes it under authz.ChangeEpicMembership and authz.EditTicket,
// without a revision. A closed epic takes no ticket (conflict). A change raises the ticket's revision,
// sets the updated_at of each epic involved and writes a ticket.edit entry for the field epic, with the
// epic IDs, and one ticket board event per epic involved. Every ticket event of a ticket in an epic
// carries its epic_id. CloseWithEpic closes one ticket inside the transaction that closes its epic.
// FindBoard, FindEpicID and ListByID give the claim service a member board, an epic filter and compact
// rows in a chosen order inside its own transaction; Read runs a read transaction, and
// Opened.RecordBranch records the branch of a ticket that has none.
// A ticket takes the branch of its epic as its base branch, with source epic, unless its own is manual; it
// takes the board's default branch again when it leaves. The merge ticket of an epic with a branch has an
// automatic dependency on every other ticket of the epic, finished or not: unfinished_blockers counts only
// the unfinished ones, and the cycle check sees them all, so a ticket that waits for the merge ticket cannot
// join. A dependency added by hand becomes automatic when its blocker joins, and goes when it leaves. The
// merge ticket cannot change epics, its branches follow the epic, and Move, StopWork, Close, CloseWithEpic
// and Reopen refuse to finish it as blocked while a blocker is unfinished; OverrideMerge skips only that
// rule and writes a ticket.merge_override entry with the reason. Closing it closes its epic in the same
// transaction, whatever the state of the epic's other tickets. CreateMergeTicket, UpdateMergeTicket,
// RetireMergeTicket and InheritBaseBranch are the ticket side of a change to the epic's branch.
// AutoClose is the housekeeping job for Design §4.3 and §5.6 (Database-Design §11.5): it closes up to AutoCloseBatch
// tickets that have been in Done for their board's auto_close_after_ms on the instance clock (0 means never), outside
// grace and maintenance, oldest first. Each closes in its own transaction, after it is checked again, as the system and
// with the reason auto-closed. A merge ticket in Done counts as landed, so it closes, and closes its epic, even when a
// ticket that joined later is unfinished.
// CreateImported creates one Backlog ticket of an issue import inside the transaction of the issueimport
// service, with its labels and its issue link; WithNumbers reserves the ticket numbers of a batch.
package ticket
