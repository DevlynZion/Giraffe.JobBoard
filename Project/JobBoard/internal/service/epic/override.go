package epic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const EventMergeOverride = "merge.override"

const FieldReason = "reason"

const (
	overrideClosed   = "closed"
	maxNamedBlockers = 20
)

var errNotConfigured = errors.New("epic: step-up confirmation is not configured")

type AdminActor struct {
	ticket.Actor
	StepUpID string
}

type overrideParams struct {
	Ticket     string   `json:"ticket"`
	To         string   `json:"to"`
	Reason     string   `json:"reason"`
	Unfinished []string `json:"unfinished"`
}

func (s *Service) OverrideMerge(ctx context.Context, a AdminActor, id, to, reason string) (ticket.Ticket, error) {
	if err := authz.Can(ctx, a.Principal, authz.MergeTicketOverride, authz.Target{Member: true, StepUpConfirmed: true}); err != nil {
		return ticket.Ticket{}, err
	}
	if s.stepUps == nil {
		return ticket.Ticket{}, errNotConfigured
	}
	to, reason = strings.ToLower(strings.TrimSpace(to)), strings.TrimSpace(reason)
	if to != string(ticket.Done) && to != overrideClosed {
		return ticket.Ticket{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldTo, Reason: "must be done or closed"})
	}
	if err := checkOverrideReason(reason); err != nil {
		return ticket.Ticket{}, err
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		t, err := s.tickets.Show(ctx, a.Principal.AccountID, id)
		if err != nil {
			return ticket.Ticket{}, err
		}
		params, err := planOverride(t, to, reason)
		if err != nil {
			return ticket.Ticket{}, err
		}
		return ticket.Ticket{}, s.stepUps.Demand(ctx, a.Principal, authz.MergeTicketOverride.String(), params, params.describe(t.Title))
	}
	var params overrideParams
	return s.tickets.OverrideMerge(ctx, a.Actor, id, ticket.MergeOverride{
		Closed: to == overrideClosed,
		Reason: reason,
		Confirm: func(w *write.W, t ticket.Ticket) error {
			var err error
			if params, err = planOverride(t, to, reason); err != nil {
				return err
			}
			return s.stepUps.Consume(w, stepUpID, authz.MergeTicketOverride.String(), params)
		},
		Record: func(w *write.W, t ticket.Ticket) error {
			return s.recordOverride(w, a, t.BoardKey, params)
		},
	})
}

func checkOverrideReason(reason string) error {
	if err := validate.OverrideReason(reason); err != nil {
		return err
	}
	if len(secretscan.Scan(reason)) > 0 {
		return errs.With(errs.ErrPossibleSecret, errs.Details{Field: FieldReason, Reason: "the reason looks like it contains a credential; it is kept in the history and the security log, so leave the credential out"})
	}
	return nil
}

func planOverride(t ticket.Ticket, to, reason string) (overrideParams, error) {
	refuse := func(why string) (overrideParams, error) {
		return overrideParams{}, errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: t.Ref + " " + why})
	}
	unfinished := t.UnfinishedBlockerRefs()
	switch {
	case !t.MergeTicket:
		return refuse("is not the merge ticket of an epic")
	case t.Closed:
		return refuse("is already closed")
	case to == string(ticket.Done) && t.Column == ticket.Done:
		return refuse("is already in Done")
	case len(unfinished) == 0:
		return refuse("has no unfinished blockers, so it needs no override; move or close it")
	}
	return overrideParams{Ticket: t.Ref, To: to, Reason: reason, Unfinished: unfinished}, nil
}

func (p overrideParams) describe(title string) string {
	what := "Move the merge ticket %s %q to Done"
	if p.To == overrideClosed {
		what = "Close the merge ticket %s %q"
	}
	named, more := p.Unfinished, ""
	if extra := len(named) - maxNamedBlockers; extra > 0 {
		named, more = named[:maxNamedBlockers], fmt.Sprintf(" and %d more", extra)
	}
	return fmt.Sprintf(what+" although these tickets are not finished: %s%s. Reason: %s", p.Ticket, title, strings.Join(named, ", "), more, p.Reason)
}

func (s *Service) recordOverride(w *write.W, a AdminActor, boardKey string, params overrideParams) error {
	details, err := json.Marshal(params)
	if err != nil {
		return fmt.Errorf("epic: event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       EventMergeOverride,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			BoardKey:    boardKey,
			Details:     details,
		})
	})
}
