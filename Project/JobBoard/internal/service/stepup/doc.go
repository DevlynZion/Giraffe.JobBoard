// Package stepup holds step-up confirmation: the short-lived, single-use approval a human gives in a
// signed-in web session before an administrative or destructive action runs (Design §6.6,
// Architecture §6.4). Request records a pending step-up for a human account (an agent gets
// forbidden) with the exact action, its parameters as canonical JSON (sorted keys, no spaces), the
// description the human will see, the current instance epoch and an expiry five minutes ahead on
// the wall clock; Demand does the same and returns it as a step_up_required error carrying the
// step-up's ID and confirmation link. Approve and Reject take the web session the human decided
// in: it must belong to the requesting account, be live and of the current epoch, and have
// re-authenticated with a passkey within the last five minutes; each decision is written to the
// security log (stepup.approve, stepup.reject) before the record changes. Wait long-polls a
// requester's own step-up until it is decided, expires or the wait ends. Consume runs inside the
// action's own write-pipeline transaction: it checks that the step-up is approved, unused,
// unexpired, of the current epoch, requested by the same account and for exactly the same action
// and canonical parameters, then marks it used, so the action and the use commit or roll back
// together; any mismatch is step_up_required and nothing is used. Request, Approve and Reject write
// their own short task-store transactions, like auth/token, because they record no board activity
// and emit no live events. For CLI and terminal UI authors: a --yes style flag only skips the
// client's own prompts; it never replaces step-up confirmation, and the instance never accepts one
// in its place. VerifySession is the web session check on its own, for other decisions that need the
// same recent passkey re-authentication (auth/clisignin). Confirm is the whole flow for an
// administrative service method: without a step-up ID it runs the checks and demands one, and with an ID
// it runs the checks, Consume and the change in one write.Pipeline transaction and replays the stored
// result for a repeated request key.
package stepup
