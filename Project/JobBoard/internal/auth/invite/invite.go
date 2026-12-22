package invite

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	Lifetime    = 7 * 24 * time.Hour
	JoinPath    = "/join"
	EventCreate = "invite.create"
	EventUse    = "invite.use"
	EventRevoke = "invite.revoke"
	EventFail   = "invite.fail"
)

type Status string

const (
	StatusPending Status = "pending"
	StatusUsed    Status = "used"
	StatusExpired Status = "expired"
	StatusRevoked Status = "revoked"
)

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
	SourceIP  string
}

type Invitation struct {
	ID            int64
	SuggestedName string
	Status        Status
	CreatedAt     time.Time
	CreatedBy     string
	ExpiresAt     time.Time
	UsedAt        time.Time
	UsedBy        string
	RevokedAt     time.Time
	RevokedBy     string
}

type Issued struct {
	Invitation Invitation
	Code       string
	URL        string
}

type Pending struct {
	ID            int64
	SuggestedName string
}

type createParams struct {
	SuggestedName string `json:"suggested_name,omitempty"`
}

type revokeParams struct {
	ID int64 `json:"id"`
}

type eventDetails struct {
	InvitationID  int64  `json:"invitation_id"`
	SuggestedName string `json:"suggested_name,omitempty"`
}

var (
	errNotConfigured  = errors.New("invite: step-up confirmation is not configured")
	errNoInvitation   = errs.With(errs.ErrNotFound, errs.Details{Field: "invitation", Reason: "no such invitation"})
	errAlreadyUsed    = errs.With(errs.ErrConflict, errs.Details{Field: "invitation", Reason: "the invitation has already been used"})
	errAlreadyRevoked = errs.With(errs.ErrConflict, errs.Details{Field: "invitation", Reason: "the invitation is already revoked"})

	errCodeWrong   = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the invitation code is not valid"})
	errCodeUsed    = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the invitation code has already been used"})
	errCodeRevoked = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the invitation was revoked"})
	errCodeExpired = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the invitation has expired"})
)

type Service struct {
	Now     func() time.Time
	BaseURL string

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service) *Service {
	return &Service{Now: time.Now, store: st, pipeline: p, stepUps: stepUps}
}

func (s *Service) JoinURL(code string) string {
	return strings.TrimSuffix(s.BaseURL, "/") + JoinPath + "?code=" + url.QueryEscape(code)
}

func (s *Service) Create(ctx context.Context, a Actor, suggestedName string) (Issued, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return Issued{}, err
	}
	params := createParams{SuggestedName: strings.TrimSpace(suggestedName)}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		err := s.store.ReadTx(ctx, func(q *store.Queries) error { return checkSuggestion(ctx, q, params.SuggestedName) })
		if err != nil {
			return Issued{}, err
		}
		return Issued{}, s.stepUps.Demand(ctx, a.Principal, EventCreate, params, describeCreate(params.SuggestedName))
	}
	var code string
	inv, err := s.change(ctx, a, func(w *write.W) (int64, error) {
		ctx, q := w.Context(), w.Queries()
		if err := s.stepUps.Consume(w, stepUpID, EventCreate, params); err != nil {
			return 0, err
		}
		if err := checkSuggestion(ctx, q, params.SuggestedName); err != nil {
			return 0, err
		}
		code = rand.Text()
		id, err := q.InsertInvitation(ctx, db.InsertInvitationParams{
			CodeHash:      Hash(code),
			SuggestedName: sql.NullString{String: params.SuggestedName, Valid: params.SuggestedName != ""},
			CreatedAt:     w.Now().UnixMilli(),
			CreatedBy:     sql.NullInt64{Int64: a.Principal.AccountID, Valid: true},
			ExpiresAt:     w.Now().Add(Lifetime).UnixMilli(),
		})
		if err != nil {
			return 0, fmt.Errorf("invite: insert: %w", err)
		}
		if err := w.Activity(write.ActivityEntry{Action: EventCreate, NewValue: params, Message: "Invited a human" + suggestion(params.SuggestedName)}); err != nil {
			return 0, err
		}
		return id, s.recordSecurity(w, a, EventCreate, eventDetails{InvitationID: id, SuggestedName: params.SuggestedName}, nil)
	})
	if err != nil {
		return Issued{}, err
	}
	issued := Issued{Invitation: inv, Code: code}
	if code != "" {
		issued.URL = s.JoinURL(code)
	}
	return issued, nil
}

