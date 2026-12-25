package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const (
	AccountDisabled = "disabled"
	KindHuman       = "human"

	EnrollmentActive    = "active"
	EnrollmentExhausted = "exhausted"
	EnrollmentExpired   = "expired"
	EnrollmentRevoked   = "revoked"
)

type Identity struct {
	Account     string   `json:"account"`
	Kind        string   `json:"kind"`
	Boards      []string `json:"boards"`
	WorktreeUID string   `json:"worktree_uid,omitempty"`
	TokenID     int64    `json:"token_id,omitempty"`
}

type Enrollment struct {
	Credential     string `json:"credential"`
	AgentName      string `json:"agent_name,omitempty"`
	ProductKey     string `json:"product_key,omitempty"`
	WorktreeFolder string `json:"worktree_folder"`
}

type Enrolled struct {
	Account     string `json:"account"`
	WorktreeUID string `json:"worktree_uid"`
	Token       string `json:"token"`
}

type CheckedEnrollment struct {
	Board     string    `json:"board"`
	Status    string    `json:"status"`
	ExpiresAt time.Time `json:"expires_at"`
	MaxUses   int64     `json:"max_uses"`
	UseCount  int64     `json:"use_count"`
}

type checkEnrollmentRequest struct {
	Credential string `json:"credential"`
}

func (c *Client) WhoAmI(ctx context.Context) (Identity, error) {
	return get[Identity](ctx, c, nil, "whoami")
}

func (c *Client) Enroll(ctx context.Context, enrollment Enrollment) (Enrolled, error) {
	enrolled, err := write[Enrolled](ctx, c, http.MethodPost, enrollment, 0, []WriteOption{withoutToken}, "enroll")
	return enrolled.Data, err
}

func (c *Client) CheckEnrollment(ctx context.Context, credential string) (CheckedEnrollment, error) {
	checked, err := write[CheckedEnrollment](ctx, c, http.MethodPost, checkEnrollmentRequest{Credential: credential}, 0, []WriteOption{withoutToken}, "enroll", "check")
	return checked.Data, err
}

type Account struct {
	ID             int64     `json:"id"`
	Name           string    `json:"name"`
	DisplayName    string    `json:"display_name,omitempty"`
	Kind           string    `json:"kind"`
	State          string    `json:"state"`
	CreatedAt      time.Time `json:"created_at"`
	LastActiveAt   time.Time `json:"last_active_at,omitzero"`
	DisabledAt     time.Time `json:"disabled_at,omitzero"`
	DisabledBy     string    `json:"disabled_by,omitempty"`
	DisabledReason string    `json:"disabled_reason,omitempty"`
}

type UnusedAccount struct {
	ID           int64     `json:"id"`
	Name         string    `json:"name"`
	CreatedAt    time.Time `json:"created_at"`
	LastActiveAt time.Time `json:"last_active_at,omitzero"`
}

type CleanUpPreview struct {
	Accounts []UnusedAccount `json:"accounts"`
	Reason   string          `json:"reason"`
	More     bool            `json:"more"`
}

type CleanedAccount struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type CleanUp struct {
	Disabled []CleanedAccount `json:"disabled"`
	Skipped  []int64          `json:"skipped"`
	Reason   string           `json:"reason"`
}

type Invitation struct {
	ID            int64     `json:"id"`
	SuggestedName string    `json:"suggested_name,omitempty"`
	Status        string    `json:"status"`
	CreatedAt     time.Time `json:"created_at"`
	CreatedBy     string    `json:"created_by,omitempty"`
	ExpiresAt     time.Time `json:"expires_at"`
	UsedAt        time.Time `json:"used_at,omitzero"`
	UsedBy        string    `json:"used_by,omitempty"`
	RevokedAt     time.Time `json:"revoked_at,omitzero"`
	RevokedBy     string    `json:"revoked_by,omitempty"`
}

type NewInvitation struct {
	Invitation
	Code    string `json:"code,omitempty"`
	JoinURL string `json:"join_url,omitempty"`
}

type EnrollmentLimits struct {
	LifetimeSeconds int64 `json:"lifetime_seconds,omitempty"`
	MaxUses         int64 `json:"max_uses,omitempty"`
}

