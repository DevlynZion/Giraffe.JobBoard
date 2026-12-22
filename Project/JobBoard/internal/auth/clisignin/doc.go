// Package clisignin signs a CLI or terminal UI in by approval in a signed-in browser session
// (Design §6.3, Architecture §6.5, Database-Design §5.6). Create needs no credential, is rate
// limited per address and answers a public ID, a short code to compare, the approval link and a poll
// secret, of which only the SHA-256 is stored. A sign-in lives 10 minutes on the wall clock. Get,
// Approve and Reject take the principal of a web session: Get gives the approval page the client
// label and code to show, and deciding also needs a passkey re-authentication within the last five
// minutes, checked by the same rule as step-up confirmation. Approving writes cli_signin.approve to
// the security log. Collect is for the waiting client: it checks the poll secret, waits up to a
// minute for the decision and, once approved, issues the approver's API token, labelled with the
// client label, exactly once. An unknown ID and a wrong secret get the same answer and count towards
// the failed-authentication lockout. The token is stored nowhere, so if the answer is lost the human
// signs in again. A sign-in approved before a restore (older epoch) reads as expired. Security
// records commit just before the task-store transaction they belong to, and like auth/token this
// package writes its own short transactions: these rows record no activity and emit no live events.
package clisignin