func (s *Service) List(ctx context.Context, p auth.Principal) ([]Invitation, error) {
	if err := s.authorize(ctx, p); err != nil {
		return nil, err
	}
	var rows []db.ListInvitationsRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		rows, err = q.ListInvitations(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("invite: list: %w", err)
	}
	now := s.Now()
	out := make([]Invitation, 0, len(rows))
	for _, row := range rows {
		out = append(out, fromRow(db.GetInvitationRow(row), now))
	}
	return out, nil
}

func (s *Service) Revoke(ctx context.Context, a Actor, id int64) (Invitation, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return Invitation{}, err
	}
	params := revokeParams{ID: id}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var row db.GetInvitationRow
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			row, err = revocable(ctx, q, id)
			return err
		})
		if err != nil {
			return Invitation{}, err
		}
		return Invitation{}, s.stepUps.Demand(ctx, a.Principal, EventRevoke, params, describeRevoke(row))
	}
	return s.change(ctx, a, func(w *write.W) (int64, error) {
		ctx, q := w.Context(), w.Queries()
		row, err := revocable(ctx, q, id)
		if err != nil {
			return 0, err
		}
		if err := s.stepUps.Consume(w, stepUpID, EventRevoke, params); err != nil {
			return 0, err
		}
		n, err := q.RevokeInvitation(ctx, db.RevokeInvitationParams{
			RevokedAt: sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true},
			RevokedBy: sql.NullInt64{Int64: a.Principal.AccountID, Valid: true},
			ID:        id,
		})
		if err != nil {
			return 0, fmt.Errorf("invite: revoke: %w", err)
		}
		if n != 1 {
			return 0, errAlreadyRevoked
		}
		name := row.SuggestedName.String
		if err := w.Activity(write.ActivityEntry{Action: EventRevoke, OldValue: params, Message: fmt.Sprintf("Revoked invitation %d%s", id, suggestion(name))}); err != nil {
			return 0, err
		}
		return id, s.recordSecurity(w, a, EventRevoke, eventDetails{InvitationID: id, SuggestedName: name}, row.CodeHash)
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

func (s *Service) change(ctx context.Context, a Actor, fn func(w *write.W) (int64, error)) (Invitation, error) {
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	meta.SessionID = a.Principal.SessionID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		id, err := fn(w)
		if err != nil {
			return write.Result{}, err
		}
		row, err := w.Queries().GetInvitation(w.Context(), id)
		if err != nil {
			return write.Result{}, fmt.Errorf("invite: read changed: %w", err)
		}
		response, err := json.Marshal(fromRow(row, w.Now()))
		if err != nil {
			return write.Result{}, fmt.Errorf("invite: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Invitation{}, err
	}
	var inv Invitation
	if err := json.Unmarshal(result.Response, &inv); err != nil {
		return Invitation{}, fmt.Errorf("invite: decode result: %w", err)
	}
	return inv, nil
}

func (s *Service) recordSecurity(w *write.W, a Actor, event string, d eventDetails, revoked []byte) error {
	details, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("invite: event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		if revoked != nil {
			if err := sec.RecordRevoked(ctx, store.CredentialInvitation, revoked, w.Now()); err != nil {
				return err
			}
		}
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       event,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    a.SourceIP,
			Details:     details,
		})
	})
}

func Hash(code string) []byte {
	sum := sha256.Sum256([]byte(code))
	return sum[:]
}

