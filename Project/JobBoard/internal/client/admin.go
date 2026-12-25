package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

type Setting struct {
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	Source string          `json:"source"`
}

type DetectSigns struct {
	Env         []string `json:"env,omitempty"`
	EnvPrefixes []string `json:"env_prefixes,omitempty"`
	Processes   []string `json:"processes,omitempty"`
}

type AIProduct struct {
	Key         string      `json:"key"`
	DisplayName string      `json:"display_name"`
	Detect      DetectSigns `json:"detect"`
	Source      string      `json:"source"`
	State       string      `json:"state"`
	UpdatedAt   time.Time   `json:"updated_at"`
}

type AIModel struct {
	Product     string    `json:"product"`
	Key         string    `json:"key"`
	DisplayName string    `json:"display_name"`
	Source      string    `json:"source"`
	State       string    `json:"state"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type CatalogueProduct struct {
	AIProduct
	Models []AIModel `json:"models"`
}

type NewAIProduct struct {
	Key         string       `json:"key"`
	DisplayName string       `json:"display_name"`
	Detect      *DetectSigns `json:"detect,omitempty"`
}

type AIProductEdit struct {
	DisplayName *string      `json:"display_name,omitempty"`
	Detect      *DetectSigns `json:"detect,omitempty"`
}

type Board struct {
	Key           string    `json:"key"`
	Name          string    `json:"name"`
	DefaultBranch string    `json:"default_branch"`
	Repository    string    `json:"repository,omitempty"`
	KeyEditable   bool      `json:"key_editable"`
	Archived      bool      `json:"archived"`
	ArchivedAt    time.Time `json:"archived_at,omitzero"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type NewBoard struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch,omitempty"`
}

type BoardEdit struct {
	Key           *string `json:"key,omitempty"`
	Name          *string `json:"name,omitempty"`
	DefaultBranch *string `json:"default_branch,omitempty"`
}

type ClearoutChoice struct {
	OlderThan    string    `json:"older_than,omitempty"`
	ClosedBefore time.Time `json:"closed_before,omitzero"`
	All          bool      `json:"all,omitempty"`
}

type ClearoutPreview struct {
	Board          string    `json:"board"`
	ClosedBefore   time.Time `json:"closed_before,omitzero"`
	All            bool      `json:"all"`
	Tickets        int64     `json:"tickets"`
	Epics          int64     `json:"epics"`
	OldestClosedAt time.Time `json:"oldest_closed_at,omitzero"`
	NewestClosedAt time.Time `json:"newest_closed_at,omitzero"`
	Description    string    `json:"description"`
}

type Clearout struct {
	ID           int64     `json:"id"`
	Board        string    `json:"board"`
	ClosedBefore time.Time `json:"closed_before,omitzero"`
	Tickets      int64     `json:"tickets"`
	Epics        int64     `json:"epics"`
	CreatedAt    time.Time `json:"created_at"`
	GraceSeconds *int64    `json:"grace_seconds,omitempty"`
	UndoneAt     time.Time `json:"undone_at,omitzero"`
}

type RedactionTarget struct {
	Type    string `json:"type"`
	ID      int64  `json:"id,omitempty"`
	Ticket  string `json:"ticket,omitempty"`
	Epic    string `json:"epic,omitempty"`
	Version string `json:"version,omitempty"`
	Reason  string `json:"reason"`
}

type Redaction struct {
	Type       string    `json:"type"`
	ID         int64     `json:"id,omitempty"`
	Ticket     string    `json:"ticket,omitempty"`
	Epic       string    `json:"epic,omitempty"`
	Tombstone  string    `json:"tombstone"`
	Reason     string    `json:"reason"`
	RedactedBy string    `json:"redacted_by"`
	RedactedAt time.Time `json:"redacted_at"`
	Activity   []int64   `json:"activity"`
}

type SecurityLogFilter struct {
	Event   string
	Account string
	Board   string
	Since   time.Time
}

type SecurityLogEntry struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	Event     string          `json:"event"`
	Account   string          `json:"account,omitempty"`
	TokenID   int64           `json:"token_id,omitempty"`
	SessionID int64           `json:"session_id,omitempty"`
	Interface string          `json:"interface,omitempty"`
	SourceIP  string          `json:"source_ip,omitempty"`
	Board     string          `json:"board,omitempty"`
	Details   json.RawMessage `json:"details,omitempty"`
}

type setSettingRequest struct {
	Value any `json:"value"`
}

type aiModelRequest struct {
	Key         string `json:"key,omitempty"`
	DisplayName string `json:"display_name"`
}

type clearoutCounts struct {
	Tickets int64 `json:"tickets"`
	Epics   int64 `json:"epics"`
}

type runClearoutRequest struct {
	ClosedBefore time.Time      `json:"closed_before,omitzero"`
	All          bool           `json:"all,omitempty"`
	Expected     clearoutCounts `json:"expected"`
}

func settingsPath(board string, more ...string) []string {
	path := []string{"settings"}
	if board != "" {
		path = []string{"boards", board, "settings"}
	}
	return append(path, more...)
}

func (c *Client) Settings(ctx context.Context, board string) ([]Setting, error) {
	return get[[]Setting](ctx, c, nil, settingsPath(board)...)
}

func (c *Client) SetSetting(ctx context.Context, board, key string, value any, opts ...WriteOption) (Acted[Setting], error) {
	return write[Setting](ctx, c, http.MethodPut, setSettingRequest{Value: value}, 0, opts, settingsPath(board, key)...)
}

