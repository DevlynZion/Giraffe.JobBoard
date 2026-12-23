package enroll

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	SecretPrefix = "jbe_"
	EventCreate  = "enrollment.create"
	EventRevoke  = "enrollment.revoke"
	EventEnroll  = "enroll"
)

type Status string

const (
	StatusActive    Status = "active"
	StatusExhausted Status = "exhausted"
	StatusExpired   Status = "expired"
	StatusRevoked   Status = "revoked"
)

type Limiter interface {
	AllowEnrollment(source string) error
}

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
	SourceIP  string
}

type Options struct {
	LifetimeSeconds *int64
	MaxUses         *int64
}

type Credential struct {
	ID        int64
	Board     string
	Status    Status
	CreatedAt time.Time
	CreatedBy string
	ExpiresAt time.Time
	MaxUses   int64
	UseCount  int64
	RevokedAt time.Time
	RevokedBy string
}

type Issued struct {
	Credential Credential
	Secret     string
}

type createParams struct {
	Board      string `json:"board"`
	LifetimeMS int64  `json:"lifetime_ms"`
	MaxUses    int64  `json:"max_uses"`
}

type revokeParams struct {
	Board string `json:"board"`
	ID    int64  `json:"id"`
}

type eventDetails struct {
	CredentialID int64  `json:"enrollment_credential_id"`
	Board        string `json:"board"`
	WorktreeUID  string `json:"worktree_uid,omitempty"`
	Folder       string `json:"worktree_folder,omitempty"`
}

var (
	errNotConfigured  = errors.New("enroll: step-up confirmation is not configured")
	errNoBoard        = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
	errBoardArchived  = errs.With(errs.ErrConflict, errs.Details{Field: "board", Reason: "the board is archived"})
	errNoCredential   = errs.With(errs.ErrNotFound, errs.Details{Field: "enrollment_credential", Reason: "no such enrollment credential on this board"})
	errAlreadyRevoked = errs.With(errs.ErrConflict, errs.Details{Field: "enrollment_credential", Reason: "the enrollment credential is already revoked"})
)

type Service struct {
	Now      func() time.Time
	Limiter  Limiter
	Lockout  auth.SourceLockout
	Failures auth.FailureRecorder
	Metrics  *metrics.Registry

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
	tokens   *token.Service
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service, tokens *token.Service) *Service {
	return &Service{Now: time.Now, store: st, pipeline: p, stepUps: stepUps, tokens: tokens}
}

func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

func (s *Service) Create(ctx context.Context, a Actor, boardKey string, o Options) (Issued, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return Issued{}, err
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var params createParams
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			_, params, err = createInput(ctx, q, a.Principal, boardKey, o)
			return err
		})
		if err != nil {
			return Issued{}, err
		}
		return Issued{}, s.stepUps.Demand(ctx, a.Principal, EventCreate, params, describeCreate(params))
	}
	var secret string
	created, err := s.change(ctx, a, func(w *write.W) (int64, int64, error) {
		ctx, q := w.Context(), w.Queries()
		b, params, err := createInput(ctx, q, a.Principal, boardKey, o)
		if err != nil {
			return 0, 0, err
		}
		if err := s.stepUps.Consume(w, stepUpID, EventCreate, params); err != nil {
			return 0, 0, err
		}
		secret = SecretPrefix + rand.Text()
		id, err := q.InsertEnrollmentCredential(ctx, db.InsertEnrollmentCredentialParams{
			BoardID:    b.ID,
			SecretHash: Hash(secret),
			CreatedAt:  w.Now().UnixMilli(),
			CreatedBy:  sql.NullInt64{Int64: a.Principal.AccountID, Valid: true},
			ExpiresAt:  w.Now().UnixMilli() + params.LifetimeMS,
			MaxUses:    params.MaxUses,
		})
		if err != nil {
			return 0, 0, fmt.Errorf("enroll: insert credential: %w", err)
		}
		err = w.Activity(write.ActivityEntry{BoardID: b.ID, Action: EventCreate, NewValue: params, Message: fmt.Sprintf("Created enrollment credential %d", id)})
		if err != nil {
			return 0, 0, err
		}
		return b.ID, id, s.recordSecurity(w, a, EventCreate, eventDetails{CredentialID: id, Board: b.Key}, nil)
	})
	if err != nil {
		return Issued{}, err
	}
	return Issued{Credential: created, Secret: secret}, nil
}