func Open(ctx context.Context, q *store.Queries, codeHash []byte, now time.Time) (Pending, error) {
	row, err := q.GetInvitationByCode(ctx, codeHash)
	if errors.Is(err, sql.ErrNoRows) {
		return Pending{}, errCodeWrong
	}
	if err != nil {
		return Pending{}, fmt.Errorf("invite: read by code: %w", err)
	}
	switch status(row.UsedAt, row.RevokedAt, row.ExpiresAt, now) {
	case StatusUsed:
		return Pending{}, errCodeUsed
	case StatusRevoked:
		return Pending{}, errCodeRevoked
	case StatusExpired:
		return Pending{}, errCodeExpired
	}
	return Pending{ID: row.ID, SuggestedName: row.SuggestedName.String}, nil
}

func Refused(err error) bool {
	return errors.Is(err, errCodeWrong) || errors.Is(err, errCodeUsed) || errors.Is(err, errCodeRevoked) || errors.Is(err, errCodeExpired)
}

func Use(w *write.W, id, accountID int64, at time.Time) error {
	n, err := w.Queries().UseInvitation(w.Context(), db.UseInvitationParams{
		UsedAt:          sql.NullInt64{Int64: at.UnixMilli(), Valid: true},
		UsedByAccountID: sql.NullInt64{Int64: accountID, Valid: true},
		ID:              id,
	})
	if err != nil {
		return fmt.Errorf("invite: use: %w", err)
	}
	if n != 1 {
		return errCodeUsed
	}
	return nil
}

func checkSuggestion(ctx context.Context, q *store.Queries, name string) error {
	if name == "" {
		return nil
	}
	return account.CheckHuman(ctx, q, name, "")
}

func revocable(ctx context.Context, q *store.Queries, id int64) (db.GetInvitationRow, error) {
	row, err := q.GetInvitation(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return db.GetInvitationRow{}, errNoInvitation
	}
	if err != nil {
		return db.GetInvitationRow{}, fmt.Errorf("invite: read: %w", err)
	}
	if row.UsedAt.Valid {
		return db.GetInvitationRow{}, errAlreadyUsed
	}
	if row.RevokedAt.Valid {
		return db.GetInvitationRow{}, errAlreadyRevoked
	}
	return row, nil
}

func describeCreate(name string) string {
	return fmt.Sprintf("Invite another human%s. Whoever has the code can create a human account, once, within %d days.", suggestion(name), int(Lifetime.Hours()/24))
}

func describeRevoke(row db.GetInvitationRow) string {
	return fmt.Sprintf("Revoke invitation %d%s, created by %s on %s. Its code stops working.",
		row.ID, suggestion(row.SuggestedName.String), row.CreatedByName.String, time.UnixMilli(row.CreatedAt).UTC().Format(time.DateOnly))
}

func suggestion(name string) string {
	if name == "" {
		return ""
	}
	return " (suggested name: " + name + ")"
}

func status(used, revoked sql.NullInt64, expiresAt int64, now time.Time) Status {
	switch {
	case used.Valid:
		return StatusUsed
	case revoked.Valid:
		return StatusRevoked
	case now.UnixMilli() >= expiresAt:
		return StatusExpired
	}
	return StatusPending
}

func fromRow(row db.GetInvitationRow, now time.Time) Invitation {
	return Invitation{
		ID:            row.ID,
		SuggestedName: row.SuggestedName.String,
		Status:        status(row.UsedAt, row.RevokedAt, row.ExpiresAt, now),
		CreatedAt:     time.UnixMilli(row.CreatedAt).UTC(),
		CreatedBy:     row.CreatedByName.String,
		ExpiresAt:     time.UnixMilli(row.ExpiresAt).UTC(),
		UsedAt:        fromMillis(row.UsedAt),
		UsedBy:        row.UsedByName.String,
		RevokedAt:     fromMillis(row.RevokedAt),
		RevokedBy:     row.RevokedByName.String,
	}
}

func fromMillis(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}
