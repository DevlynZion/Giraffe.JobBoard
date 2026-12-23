// Package claim gives one account at a time the exclusive right to work on a ticket (Design §4.2
// r2-r5, §4.7, §5.1; Architecture §6.1; Database-Design §7.1, §7.2). Claim takes a named ticket in
// one write-pipeline transaction, so of two accounts claiming the same ticket exactly one wins. A
// ticket with a claim is already_claimed (details name the holder and since when), whoever asks.
// Agents may claim only open tickets in Ready, tickets with the attention flag only while
// allow_agent_stale_takeover is on, and no more per board than max_active_claims_per_agent, counting
// their claims and review claims but not review holds (claim_limit). Humans may claim from Backlog,
// Ready or Review, without a limit. A ticket in another column or a closed one is a conflict, and one
// with unfinished blockers is blocked, with their numbers. Claim moves the ticket to the bottom of In
// Progress, clears the attention flag and records the caller's branch when the ticket has none; a
// different recorded branch stays and gives the warning branch_mismatch. An agent's claim starts its
// stale timeout on the instance clock and gets an agent_session with a random public ID and the
// process that asked, and the result carries the heartbeat interval; a human's claim has neither.
// A claim on a flagged ticket whose last claim went stale records the handoff in taken_over_from and in
// history. The ticket's latest claim entry must be claim.stale: one claimed, taken over, released or sent
// back from Review since has no handoff. The minutes of inactivity are the stale timeout plus the time since that entry.
// The result's Note tells the new holder the reason of the attention flag the claim cleared and that handoff.
// Takeover (Design §5.4) gives a human the live claim an agent holds on a ticket in In Progress:
// unconfirmed it is a conflict whose details carry the warning to show; confirmed it replaces the claim
// in one transaction, ends the agent's session as taken_over, and writes claim.takeover activity, a
// claim event and the security event takeover. Until the new claim ends, the ticket service refuses
// every write by the old agent on the ticket as taken_over. Agents are forbidden, and a human's claim
// is a conflict, because any human can release it.
// Release, for the holder or a human, moves a claimed ticket from In Progress to Ready, Backlog
// or Done without flags; from another column it is a conflict, so it never stands in for a review.
// Released into Ready it is approved anew when the caller may approve; otherwise it keeps its approval,
// and is refused as forbidden when it has none left, because an account that may not approve changed its
// title, description, AI agent or model since. New hooks the package into ticket.Service: a ticket that
// leaves its column or is closed loses its claim, review hold and review claim, and their agent
// sessions end with the reason (released, done, approved or taken_over). A move into Review ends the
// session with the reason review and turns the claim into a review hold without a heartbeat (claim.review_hold).
// That ends a takeover too: the hold and a later claim of the same holder no longer name whom it was taken
// from. A ticket sent back for changes turns the hold into a claim again (claim.return), last seen at that
// moment when an agent holds it, and ends the review claim as changes_requested. Change runs a review service
// change in the same way as a claim, and CheckBlocked is the blocked rule of Claim.
// Touch moves last_seen forward for the agent holding the claim or review claim; ticket writes by the
// holder call it. Claims write claim.acquire and claim.release activity and claim board events that name the ticket.
// Sessions serves the heartbeat helper (Design §5.3, Architecture §6.2). Heartbeat moves last_seen of the
// claim or review claim of that very session forward, writes no activity, event or request key, and
// returns the heartbeat interval and the board's stale timeout. On an ended session it fails with
// taken_over, stale or, for every other reason, not_found, and details name the end reason. State reads a
// session. End records that the agent process ended (session_ended) and leaves the claim to go stale; a
// session that already ended keeps its reason. Another account's session is forbidden.
// StaleReleaser is the housekeeping job for silent claims (Design §5.4, §5.6; Database-Design §11.2). Run
// finds up to StaleBatch claims in In Progress whose last heartbeat or write is older than their board's
// stale timeout on the instance clock, outside grace and maintenance, and releases each in its own
// transaction after checking it again: the session ends as stale, the ticket goes back with the attention
// flag, and the system writes claim.stale activity. It does the same for up to StaleBatch review claims,
// but only the review claim ends (review.stale): the ticket stays in Review, unflagged and with its
// author's hold. Claims of humans and review holds are never touched; a claim sent back for changes counts from the moment it was sent back.
// EndForNewEpoch is the claim part of a restore from backup (Database-Design §9.4), for the transaction that
// starts the new epoch: every agent session ends as epoch, every claim, also a human's, ends as claim.release
// with its ticket returned like a stale one, review claims end while their tickets stay in Review, and review
// holds move to the new epoch.
// ClaimNext picks and claims in the same single transaction (Design §5.5; Database-Design §11.1). It
// first resumes a claim of the calling agent without an agent session, one sent back for changes: the
// claim gets a new session and claim.resume activity, whatever the filter and even above the limit.
// Otherwise, below the claim limit, it takes the first open, unblocked, unclaimed ticket in Ready by
// priority, rank and age, those that request another AI agent last or, with OnlyMine, never; without one
// it returns no_work. Next lists the same tickets in the same order without claiming, next_preview_size
// of them unless a number is given, and ignores the claim limit. ClaimNextWait does the same as ClaimNext
// but, while the answer is no_work, waits in the line of events.Waiters and tries again each time it is
// woken, until the wait ends or the instance is in maintenance mode when it is woken; every other answer comes at once. BoundWait caps the time asked for at
// claim_next_max_wait_ms.
// The optional Metrics of Service and StaleReleaser count what Design §15.1 reports: the time ClaimNextWait
// takes to answer without the time parked in the line, claims refused as already_claimed, and released stale
// claims and review claims. A claim-next whose caller went away is not counted.
// Package review picks the ticket of a review-next (Design §5.7). StartReview gives an agent the review
// claim on it with an agent session of kind review, review.claim activity and a claim event, and leaves
// the ticket as it is; WaitForReview is the wait of ClaimNextWait in the board's line of reviewers. An
// agent's approval under the mixed model ends its review claim as approved while the ticket stays.
package claim
