package client

import (
	"context"
	"net/http"
	"net/url"
	"time"
)

const (
	EpicClosed = "closed"

	MergeWaiting = "waiting"
	MergeReady   = "ready"

	FieldConfirmOpenTickets = "confirm_open_tickets"
)

type EpicColumns struct {
	Backlog    int64 `json:"backlog"`
	Ready      int64 `json:"ready"`
	InProgress int64 `json:"in_progress"`
	Review     int64 `json:"review"`
	Done       int64 `json:"done"`
}

type EpicProgress struct {
	Columns  EpicColumns `json:"columns"`
	Closed   int64       `json:"closed"`
	Finished int64       `json:"finished"`
	Total    int64       `json:"total"`
	Percent  *int64      `json:"percent,omitempty"`
	Blocked  int64       `json:"blocked"`
	Flagged  int64       `json:"flagged"`
}

type EpicMergeTicket struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	WaitingFor int64  `json:"waiting_for"`
}

type EpicSummary struct {
	ID          string           `json:"id"`
	Board       string           `json:"board"`
	Number      int64            `json:"number"`
	Title       string           `json:"title"`
	Colour      string           `json:"colour"`
	State       string           `json:"state"`
	Branch      string           `json:"branch,omitempty"`
	BaseBranch  string           `json:"base_branch"`
	MergeTicket *EpicMergeTicket `json:"merge_ticket,omitempty"`
	Progress    EpicProgress     `json:"progress"`
	Revision    int64            `json:"revision"`
	CreatedAt   time.Time        `json:"created_at"`
	CreatedBy   string           `json:"created_by,omitempty"`
	UpdatedAt   time.Time        `json:"updated_at"`
	UpdatedBy   string           `json:"updated_by,omitempty"`
	ClosedAt    time.Time        `json:"closed_at,omitzero"`
	ClosedBy    string           `json:"closed_by,omitempty"`
}

type Epic struct {
	EpicSummary
	Description string `json:"description"`
}

type NewEpic struct {
	Title                 string `json:"title"`
	Description           string `json:"description,omitempty"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret,omitempty"`
}

type EpicEdit struct {
	Revision              int64   `json:"revision,omitempty"`
	Title                 *string `json:"title,omitempty"`
	Description           *string `json:"description,omitempty"`
	Colour                *string `json:"colour,omitempty"`
	ConfirmPossibleSecret bool    `json:"confirm_possible_secret,omitempty"`
}

type EpicBranch struct {
	Branch     *string `json:"branch"`
	BaseBranch *string `json:"base_branch,omitempty"`
}

type closeEpicRequest struct {
	ConfirmOpenTickets bool `json:"confirm_open_tickets"`
}

type ticketEpicRequest struct {
	Epic *string `json:"epic"`
}

func (c *Client) CreateEpic(ctx context.Context, board string, epic NewEpic, opts ...WriteOption) (Acted[Epic], error) {
	return write[Epic](ctx, c, http.MethodPost, epic, 0, opts, "boards", board, "epics")
}

func (c *Client) Epic(ctx context.Context, id string) (Epic, error) {
	return get[Epic](ctx, c, nil, "epics", id)
}

func (c *Client) Epics(ctx context.Context, board string, page PageOptions) (Page[EpicSummary], error) {
	query := url.Values{}
	page.addTo(query)
	return getPage[EpicSummary](ctx, c, query, "boards", board, "epics")
}

func (c *Client) EditEpic(ctx context.Context, id string, edit EpicEdit, opts ...WriteOption) (Acted[Epic], error) {
	return write[Epic](ctx, c, http.MethodPatch, edit, 0, opts, "epics", id)
}

func (c *Client) SetEpicBranch(ctx context.Context, id string, branch EpicBranch, opts ...WriteOption) (Acted[Epic], error) {
	return write[Epic](ctx, c, http.MethodPut, branch, 0, opts, "epics", id, "branch")
}

func (c *Client) CloseEpic(ctx context.Context, id string, confirmOpenTickets bool, opts ...WriteOption) (Acted[Epic], error) {
	return write[Epic](ctx, c, http.MethodPost, closeEpicRequest{ConfirmOpenTickets: confirmOpenTickets}, 0, opts, "epics", id, "close")
}

func (c *Client) ReopenEpic(ctx context.Context, id string, opts ...WriteOption) (Acted[Epic], error) {
	return write[Epic](ctx, c, http.MethodPost, nil, 0, opts, "epics", id, "reopen")
}

func (c *Client) AddToEpic(ctx context.Context, ticket, epic string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPut, ticketEpicRequest{Epic: &epic}, 0, opts, "tickets", ticket, "epic")
}

func (c *Client) RemoveFromEpic(ctx context.Context, ticket string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPut, ticketEpicRequest{}, 0, opts, "tickets", ticket, "epic")
}
