package client

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const HoldClaim = "claim"

type TicketHold struct {
	Kind      string    `json:"kind"`
	Holder    string    `json:"holder"`
	ClaimedAt time.Time `json:"claimed_at"`
}

type TicketEpic struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type CatalogueEntry struct {
	Key  string `json:"key"`
	Name string `json:"name"`
}

type RelatedTicket struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Column   string `json:"column"`
	Closed   bool   `json:"closed"`
	Finished bool   `json:"finished"`
}

type PullRequest struct {
	Owner  string `json:"owner"`
	Repo   string `json:"repo"`
	Number int64  `json:"number"`
}

type Link struct {
	ID          int64        `json:"id"`
	Kind        string       `json:"kind"`
	Value       string       `json:"value"`
	PullRequest *PullRequest `json:"pull_request,omitempty"`
}

type Subtask struct {
	ID       int64  `json:"id"`
	Text     string `json:"text"`
	Done     bool   `json:"done"`
	Position string `json:"position"`
}

type Subtasks struct {
	Total int64     `json:"total"`
	Done  int64     `json:"done"`
	Items []Subtask `json:"items"`
}

type Comment struct {
	ID              int64     `json:"id"`
	Ticket          string    `json:"ticket"`
	Author          string    `json:"author"`
	Body            string    `json:"body"`
	Revision        int64     `json:"revision"`
	CreatedAt       time.Time `json:"created_at"`
	EditedAt        time.Time `json:"edited_at,omitzero"`
	Removed         bool      `json:"removed"`
	RemovedAt       time.Time `json:"removed_at,omitzero"`
	RemovedBy       string    `json:"removed_by,omitempty"`
	Redacted        bool      `json:"redacted"`
	RedactedAt      time.Time `json:"redacted_at,omitzero"`
	RedactedBy      string    `json:"redacted_by,omitempty"`
	RedactionReason string    `json:"redaction_reason,omitempty"`
}

type CommentPage struct {
	Items      []Comment `json:"items"`
	NextCursor string    `json:"next_cursor,omitempty"`
}

type Ticket struct {
	ID               string          `json:"id"`
	Board            string          `json:"board"`
	Number           int64           `json:"number"`
	Title            string          `json:"title"`
	Description      string          `json:"description"`
	Column           string          `json:"column"`
	Closed           bool            `json:"closed"`
	CloseReason      string          `json:"close_reason,omitempty"`
	Priority         string          `json:"priority"`
	Rank             string          `json:"rank"`
	Assignee         string          `json:"assignee,omitempty"`
	Author           string          `json:"author,omitempty"`
	Claim            *TicketHold     `json:"claim,omitempty"`
	ReviewClaim      *TicketHold     `json:"review_claim,omitempty"`
	Epic             *TicketEpic     `json:"epic,omitempty"`
	MergeTicket      bool            `json:"merge_ticket"`
	Branch           string          `json:"branch,omitempty"`
	BaseBranch       string          `json:"base_branch"`
	BaseBranchSource string          `json:"base_branch_source"`
	AIAgent          *CatalogueEntry `json:"ai_agent,omitempty"`
	AIModel          *CatalogueEntry `json:"ai_model,omitempty"`
	Labels           []string        `json:"labels"`
	Links            []Link          `json:"links"`
	Subtasks         Subtasks        `json:"subtasks"`
	Comments         int64           `json:"comments"`
	CommentPage      *CommentPage    `json:"comment_page,omitempty"`
	Blocked          bool            `json:"blocked"`
	BlockedBy        []RelatedTicket `json:"blocked_by"`
	Blocks           []RelatedTicket `json:"blocks"`
	Attention        bool            `json:"attention"`
	AttentionReason  string          `json:"attention_reason,omitempty"`
	ApprovedBy       string          `json:"approved_by,omitempty"`
	ApprovedAt       time.Time       `json:"approved_at,omitzero"`
	AgentApprovedBy  string          `json:"agent_approved_by,omitempty"`
	AgentApprovedAt  time.Time       `json:"agent_approved_at,omitzero"`
	Revision         int64           `json:"revision"`
	CreatedAt        time.Time       `json:"created_at"`
	CreatedBy        string          `json:"created_by,omitempty"`
	UpdatedAt        time.Time       `json:"updated_at"`
	UpdatedBy        string          `json:"updated_by,omitempty"`
	DoneAt           time.Time       `json:"done_at,omitzero"`
	ClosedAt         time.Time       `json:"closed_at,omitzero"`
	ClosedBy         string          `json:"closed_by,omitempty"`
}

