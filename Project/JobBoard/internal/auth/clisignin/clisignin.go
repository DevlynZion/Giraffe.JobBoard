package clisignin

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	Lifetime         = 10 * time.Minute
	MaxWait          = 60 * time.Second
	MaxLabelRunes    = token.MaxLabelRunes
	WebPath          = "/cli-signin/"
	EventApprove     = "cli_signin.approve"
	EventTokenCreate = "token.create"

	codeAlphabet = "BCDFGHJKLMNPQRSTVWXZ"
	codeLength   = 8
)

type Status string

const (
	StatusPending   Status = "pending"
	StatusApproved  Status = "approved"
	StatusRejected  Status = "rejected"
	StatusCollected Status = "collected"
	StatusExpired   Status = "expired"
)

type Limiter interface {
	AllowSignIn(source string) error
}

type Created struct {
	ID         string
	UserCode   string
	PollSecret string
	URL        string
	ExpiresIn  time.Duration
}

type SignIn struct {
	ID          string
	UserCode    string
	ClientLabel string
	Status      Status
	ExpiresAt   time.Time
}

type Collected struct {
	Status  Status
	Token   string
	Account string
}

type eventDetails struct {
	SignInID    string `json:"cli_signin_id"`
	ClientLabel string `json:"client_label"`
}

var (
	errNoSignIn         = errs.With(errs.ErrNotFound, errs.Details{Field: "cli_signin", Reason: "no such CLI sign-in"})
	errNoSession        = errs.With(errs.ErrForbidden, errs.Details{Field: "web_session", Reason: "a CLI sign-in is decided in a signed-in web session, not with an API token"})
	errWrongSecret      = errs.With(errs.ErrForbidden, errs.Details{Field: "poll_secret", Reason: "no CLI sign-in has this ID and poll secret"})
	errAlreadyCollected = errs.With(errs.ErrConflict, errs.Details{Field: "cli_signin", Reason: "the token of this CLI sign-in was already collected; sign in again"})
)

type Service struct {
	Now      func() time.Time
	BaseURL  string
	Limiter  Limiter
	Lockout  auth.SourceLockout
	Failures auth.FailureRecorder
	Wait     time.Duration

	store   *store.Store
	tokens  *token.Service
	mu      sync.Mutex
	changed chan struct{}
}

func New(st *store.Store, tokens *token.Service) *Service {
	return &Service{Now: time.Now, Wait: MaxWait, store: st, tokens: tokens}
}

func (s *Service) URL(publicID string) string {
	return strings.TrimSuffix(s.BaseURL, "/") + WebPath + url.PathEscape(publicID)
}

func (s *Service) Create(ctx context.Context, clientLabel, sourceIP string) (Created, error) {
	if s.Limiter != nil {
		if err := s.Limiter.AllowSignIn(sourceIP); err != nil {
			return Created{}, err
		}
	}
	label, err := checkLabel(clientLabel)
	if err != nil {
		return Created{}, err
	}
	code, err := newUserCode()
	if err != nil {
		return Created{}, err
	}
	created := Created{ID: rand.Text(), UserCode: code, PollSecret: rand.Text(), ExpiresIn: Lifetime}
	created.URL = s.URL(created.ID)
	now := s.Now()
	err = s.store.WriteTx(ctx, func(q *store.Queries) error {
		return q.InsertCLISignIn(ctx, db.InsertCLISignInParams{
			PublicID:       created.ID,
			PollSecretHash: hash(created.PollSecret),
			UserCode:       created.UserCode,
			ClientLabel:    sql.NullString{String: label, Valid: true},
			CreatedAt:      now.UnixMilli(),
			ExpiresAt:      now.Add(Lifetime).UnixMilli(),
		})
	})
	if err != nil {
		return Created{}, fmt.Errorf("clisignin: insert: %w", err)
	}
	return created, nil
}

func (s *Service) Get(ctx context.Context, p auth.Principal, publicID string) (SignIn, error) {
	if err := checkPrincipal(p); err != nil {
		return SignIn{}, err
	}
	row, err := s.read(ctx, publicID)
	if err != nil {
		return SignIn{}, err
	}
	return fromRow(row, effectiveStatus(row, s.Now())), nil
}

