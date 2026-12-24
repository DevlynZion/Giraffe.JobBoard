// Package review takes a ticket through Review (Design §4.2 r6, §5.7; Architecture §6.1).
// HandOverToReview, for the claim holder or a human, moves claimed work from In Progress to Review: the
// claim's holder becomes the ticket's author, its agent session ends with the reason review, and its
// claim becomes a review hold without a heartbeat. A move of a claimed ticket into Review does the same,
// because the work happens in the hook package claim adds to the ticket service. Approve moves a ticket
// from Review to Done like a move does, but only for those who may review it under the board's review
// model, and a merge ticket waits for its blockers. An agent's approval under the mixed model is recorded instead: its review
// claim ends and the ticket stays in Review for a human. RequestChanges adds the required comment and, in the same transaction,
// sends the ticket back to In Progress, where the author's review hold becomes a claim without an agent
// session; an agent's claim is last seen at that moment, so it goes stale if claim-next never resumes it, and the agent's waiting claim-next wakes for it.
// A ticket whose author's account is disabled, or that nobody holds, goes to Ready with the attention
// flag instead. Both end a review claim, and neither is open to the ticket's author. A ticket outside
// Review is a conflict, and a blocked ticket cannot go back to In Progress.
// ReviewNext picks a ticket for an agent reviewer and gives it the review claim, in one transaction
// (Database-Design §11.4). It offers open tickets in Review with another account's review hold and without a
// review claim, under mixed only those no agent approved yet, by priority and then the longest waiting, and
// otherwise waits for one or returns no_work. A board with the human model is review_not_enabled, a human
// caller is forbidden, and an agent at its active-claim limit gets claim_limit.
package review
