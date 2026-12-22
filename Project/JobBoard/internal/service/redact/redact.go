package redact

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const Action = "redact"

type Kind string

const (
	Comment     Kind = "comment"
	Description Kind = "description"
	Activity    Kind = "activity"
)

type Target struct {
	Kind    Kind
	ID      int64
	Ticket  string
	Epic    string
	Version string
}

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
}

type Redaction struct {
	Kind       Kind
	ID         int64
	Ticket     string
	Epic       string
	Tombstone  string
	Reason     string
	RedactedBy string
	RedactedAt time.Time
	Entries    []int64
}

type params struct {
	Type    Kind   `json:"type"`
	ID      int64  `json:"id,omitempty"`
	Ticket  string `json:"ticket,omitempty"`
	Epic    string `json:"epic,omitempty"`
	Version string `json:"version,omitempty"`
	Reason  string `json:"reason"`
}

type eventDetails struct {
	Target  Kind    `json:"target"`
	ID      int64   `json:"id,omitempty"`
	Ticket  string  `json:"ticket,omitempty"`
	Epic    string  `json:"epic,omitempty"`
	Entries []int64 `json:"activity"`
}

var errNotConfigured = errors.New("redact: step-up confirmation is not configured")

type Service struct {
	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service) *Service {
	return &Service{store: st, pipeline: p, stepUps: stepUps}
}

func Tombstone(name, reason string) string {
	return fmt.Sprintf("redacted by %s, reason: %s", name, reason)
}

func (s *Service) Redact(ctx context.Context, a Actor, t Target, reason string) (Redaction, error) {
	if err := authz.Can(ctx, a.Principal, authz.Redact, authz.Target{Member: true, StepUpConfirmed: true}); err != nil {
		return Redaction{}, err
	}
	if s.stepUps == nil {
		return Redaction{}, errNotConfigured
	}
	reason = strings.TrimSpace(reason)
	if err := checkReason(reason); err != nil {
		return Redaction{}, err
	}
	if err := t.check(); err != nil {
		return Redaction{}, err
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var sub subject
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			sub, err = find(ctx, q, a.Principal.AccountID, t)
			return err
		})
		if err != nil {
			return Redaction{}, err
		}
		return Redaction{}, s.stepUps.Demand(ctx, a.Principal, Action, sub.params(reason), sub.describe(reason))
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		sub, err := find(w.Context(), w.Queries(), a.Principal.AccountID, t)
		if err != nil {
			return write.Result{}, err
		}
		if err := s.stepUps.Consume(w, stepUpID, Action, sub.params(reason)); err != nil {
			return write.Result{}, err
		}
		r, err := apply(w, a.Principal, sub, reason)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(r)
		if err != nil {
			return write.Result{}, fmt.Errorf("redact: encode result: %w", err)
		}
		return write.Result{Response: response}, s.recordSecurity(w, a.Principal, sub, r)
	})
	if err != nil {
		return Redaction{}, err
	}
	var r Redaction
	if err := json.Unmarshal(result.Response, &r); err != nil {
		return Redaction{}, fmt.Errorf("redact: decode result: %w", err)
	}
	return r, nil
}

func (s *Service) recordSecurity(w *write.W, p auth.Principal, sub subject, r Redaction) error {
	details, err := json.Marshal(eventDetails{Target: r.Kind, ID: r.ID, Ticket: r.Ticket, Epic: r.Epic, Entries: r.Entries})
	if err != nil {
		return fmt.Errorf("redact: event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       Action,
			AccountID:   p.AccountID,
			AccountName: p.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			BoardKey:    sub.boardKey,
			Details:     details,
		})
	})
}

func checkReason(reason string) error {
	if err := validate.RedactionReason(reason); err != nil {
		return err
	}
	if len(secretscan.Scan(reason)) > 0 {
		return errs.With(errs.ErrPossibleSecret, errs.Details{Field: "reason", Reason: "the reason looks like it contains a credential; it stays visible, so describe the content without quoting it"})
	}
	return nil
}

func (t Target) check() error {
	bad := func(field, reason string) error {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: reason})
	}
	switch t.Kind {
	case Comment, Activity:
		if t.ID < 1 {
			return bad("id", fmt.Sprintf("the ID of the %s to redact must be a positive whole number", t.Kind))
		}
		if t.Ticket != "" || t.Epic != "" || t.Version != "" {
			return bad("type", fmt.Sprintf("a redaction of type %s takes only id and reason", t.Kind))
		}
	case Description:
		if t.ID != 0 {
			return bad("id", "a description is named by its ticket or epic, not by an ID")
		}
		if (t.Ticket == "") == (t.Epic == "") {
			return bad("ticket", "give either the ticket or the epic whose description to redact")
		}
	default:
		return bad("type", "must be comment, description or activity")
	}
	return nil
}
