package account

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	IdleBatch     = 100
	ActionCleanUp = "account.cleanup"
)

var (
	errIdleClockMissing = errors.New("account: the clean-up has no instance clock")
	errCleanUpCount     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "account_ids", Reason: fmt.Sprintf("must name 1 to %d accounts from the preview", IdleBatch)})
	errCleanUpID        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "account_ids", Reason: "must be account IDs from the preview"})
	errNothingToCleanUp = errs.With(errs.ErrConflict, errs.Details{Field: "account_ids", Reason: "none of these accounts is an unused agent account any more; read the preview again"})
)

type Idle struct {
	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
	itime    func() int64
}

type IdlePreview struct {
	Accounts []Account
	Reason   string
	More     bool
}

type CleanedAccount struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type CleanUpResult struct {
	Disabled []CleanedAccount `json:"disabled"`
	Skipped  []int64          `json:"skipped"`
	Reason   string           `json:"reason"`
}

type cleanUpParams struct {
	AccountIDs []int64 `json:"account_ids"`
}

type cleanUpPlan struct {
	targets []Account
	skipped []int64
	reason  string
}

type idlePolicy struct {
	automatic bool
	after     time.Duration
}

func NewIdle(st *store.Store, p *write.Pipeline, stepUps *stepup.Service, itime func() int64) *Idle {
	return &Idle{store: st, pipeline: p, stepUps: stepUps, itime: itime}
}

func (s *Idle) Run(ctx context.Context, now int64) (bool, error) {
	var due []Account
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		policy, err := readIdlePolicy(ctx, q)
		if err != nil || !policy.automatic {
			return err
		}
		due, err = policy.list(ctx, q, now, IdleBatch)
		return err
	})
	if err != nil {
		return false, err
	}
	var failed error
	for _, a := range due {
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		if err := s.disableUnused(ctx, a.ID, now); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return len(due) == IdleBatch, failed
}

func (s *Idle) disableUnused(ctx context.Context, id, now int64) error {
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		policy, err := readIdlePolicy(w.Context(), w.Queries())
		if err != nil || !policy.automatic {
			return write.Result{}, err
		}
		target, found, err := policy.find(w.Context(), w.Queries(), id, now)
		if err != nil || !found {
			return write.Result{}, err
		}
		return write.Result{}, s.disable(w, []Account{target}, "", "", policy.reason())
	})
	return err
}

func (s *Idle) Preview(ctx context.Context, p auth.Principal) (IdlePreview, error) {
	if err := s.authorize(ctx, p); err != nil {
		return IdlePreview{}, err
	}
	var out IdlePreview
	now := s.itime()
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		policy, err := readIdlePolicy(ctx, q)
		if err != nil {
			return err
		}
		out.Reason = policy.reason()
		out.Accounts, err = policy.list(ctx, q, now, IdleBatch+1)
		return err
	})
	if err != nil {
		return IdlePreview{}, err
	}
	if len(out.Accounts) > IdleBatch {
		out.Accounts = out.Accounts[:IdleBatch]
		out.More = true
	}
	return out, nil
}

func (s *Idle) CleanUp(ctx context.Context, a stepup.Actor, ids []int64) (CleanUpResult, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return CleanUpResult{}, err
	}
	ids, err := cleanUpIDs(ids)
	if err != nil {
		return CleanUpResult{}, err
	}
	itime := s.itime()
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionCleanUp, func(ctx context.Context, q *store.Queries) (stepup.Plan[CleanUpResult], error) {
		plan, err := planCleanUp(ctx, q, ids, itime)
		if err != nil {
			return stepup.Plan[CleanUpResult]{}, err
		}
		return stepup.Plan[CleanUpResult]{
			Params:      cleanUpParams{AccountIDs: ids},
			Description: plan.describe(),
			Apply: func(w *write.W) (CleanUpResult, error) {
				return plan.result(), s.disable(w, plan.targets, a.Principal.Name, a.SourceIP, plan.reason)
			},
		}, nil
	})
}

