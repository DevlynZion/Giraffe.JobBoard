// Package board holds boards and their member lists (Design §3, Database-Design §6.1, §6.1.1,
// §6.2). A board key is 2 to 6 uppercase letters A-Z and is never reused: Create and a key change
// refuse any key another board has ever had, the former keys of renamed boards and deleted boards
// included (board_key_reservation, kept by triggers), and any key with a counter high-water mark in
// security.db, which survives a restore of the task store; a board may go back to one of its own
// former keys. SuggestKey skips the same keys. The key can change only
// while the board has had no ticket (next_ticket_number = 1); the name (1 to 200 characters) and the
// default branch (a valid Git branch name, main when none is given) stay editable. Create, Update,
// Archive and Restore are human-only administrative actions (board.create, board.update,
// board.archive, board.restore): an agent, or a human token without administrative scope, gets
// forbidden. Called without a step-up ID they check their input and the board's state, then record
// a step-up for the exact canonical parameters and answer step_up_required with its ID and link;
// called with an approved step-up they consume it in the same write-pipeline transaction as the
// change, together with the activity entries and a board live-update event, so a failed change
// leaves the step-up unused. A keyed retry replays the stored board. Create makes every human
// account a member of the new board; AddToAllBoards adds a new human to every board that is not
// deleted, and AddMember adds one account (an agent at enrollment) to one board. Get and List show
// only boards the account is a member of and never deleted ones; List shows either the active or
// the archived boards, and Get reads an archived board too. SuggestKey abbreviates a repository
// name: the initials of its words (split on - _ . spaces, other non-letters and case changes),
// then shorter initials, then longer word prefixes, then added letters, the first one that is a
// valid key no board has ever used, so Giraffe.JobBoard gives GJB, or GJ when GJB is taken.
// Delete (board.delete, the same step-up flow) works only on a board without any ticket row, tickets a
// clear-out still hides included. It sets deleted_at, keeps the row so the key stays reserved, and writes
// the security event board.delete last.
// LinkRepository and UnlinkRepository (board.link_repository, board.unlink_repository, the same step-up
// flow; Design §10.2) keep the board's GitHub repository. LinkRepository asks GitHub, outside any
// transaction, before it records the step-up; the confirmed call links what the step-up holds and asks
// nothing. The numeric ID tells a renamed repository from another one. The default branch follows the
// repository's only while the board has had no ticket.
// GrantTriage and RevokeTriage change an agent member's triage permission on one board (Design §6.5)
// with the same step-up flow (triage.grant, triage.revoke). Each also writes a security event of that
// name as the last step before the commit, so no change is made without its event. A human member is
// invalid_input, and a change already in place is a conflict.
package board
