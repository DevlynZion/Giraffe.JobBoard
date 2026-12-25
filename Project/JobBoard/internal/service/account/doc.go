// Package account is the account model shared by humans and agents (Design §6.1). CreateHuman and
// CreateAgent are internal functions for the bootstrap, invitation and enrollment flows; there is no
// public create endpoint. They set the kind, which never changes afterwards; CreateHuman also makes
// the new human a member of every board in the same transaction (Design §3). CreateHumanIn does the
// same inside a caller's write-pipeline transaction, so a joining flow can create the account, its
// passkey and its web session together; CheckHuman checks a new human's name and display name ahead
// of time with the same rules. A name must pass
// names.ValidName, and it is rejected with invalid_input when another account, active or disabled,
// already has it or has the same names.Skeleton ("name looks like an existing account"), so names are
// never reused. UniqueAgentName adds -2, -3, ... to a base name until neither clashes; it reads in its
// own transaction, so a caller that loses a race gets the clash error from CreateAgent and asks again.
// UniqueAgentNameIn and CreateAgentIn do the same inside a caller's transaction, for enrollment.
// Display names and disable reasons must be valid UTF-8 of at most 200 characters. Disable and Enable
// write the account_state fact and an account.disable or account.enable event to security.db first
// and only then change the task store, so the change survives a restore of the task store, which
// re-applies account_state. If the task write fails, the security fact is kept and the error is
// returned. A Disable or Enable of an account already in that state changes nothing in the task store,
// but rewrites the security fact when it says otherwise, so a half-finished change can be undone. The
// task write records an activity entry, with the system as actor when the change carries no account.
// Disabling an agent also clears the assignee of every ticket assigned to it, recording a ticket.assign
// entry, a new revision and a board event per ticket (Design §6.1.1 r3). A non-system change must come
// from an active human account. A human may disable their own account, but the last active human
// account can never be disabled. List hides disabled accounts unless asked, and Account.Label renders
// a name with its kind. Tokens is the audited way to manage API tokens and to answer who the caller
// is: every account lists and revokes its own tokens, while creating one for oneself and listing or
// revoking those of another account are for humans, with step-up. Agents never create tokens; theirs
// come from enrollment. A new token is answered once and never stored with the request result. Idle
// disables unused agent accounts (Design §6.1.1): active agents without a call for agent_idle_after_ms
// of instance time that hold no claim, review claim or review hold. Its Run is the hourly scheduler
// job, one transaction per account, each checking the account again; Preview and CleanUp are the same
// on demand, for humans, CleanUp with step-up for exactly the previewed IDs that still qualify. Both
// commit the security facts just before the task store. Idle time starts when an account is created or
// enabled again. Reapply makes an account follow its account_state fact, after a restore or a half-finished
// change; a fact older than the account belongs to an earlier account of that name and is skipped.
// Admin is what a human asks for by name: List for administrative scope without step-up, Disable and
// Enable with step-up. Its List answers one page in name order, and its cursor is the last name of the
// page, so accounts that change between two pages neither repeat nor hide others. It refuses a change already
// in place, and commits the security facts just before the task store.
package account