type Person struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

type ListedTicket struct {
	ID        string   `json:"id"`
	Title     string   `json:"title"`
	Column    string   `json:"column"`
	Closed    bool     `json:"closed,omitempty"`
	Priority  string   `json:"priority"`
	Labels    []string `json:"labels"`
	Epic      string   `json:"epic,omitempty"`
	Holder    *Person  `json:"holder,omitempty"`
	Assignee  *Person  `json:"assignee,omitempty"`
	Blocked   bool     `json:"blocked"`
	Attention bool     `json:"attention"`
	AIAgent   string   `json:"ai_agent,omitempty"`
	AIModel   string   `json:"ai_model,omitempty"`

	PullRequests []PullRequestStatus `json:"pull_requests,omitempty"`
}

type PullRequestStatus struct {
	Owner          string    `json:"owner"`
	Repo           string    `json:"repo"`
	Number         int64     `json:"number"`
	State          string    `json:"state,omitempty"`
	Draft          bool      `json:"draft,omitempty"`
	ReviewDecision string    `json:"review_decision,omitempty"`
	Checks         string    `json:"checks,omitempty"`
	SyncedAt       time.Time `json:"synced_at,omitzero"`
}

type HistoryEntry struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	Actor     *Person         `json:"actor,omitempty"`
	Interface string          `json:"interface"`
	Action    string          `json:"action"`
	Field     string          `json:"field,omitempty"`
	OldValue  json.RawMessage `json:"old_value,omitempty"`
	NewValue  json.RawMessage `json:"new_value,omitempty"`
	Message   string          `json:"message,omitempty"`
	Redacted  bool            `json:"redacted"`
}

type ActivityEntry struct {
	ID        int64           `json:"id"`
	At        time.Time       `json:"at"`
	Actor     *Person         `json:"actor,omitempty"`
	Interface string          `json:"interface"`
	Ticket    string          `json:"ticket,omitempty"`
	Epic      string          `json:"epic,omitempty"`
	Action    string          `json:"action"`
	Field     string          `json:"field,omitempty"`
	OldValue  json.RawMessage `json:"old_value,omitempty"`
	NewValue  json.RawMessage `json:"new_value,omitempty"`
	Message   string          `json:"message,omitempty"`
	Redacted  bool            `json:"redacted"`
}

type ActivityFilter struct {
	Ticket string
	Epic   string
}

type ArchivedTicket struct {
	ID          string    `json:"id"`
	Number      int64     `json:"number"`
	Title       string    `json:"title"`
	Column      string    `json:"column"`
	Priority    string    `json:"priority"`
	CloseReason string    `json:"close_reason,omitempty"`
	DoneAt      time.Time `json:"done_at,omitzero"`
	ClosedAt    time.Time `json:"closed_at"`
	ClosedBy    string    `json:"closed_by,omitempty"`
}

