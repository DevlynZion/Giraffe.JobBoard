package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionTriageGrant  = "triage.grant"
	ActionTriageRevoke = "triage.revoke"
)

var (
	errNoMember        = errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such member of this board"})
	errTriageHuman     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "account", Reason: "the triage permission is for agent accounts; humans already have its rights"})
	errTriageGranted   = errs.With(errs.ErrConflict, errs.Details{Field: "account", Reason: "the agent already has the triage permission on this board"})
	errTriageUngranted = errs.With(errs.ErrConflict, errs.Details{Field: "account", Reason: "the agent does not have the triage permission on this board"})
)

type TriageMember struct {
	Board   string `json:"board"`
	Account string `json:"account"`
	Triage  bool   `json:"triage"`
}

type triageParams struct {
	Board   string `json:"board"`
	Account string `json:"account"`
}

type triagePlan struct {
	boardID   int64
	accountID int64
	action    string
	params    triageParams
	grant     bool
}

func (s *Service) GrantTriage(ctx context.Context, a Actor, key, account string) (TriageMember, error) {
	return s.setTriage(ctx, a, key, account, true)
}

func (s *Service) RevokeTriage(ctx context.Context, a Actor, key, account string) (TriageMember, error) {
	return s.setTriage(ctx, a, key, account, false)
}

func (s *Service) setTriage(ctx context.Context, a Actor, key, account string, grant bool) (TriageMember, error) {
	if err := authz.Can(ctx, a.Principal, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return TriageMember{}, err
	}
	if s.stepUps == nil {
		return TriageMember{}, errNotConfigured
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var p triagePlan
		err := s.read(ctx, func(q *store.Queries) error {
			var err error
			p, err = planTriage(ctx, q, a.Principal.AccountID, key, account, grant)
			return err
		})
		if err != nil {
			return TriageMember{}, err
		}
		return TriageMember{}, s.stepUps.Demand(ctx, a.Principal, p.action, p.params, p.describe())
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		p, err := planTriage(w.Context(), w.Queries(), a.Principal.AccountID, key, account, grant)
		if err != nil {
			return write.Result{}, err
		}
		if err := s.stepUps.Consume(w, stepUpID, p.action, p.params); err != nil {
			return write.Result{}, err
		}
		if err := p.apply(w); err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(p.member())
		if err != nil {
			return write.Result{}, fmt.Errorf("board: encode triage result: %w", err)
		}
		return write.Result{Response: response}, s.recordTriage(w, a.Principal, p)
	})
	if err != nil {
		return TriageMember{}, err
	}
	var m TriageMember
	if err := json.Unmarshal(result.Response, &m); err != nil {
		return TriageMember{}, fmt.Errorf("board: decode triage result: %w", err)
	}
	return m, nil
}

func planTriage(ctx context.Context, q *store.Queries, actorID int64, key, account string, grant bool) (triagePlan, error) {
	b, err := memberBoard(ctx, q, actorID, key)
	if err != nil {
		return triagePlan{}, err
	}
	row, err := q.GetBoardMemberByName(ctx, db.GetBoardMemberByNameParams{BoardID: b.ID, Name: strings.TrimSpace(account)})
	if errors.Is(err, sql.ErrNoRows) {
		return triagePlan{}, errNoMember
	}
	if err != nil {
		return triagePlan{}, fmt.Errorf("board: read member: %w", err)
	}
	switch {
	case row.Kind != string(auth.KindAgent):
		return triagePlan{}, errTriageHuman
	case grant && row.Triage == 1:
		return triagePlan{}, errTriageGranted
	case !grant && row.Triage == 0:
		return triagePlan{}, errTriageUngranted
	}
	action := ActionTriageRevoke
	if grant {
		action = ActionTriageGrant
	}
	return triagePlan{
		boardID:   b.ID,
		accountID: row.ID,
		action:    action,
		params:    triageParams{Board: b.Key, Account: row.Name},
		grant:     grant,
	}, nil
}

func (p triagePlan) member() TriageMember {
	return TriageMember{Board: p.params.Board, Account: p.params.Account, Triage: p.grant}
}

func (p triagePlan) describe() string {
	if p.grant {
		return fmt.Sprintf("Grant agent %s the triage permission on board %s, so it can approve tickets into Ready and raise priorities to Urgent or High", p.params.Account, p.params.Board)
	}
	return fmt.Sprintf("Revoke the triage permission of agent %s on board %s", p.params.Account, p.params.Board)
}

func (p triagePlan) apply(w *write.W) error {
	err := w.Queries().SetMemberTriage(w.Context(), db.SetMemberTriageParams{
		Triage:    boolInt(p.grant),
		BoardID:   p.boardID,
		AccountID: p.accountID,
	})
	if err != nil {
		return fmt.Errorf("board: set triage: %w", err)
	}
	change := func(triage bool) map[string]any {
		return map[string]any{"account": p.params.Account, "triage": triage}
	}
	message := "Granted the triage permission to %s (agent)"
	if !p.grant {
		message = "Revoked the triage permission of %s (agent)"
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  p.boardID,
		Action:   p.action,
		Field:    "members",
		OldValue: change(!p.grant),
		NewValue: change(p.grant),
		Message:  fmt.Sprintf(message, p.params.Account),
	})
	if err != nil {
		return err
	}
	return w.Event(p.boardID, write.EntityBoard, p.boardID, map[string]any{"member": change(p.grant)})
}

func (s *Service) recordTriage(w *write.W, by auth.Principal, p triagePlan) error {
	details, err := json.Marshal(struct {
		Account   string `json:"account"`
		AccountID int64  `json:"account_id"`
	}{Account: p.params.Account, AccountID: p.accountID})
	if err != nil {
		return fmt.Errorf("board: triage event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       p.action,
			AccountID:   by.AccountID,
			AccountName: by.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			BoardKey:    p.params.Board,
			Details:     details,
		})
	})
}
