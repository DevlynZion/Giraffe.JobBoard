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
// blockers and the tickets it blocks.
package ticket
