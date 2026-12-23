package account

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

var (
	errAlreadyDisabled = errs.With(errs.ErrConflict, errs.Details{Field: "account", Reason: "the account is already disabled"})
	errAlreadyActive   = errs.With(errs.ErrConflict, errs.Details{Field: "account", Reason: "the account is already active"})
	errReasonNotLine   = errs.With(errs.ErrInvalidInput, errs.Details{Field: "reason", Reason: "must be one line of printable text"})
)

type Admin struct {
	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

type Listed struct {
	Account
	DisabledByName string
}

type disableParams struct {
	Account string `json:"account"`
	Reason  string `json:"reason,omitempty"`
}

type enableParams struct {
	Account string `json:"account"`
}

func NewAdmin(st *store.Store, p *write.Pipeline, stepUps *stepup.Service) *Admin {
	return &Admin{store: st, pipeline: p, stepUps: stepUps}
}

func (s *Admin) List(ctx context.Context, p auth.Principal, includeDisabled bool) ([]Listed, error) {
	if err := authz.Can(ctx, p, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return nil, err
	}
	var listed []Listed
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		rows, err := q.ListAccounts(ctx, boolInt(includeDisabled))
		if err != nil {
			return fmt.Errorf("account: list: %w", err)
		}
		listed = make([]Listed, 0, len(rows))
		names := make(map[int64]string, len(rows))
		for _, row := range rows {
			names[row.ID] = row.Name
			listed = append(listed, Listed{Account: fromRow(row)})
		}
		for i := range listed {
			listed[i].DisabledByName = names[listed[i].DisabledBy]
		}
		return nil
	})
	return listed, err
}

func (s *Admin) Disable(ctx context.Context, a stepup.Actor, name, reason string) (Listed, error) {
	reason = strings.TrimSpace(reason)
	if err := checkText("reason", reason, MaxReasonRunes); err != nil {
		return Listed{}, err
	}
	if strings.ContainsFunc(reason, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return Listed{}, errReasonNotLine
	}
	return s.change(ctx, a, ActionDisable, name, func(ctx context.Context, q *store.Queries, target Account) (accountChange, error) {
		if target.Disabled() {
			return accountChange{}, errAlreadyDisabled
		}
		if err := checkLastHuman(ctx, q, target); err != nil {
			return accountChange{}, err
		}
		return accountChange{
			params:      disableParams{Account: target.Name, Reason: reason},
			description: describeDisable(target, reason),
			state:       store.AccountDisabled,
			reason:      reason,
			apply:       func(w *write.W) error { return disableIn(w, target, reason, w.Now()) },
		}, nil
	})
}

func (s *Admin) Enable(ctx context.Context, a stepup.Actor, name string) (Listed, error) {
	return s.change(ctx, a, ActionEnable, name, func(_ context.Context, _ *store.Queries, target Account) (accountChange, error) {
		if !target.Disabled() {
			return accountChange{}, errAlreadyActive
		}
		return accountChange{
			params:      enableParams{Account: target.Name},
			description: "Enable " + target.Label() + " again. Its tokens that are not revoked or expired work again.",
			state:       store.AccountActive,
			apply:       func(w *write.W) error { return enableIn(w, target) },
		}, nil
	})
}

type accountChange struct {
	params      any
	description string
	state       store.AccountStatus
	reason      string
	apply       func(w *write.W) error
}

type planChange func(ctx context.Context, q *store.Queries, target Account) (accountChange, error)

func (s *Admin) change(ctx context.Context, a stepup.Actor, action, name string, plan planChange) (Listed, error) {
	if err := authz.Can(ctx, a.Principal, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return Listed{}, err
	}
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, action, func(ctx context.Context, q *store.Queries) (stepup.Plan[Listed], error) {
		target, err := accountByName(ctx, q, name)
		if err != nil {
			return stepup.Plan[Listed]{}, err
		}
		change, err := plan(ctx, q, target)
		if err != nil {
			return stepup.Plan[Listed]{}, err
		}
		return stepup.Plan[Listed]{
			Params:      change.params,
			Description: change.description,
			Apply: func(w *write.W) (Listed, error) {
				if err := change.apply(w); err != nil {
					return Listed{}, err
				}
				changed, err := accountByName(w.Context(), w.Queries(), target.Name)
				if err != nil {
					return Listed{}, err
				}
				listed := Listed{Account: changed}
				if changed.Disabled() {
					listed.DisabledByName = a.Principal.Name
				}
				return listed, s.record(w, target, a, change)
			},
		}, nil
	})
}

func (s *Admin) record(w *write.W, target Account, a stepup.Actor, change accountChange) error {
	return s.store.SecurityWrite(w.Context(), func(sec *store.Security) error {
		return stateChange{
			target:    target,
			actorName: a.Principal.Name,
			by:        w.Meta(),
			sourceIP:  a.SourceIP,
			state:     change.state,
			reason:    change.reason,
			at:        w.Now(),
		}.record(w.Context(), sec)
	})
}

func describeDisable(target Account, reason string) string {
	text := "Disable " + target.Label() + ". Its tokens stop working at once"
	if target.Kind == auth.KindAgent {
		text += " and its tickets lose the assignment"
	}
	text += "; its history is kept."
	if reason != "" {
		text += " Reason: " + reason
	}
	return text
}