func (s *Service) Approve(ctx context.Context, p auth.Principal, publicID, sourceIP string) (SignIn, error) {
	return s.decide(ctx, p, publicID, StatusApproved, func(q *store.Queries, row db.GetCLISignInRow, now time.Time) error {
		n, err := q.ApproveCLISignIn(ctx, db.ApproveCLISignInParams{
			ApprovedBy:        sql.NullInt64{Int64: p.AccountID, Valid: true},
			ApprovedSessionID: sql.NullInt64{Int64: p.SessionID, Valid: true},
			ID:                row.ID,
		})
		if err := changedOne(n, err); err != nil {
			return err
		}
		return s.recordSecurity(ctx, row, store.SecurityEvent{
			At:          now,
			Event:       EventApprove,
			AccountID:   p.AccountID,
			AccountName: p.Name,
			SessionID:   p.SessionID,
			Interface:   string(write.InterfaceWeb),
			SourceIP:    sourceIP,
		})
	})
}

func (s *Service) Reject(ctx context.Context, p auth.Principal, publicID string) (SignIn, error) {
	return s.decide(ctx, p, publicID, StatusRejected, func(q *store.Queries, row db.GetCLISignInRow, _ time.Time) error {
		return changedOne(q.RejectCLISignIn(ctx, row.ID))
	})
}

func (s *Service) decide(ctx context.Context, p auth.Principal, publicID string, decision Status, apply func(*store.Queries, db.GetCLISignInRow, time.Time) error) (SignIn, error) {
	if err := checkPrincipal(p); err != nil {
		return SignIn{}, err
	}
	now := s.Now()
	var row db.GetCLISignInRow
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		var err error
		if row, err = get(ctx, q, publicID); err != nil {
			return err
		}
		if err := stepup.VerifySession(ctx, q, p.SessionID, p.AccountID, now); err != nil {
			return err
		}
		switch status := effectiveStatus(row, now); status {
		case StatusPending:
			return apply(q, row, now)
		case StatusExpired:
			return conflict("the CLI sign-in has expired; start it again")
		default:
			return conflict("the CLI sign-in is already " + string(status))
		}
	})
	if err != nil {
		return SignIn{}, err
	}
	s.notify()
	return fromRow(row, decision), nil
}

func (s *Service) Collect(ctx context.Context, publicID, pollSecret, sourceIP string) (Collected, error) {
	if strings.TrimSpace(pollSecret) == "" {
		return Collected{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "poll_secret", Reason: "is required"})
	}
	timer := time.NewTimer(min(max(s.Wait, 0), MaxWait))
	defer timer.Stop()
	for {
		changed := s.signal()
		row, err := s.read(ctx, publicID)
		if err != nil && !errors.Is(err, errNoSignIn) {
			return Collected{}, err
		}
		if err != nil || subtle.ConstantTimeCompare(row.PollSecretHash, hash(pollSecret)) != 1 {
			return Collected{}, s.refuse(sourceIP)
		}
		now := s.Now()
		switch status := effectiveStatus(row, now); status {
		case StatusPending:
		case StatusApproved:
			return s.issue(ctx, publicID, sourceIP)
		case StatusCollected:
			return Collected{}, errAlreadyCollected
		default:
			return Collected{Status: status}, nil
		}
		untilExpiry := time.NewTimer(max(time.UnixMilli(row.ExpiresAt).Sub(now), 0))
		waiting := true
		select {
		case <-changed:
		case <-untilExpiry.C:
		case <-timer.C:
			waiting = false
		case <-ctx.Done():
			waiting = false
		}
		untilExpiry.Stop()
		if !waiting {
			return Collected{Status: StatusPending}, nil
		}
	}
}

func (s *Service) issue(ctx context.Context, publicID, sourceIP string) (Collected, error) {
	var out Collected
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		row, err := get(ctx, q, publicID)
		if err != nil {
			return err
		}
		now := s.Now()
		switch status := effectiveStatus(row, now); status {
		case StatusApproved:
		case StatusCollected:
			return errAlreadyCollected
		default:
			out = Collected{Status: status}
			return nil
		}
		account := row.ApprovedBy.Int64
		issued, err := s.tokens.IssueIn(ctx, q, account, row.ClientLabel.String, time.Time{}, account)
		if err != nil {
			return err
		}
		n, err := q.CollectCLISignIn(ctx, db.CollectCLISignInParams{
			TokenID: sql.NullInt64{Int64: issued.ID, Valid: true},
			ID:      row.ID,
		})
		if err := changedOne(n, err); err != nil {
			return err
		}
		out = Collected{Status: StatusCollected, Token: issued.Token, Account: row.ApprovedByName.String}
		return s.recordSecurity(ctx, row, store.SecurityEvent{
			At:          now,
			Event:       EventTokenCreate,
			AccountID:   account,
			AccountName: row.ApprovedByName.String,
			TokenID:     issued.ID,
			SessionID:   row.ApprovedSessionID.Int64,
			Interface:   string(write.InterfaceCLI),
			SourceIP:    sourceIP,
		})
	})
	if err != nil {
		return Collected{}, err
	}
	return out, nil
}