func (c *Client) UnsetSetting(ctx context.Context, board, key string, opts ...WriteOption) (Acted[Setting], error) {
	return write[Setting](ctx, c, http.MethodDelete, nil, 0, opts, "boards", board, "settings", key)
}

func (c *Client) Catalogue(ctx context.Context, includeRetired bool) ([]CatalogueProduct, error) {
	query := url.Values{}
	if includeRetired {
		query.Set("include_retired", "true")
	}
	return get[[]CatalogueProduct](ctx, c, query, "catalogue", "products")
}

func (c *Client) AddAIProduct(ctx context.Context, product NewAIProduct, opts ...WriteOption) (Acted[AIProduct], error) {
	return write[AIProduct](ctx, c, http.MethodPost, product, 0, opts, "catalogue", "products")
}

func (c *Client) EditAIProduct(ctx context.Context, product string, edit AIProductEdit, opts ...WriteOption) (Acted[AIProduct], error) {
	return write[AIProduct](ctx, c, http.MethodPatch, edit, 0, opts, "catalogue", "products", product)
}

func (c *Client) RetireAIProduct(ctx context.Context, product string, opts ...WriteOption) (Acted[AIProduct], error) {
	return write[AIProduct](ctx, c, http.MethodPost, nil, 0, opts, "catalogue", "products", product, "retire")
}

func (c *Client) AddAIModel(ctx context.Context, product, model, displayName string, opts ...WriteOption) (Acted[AIModel], error) {
	return write[AIModel](ctx, c, http.MethodPost, aiModelRequest{Key: model, DisplayName: displayName}, 0, opts, "catalogue", "products", product, "models")
}

func (c *Client) EditAIModel(ctx context.Context, product, model, displayName string, opts ...WriteOption) (Acted[AIModel], error) {
	return write[AIModel](ctx, c, http.MethodPatch, aiModelRequest{DisplayName: displayName}, 0, opts, "catalogue", "products", product, "models", model)
}

func (c *Client) RetireAIModel(ctx context.Context, product, model string, opts ...WriteOption) (Acted[AIModel], error) {
	return write[AIModel](ctx, c, http.MethodPost, nil, 0, opts, "catalogue", "products", product, "models", model, "retire")
}

func (c *Client) Boards(ctx context.Context, archived bool) ([]Board, error) {
	query := url.Values{}
	if archived {
		query.Set("archived", "true")
	}
	return get[[]Board](ctx, c, query, "boards")
}

func (c *Client) Board(ctx context.Context, key string) (Board, error) {
	return get[Board](ctx, c, nil, "boards", key)
}

func (c *Client) CreateBoard(ctx context.Context, board NewBoard, opts ...WriteOption) (Acted[Board], error) {
	return write[Board](ctx, c, http.MethodPost, board, 0, opts, "boards")
}

func (c *Client) EditBoard(ctx context.Context, key string, edit BoardEdit, opts ...WriteOption) (Acted[Board], error) {
	return write[Board](ctx, c, http.MethodPatch, edit, 0, opts, "boards", key)
}

func (c *Client) ArchiveBoard(ctx context.Context, key string, opts ...WriteOption) (Acted[Board], error) {
	return write[Board](ctx, c, http.MethodPost, nil, 0, opts, "boards", key, "archive")
}

func (c *Client) RestoreBoard(ctx context.Context, key string, opts ...WriteOption) (Acted[Board], error) {
	return write[Board](ctx, c, http.MethodPost, nil, 0, opts, "boards", key, "restore")
}

func (c *Client) DeleteBoard(ctx context.Context, key string, opts ...WriteOption) (Acted[Board], error) {
	return write[Board](ctx, c, http.MethodDelete, nil, 0, opts, "boards", key)
}

func (c *Client) PreviewClearout(ctx context.Context, board string, choice ClearoutChoice) (ClearoutPreview, error) {
	got, err := write[ClearoutPreview](ctx, c, http.MethodPost, choice, 0, nil, "boards", board, "clearouts", "preview")
	return got.Data, err
}

func (c *Client) RunClearout(ctx context.Context, previewed ClearoutPreview, opts ...WriteOption) (Acted[Clearout], error) {
	return write[Clearout](ctx, c, http.MethodPost, runClearoutRequest{
		ClosedBefore: previewed.ClosedBefore,
		All:          previewed.All,
		Expected:     clearoutCounts{Tickets: previewed.Tickets, Epics: previewed.Epics},
	}, backupTimeout, opts, "boards", previewed.Board, "clearouts")
}

func (c *Client) UndoClearout(ctx context.Context, id int64, opts ...WriteOption) (Acted[Clearout], error) {
	return write[Clearout](ctx, c, http.MethodPost, nil, 0, opts, "clearouts", strconv.FormatInt(id, 10), "undo")
}

func (c *Client) Redact(ctx context.Context, target RedactionTarget, opts ...WriteOption) (Acted[Redaction], error) {
	return write[Redaction](ctx, c, http.MethodPost, target, 0, opts, "redactions")
}

func (c *Client) SecurityLog(ctx context.Context, filter SecurityLogFilter, page PageOptions) (Page[SecurityLogEntry], error) {
	query := url.Values{}
	setQuery(query, "event", filter.Event)
	setQuery(query, "account", filter.Account)
	setQuery(query, "board", filter.Board)
	if !filter.Since.IsZero() {
		query.Set("since", filter.Since.UTC().Format(time.RFC3339Nano))
	}
	page.addTo(query)
	return getPage[SecurityLogEntry](ctx, c, query, "security-log")
}