type EnrollmentCredential struct {
	ID        int64     `json:"id"`
	Board     string    `json:"board"`
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
	CreatedBy string    `json:"created_by,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
	MaxUses   int64     `json:"max_uses"`
	UseCount  int64     `json:"use_count"`
	RevokedAt time.Time `json:"revoked_at,omitzero"`
	RevokedBy string    `json:"revoked_by,omitempty"`
}

type NewEnrollmentCredential struct {
	EnrollmentCredential
	Credential string `json:"credential,omitempty"`
}

type APIToken struct {
	ID         int64     `json:"id"`
	Label      string    `json:"label,omitempty"`
	Hint       string    `json:"hint"`
	CreatedAt  time.Time `json:"created_at"`
	LastUsedAt time.Time `json:"last_used_at,omitzero"`
	ExpiresAt  time.Time `json:"expires_at,omitzero"`
}

type NewAPIToken struct {
	APIToken
	Token string `json:"token,omitempty"`
}

type TriageMember struct {
	Board   string `json:"board"`
	Account string `json:"account"`
	Triage  bool   `json:"triage"`
}

type disableAccountRequest struct {
	Reason string `json:"reason,omitempty"`
}

type cleanUpRequest struct {
	AccountIDs []int64 `json:"account_ids"`
}

type inviteRequest struct {
	SuggestedName string `json:"suggested_name,omitempty"`
}

type createTokenRequest struct {
	Label     string    `json:"label"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

func (c *Client) Accounts(ctx context.Context, includeDisabled bool, page PageOptions) (Page[Account], error) {
	query := url.Values{}
	if includeDisabled {
		query.Set("include_disabled", "true")
	}
	page.addTo(query)
	return getPage[Account](ctx, c, query, "accounts")
}

func (c *Client) DisableAccount(ctx context.Context, name, reason string, opts ...WriteOption) (Acted[Account], error) {
	return write[Account](ctx, c, http.MethodPost, disableAccountRequest{Reason: reason}, 0, opts, "accounts", name, "disable")
}

func (c *Client) EnableAccount(ctx context.Context, name string, opts ...WriteOption) (Acted[Account], error) {
	return write[Account](ctx, c, http.MethodPost, nil, 0, opts, "accounts", name, "enable")
}

func (c *Client) PreviewCleanUp(ctx context.Context) (CleanUpPreview, error) {
	return get[CleanUpPreview](ctx, c, nil, "accounts", "cleanup-preview")
}

func (c *Client) CleanUpAccounts(ctx context.Context, ids []int64, opts ...WriteOption) (Acted[CleanUp], error) {
	return write[CleanUp](ctx, c, http.MethodPost, cleanUpRequest{AccountIDs: ids}, 0, opts, "accounts", "cleanup")
}

func (c *Client) Invite(ctx context.Context, suggestedName string, opts ...WriteOption) (Acted[NewInvitation], error) {
	return write[NewInvitation](ctx, c, http.MethodPost, inviteRequest{SuggestedName: suggestedName}, 0, opts, "invitations")
}

func (c *Client) CreateEnrollmentCredential(ctx context.Context, board string, limits EnrollmentLimits, opts ...WriteOption) (Acted[NewEnrollmentCredential], error) {
	return write[NewEnrollmentCredential](ctx, c, http.MethodPost, limits, 0, opts, "boards", board, "enrollment-credentials")
}

func (c *Client) EnrollmentCredentials(ctx context.Context, board string) ([]EnrollmentCredential, error) {
	return get[[]EnrollmentCredential](ctx, c, nil, "boards", board, "enrollment-credentials")
}

func (c *Client) RevokeEnrollmentCredential(ctx context.Context, board string, id int64, opts ...WriteOption) (Acted[EnrollmentCredential], error) {
	return write[EnrollmentCredential](ctx, c, http.MethodDelete, nil, 0, opts, "boards", board, "enrollment-credentials", strconv.FormatInt(id, 10))
}

func (c *Client) Tokens(ctx context.Context) ([]APIToken, error) {
	return get[[]APIToken](ctx, c, nil, "tokens")
}

func (c *Client) TokensOf(ctx context.Context, account string, opts ...WriteOption) ([]APIToken, error) {
	path, err := apiPath("accounts", account, "tokens")
	if err != nil {
		return nil, err
	}
	req := call{method: http.MethodGet, path: path}
	for _, opt := range opts {
		opt(&req)
	}
	var out struct {
		Data []APIToken `json:"data"`
	}
	err = c.do(ctx, req, envelopeInto(&out))
	return out.Data, err
}

func (c *Client) CreateToken(ctx context.Context, label string, expiresAt time.Time, opts ...WriteOption) (Acted[NewAPIToken], error) {
	return write[NewAPIToken](ctx, c, http.MethodPost, createTokenRequest{Label: label, ExpiresAt: expiresAt}, 0, opts, "tokens")
}

func (c *Client) RevokeTokenOf(ctx context.Context, account string, id int64, opts ...WriteOption) (Acted[RevokedToken], error) {
	return write[RevokedToken](ctx, c, http.MethodDelete, nil, 0, opts, "accounts", account, "tokens", strconv.FormatInt(id, 10))
}

func (c *Client) GrantTriage(ctx context.Context, board, agent string, opts ...WriteOption) (Acted[TriageMember], error) {
	return write[TriageMember](ctx, c, http.MethodPut, nil, 0, opts, "boards", board, "members", agent, "triage")
}

func (c *Client) RevokeTriage(ctx context.Context, board, agent string, opts ...WriteOption) (Acted[TriageMember], error) {
	return write[TriageMember](ctx, c, http.MethodDelete, nil, 0, opts, "boards", board, "members", agent, "triage")
}