func (s *Service) refuse(sourceIP string) error {
	if s.Lockout != nil {
		if err := s.Lockout.CheckSource(sourceIP); err != nil {
			return err
		}
	}
	if s.Failures != nil {
		s.Failures.RecordFailure(sourceIP, s.Now())
	}
	return errWrongSecret
}

func (s *Service) read(ctx context.Context, publicID string) (db.GetCLISignInRow, error) {
	var row db.GetCLISignInRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = get(ctx, q, publicID)
		return err
	})
	return row, err
}

func (s *Service) recordSecurity(ctx context.Context, row db.GetCLISignInRow, ev store.SecurityEvent) error {
	details, err := json.Marshal(eventDetails{SignInID: row.PublicID, ClientLabel: row.ClientLabel.String})
	if err != nil {
		return fmt.Errorf("clisignin: event details: %w", err)
	}
	ev.Details = details
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error { return sec.AppendEvent(ctx, ev) })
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

func get(ctx context.Context, q *store.Queries, publicID string) (db.GetCLISignInRow, error) {
	row, err := q.GetCLISignIn(ctx, publicID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.GetCLISignInRow{}, errNoSignIn
	}
	if err != nil {
		return db.GetCLISignInRow{}, fmt.Errorf("clisignin: read: %w", err)
	}
	return row, nil
}

func changedOne(n int64, err error) error {
	if err != nil {
		return fmt.Errorf("clisignin: update: %w", err)
	}
	if n != 1 {
		return conflict("the CLI sign-in was changed by another request")
	}
	return nil
}

func conflict(reason string) error {
	return errs.With(errs.ErrConflict, errs.Details{Field: "cli_signin", Reason: reason})
}

func checkPrincipal(p auth.Principal) error {
	if p.AccountID == 0 {
		return errs.ErrIdentityNotResolved
	}
	if p.Kind != auth.KindHuman || p.SessionID == 0 {
		return errNoSession
	}
	return nil
}

func effectiveStatus(row db.GetCLISignInRow, now time.Time) Status {
	status := Status(row.Status)
	switch {
	case status != StatusPending && status != StatusApproved:
		return status
	case now.UnixMilli() >= row.ExpiresAt:
		return StatusExpired
	case status == StatusApproved && (!row.SessionEpoch.Valid || row.SessionEpoch.Int64 != row.InstanceEpoch):
		return StatusExpired
	}
	return status
}

func fromRow(row db.GetCLISignInRow, status Status) SignIn {
	return SignIn{
		ID:          row.PublicID,
		UserCode:    row.UserCode,
		ClientLabel: row.ClientLabel.String,
		Status:      status,
		ExpiresAt:   time.UnixMilli(row.ExpiresAt).UTC(),
	}
}

func checkLabel(label string) (string, error) {
	label = strings.TrimSpace(label)
	if label == "" {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "client_label", Reason: "is required"})
	}
	if utf8.RuneCountInString(label) > MaxLabelRunes {
		return "", errs.With(errs.ErrTooLarge, errs.Details{Field: "client_label", Reason: fmt.Sprintf("must be at most %d characters", MaxLabelRunes)})
	}
	if !utf8.ValidString(label) || strings.ContainsFunc(label, func(r rune) bool { return !unicode.IsPrint(r) }) {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: "client_label", Reason: "must be one line of printable text"})
	}
	return label, nil
}

func newUserCode() (string, error) {
	var b strings.Builder
	for i := range codeLength {
		if i == codeLength/2 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(codeAlphabet))))
		if err != nil {
			return "", fmt.Errorf("clisignin: make code: %w", err)
		}
		b.WriteByte(codeAlphabet[n.Int64()])
	}
	return b.String(), nil
}

func hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}