func (s *Service) List(ctx context.Context, p auth.Principal, boardKey string) ([]Credential, error) {
	if err := s.authorize(ctx, p); err != nil {
		return nil, err
	}
	var rows []db.ListEnrollmentCredentialsRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, p, boardKey)
		if err != nil {
			return err
		}
		if rows, err = q.ListEnrollmentCredentials(ctx, b.ID); err != nil {
			return fmt.Errorf("enroll: list credentials: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	now := s.Now()
	out := make([]Credential, 0, len(rows))
	for _, row := range rows {
		out = append(out, fromRow(db.GetEnrollmentCredentialRow(row), now))
	}
	return out, nil
}

func (s *Service) Revoke(ctx context.Context, a Actor, boardKey string, id int64) (Credential, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return Credential{}, err
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var row db.GetEnrollmentCredentialRow
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			_, row, err = revocable(ctx, q, a.Principal, boardKey, id)
			return err
		})
		if err != nil {
			return Credential{}, err
		}
		return Credential{}, s.stepUps.Demand(ctx, a.Principal, EventRevoke, revokeParams{Board: row.BoardKey, ID: id}, describeRevoke(row))
	}
	return s.change(ctx, a, func(w *write.W) (int64, int64, error) {
		ctx, q := w.Context(), w.Queries()
		b, row, err := revocable(ctx, q, a.Principal, boardKey, id)
		if err != nil {
			return 0, 0, err
		}
		params := revokeParams{Board: b.Key, ID: id}
		if err := s.stepUps.Consume(w, stepUpID, EventRevoke, params); err != nil {
			return 0, 0, err
		}
		n, err := q.RevokeEnrollmentCredential(ctx, db.RevokeEnrollmentCredentialParams{
			RevokedAt: sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true},
			RevokedBy: sql.NullInt64{Int64: a.Principal.AccountID, Valid: true},
			ID:        id,
		})
		if err != nil {
			return 0, 0, fmt.Errorf("enroll: revoke credential: %w", err)
		}
		if n != 1 {
			return 0, 0, errAlreadyRevoked
		}
		err = w.Activity(write.ActivityEntry{BoardID: b.ID, Action: EventRevoke, OldValue: params, Message: fmt.Sprintf("Revoked enrollment credential %d", id)})
		if err != nil {
			return 0, 0, err
		}
		return b.ID, id, s.recordSecurity(w, a, EventRevoke, eventDetails{CredentialID: id, Board: b.Key}, row.SecretHash)
	})
}

func (s *Service) authorize(ctx context.Context, p auth.Principal) error {
	if err := authz.Can(ctx, p, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return err
	}
	if s.stepUps == nil {
		return errNotConfigured
	}
	return nil
}

func (s *Service) change(ctx context.Context, a Actor, fn func(w *write.W) (boardID, id int64, err error)) (Credential, error) {
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	meta.SessionID = a.Principal.SessionID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		boardID, id, err := fn(w)
		if err != nil {
			return write.Result{}, err
		}
		row, err := w.Queries().GetEnrollmentCredential(w.Context(), db.GetEnrollmentCredentialParams{ID: id, BoardID: boardID})
		if err != nil {
			return write.Result{}, fmt.Errorf("enroll: read changed: %w", err)
		}
		response, err := json.Marshal(fromRow(row, w.Now()))
		if err != nil {
			return write.Result{}, fmt.Errorf("enroll: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Credential{}, err
	}
	var c Credential
	if err := json.Unmarshal(result.Response, &c); err != nil {
		return Credential{}, fmt.Errorf("enroll: decode result: %w", err)
	}
	return c, nil
}

func (s *Service) recordSecurity(w *write.W, a Actor, event string, d eventDetails, revoked []byte) error {
	details, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("enroll: event details: %w", err)
	}
	ctx := w.Context()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		if revoked != nil {
			if err := sec.RecordRevoked(ctx, store.CredentialEnrollment, revoked, w.Now()); err != nil {
				return err
			}
		}
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       event,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     a.Principal.TokenID,
			SessionID:   a.Principal.SessionID,
			Interface:   string(w.Meta().Interface),
			SourceIP:    a.SourceIP,
			Details:     details,
		})
	})
}

func createInput(ctx context.Context, q *store.Queries, p auth.Principal, boardKey string, o Options) (db.Board, createParams, error) {
	b, err := memberBoard(ctx, q, p, boardKey)
	if err != nil {
		return db.Board{}, createParams{}, err
	}
	if b.ArchivedAt.Valid {
		return db.Board{}, createParams{}, errBoardArchived
	}
	lifetime, err := limit(ctx, q, settings.EnrollmentLifetime, "lifetime_seconds", o.LifetimeSeconds, time.Second.Milliseconds())
	if err != nil {
		return db.Board{}, createParams{}, err
	}
	uses, err := limit(ctx, q, settings.EnrollmentMaxUses, "max_uses", o.MaxUses, 1)
	if err != nil {
		return db.Board{}, createParams{}, err
	}
	return b, createParams{Board: b.Key, LifetimeMS: lifetime, MaxUses: uses}, nil
}

