package session

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	TouchInterval      = time.Minute
	MaxUserAgent       = 512
	MaxSourceIP        = 64
	accountStateActive = "active"
)

var (
	errInvalidSession  = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "the web session is not valid; sign in again"})
	errAccountDisabled = errs.With(errs.ErrAccountDisabled, errs.Details{Reason: "the session's account is disabled"})
)

type Client struct {
	SourceIP  string
	UserAgent string
}

type Created struct {
	ID        int64
	AccountID int64
	Value     string
	CSRFToken string
	ExpiresAt time.Time
}

type Presented struct {
	Value    string
	SourceIP string
}

type Service struct {
	Now      func() time.Time
	ITime    func() int64
	Failures auth.FailureRecorder
	Logger   *slog.Logger

	store   *store.Store
	mu      sync.Mutex
	touched map[int64]time.Time
}

func NewService(st *store.Store, itime func() int64) *Service {
	return &Service{
		Now:      time.Now,
		ITime:    itime,
		Failures: auth.NewFailureCounter(),
		Logger:   slog.Default(),
		store:    st,
		touched:  map[int64]time.Time{},
	}
}

func (s *Service) Create(ctx context.Context, accountID int64, c Client) (Created, error) {
	var created Created
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		var err error
		created, err = s.CreateIn(ctx, q, accountID, c)
		return err
	})
	if err != nil {
		return Created{}, err
	}
	return created, nil
}

func (s *Service) CreateIn(ctx context.Context, q *store.Queries, accountID int64, c Client) (Created, error) {
	now := s.Now()
	account, err := q.GetWebSessionAccount(ctx, accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return Created{}, errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such account"})
	}
	if err != nil {
		return Created{}, fmt.Errorf("session: read account: %w", err)
	}
	if account.Kind != string(auth.KindHuman) {
		return Created{}, errs.With(errs.ErrForbidden, errs.Details{Field: "account", Reason: "web sessions are for human accounts only"})
	}
	if account.State != accountStateActive {
		return Created{}, errAccountDisabled
	}
	plain, hash := NewValue()
	expires := now.Add(AbsoluteLifetime)
	at := now.UnixMilli()
	id, err := q.InsertWebSession(ctx, db.InsertWebSessionParams{
		AccountID:    accountID,
		SessionHash:  hash,
		Epoch:        account.Epoch,
		CreatedAt:    at,
		ExpiresAt:    expires.UnixMilli(),
		LastSeenAt:   sql.NullInt64{Int64: at, Valid: true},
		LastReauthAt: sql.NullInt64{Int64: at, Valid: true},
		SourceIp:     optional(c.SourceIP, MaxSourceIP),
		UserAgent:    optional(c.UserAgent, MaxUserAgent),
	})
	if err != nil {
		return Created{}, fmt.Errorf("session: insert: %w", err)
	}
	s.claimTouch(id, now)
	return Created{ID: id, AccountID: accountID, Value: plain, CSRFToken: CSRFToken(plain), ExpiresAt: expires}, nil
}

func (s *Service) Authenticate(ctx context.Context, p Presented) (auth.Principal, error) {
	principal, err := s.authenticate(ctx, p)
	if err != nil && contract.CodeOf(err) != contract.Internal && s.Failures != nil {
		s.Failures.RecordFailure(p.SourceIP, s.Now())
	}
	return principal, err
}

func (s *Service) authenticate(ctx context.Context, p Presented) (auth.Principal, error) {
	if !WellFormed(p.Value) {
		return auth.Principal{}, errInvalidSession
	}
	var row db.GetWebSessionByHashRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetWebSessionByHash(ctx, Hash(p.Value))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Principal{}, errInvalidSession
	}
	if err != nil {
		return auth.Principal{}, fmt.Errorf("session: look up: %w", err)
	}
	now := s.Now()
	if err := usable(row, now); err != nil {
		return auth.Principal{}, err
	}
	s.touch(ctx, row.ID, row.AccountID, now)
	return auth.Principal{
		AccountID: row.AccountID,
		Kind:      auth.KindHuman,
		Name:      row.AccountName,
		SessionID: row.ID,
		Scope:     auth.ScopeFull,
	}, nil
}

