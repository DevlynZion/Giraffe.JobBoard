package token

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	TouchInterval      = time.Minute
	MaxLabelRunes      = 200
	EventCreate        = "token.create"
	EventRevoke        = "token.revoke"
	MaxClientVersion   = 64
	accountStateActive = "active"
)

type Source string

const (
	SourceEnv   Source = "env"
	SourceStore Source = "store"
	SourceFlag  Source = "flag"
)

func ParseSource(s string) Source {
	switch v := Source(strings.ToLower(strings.TrimSpace(s))); v {
	case SourceEnv, SourceStore, SourceFlag:
		return v
	}
	return ""
}

func ScopeFor(src Source) auth.Scope {
	if src == SourceStore || src == SourceFlag {
		return auth.ScopeFull
	}
	return auth.ScopeNoAdmin
}

type Presented struct {
	Token         string
	Source        Source
	ClientVersion string
	SourceIP      string
}

type Issued struct {
	ID    int64
	Token string
	Hint  string
}

type Revocation struct {
	By        int64
	ByName    string
	SessionID int64
	Interface string
	SourceIP  string
}

var (
	ErrNoToken        = errs.With(errs.ErrNotFound, errs.Details{Field: "token", Reason: "no such token"})
	ErrExpiryPast     = errs.With(errs.ErrInvalidInput, errs.Details{Field: "expires_at", Reason: "must be in the future"})
	ErrAlreadyRevoked = errs.With(errs.ErrConflict, errs.Details{Field: "token", Reason: "the token was already revoked"})

	errInvalidToken    = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "the API token is not valid"})
	errAccountDisabled = errs.With(errs.ErrAccountDisabled, errs.Details{Reason: "the token's account is disabled"})
)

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

func (s *Service) Issue(ctx context.Context, accountID int64, label string, expiresAt time.Time, createdBy int64) (Issued, error) {
	var issued Issued
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		var err error
		issued, err = s.IssueIn(ctx, q, accountID, label, expiresAt, createdBy)
		return err
	})
	if err != nil {
		return Issued{}, err
	}
	return issued, nil
}

func (s *Service) IssueIn(ctx context.Context, q *store.Queries, accountID int64, label string, expiresAt time.Time, createdBy int64) (Issued, error) {
	label = strings.TrimSpace(label)
	if utf8.RuneCountInString(label) > MaxLabelRunes {
		return Issued{}, errs.With(errs.ErrTooLarge, errs.Details{Field: "label", Reason: fmt.Sprintf("must be at most %d characters", MaxLabelRunes)})
	}
	now := s.Now()
	if err := s.CheckExpiry(expiresAt); err != nil {
		return Issued{}, err
	}
	account, err := q.GetTokenAccount(ctx, accountID)
	if errors.Is(err, sql.ErrNoRows) {
		return Issued{}, errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such account"})
	}
	if err != nil {
		return Issued{}, fmt.Errorf("token: read account: %w", err)
	}
	if account.State != accountStateActive {
		return Issued{}, errs.With(errs.ErrAccountDisabled, errs.Details{Reason: "tokens cannot be issued to a disabled account"})
	}
	plain, hash, hint := New()
	params := db.InsertAPITokenParams{
		AccountID: accountID,
		TokenHash: hash,
		Hint:      hint,
		Label:     sql.NullString{String: label, Valid: label != ""},
		CreatedAt: now.UnixMilli(),
		CreatedBy: sql.NullInt64{Int64: createdBy, Valid: createdBy != 0},
	}
	if !expiresAt.IsZero() {
		params.ExpiresAt = sql.NullInt64{Int64: expiresAt.UnixMilli(), Valid: true}
	}
	id, err := q.InsertAPIToken(ctx, params)
	if err != nil {
		return Issued{}, fmt.Errorf("token: insert: %w", err)
	}
	return Issued{ID: id, Token: plain, Hint: hint}, nil
}

func (s *Service) CheckExpiry(expiresAt time.Time) error {
	if !expiresAt.IsZero() && !expiresAt.After(s.Now()) {
		return ErrExpiryPast
	}
	return nil
}

func CleanLabel(field, label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: "is required"})
	}
	if utf8.RuneCountInString(label) > MaxLabelRunes {
		return "", errs.With(errs.ErrTooLarge, errs.Details{Field: field, Reason: fmt.Sprintf("must be at most %d characters", MaxLabelRunes)})
	}
	if !utf8.ValidString(label) || strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: "must be one line of printable text"})
	}
	return label, nil
}

func (s *Service) Revoke(ctx context.Context, tokenID, by int64) error {
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		return s.RevokeIn(ctx, q, tokenID, Revocation{By: by})
	})
	if errors.Is(err, ErrAlreadyRevoked) {
		return nil
	}
	return err
}

