// Package authz holds the one permission check every service calls before an action (Design §6.5,
// §4.2 r8-r9, §5.7, §6.4 r1, §6.6; Architecture §8). Can takes the principal, the Action and a
// Target the caller fills from the store: board membership, the board_member.triage flag, the
// board policies policy_agents_approve_ready and policy_agents_raise_priority, the review model,
// the ticket's claim or review hold, its review claim holder and whether a confirmed step-up
// accompanies the request. The rules live in one table, matrix, with one entry per row of Design
// §6.5 in the same order; some row labels are shortened or split, and the held-ticket row is
// enforced by claim-holder protection. The approval row is split into its two policies.
// An unresolved principal gets identity_not_resolved, an unknown action or account kind and every
// refusal get forbidden with a reason, except an agent reviewing, or anyone asking for review-next, on a
// board with the Human review model, which gets review_not_enabled (Design §5.7). Review-next is for
// agents only. Board-scoped actions need board membership.
// Step-up actions are for humans whose token has administrative scope (a token passed through an
// environment variable never has it); without a confirmed step-up they get step_up_required, and
// the caller then records one with stepup.Demand. Reading the security log needs the same scope but no
// step-up. Claim-holder protection (§4.2 r9): while a ticket
// has a claim or a review hold, only the holder or a human may edit, close, move or release it or
// change its dependencies; the agent holding the review claim may move it out of Review; comments
// stay open to everyone. An agent approves or requests changes only while it holds the review
// claim, and an author, the holder of the review hold or the recorded AuthorID, never reviews their own ticket. Can checks permissions only: stage rules,
// blockers, claim limits, stale takeovers and PR sync throttling stay with their services.
package authz