func (s *Service) Check(ctx context.Context, sessionID, accountID int64) error {
	var row db.GetWebSessionByIDRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetWebSessionByID(ctx, sessionID)
		return err
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("session: check: %w", err)
	}
	if err != nil || row.AccountID != accountID {
		return errInvalidSession
	}
	return usable(db.GetWebSessionByHashRow(row), s.Now())
}

func usable(row db.GetWebSessionByHashRow, now time.Time) error {
	if !live(row, now) || row.AccountKind != string(auth.KindHuman) {
		return errInvalidSession
	}
	if row.AccountState != accountStateActive {
		return errAccountDisabled
	}
	return nil
}

func live(row db.GetWebSessionByHashRow, now time.Time) bool {
	at := now.UnixMilli()
	lastSeen := row.CreatedAt
	if row.LastSeenAt.Valid && row.LastSeenAt.Int64 > lastSeen {
		lastSeen = row.LastSeenAt.Int64
	}
	switch {
	case row.RevokedAt.Valid:
		return false
	case at >= row.ExpiresAt:
		return false
	case at-lastSeen >= IdleTimeout.Milliseconds():
		return false
	case row.Epoch != row.InstanceEpoch:
		return false
	}
	return true
}

func (s *Service) Reauth(ctx context.Context, sessionID int64, at time.Time) error {
	return s.store.WriteTx(ctx, func(q *store.Queries) error {
		n, err := q.ReauthWebSession(ctx, db.ReauthWebSessionParams{
			LastReauthAt: sql.NullInt64{Int64: at.UnixMilli(), Valid: true},
			ID:           sessionID,
		})
		if err != nil {
			return fmt.Errorf("session: record re-authentication: %w", err)
		}
		if n != 1 {
			return errInvalidSession
		}
		return nil
	})
}

func (s *Service) End(ctx context.Context, sessionID int64) error {
	return s.store.WriteTx(ctx, func(q *store.Queries) error {
		err := q.EndWebSession(ctx, db.EndWebSessionParams{
			RevokedAt: sql.NullInt64{Int64: s.Now().UnixMilli(), Valid: true},
			ID:        sessionID,
		})
		if err != nil {
			return fmt.Errorf("session: end: %w", err)
		}
		return nil
	})
}

func (s *Service) touch(ctx context.Context, sessionID, accountID int64, now time.Time) {
	if !s.claimTouch(sessionID, now) {
		return
	}
	at := sql.NullInt64{Int64: now.UnixMilli(), Valid: true}
	itime := s.itime()
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		if err := q.TouchWebSession(ctx, db.TouchWebSessionParams{LastSeenAt: at, ID: sessionID}); err != nil {
			return err
		}
		return q.TouchAccountActivity(ctx, db.TouchAccountActivityParams{
			LastActiveItime: itime,
			LastActiveAt:    at,
			ID:              accountID,
		})
	})
	if err != nil && s.Logger != nil {
		s.Logger.WarnContext(ctx, "web session last-seen update failed", slog.Int64("session_id", sessionID), slog.Any("error", err))
	}
}

func (s *Service) claimTouch(sessionID int64, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.touched[sessionID]; ok && now.Sub(last) < TouchInterval {
		return false
	}
	for id, last := range s.touched {
		if now.Sub(last) >= IdleTimeout {
			delete(s.touched, id)
		}
	}
	s.touched[sessionID] = now
	return true
}

func (s *Service) itime() sql.NullInt64 {
	if s.ITime == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: s.ITime(), Valid: true}
}

func optional(v string, limit int) sql.NullString {
	v = strings.TrimSpace(v)
	if v == "" || !utf8.ValidString(v) {
		return sql.NullString{}
	}
	if len(v) > limit {
		v = strings.ToValidUTF8(v[:limit], "")
	}
	return sql.NullString{String: v, Valid: true}
}
