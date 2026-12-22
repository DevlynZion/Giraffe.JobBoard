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
// or review hold, review claim, epic, AI agent and model, labels, links, subtask and comment counts,
// blockers and the tickets it blocks. Edit changes the fields a patch names, in one write-pipeline
// transaction (Design §4.1, §4.2 r8-r9, §4.7, §4.8, §12): title and description need the ticket's
// current revision, or the edit is a conflict naming it; priority, assignee, AI agent and model,
// branch and base branch are last-write-wins. Raising to urgent or high needs
// authz.RaisePriority; the assignee must be an active board member; AI agent and model must be
// catalogue entries, the model of that agent, and not retired unless unchanged; the branch and base
// branch need the claim holder or a human, and a set base branch becomes manual. authz.EditTicket
// keeps a held ticket to its holder and humans. When an account without authz.ApproveIntoReady
// changes the title, description, AI agent or model of a ticket in Ready, it returns to the end of
// Backlog with a ticket.move entry. Each changed field gets a ticket.edit entry with its old and new
// value (the description by blob hash), the revision rises once, and one ticket board event lists
// the new values; an edit that changes nothing writes nothing. AddLabel and RemoveLabel change one
// label at a time (Design §4.1, §12; Database-Design §6.5) under authz.EditTicket and without a
// revision, so changes to different labels never conflict. A label name is trimmed, 1 to 50
// characters without control characters, and matched per board ignoring ASCII case; AddLabel creates
// the board label on first use, allows 100 labels per ticket and does nothing when the ticket has
// the label; RemoveLabel is not_found when it does not. Each change raises the revision and writes a
// ticket.edit entry for the field labels, with the name as its new or old value, and a ticket board
// event with the ticket's full label list. ListLabels returns a board's labels by name, including
// those no ticket has any more.
package ticket