type NewTicket struct {
	Title                 string `json:"title"`
	Description           string `json:"description,omitempty"`
	Priority              string `json:"priority,omitempty"`
	Column                string `json:"column,omitempty"`
	Epic                  string `json:"epic,omitempty"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type TicketEdit struct {
	Revision              int64   `json:"revision,omitempty"`
	Title                 *string `json:"title,omitempty"`
	Description           *string `json:"description,omitempty"`
	Priority              *string `json:"priority,omitempty"`
	Assignee              *string `json:"assignee,omitempty"`
	AIAgent               *string `json:"ai_agent,omitempty"`
	AIModel               *string `json:"ai_model,omitempty"`
	Branch                *string `json:"branch,omitempty"`
	BaseBranch            *string `json:"base_branch,omitempty"`
	ConfirmPossibleSecret bool    `json:"confirm_possible_secret,omitempty"`
}

type Position struct {
	Before string `json:"before,omitempty"`
	After  string `json:"after,omitempty"`
	Top    bool   `json:"top,omitempty"`
	Bottom bool   `json:"bottom,omitempty"`
}

type TicketMove struct {
	To       string    `json:"to"`
	Position *Position `json:"position,omitempty"`
}

type TicketClosing struct {
	Reason                string `json:"reason,omitempty"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type reopenRequest struct {
	To string `json:"to,omitempty"`
}

type TicketFilter struct {
	Columns  []string
	Label    string
	Priority string
	Assignee string
	Holder   string
	AIAgent  string
	Epic     string
	Text     string
	Blocked  *bool
	Flagged  *bool
}

func (f TicketFilter) query() url.Values {
	query := url.Values{}
	for _, column := range f.Columns {
		query.Add("column", column)
	}
	setQuery(query, "label", f.Label)
	setQuery(query, "priority", f.Priority)
	setQuery(query, "assignee", f.Assignee)
	setQuery(query, "holder", f.Holder)
	setQuery(query, "ai_agent", f.AIAgent)
	setQuery(query, "epic", f.Epic)
	setQuery(query, "q", f.Text)
	if f.Blocked != nil {
		query.Set("blocked", strconv.FormatBool(*f.Blocked))
	}
	if f.Flagged != nil {
		query.Set("flagged", strconv.FormatBool(*f.Flagged))
	}
	return query
}

func (c *Client) CreateTicket(ctx context.Context, board string, ticket NewTicket, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, ticket, 0, opts, "boards", board, "tickets")
}

func (c *Client) Ticket(ctx context.Context, id string) (Ticket, error) {
	return get[Ticket](ctx, c, nil, "tickets", id)
}

func (c *Client) Comments(ctx context.Context, id string, page PageOptions) (Page[Comment], error) {
	query := url.Values{}
	page.addTo(query)
	return getPage[Comment](ctx, c, query, "tickets", id, "comments")
}

func (c *Client) History(ctx context.Context, id string, page PageOptions) (Page[HistoryEntry], error) {
	query := url.Values{}
	page.addTo(query)
	return getPage[HistoryEntry](ctx, c, query, "tickets", id, "history")
}

func (c *Client) Activity(ctx context.Context, board string, filter ActivityFilter, page PageOptions) (Page[ActivityEntry], error) {
	query := url.Values{}
	setQuery(query, "ticket", filter.Ticket)
	setQuery(query, "epic", filter.Epic)
	page.addTo(query)
	return getPage[ActivityEntry](ctx, c, query, "boards", board, "activity")
}

func (c *Client) EditTicket(ctx context.Context, id string, edit TicketEdit, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPatch, edit, 0, opts, "tickets", id)
}

func (c *Client) MoveTicket(ctx context.Context, id string, move TicketMove, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, move, 0, opts, "tickets", id, "move")
}

func (c *Client) CloseTicket(ctx context.Context, id string, closing TicketClosing, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, closing, 0, opts, "tickets", id, "close")
}

func (c *Client) ReopenTicket(ctx context.Context, id, column string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, reopenRequest{To: column}, 0, opts, "tickets", id, "reopen")
}

func (c *Client) ArchivedTickets(ctx context.Context, board string, filter TicketFilter, page PageOptions) (Page[ArchivedTicket], error) {
	query := filter.query()
	page.addTo(query)
	return getPage[ArchivedTicket](ctx, c, query, "boards", board, "archive")
}

func (c *Client) Tickets(ctx context.Context, board string, filter TicketFilter, page PageOptions) (Page[ListedTicket], error) {
	query := filter.query()
	page.addTo(query)
	return getPage[ListedTicket](ctx, c, query, "boards", board, "tickets")
}
