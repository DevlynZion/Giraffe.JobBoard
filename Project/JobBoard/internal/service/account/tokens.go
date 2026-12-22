package account

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const ActionListTokens = "token.list"

type TokenActor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
	SourceIP  string
}

type Token struct {
	ID         int64
	Label      string
	Hint       string
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time
}

type NewToken struct {
	Token Token
	Plain string
}

type Identity struct {
	Account     string
	Kind        auth.Kind
	Boards      []string
	WorktreeUID string
	TokenID     int64
}

type listTokensParams struct {
	Account string `json:"account"`
}

type createTokenParams struct {
	Label     string `json:"label"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

type revokeTokenParams struct {
	Account string `json:"account"`
	TokenID int64  `json:"token_id"`
}

type createTokenDetails struct {
	TokenID   int64  `json:"token_id"`
	Label     string `json:"label"`
	ExpiresAt string `json:"expires_at,omitempty"`
}

var (
	errTokenStepUpsMissing = errors.New("account: step-up confirmation is not configured")
	errAgentCreatesToken   = errs.With(errs.ErrForbidden, errs.Details{Reason: "agents cannot create tokens: an agent gets its token when it enrolls"})
)

type Tokens struct {
	store    *store.Store
	pipeline *write.Pipeline
	tokens   *token.Service
	stepUps  *stepup.Service
}

func NewTokens(st *store.Store, p *write.Pipeline, tokens *token.Service, stepUps *stepup.Service) *Tokens {
	return &Tokens{store: st, pipeline: p, tokens: tokens, stepUps: stepUps}
}

func (s *Tokens) WhoAmI(ctx context.Context, p auth.Principal) (Identity, error) {
	if p.AccountID == 0 {
		return Identity{}, errs.ErrIdentityNotResolved
	}
	id := Identity{Account: p.Name, Kind: p.Kind, TokenID: p.TokenID}
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if id.Boards, err = q.ListAccountBoardKeys(ctx, p.AccountID); err != nil {
			return fmt.Errorf("account: list boards: %w", err)
		}
		id.WorktreeUID, err = q.GetAccountWorktreeUID(ctx, p.AccountID)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("account: read worktree: %w", err)
		}
		return nil
	})
	if err != nil {
		return Identity{}, err
	}
	return id, nil
}

func (s *Tokens) ListOwn(ctx context.Context, p auth.Principal) ([]Token, error) {
	if p.AccountID == 0 {
		return nil, errs.ErrIdentityNotResolved
	}
	var list []Token
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		list, err = liveTokens(ctx, q, p.AccountID)
		return err
	})
	return list, err
}

func (s *Tokens) ListOf(ctx context.Context, a TokenActor, accountName string) ([]Token, error) {
	if ownName(a.Principal, accountName) {
		return s.ListOwn(ctx, a.Principal)
	}
	if err := s.authorize(ctx, a.Principal); err != nil {
		return nil, err
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		target, err := s.lookUp(ctx, accountName)
		if err != nil {
			return nil, err
		}
		return nil, s.stepUps.Demand(ctx, a.Principal, ActionListTokens, listTokensParams{Account: target.Name}, "List the API tokens of "+target.Label()+": their labels, hints, last use and expiry, never the tokens themselves.")
	}
	var list []Token
	_, err := s.pipeline.Do(ctx, a.meta(), func(w *write.W) (write.Result, error) {
		target, err := accountByName(w.Context(), w.Queries(), accountName)
		if err != nil {
			return write.Result{}, err
		}
		if err := s.stepUps.Consume(w, stepUpID, ActionListTokens, listTokensParams{Account: target.Name}); err != nil {
			return write.Result{}, err
		}
		list, err = liveTokens(w.Context(), w.Queries(), target.ID)
		return write.Result{}, err
	})
	if err != nil {
		return nil, err
	}
	return list, nil
}

func (s *Tokens) Create(ctx context.Context, a TokenActor, label string, expiry *time.Time) (NewToken, error) {
	if a.Principal.Kind == auth.KindAgent {
		return NewToken{}, errAgentCreatesToken
	}
	if err := s.authorize(ctx, a.Principal); err != nil {
		return NewToken{}, err
	}
	label, err := token.CleanLabel("label", label)
	if err != nil {
		return NewToken{}, err
	}
	var expiresAt time.Time
	if expiry != nil {
		expiresAt = time.UnixMilli(expiry.UnixMilli()).UTC()
		if expiresAt.IsZero() {
			return NewToken{}, token.ErrExpiryPast
		}
	}
	params := createTokenParams{Label: label, ExpiresAt: optionalTime(expiresAt)}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		if err := s.tokens.CheckExpiry(expiresAt); err != nil {
			return NewToken{}, err
		}
		return NewToken{}, s.stepUps.Demand(ctx, a.Principal, token.EventCreate, params, describeCreateToken(a.Principal.Name, params))
	}
	var plain string
	result, err := s.pipeline.Do(ctx, a.meta(), func(w *write.W) (write.Result, error) {
		if err := s.stepUps.Consume(w, stepUpID, token.EventCreate, params); err != nil {
			return write.Result{}, err
		}
		issued, err := s.tokens.IssueIn(w.Context(), w.Queries(), a.Principal.AccountID, label, expiresAt, a.Principal.AccountID)
		if err != nil {
			return write.Result{}, err
		}
		plain = issued.Token
		details := createTokenDetails{TokenID: issued.ID, Label: label, ExpiresAt: params.ExpiresAt}
		err = w.Activity(write.ActivityEntry{Action: token.EventCreate, NewValue: details, Message: fmt.Sprintf("Created API token %d for %s", issued.ID, a.Principal.Name)})
		if err != nil {
			return write.Result{}, err
		}
		created, err := liveToken(w.Context(), w.Queries(), a.Principal.AccountID, issued.ID)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(created)
		if err != nil {
			return write.Result{}, fmt.Errorf("account: encode token: %w", err)
		}
		return write.Result{Response: response}, s.recordCreate(w, a, details)
	})
	if err != nil {
		return NewToken{}, err
	}
	out := NewToken{Plain: plain}
	if err := json.Unmarshal(result.Response, &out.Token); err != nil {
		return NewToken{}, fmt.Errorf("account: decode token: %w", err)
	}
	return out, nil
}

func (s *Tokens) RevokeOwn(ctx context.Context, a TokenActor, tokenID int64) error {
	if a.Principal.AccountID == 0 {
		return errs.ErrIdentityNotResolved
	}
	_, err := s.pipeline.Do(ctx, a.meta(), func(w *write.W) (write.Result, error) {
		if _, err := liveToken(w.Context(), w.Queries(), a.Principal.AccountID, tokenID); err != nil {
			return write.Result{}, err
		}
		return write.Result{}, s.revoke(w, a, revokeTokenParams{Account: a.Principal.Name, TokenID: tokenID})
	})
	return err
}

func (s *Tokens) RevokeOf(ctx context.Context, a TokenActor, accountName string, tokenID int64) error {
	if ownName(a.Principal, accountName) {
		return s.RevokeOwn(ctx, a, tokenID)
	}
	if err := s.authorize(ctx, a.Principal); err != nil {
		return err
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var target Account
		var live Token
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			if target, err = accountByName(ctx, q, accountName); err != nil {
				return err
			}
			live, err = liveToken(ctx, q, target.ID, tokenID)
			return err
		})
		if err != nil {
			return err
		}
		return s.stepUps.Demand(ctx, a.Principal, token.EventRevoke, revokeTokenParams{Account: target.Name, TokenID: tokenID}, describeRevokeToken(target, live))
	}
	_, err := s.pipeline.Do(ctx, a.meta(), func(w *write.W) (write.Result, error) {
		target, err := accountByName(w.Context(), w.Queries(), accountName)
		if err != nil {
			return write.Result{}, err
		}
		if _, err := liveToken(w.Context(), w.Queries(), target.ID, tokenID); err != nil {
			return write.Result{}, err
		}
		params := revokeTokenParams{Account: target.Name, TokenID: tokenID}
		if err := s.stepUps.Consume(w, stepUpID, token.EventRevoke, params); err != nil {
			return write.Result{}, err
		}
		return write.Result{}, s.revoke(w, a, params)
	})
	return err
}

func (s *Tokens) revoke(w *write.W, a TokenActor, params revokeTokenParams) error {
	err := w.Activity(write.ActivityEntry{Action: token.EventRevoke, OldValue: params, Message: fmt.Sprintf("Revoked API token %d of %s", params.TokenID, params.Account)})
	if err != nil {
		return err
	}
	return s.tokens.RevokeIn(w.Context(), w.Queries(), params.TokenID, token.Revocation{
		By:        a.Principal.AccountID,
		ByName:    a.Principal.Name,
		SessionID: a.Principal.SessionID,
		Interface: string(w.Meta().Interface),
		SourceIP:  a.SourceIP,
	})
}

func (s *Tokens) recordCreate(w *write.W, a TokenActor, d createTokenDetails) error {
	details, err := json.Marshal(d)
	if err != nil {
		return fmt.Errorf("account: token event details: %w", err)
	}
	ctx := w.Context()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       token.EventCreate,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     d.TokenID,
			SessionID:   a.Principal.SessionID,
			Interface:   string(w.Meta().Interface),
			SourceIP:    a.SourceIP,
			Details:     details,
		})
	})
}

func (s *Tokens) authorize(ctx context.Context, p auth.Principal) error {
	if err := authz.Can(ctx, p, authz.ManageAccounts, authz.Target{StepUpConfirmed: true}); err != nil {
		return err
	}
	if s.stepUps == nil {
		return errTokenStepUpsMissing
	}
	return nil
}

func (s *Tokens) lookUp(ctx context.Context, name string) (Account, error) {
	var target Account
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		target, err = accountByName(ctx, q, name)
		return err
	})
	return target, err
}

func (a TokenActor) meta() write.Meta {
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	meta.SessionID = a.Principal.SessionID
	return meta
}

func ownName(p auth.Principal, name string) bool {
	return p.AccountID != 0 && strings.TrimSpace(name) == p.Name
}

func accountByName(ctx context.Context, q *store.Queries, name string) (Account, error) {
	row, err := q.GetAccountByName(ctx, strings.TrimSpace(name))
	if errors.Is(err, sql.ErrNoRows) {
		return Account{}, errNoAccount
	}
	if err != nil {
		return Account{}, fmt.Errorf("account: read by name: %w", err)
	}
	return fromRow(row), nil
}

func liveToken(ctx context.Context, q *store.Queries, accountID, tokenID int64) (Token, error) {
	row, err := q.GetAccountAPIToken(ctx, db.GetAccountAPITokenParams{ID: tokenID, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return Token{}, token.ErrNoToken
	}
	if err != nil {
		return Token{}, fmt.Errorf("account: read token: %w", err)
	}
	if row.RevokedAt.Valid {
		return Token{}, token.ErrAlreadyRevoked
	}
	return tokenFromRow(db.ListAccountAPITokensRow(row)), nil
}

func liveTokens(ctx context.Context, q *store.Queries, accountID int64) ([]Token, error) {
	rows, err := q.ListAccountAPITokens(ctx, accountID)
	if err != nil {
		return nil, fmt.Errorf("account: list tokens: %w", err)
	}
	list := make([]Token, 0, len(rows))
	for _, row := range rows {
		list = append(list, tokenFromRow(row))
	}
	return list, nil
}

func tokenFromRow(row db.ListAccountAPITokensRow) Token {
	return Token{
		ID:         row.ID,
		Label:      row.Label.String,
		Hint:       row.Hint,
		CreatedAt:  time.UnixMilli(row.CreatedAt).UTC(),
		LastUsedAt: fromMillis(row.LastUsedAt),
		ExpiresAt:  fromMillis(row.ExpiresAt),
	}
}

func optionalTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format(time.RFC3339Nano)
}

func describeCreateToken(account string, p createTokenParams) string {
	expiry := "It never expires."
	if p.ExpiresAt != "" {
		expiry = "It expires at " + p.ExpiresAt + "."
	}
	return fmt.Sprintf("Create an API token for %s, labelled %q. Whoever has the token can act as %s. %s", account, p.Label, account, expiry)
}

func describeRevokeToken(target Account, t Token) string {
	label := ""
	if t.Label != "" {
		label = fmt.Sprintf(", labelled %q", t.Label)
	}
	return fmt.Sprintf("Revoke API token %d of %s, ending in %s%s, created on %s. It stops working at once.", t.ID, target.Label(), t.Hint, label, t.CreatedAt.Format(time.DateOnly))
}
