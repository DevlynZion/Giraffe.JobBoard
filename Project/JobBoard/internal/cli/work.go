package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

type work struct {
	app      *app
	api      *client.Client
	instance client.Instance
	tree     checkout
	path     string
	state    workState
}

func (a *app) startWork(ctx context.Context) (*work, error) {
	api, instance, err := a.signedInClient(ctx)
	if err != nil {
		return nil, err
	}
	tree, err := a.currentCheckout()
	if err != nil {
		return nil, err
	}
	w := &work{app: a, api: api, instance: instance, tree: tree}
	w.path, err = workStatePath(ctx, tree)
	if err != nil && tree != nil {
		a.out.Warning("git cannot read this worktree, so its branch and its claim are not recorded: " + err.Error())
		w.tree = nil
		w.path, err = workStatePath(ctx, nil)
	}
	if err != nil {
		return nil, err
	}
	w.state = readWorkState(w.path)
	w.warnWhenRestored(ctx)
	return w, nil
}

func (w *work) warnWhenRestored(ctx context.Context) {
	status, err := w.api.InstanceStatus(ctx)
	if err != nil || status.RestoredAt.IsZero() || w.state.RestoreShown[w.instance.UID].Equal(status.RestoredAt) {
		return
	}
	w.app.out.Warning("instance restored at " + status.RestoredAt.UTC().Format(time.RFC3339) +
		" from a backup: changes made after that backup are lost, and claims from before the restore have ended")
	if w.state.RestoreShown == nil {
		w.state.RestoreShown = map[string]time.Time{}
	}
	w.state.RestoreShown[w.instance.UID] = status.RestoredAt
	_ = w.state.save(w.path)
}

func callingProcess() client.ClaimOptions {
	pid := proc.Parent()
	started, err := proc.StartTime(pid)
	if err != nil {
		return client.ClaimOptions{}
	}
	return client.ClaimOptions{ProcessID: int64(pid), ProcessStartedAt: started}
}

func (w *work) claimOptions(ctx context.Context) client.ClaimOptions {
	opts := w.app.caller()
	if w.tree == nil {
		return opts
	}
	branch, err := w.tree.Branch(ctx)
	if err != nil {
		w.app.out.Warning("the current git branch is not known, so it is not recorded: " + err.Error())
	}
	opts.Branch = branch
	return opts
}

func (w *work) claimed(got client.Acted[client.ClaimedTicket], opts client.ClaimOptions, review bool) error {
	w.startHelper(got.Data, opts)
	w.remember(workClaim{Ticket: got.Data.Ticket.ID, Account: got.ActedAs, Review: review, SessionID: got.Data.SessionID})
	for _, warning := range got.Data.Warnings {
		if warning == client.WarningBranchMismatch {
			warning = fmt.Sprintf("%s is worked on in branch %s, but this worktree is on %s; switch branches or update the ticket", got.Data.Ticket.ID, got.Data.Ticket.Branch, opts.Branch)
		}
		w.app.out.Warning(warning)
	}
	if review {
		return w.app.out.As(got.ActedAs).Reviewing(got.Data)
	}
	return w.app.out.As(got.ActedAs).Claimed(got.Data)
}

func (w *work) startHelper(claimed client.ClaimedTicket, opts client.ClaimOptions) {
	if claimed.SessionID == "" {
		return
	}
	interval := time.Duration(claimed.HeartbeatIntervalMS) * time.Millisecond
	err := w.app.spawnHelper(helper.Session{
		ID:          claimed.SessionID,
		PID:         int(opts.ProcessID),
		PIDStart:    opts.ProcessStartedAt,
		Interval:    interval,
		Address:     w.instance.Address,
		WorktreeUID: w.app.agentTree,
	})
	if err != nil {
		w.app.out.Warning(fmt.Sprintf("no heartbeat helper runs for this claim (%v); run \"jobboard heartbeat\" every %s, or the claim goes stale", err, interval))
	}
}

func (w *work) remember(claim workClaim) {
	if w.tree == nil {
		return
	}
	claim.InstanceUID = w.instance.UID
	w.state.remember(claim)
	if err := w.state.save(w.path); err != nil {
		w.app.out.Warning("this claim cannot be remembered for the worktree, so name " + claim.Ticket + " in later commands: " + err.Error())
	}
}

func (w *work) forget(ticket string) {
	if w.state.forget(w.instance.UID, ticket) {
		_ = w.state.save(w.path)
	}
}

func (w *work) current(ticket string) (workClaim, error) {
	claim, ok := w.state.find(w.instance.UID, ticket)
	if ok {
		return claim, nil
	}
	message := "this worktree has no current claim; name the ticket"
	if ticket != "" {
		message = "this worktree has no claim on " + ticket
	}
	return workClaim{}, &client.Error{Code: contract.NotFound, Message: message}
}

func (w *work) ticket(ctx context.Context, args []string) (string, error) {
	if len(args) > 0 {
		return args[0], nil
	}
	claim, err := w.current("")
	if err != nil {
		return "", err
	}
	t, err := w.api.Ticket(ctx, claim.Ticket)
	if err != nil {
		return "", err
	}
	if claim.heldIn(t) {
		return claim.Ticket, nil
	}
	return "", w.ended(ctx, claim, t)
}

func (w *work) ended(ctx context.Context, claim workClaim, t client.Ticket) error {
	var reason string
	if claim.SessionID != "" {
		session, err := w.api.AgentSession(ctx, claim.SessionID)
		if err != nil && contract.CodeOf(err) != contract.NotFound {
			return err
		}
		reason = session.EndReason
	}
	w.forget(claim.Ticket)
	failed := &client.Error{
		Code:    contract.Conflict,
		Message: claim.Account + " no longer holds " + claim.Ticket + ", the current claim of this worktree",
		Details: client.Details{EndReason: reason},
	}
	switch reason {
	case string(contract.TakenOver):
		failed.Code, failed.Message = contract.TakenOver, "the claim on "+claim.Ticket+" was taken over; stop work on it"
		if t.Claim != nil {
			failed.Details.Holder, failed.Details.Since = t.Claim.Holder, t.Claim.ClaimedAt
		}
	case string(contract.Stale):
		failed.Code, failed.Message = contract.Stale, "the claim on "+claim.Ticket+" went stale; stop work on it"
	}
	return failed
}

func (w *work) finished(got client.Acted[client.Ticket], text string) error {
	w.forget(got.Data.ID)
	return w.app.out.As(got.ActedAs).Message(text, got.Data)
}

func takenOverText(t client.Ticket, from string) string {
	return fmt.Sprintf("Took over %s from %s\n%s", t.ID, from, output.BranchLine(t))
}
