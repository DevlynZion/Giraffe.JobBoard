// Package account is the account model shared by humans and agents (Design §6.1). CreateHuman and
// CreateAgent are internal functions for the bootstrap, invitation and enrollment flows; there is no
// public create endpoint. They set the kind, which never changes afterwards. A name must pass
// names.ValidName, and it is rejected with invalid_input when another account, active or disabled,
// already has it or has the same names.Skeleton ("name looks like an existing account"), so names are
// never reused. UniqueAgentName adds -2, -3, ... to a base name until neither clashes. Disable and
// Enable write the account_state fact and an account.disable or account.enable event to security.db
// first and only then change the task store, so the change survives a restore of the task store; if
// the task write fails, the start-up check completes it. The task write records an activity entry,
// with the system as actor when the change carries no account. Disabling an agent also clears the
// assignee of every ticket assigned to it, recording a ticket.assign entry, a new revision and a board
// event per ticket (Design §6.1.1 r3). A non-system change must come from an active human account.
// List hides disabled accounts unless asked, and Account.Label renders a name with its kind.
package account
