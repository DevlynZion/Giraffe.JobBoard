package stepup

import (
	"bytes"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	Lifetime            = 5 * time.Minute
	ReauthWindow        = 5 * time.Minute
	MaxWait             = 60 * time.Second
	MaxActionBytes      = 64
	MaxDescriptionBytes = 4096
	MaxParamsBytes      = 64 * 1024
	Header              = "Jobboard-Step-Up"
	WebPath             = "/step-up/"
	EventApprove        = "stepup.approve"
	EventReject         = "stepup.reject"
	accountStateActive  = "active"
)

type Status string

const (
	StatusPending  Status = "pending"
	StatusApproved Status = "approved"
	StatusRejected Status = "rejected"
	StatusUsed     Status = "used"
	StatusExpired  Status = "expired"
)

type StepUp struct {
	ID          string
	Action      string
	Params      json.RawMessage
	Description string
	Status      Status
	CreatedAt   time.Time
	ExpiresAt   time.Time
	DecidedAt   time.Time
	URL         string
	ViaToken    bool
}

type Service struct {
	Now     func() time.Time
	BaseURL string

	store   *store.Store
	mu      sync.Mutex
	changed chan struct{}
}

func New(st *store.Store) *Service {
	return &Service{Now: time.Now, store: st}
}

func (s *Service) URL(publicID string) string {
	return strings.TrimSuffix(s.BaseURL, "/") + WebPath + url.PathEscape(publicID)
}

