package recovery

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
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	Lifetime           = 24 * time.Hour
	RecoverPath        = "/recover"
	EventIssue         = "recovery.issue"
	EventUse           = "recovery.use"
	EventFail          = "recovery.fail"
	accountStateActive = "active"
)

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
	SourceIP  string
}

type Recovery struct {
	ID        int64
	Account   string
	CreatedAt time.Time
	CreatedBy string
	ExpiresAt time.Time
}

type Issued struct {
	Recovery Recovery
	Code     string
	URL      string
}

type Pending struct {
	ID        int64
	AccountID int64
}

type issueParams struct {
	Account string `json:"account"`
}

type issueDetails struct {
	RecoveryID int64  `json:"recovery_id"`
	AccountID  int64  `json:"account_id"`
	Account    string `json:"account"`
	OnHost     bool   `json:"on_host,omitempty"`
}

var (
	errNotConfigured = errors.New("recovery: step-up confirmation is not configured")
	errNoAccount     = errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such account"})
	errHumansOnly    = errs.With(errs.ErrForbidden, errs.Details{Field: "account", Reason: "recovery codes are for human accounts only"})
	errDisabled      = errs.With(errs.ErrConflict, errs.Details{Field: "account", Reason: "the account is disabled"})
	errOwnAccount    = errs.With(errs.ErrForbidden, errs.Details{Field: "account", Reason: "another human must issue the recovery code for your account, or run jobboard server recovery-code on the instance host"})

	errCodeWrong   = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the recovery code is not valid"})
	errCodeUsed    = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the recovery code has already been used"})
	errCodeRevoked = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the recovery code was revoked"})
	errCodeExpired = errs.With(errs.ErrForbidden, errs.Details{Field: "code", Reason: "the recovery code has expired"})
)

type Service struct {
	BaseURL string

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service) *Service {
	return &Service{store: st, pipeline: p, stepUps: stepUps}
}

func (s *Service) RecoverURL(code string) string {
	return strings.TrimSuffix(s.BaseURL, "/") + RecoverPath + "?code=" + url.QueryEscape(code)
}

func (s *Service) Issue(ctx context.Context, a Actor, accountName string) (Issued, error) {
	if err := authz.Can(ctx, a.Principal, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return Issued{}, err
	}
	if s.stepUps == nil {
		return Issued{}, errNotConfigured
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var target db.Account
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			target, err = othersAccount(ctx, q, a.Principal, accountName)
			return err
		})
		if err != nil {
			return Issued{}, err
		}
		return Issued{}, s.stepUps.Demand(ctx, a.Principal, EventIssue, issueParams{Account: target.Name}, describe(target.Name))
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	meta.SessionID = a.Principal.SessionID
	return s.issue(ctx, meta, a, func(w *write.W) (db.Account, error) {
		target, err := othersAccount(w.Context(), w.Queries(), a.Principal, accountName)
		if err != nil {
			return db.Account{}, err
		}
		return target, s.stepUps.Consume(w, stepUpID, EventIssue, issueParams{Account: target.Name})
	})
}

func (s *Service) IssueOnHost(ctx context.Context, accountName string) (Issued, error) {
	return s.issue(ctx, write.Meta{Interface: write.InterfaceCLI}, Actor{}, func(w *write.W) (db.Account, error) {
		return recoverable(w.Context(), w.Queries(), accountName)
	})
}