func (s *Service) RevokeIn(ctx context.Context, q *store.Queries, tokenID int64, r Revocation) error {
	row, err := q.GetAPIToken(ctx, tokenID)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNoToken
	}
	if err != nil {
		return fmt.Errorf("token: read: %w", err)
	}
	if row.RevokedAt.Valid {
		return ErrAlreadyRevoked
	}
	now := s.Now()
	details, err := json.Marshal(struct {
		RevokedBy     int64  `json:"revoked_by,omitempty"`
		RevokedByName string `json:"revoked_by_name,omitempty"`
	}{RevokedBy: r.By, RevokedByName: r.ByName})
	if err != nil {
		return fmt.Errorf("token: event details: %w", err)
	}
	_, err = q.RevokeAPIToken(ctx, db.RevokeAPITokenParams{
		RevokedAt: sql.NullInt64{Int64: now.UnixMilli(), Valid: true},
		RevokedBy: sql.NullInt64{Int64: r.By, Valid: r.By != 0},
		ID:        row.ID,
	})
	if err != nil {
		return fmt.Errorf("token: revoke: %w", err)
	}
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		if err := sec.RecordRevoked(ctx, store.CredentialToken, row.TokenHash, now); err != nil {
			return err
		}
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          now,
			Event:       EventRevoke,
			AccountID:   row.AccountID,
			AccountName: row.AccountName,
			TokenID:     row.ID,
			SessionID:   r.SessionID,
			Interface:   r.Interface,
			SourceIP:    r.SourceIP,
			Details:     details,
		})
	})
}

func (s *Service) Authenticate(ctx context.Context, p Presented) (auth.Principal, error) {
	principal, err := s.authenticate(ctx, p)
	if err != nil && !isInternal(err) && s.Failures != nil {
		s.Failures.RecordFailure(p.SourceIP, s.Now())
	}
	return principal, err
}

func (s *Service) authenticate(ctx context.Context, p Presented) (auth.Principal, error) {
	if !WellFormed(p.Token) {
		return auth.Principal{}, errInvalidToken
	}
	var row db.GetAPITokenByHashRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetAPITokenByHash(ctx, Hash(p.Token))
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return auth.Principal{}, errInvalidToken
	}
	if err != nil {
		return auth.Principal{}, fmt.Errorf("token: look up: %w", err)
	}
	now := s.Now()
	if err := usable(row, now); err != nil {
		return auth.Principal{}, err
	}
	s.touch(ctx, row.ID, row.AccountID, p.ClientVersion, now)
	return auth.Principal{
		AccountID: row.AccountID,
		Kind:      auth.Kind(row.AccountKind),
		Name:      row.AccountName,
		TokenID:   row.ID,
		Scope:     ScopeFor(p.Source),
	}, nil
}

func (s *Service) Check(ctx context.Context, tokenID, accountID int64) error {
	var row db.GetAPITokenByIDRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetAPITokenByID(ctx, tokenID)
		return err
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("token: check: %w", err)
	}
	if err != nil || row.AccountID != accountID {
		return errInvalidToken
	}
	return usable(db.GetAPITokenByHashRow(row), s.Now())
}

func usable(row db.GetAPITokenByHashRow, now time.Time) error {
	if row.RevokedAt.Valid {
		return errInvalidToken
	}
	if row.ExpiresAt.Valid && now.UnixMilli() >= row.ExpiresAt.Int64 {
		return errInvalidToken
	}
	if row.AccountState != accountStateActive {
		return errAccountDisabled
	}
	return nil
}

func (s *Service) touch(ctx context.Context, tokenID, accountID int64, clientVersion string, now time.Time) {
	if !s.claimTouch(tokenID, now) {
		return
	}
	clientVersion = strings.TrimSpace(clientVersion)
	if len(clientVersion) > MaxClientVersion || !utf8.ValidString(clientVersion) {
		clientVersion = ""
	}
	at := now.UnixMilli()
	itime := s.itime()
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		if err := q.TouchAPIToken(ctx, db.TouchAPITokenParams{
			LastUsedAt:        sql.NullInt64{Int64: at, Valid: true},
			LastClientVersion: sql.NullString{String: clientVersion, Valid: clientVersion != ""},
			ID:                tokenID,
		}); err != nil {
			return err
		}
		return q.TouchAccountActivity(ctx, db.TouchAccountActivityParams{
			LastActiveItime: itime,
			LastActiveAt:    sql.NullInt64{Int64: at, Valid: true},
			ID:              accountID,
		})
	})
	if err != nil && s.Logger != nil {
		s.Logger.WarnContext(ctx, "token last-used update failed", slog.Int64("token_id", tokenID), slog.Any("error", err))
	}
}

func (s *Service) itime() sql.NullInt64 {
	if s.ITime == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: s.ITime(), Valid: true}
}

func (s *Service) claimTouch(tokenID int64, now time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if last, ok := s.touched[tokenID]; ok && now.Sub(last) < TouchInterval {
		return false
	}
	s.touched[tokenID] = now
	return true
}

func isInternal(err error) bool {
	return contract.CodeOf(err) == contract.Internal
}