func limit(ctx context.Context, q *store.Queries, setting, field string, given *int64, unit int64) (int64, error) {
	if given == nil {
		value, err := settings.Resolve(ctx, q, 0, setting)
		if err != nil {
			return 0, fmt.Errorf("enroll: read %s: %w", setting, err)
		}
		n, ok := value.(int64)
		if !ok {
			return 0, fmt.Errorf("enroll: %s holds %T", setting, value)
		}
		return n, nil
	}
	def, ok := settings.Lookup(setting)
	if !ok {
		return 0, fmt.Errorf("enroll: no setting %s", setting)
	}
	if *given < def.Min/unit {
		return 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: fmt.Sprintf("must be at least %d", def.Min/unit)})
	}
	if def.Max > 0 && *given > def.Max/unit {
		return 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: fmt.Sprintf("must be at most %d", def.Max/unit)})
	}
	return *given * unit, nil
}

func memberBoard(ctx context.Context, q *store.Queries, p auth.Principal, key string) (db.Board, error) {
	b, err := q.GetMemberBoard(ctx, db.GetMemberBoardParams{Key: strings.TrimSpace(key), AccountID: p.AccountID})
	if errors.Is(err, sql.ErrNoRows) {
		return db.Board{}, errNoBoard
	}
	if err != nil {
		return db.Board{}, fmt.Errorf("enroll: read board: %w", err)
	}
	return b, nil
}

func revocable(ctx context.Context, q *store.Queries, p auth.Principal, boardKey string, id int64) (db.Board, db.GetEnrollmentCredentialRow, error) {
	b, err := memberBoard(ctx, q, p, boardKey)
	if err != nil {
		return db.Board{}, db.GetEnrollmentCredentialRow{}, err
	}
	row, err := q.GetEnrollmentCredential(ctx, db.GetEnrollmentCredentialParams{ID: id, BoardID: b.ID})
	if errors.Is(err, sql.ErrNoRows) {
		return db.Board{}, db.GetEnrollmentCredentialRow{}, errNoCredential
	}
	if err != nil {
		return db.Board{}, db.GetEnrollmentCredentialRow{}, fmt.Errorf("enroll: read credential: %w", err)
	}
	if row.RevokedAt.Valid {
		return db.Board{}, db.GetEnrollmentCredentialRow{}, errAlreadyRevoked
	}
	return b, row, nil
}

func describeCreate(p createParams) string {
	return fmt.Sprintf("Create an enrollment credential for board %s. Whoever has it can create up to %d agent accounts on that board within %s.",
		p.Board, p.MaxUses, describeLifetime(time.Duration(p.LifetimeMS)*time.Millisecond))
}

func describeLifetime(d time.Duration) string {
	const day = 24 * time.Hour
	if d == day {
		return "1 day"
	}
	if d%day == 0 {
		return fmt.Sprintf("%d days", d/day)
	}
	return d.String()
}

func describeRevoke(row db.GetEnrollmentCredentialRow) string {
	return fmt.Sprintf("Revoke enrollment credential %d of board %s, created by %s on %s and used %d of %d times. No agent can enroll with it any more; agents already enrolled keep their accounts.",
		row.ID, row.BoardKey, row.CreatedByName.String, time.UnixMilli(row.CreatedAt).UTC().Format(time.DateOnly), row.UseCount, row.MaxUses)
}

func status(revoked sql.NullInt64, expiresAt, useCount, maxUses int64, now time.Time) Status {
	switch {
	case revoked.Valid:
		return StatusRevoked
	case now.UnixMilli() >= expiresAt:
		return StatusExpired
	case useCount >= maxUses:
		return StatusExhausted
	}
	return StatusActive
}

func fromRow(row db.GetEnrollmentCredentialRow, now time.Time) Credential {
	c := Credential{
		ID:        row.ID,
		Board:     row.BoardKey,
		Status:    status(row.RevokedAt, row.ExpiresAt, row.UseCount, row.MaxUses, now),
		CreatedAt: time.UnixMilli(row.CreatedAt).UTC(),
		CreatedBy: row.CreatedByName.String,
		ExpiresAt: time.UnixMilli(row.ExpiresAt).UTC(),
		MaxUses:   row.MaxUses,
		UseCount:  row.UseCount,
		RevokedBy: row.RevokedByName.String,
	}
	if row.RevokedAt.Valid {
		c.RevokedAt = time.UnixMilli(row.RevokedAt.Int64).UTC()
	}
	return c
}