func (s *Service) issue(ctx context.Context, meta write.Meta, a Actor, allow func(w *write.W) (db.Account, error)) (Issued, error) {
	var code string
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		target, err := allow(w)
		if err != nil {
			return write.Result{}, err
		}
		code = rand.Text()
		createdAt := w.Now()
		expiresAt := createdAt.Add(Lifetime)
		id, err := w.Queries().InsertRecoveryCode(w.Context(), db.InsertRecoveryCodeParams{
			CodeHash:  Hash(code),
			AccountID: sql.NullInt64{Int64: target.ID, Valid: true},
			CreatedAt: createdAt.UnixMilli(),
			CreatedBy: sql.NullInt64{Int64: a.Principal.AccountID, Valid: a.Principal.AccountID != 0},
			ExpiresAt: expiresAt.UnixMilli(),
		})
		if err != nil {
			return write.Result{}, fmt.Errorf("recovery: insert: %w", err)
		}
		err = w.Activity(write.ActivityEntry{Action: EventIssue, NewValue: issueParams{Account: target.Name}, Message: "Issued a recovery code for " + target.Name})
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(Recovery{
			ID:        id,
			Account:   target.Name,
			CreatedAt: time.UnixMilli(createdAt.UnixMilli()).UTC(),
			CreatedBy: a.Principal.Name,
			ExpiresAt: time.UnixMilli(expiresAt.UnixMilli()).UTC(),
		})
		if err != nil {
			return write.Result{}, fmt.Errorf("recovery: encode result: %w", err)
		}
		return write.Result{Response: response}, s.recordIssue(w, a, issueDetails{RecoveryID: id, AccountID: target.ID, Account: target.Name, OnHost: a.Principal.AccountID == 0})
	})
	if err != nil {
		return Issued{}, err
	}
	issued := Issued{Code: code}
	if err := json.Unmarshal(result.Response, &issued.Recovery); err != nil {
		return Issued{}, fmt.Errorf("recovery: decode result: %w", err)
	}
	if code != "" {
		issued.URL = s.RecoverURL(code)
	}
	return issued, nil
}

func (s *Service) recordIssue(w *write.W, a Actor, d issueDetails) error {
	details, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("recovery: event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       EventIssue,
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
	row, err := q.GetRecoveryCodeByHash(ctx, codeHash)
	if errors.Is(err, sql.ErrNoRows) {
		return Pending{}, errCodeWrong
	}
	if err != nil {
		return Pending{}, fmt.Errorf("recovery: read by code: %w", err)
	}
	switch {
	case row.UsedAt.Valid:
		return Pending{}, errCodeUsed
	case row.RevokedAt.Valid:
		return Pending{}, errCodeRevoked
	case now.UnixMilli() >= row.ExpiresAt:
		return Pending{}, errCodeExpired
	}
	return Pending{ID: row.ID, AccountID: row.AccountID}, nil
}

func Refused(err error) bool {
	return errors.Is(err, errCodeWrong) || errors.Is(err, errCodeUsed) || errors.Is(err, errCodeRevoked) || errors.Is(err, errCodeExpired)
}

func Use(w *write.W, id int64, at time.Time) error {
	n, err := w.Queries().UseRecoveryCode(w.Context(), db.UseRecoveryCodeParams{
		UsedAt: sql.NullInt64{Int64: at.UnixMilli(), Valid: true},
		ID:     id,
	})
	if err != nil {
		return fmt.Errorf("recovery: use: %w", err)
	}
	if n != 1 {
		return errCodeUsed
	}
	return nil
}

func othersAccount(ctx context.Context, q *store.Queries, p auth.Principal, name string) (db.Account, error) {
	target, err := recoverable(ctx, q, name)
	if err != nil {
		return db.Account{}, err
	}
	if target.ID == p.AccountID {
		return db.Account{}, errOwnAccount
	}
	return target, nil
}

func recoverable(ctx context.Context, q *store.Queries, name string) (db.Account, error) {
	target, err := q.GetAccountByName(ctx, strings.TrimSpace(name))
	if errors.Is(err, sql.ErrNoRows) {
		return db.Account{}, errNoAccount
	}
	if err != nil {
		return db.Account{}, fmt.Errorf("recovery: read account: %w", err)
	}
	if target.Kind != string(auth.KindHuman) {
		return db.Account{}, errHumansOnly
	}
	if target.State != accountStateActive {
		return db.Account{}, errDisabled
	}
	return target, nil
}

func describe(account string) string {
	return fmt.Sprintf("Issue a recovery code for %s. Whoever has the code can register a new passkey for that account and sign in as %s, once, within %d hours.", account, account, int(Lifetime.Hours()))
}