func (s *Idle) disable(w *write.W, targets []Account, actorName, sourceIP, reason string) error {
	ctx := w.Context()
	err := s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		for _, target := range targets {
			change := stateChange{target: target, actorName: actorName, by: w.Meta(), sourceIP: sourceIP, state: store.AccountDisabled, reason: reason, at: w.Now()}
			if err := change.record(ctx, sec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, target := range targets {
		if err := disableIn(w, target, reason, w.Now()); err != nil {
			return err
		}
	}
	return nil
}

func (s *Idle) authorize(ctx context.Context, p auth.Principal) error {
	if err := authz.Can(ctx, p, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return err
	}
	if s.itime == nil {
		return errIdleClockMissing
	}
	return nil
}

func cleanUpIDs(ids []int64) ([]int64, error) {
	unique := slices.Clone(ids)
	slices.Sort(unique)
	unique = slices.Compact(unique)
	if len(unique) == 0 || len(unique) > IdleBatch {
		return nil, errCleanUpCount
	}
	if unique[0] <= 0 {
		return nil, errCleanUpID
	}
	return unique, nil
}

func planCleanUp(ctx context.Context, q *store.Queries, ids []int64, now int64) (cleanUpPlan, error) {
	policy, err := readIdlePolicy(ctx, q)
	if err != nil {
		return cleanUpPlan{}, err
	}
	plan := cleanUpPlan{skipped: []int64{}, reason: policy.reason()}
	for _, id := range ids {
		target, found, err := policy.find(ctx, q, id, now)
		if err != nil {
			return cleanUpPlan{}, err
		}
		if found {
			plan.targets = append(plan.targets, target)
		} else {
			plan.skipped = append(plan.skipped, id)
		}
	}
	if len(plan.targets) == 0 {
		return cleanUpPlan{}, errNothingToCleanUp
	}
	return plan, nil
}

func (p cleanUpPlan) result() CleanUpResult {
	out := CleanUpResult{Disabled: make([]CleanedAccount, 0, len(p.targets)), Skipped: p.skipped, Reason: p.reason}
	for _, target := range p.targets {
		out.Disabled = append(out.Disabled, CleanedAccount{ID: target.ID, Name: target.Name})
	}
	return out
}

func (p cleanUpPlan) describe() string {
	const roomForCount = 32
	noun := "agent accounts"
	if len(p.targets) == 1 {
		noun = "agent account"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "Disable %d %s, %s. Their tokens stop working and their tickets lose the assignment: ", len(p.targets), noun, p.reason)
	for i, target := range p.targets {
		if b.Len()+len(target.Name)+roomForCount > stepup.MaxDescriptionBytes {
			fmt.Fprintf(&b, " and %d more", len(p.targets)-i)
			break
		}
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(target.Name)
	}
	return b.String()
}

func readIdlePolicy(ctx context.Context, q *store.Queries) (idlePolicy, error) {
	automatic, err := settings.Resolve(ctx, q, 0, settings.AgentIdleDisable)
	if err != nil {
		return idlePolicy{}, err
	}
	after, err := settings.Resolve(ctx, q, 0, settings.AgentIdleAfter)
	if err != nil {
		return idlePolicy{}, err
	}
	on, isBool := automatic.(bool)
	ms, isInt := after.(int64)
	if !isBool || !isInt {
		return idlePolicy{}, fmt.Errorf("account: the idle settings hold %T and %T, not a boolean and a number", automatic, after)
	}
	return idlePolicy{automatic: on, after: time.Duration(ms) * time.Millisecond}, nil
}

func (p idlePolicy) reason() string {
	days := int64(p.after / (24 * time.Hour))
	if days == 1 {
		return "unused for 1 day"
	}
	return fmt.Sprintf("unused for %d days", days)
}

func (p idlePolicy) list(ctx context.Context, q *store.Queries, now, limit int64) ([]Account, error) {
	rows, err := q.ListIdleAgents(ctx, db.ListIdleAgentsParams{IdleSinceItime: now - p.after.Milliseconds(), MaxRows: limit})
	if err != nil {
		return nil, fmt.Errorf("account: list unused agents: %w", err)
	}
	accounts := make([]Account, 0, len(rows))
	for _, row := range rows {
		accounts = append(accounts, fromRow(row))
	}
	return accounts, nil
}

func (p idlePolicy) find(ctx context.Context, q *store.Queries, id, now int64) (Account, bool, error) {
	row, err := q.GetIdleAgent(ctx, db.GetIdleAgentParams{ID: id, IdleSinceItime: now - p.after.Milliseconds()})
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, false, nil
	}
	if err != nil {
		return Account{}, false, fmt.Errorf("account: check unused agent: %w", err)
	}
	return fromRow(row), true, nil
}