func Canonical(params any) (string, error) {
	raw, err := json.Marshal(params)
	if err != nil {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "params", Reason: "must be JSON"})
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "params", Reason: "must be JSON"})
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return "", fmt.Errorf("stepup: encode params: %w", err)
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func (s *Service) Request(ctx context.Context, p auth.Principal, action string, params any, description string) (string, string, error) {
	if p.AccountID == 0 {
		return "", "", errs.ErrIdentityNotResolved
	}
	if p.Kind != auth.KindHuman {
		return "", "", errs.With(errs.ErrForbidden, errs.Details{Reason: "administrative actions are for human accounts only"})
	}
	action = strings.TrimSpace(action)
	if action == "" || len(action) > MaxActionBytes {
		return "", "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "action", Reason: fmt.Sprintf("must be 1 to %d bytes", MaxActionBytes)})
	}
	description = strings.TrimSpace(description)
	if description == "" || len(description) > MaxDescriptionBytes || !utf8.ValidString(description) {
		return "", "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "description", Reason: fmt.Sprintf("must be 1 to %d bytes of text", MaxDescriptionBytes)})
	}
	canonical, err := Canonical(params)
	if err != nil {
		return "", "", err
	}
	if len(canonical) > MaxParamsBytes {
		return "", "", errs.With(errs.ErrTooLarge, errs.Details{Field: "params", Reason: fmt.Sprintf("must be at most %d bytes", MaxParamsBytes)})
	}
	publicID := rand.Text()
	now := s.now()
	err = s.store.WriteTx(ctx, func(q *store.Queries) error {
		epoch, err := q.GetStepUpEpoch(ctx)
		if err != nil {
			return fmt.Errorf("stepup: read epoch: %w", err)
		}
		_, err = q.InsertStepUp(ctx, db.InsertStepUpParams{
			PublicID:            publicID,
			RequestedBy:         p.AccountID,
			RequestedViaTokenID: sql.NullInt64{Int64: p.TokenID, Valid: p.TokenID != 0},
			Action:              action,
			Params:              canonical,
			Description:         description,
			Epoch:               epoch,
			CreatedAt:           now.UnixMilli(),
			ExpiresAt:           now.Add(Lifetime).UnixMilli(),
		})
		if err != nil {
			return fmt.Errorf("stepup: insert: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", "", err
	}
	return publicID, s.URL(publicID), nil
}

func (s *Service) Demand(ctx context.Context, p auth.Principal, action string, params any, description string) error {
	publicID, link, err := s.Request(ctx, p, action, params, description)
	if err != nil {
		return err
	}
	return errs.With(errs.ErrStepUpRequired, errs.Details{
		Reason:   "confirm this action in a signed-in web session, then repeat the call with the " + Header + " header",
		StepUpID: publicID,
		URL:      link,
	})
}

func (s *Service) Approve(ctx context.Context, publicID string, webSessionID int64) error {
	return s.decide(ctx, publicID, webSessionID, StatusApproved, EventApprove)
}

func (s *Service) Reject(ctx context.Context, publicID string, webSessionID int64) error {
	return s.decide(ctx, publicID, webSessionID, StatusRejected, EventReject)
}

func (s *Service) decide(ctx context.Context, publicID string, webSessionID int64, decision Status, event string) error {
	now := s.now()
	var row db.GetStepUpRow
	var session db.GetStepUpSessionRow
	var epoch int64
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if row, err = q.GetStepUp(ctx, publicID); err != nil {
			return err
		}
		if session, err = q.GetStepUpSession(ctx, webSessionID); errors.Is(err, sql.ErrNoRows) {
			return errNoSession
		} else if err != nil {
			return err
		}
		epoch, err = q.GetStepUpEpoch(ctx)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return errNoStepUp
	}
	if errors.Is(err, errNoSession) {
		return errNoSession
	}
	if err != nil {
		return fmt.Errorf("stepup: read: %w", err)
	}
	if err := checkPending(row, epoch, now); err != nil {
		return err
	}
	if err := checkSession(session, row.RequestedBy, epoch, now); err != nil {
		return err
	}
	details, err := json.Marshal(struct {
		StepUpID string `json:"step_up_id"`
		Action   string `json:"action"`
	}{StepUpID: row.PublicID, Action: row.Action})
	if err != nil {
		return fmt.Errorf("stepup: event details: %w", err)
	}
	err = s.store.WriteSecurityThenTask(ctx,
		func(sec *store.Security) error {
			return sec.AppendEvent(ctx, store.SecurityEvent{
				At:          now,
				Event:       event,
				AccountID:   row.RequestedBy,
				AccountName: row.RequesterName,
				TokenID:     row.RequestedViaTokenID.Int64,
				SessionID:   webSessionID,
				Interface:   string(write.InterfaceWeb),
				Details:     details,
			})
		},
		func(q *store.Queries) error {
			n, err := q.DecideStepUp(ctx, db.DecideStepUpParams{
				Status:           string(decision),
				DecidedAt:        sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
				DecidedSessionID: sql.NullInt64{Int64: webSessionID, Valid: true},
				ID:               row.ID,
			})
			if err != nil {
				return fmt.Errorf("stepup: decide: %w", err)
			}
			if n != 1 {
				return errs.With(errs.ErrConflict, errs.Details{Field: "step_up", Reason: "the step-up was already decided"})
			}
			return nil
		})
	if err != nil {
		return err
	}
	s.notify()
	return nil
}

var (
	errNoStepUp  = errs.With(errs.ErrNotFound, errs.Details{Field: "step_up", Reason: "no such step-up"})
	errNoSession = errs.With(errs.ErrForbidden, errs.Details{Field: "web_session", Reason: "no such web session"})
)

func checkPending(row db.GetStepUpRow, epoch int64, now time.Time) error {
	switch status := effectiveStatus(row, epoch, now); status {
	case StatusPending:
		return nil
	case StatusExpired:
		return errs.With(errs.ErrConflict, errs.Details{Field: "step_up", Reason: "the step-up has expired; request the action again"})
	default:
		return errs.With(errs.ErrConflict, errs.Details{Field: "step_up", Reason: "the step-up is already " + string(status)})
	}
}

func VerifySession(ctx context.Context, q *store.Queries, webSessionID, accountID int64, now time.Time) error {
	session, err := q.GetStepUpSession(ctx, webSessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return errNoSession
	}
	if err != nil {
		return fmt.Errorf("stepup: read session: %w", err)
	}
	epoch, err := q.GetStepUpEpoch(ctx)
	if err != nil {
		return fmt.Errorf("stepup: read epoch: %w", err)
	}
	return checkSession(session, accountID, epoch, now)
}

func checkSession(session db.GetStepUpSessionRow, requestedBy, epoch int64, now time.Time) error {
	at := now.UnixMilli()
	switch {
	case session.AccountID != requestedBy:
		return sessionRefused("the web session belongs to another account")
	case session.AccountKind != string(auth.KindHuman):
		return sessionRefused("the web session is not a human's")
	case session.AccountState != accountStateActive:
		return errs.With(errs.ErrAccountDisabled, errs.Details{Reason: "the session's account is disabled"})
	case session.RevokedAt.Valid:
		return sessionRefused("the web session was signed out")
	case at >= session.ExpiresAt:
		return sessionRefused("the web session has expired")
	case session.Epoch != epoch:
		return sessionRefused("the web session is from an older epoch")
	case !session.LastReauthAt.Valid || at-session.LastReauthAt.Int64 > ReauthWindow.Milliseconds() || session.LastReauthAt.Int64 > at:
		return sessionRefused("re-authenticate with a passkey first")
	}
	return nil
}

func sessionRefused(reason string) error {
	return errs.With(errs.ErrForbidden, errs.Details{Field: "web_session", Reason: reason})
}

func effectiveStatus(row db.GetStepUpRow, epoch int64, now time.Time) Status {
	status := Status(row.Status)
	if status == StatusPending || status == StatusApproved {
		if now.UnixMilli() >= row.ExpiresAt || row.Epoch != epoch {
			return StatusExpired
		}
	}
	return status
}

func (s *Service) Get(ctx context.Context, accountID int64, publicID string) (StepUp, error) {
	var row db.GetStepUpRow
	var epoch int64
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if row, err = q.GetStepUp(ctx, publicID); err != nil {
			return err
		}
		epoch, err = q.GetStepUpEpoch(ctx)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return StepUp{}, errNoStepUp
	}
	if err != nil {
		return StepUp{}, fmt.Errorf("stepup: read: %w", err)
	}
	if row.RequestedBy != accountID {
		return StepUp{}, errNoStepUp
	}
	out := StepUp{
		ID:          row.PublicID,
		Action:      row.Action,
		Params:      json.RawMessage(row.Params),
		Description: row.Description,
		Status:      effectiveStatus(row, epoch, s.now()),
		CreatedAt:   time.UnixMilli(row.CreatedAt).UTC(),
		ExpiresAt:   time.UnixMilli(row.ExpiresAt).UTC(),
		URL:         s.URL(row.PublicID),
		ViaToken:    row.RequestedViaTokenID.Valid,
	}
	if row.DecidedAt.Valid {
		out.DecidedAt = time.UnixMilli(row.DecidedAt.Int64).UTC()
	}
	return out, nil
}

func (s *Service) Wait(ctx context.Context, accountID int64, publicID string, wait time.Duration) (StepUp, error) {
	if wait > MaxWait {
		wait = MaxWait
	}
	timer := time.NewTimer(max(wait, 0))
	defer timer.Stop()
	for {
		changed := s.signal()
		current, err := s.Get(ctx, accountID, publicID)
		if err != nil || current.Status != StatusPending {
			return current, err
		}
		untilExpiry := time.NewTimer(max(current.ExpiresAt.Sub(s.now()), 0))
		select {
		case <-changed:
		case <-untilExpiry.C:
		case <-timer.C:
			untilExpiry.Stop()
			return current, nil
		case <-ctx.Done():
			untilExpiry.Stop()
			return current, nil
		}
		untilExpiry.Stop()
	}
}

func (s *Service) Consume(w *write.W, publicID, action string, params any) error {
	publicID = strings.TrimSpace(publicID)
	if publicID == "" {
		return required("no step-up was given")
	}
	canonical, err := Canonical(params)
	if err != nil {
		return err
	}
	ctx := w.Context()
	q := w.Queries()
	row, err := q.GetStepUp(ctx, publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return required("no such step-up")
	}
	if err != nil {
		return fmt.Errorf("stepup: read: %w", err)
	}
	epoch, err := q.GetStepUpEpoch(ctx)
	if err != nil {
		return fmt.Errorf("stepup: read epoch: %w", err)
	}
	now := s.now()
	if err := checkUsable(row, w.Meta().ActorID, epoch, now, action, canonical); err != nil {
		return err
	}
	n, err := q.UseStepUp(ctx, db.UseStepUpParams{UsedAt: sql.NullInt64{Int64: now.UnixMilli(), Valid: true}, ID: row.ID})
	if err != nil {
		return fmt.Errorf("stepup: use: %w", err)
	}
	if n != 1 {
		return required("the step-up was already used")
	}
	return nil
}

func checkUsable(row db.GetStepUpRow, actorID, epoch int64, now time.Time, action, canonical string) error {
	switch {
	case row.RequestedBy != actorID:
		return required("the step-up was requested by another account")
	case row.UsedAt.Valid || Status(row.Status) == StatusUsed:
		return required("the step-up was already used")
	case Status(row.Status) == StatusPending:
		return required("the step-up is not approved yet")
	case Status(row.Status) != StatusApproved:
		return required("the step-up is " + row.Status)
	case now.UnixMilli() >= row.ExpiresAt:
		return required("the step-up has expired")
	case row.Epoch != epoch:
		return required("the step-up is from an older epoch")
	case row.Action != action:
		return required("the step-up was approved for a different action")
	case row.Params != canonical:
		return required("the step-up was approved for different parameters")
	}
	return nil
}

func required(reason string) error {
	return errs.With(errs.ErrStepUpRequired, errs.Details{Field: "step_up", Reason: reason})
}

func (s *Service) signal() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return s.changed
}

func (s *Service) notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed != nil {
		close(s.changed)
		s.changed = nil
	}
}

func (s *Service) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}
