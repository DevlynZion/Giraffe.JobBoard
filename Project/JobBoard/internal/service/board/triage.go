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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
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

type triageChange struct {
	boardID   int64
	accountID int64
	params    triageParams
	grant     bool
}

func (s *Service) GrantTriage(ctx context.Context, a Actor, key, account string) (TriageMember, error) {
	return s.setTriage(ctx, a, key, account, true)
}

func (s *Service) RevokeTriage(ctx context.Context, a Actor, key, account string) (TriageMember, error) {
	return s.setTriage(ctx, a, key, account, false)
}

func (s *Service) Agents(ctx context.Context, p auth.Principal, key, after string, limit int) (agents []TriageMember, more bool, err error) {
	if err := authz.Can(ctx, p, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return nil, false, err
	}
	err = s.read(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, p.AccountID, key)
		if err != nil {
			return err
		}
		rows, err := q.ListBoardAgents(ctx, db.ListBoardAgentsParams{BoardID: b.ID, AfterName: after, MaxRows: int64(limit) + 1})
		if err != nil {
			return fmt.Errorf("board: list agents: %w", err)
		}
		if more = len(rows) > limit; more {
			rows = rows[:limit]
		}
		for _, row := range rows {
			agents = append(agents, TriageMember{Board: b.Key, Account: row.Name, Triage: row.Triage == 1})
		}
		return nil
	})
	return agents, more, err
}

func (s *Service) setTriage(ctx context.Context, a Actor, key, account string, grant bool) (TriageMember, error) {
	if err := authz.Can(ctx, a.Principal, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return TriageMember{}, err
	}
	action := ActionTriageRevoke
	if grant {
		action = ActionTriageGrant
	}
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, action, func(ctx context.Context, q *store.Queries) (stepup.Plan[TriageMember], error) {
		c, err := planTriage(ctx, q, a.Principal.AccountID, key, account, grant)
		if err != nil {
			return stepup.Plan[TriageMember]{}, err
		}
		return stepup.Plan[TriageMember]{
			Params:      c.params,
			Description: c.describe(),
			Apply: func(w *write.W) (TriageMember, error) {
				if err := c.apply(w, action); err != nil {
					return TriageMember{}, err
				}
				return c.member(), s.recordTriage(w, a, action, c)
			},
		}, nil
	})
}

func planTriage(ctx context.Context, q *store.Queries, actorID int64, key, account string, grant bool) (triageChange, error) {
	b, err := memberBoard(ctx, q, actorID, key)
	if err != nil {
		return triageChange{}, err
	}
	row, err := q.GetBoardMemberByName(ctx, db.GetBoardMemberByNameParams{BoardID: b.ID, Name: strings.TrimSpace(account)})
	if errors.Is(err, sql.ErrNoRows) {
		return triageChange{}, errNoMember
	}
	if err != nil {
		return triageChange{}, fmt.Errorf("board: read member: %w", err)
	}
	switch {
	case row.Kind != string(auth.KindAgent):
		return triageChange{}, errTriageHuman
	case grant && row.Triage == 1:
		return triageChange{}, errTriageGranted
	case !grant && row.Triage == 0:
		return triageChange{}, errTriageUngranted
	}
	return triageChange{
		boardID:   b.ID,
		accountID: row.ID,
		params:    triageParams{Board: b.Key, Account: row.Name},
		grant:     grant,
	}, nil
}

func (p triageChange) member() TriageMember {
	return TriageMember{Board: p.params.Board, Account: p.params.Account, Triage: p.grant}
}

func (p triageChange) describe() string {
	if p.grant {
		return fmt.Sprintf("Grant agent %s the triage permission on board %s, so it can approve tickets into Ready and raise priorities to Urgent or High", p.params.Account, p.params.Board)
	}
	return fmt.Sprintf("Revoke the triage permission of agent %s on board %s", p.params.Account, p.params.Board)
}

func (p triageChange) apply(w *write.W, action string) error {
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
		Action:   action,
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

func (s *Service) recordTriage(w *write.W, a Actor, action string, p triageChange) error {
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
			Event:       action,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    a.SourceIP,
			BoardKey:    p.params.Board,
			Details:     details,
		})
	})
}
