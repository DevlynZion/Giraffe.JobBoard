package client

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

const WarningBranchMismatch = "branch_mismatch"

type ClaimOptions struct {
	Branch           string    `json:"branch,omitempty"`
	ProcessID        int64     `json:"process_id,omitempty"`
	ProcessStartedAt time.Time `json:"process_started_at,omitzero"`
}

type NextFilter struct {
	Epic     string `json:"epic,omitempty"`
	OnlyMine bool   `json:"only_mine,omitempty"`
}

type claimNextRequest struct {
	ClaimOptions
	NextFilter
	WaitMS int64 `json:"wait_ms,omitempty"`
}

type releaseRequest struct {
	To string `json:"to,omitempty"`
}

type takeOverRequest struct {
	Confirm bool `json:"confirm"`
}

type reviewNextRequest struct {
	ProcessID        int64     `json:"process_id,omitempty"`
	ProcessStartedAt time.Time `json:"process_started_at,omitzero"`
	WaitMS           int64     `json:"wait_ms,omitempty"`
}

type requestChangesRequest struct {
	Comment string `json:"comment"`
}

type ClaimedTicket struct {
	Ticket              Ticket   `json:"ticket"`
	SessionID           string   `json:"session_id,omitempty"`
	HeartbeatIntervalMS int64    `json:"heartbeat_interval_ms,omitempty"`
	Note                string   `json:"note,omitempty"`
	Warnings            []string `json:"warnings"`
}

func (c *Client) ClaimTicket(ctx context.Context, id string, claim ClaimOptions, opts ...WriteOption) (Acted[ClaimedTicket], error) {
	return write[ClaimedTicket](ctx, c, http.MethodPost, claim, 0, opts, "tickets", id, "claim")
}

func (c *Client) ReleaseTicket(ctx context.Context, id, column string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, releaseRequest{To: column}, 0, opts, "tickets", id, "release")
}

func (c *Client) ClaimNext(ctx context.Context, board string, filter NextFilter, claim ClaimOptions, wait time.Duration, opts ...WriteOption) (Acted[ClaimedTicket], error) {
	body := claimNextRequest{ClaimOptions: claim, NextFilter: filter, WaitMS: wait.Milliseconds()}
	return write[ClaimedTicket](ctx, c, http.MethodPost, body, c.timeout+max(wait, 0), opts, "boards", board, "claim-next")
}

func (c *Client) NextTickets(ctx context.Context, board string, filter NextFilter, limit int) ([]ListedTicket, error) {
	query := url.Values{}
	setQuery(query, "epic", filter.Epic)
	if filter.OnlyMine {
		query.Set("only_mine", strconv.FormatBool(true))
	}
	PageOptions{Limit: limit}.addTo(query)
	return get[[]ListedTicket](ctx, c, query, "boards", board, "next")
}

func (c *Client) TakeOverTicket(ctx context.Context, id string, confirm bool, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, takeOverRequest{Confirm: confirm}, 0, opts, "tickets", id, "takeover")
}

func (c *Client) HandOverToReview(ctx context.Context, id string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, nil, 0, opts, "tickets", id, "review")
}

func (c *Client) ReviewNext(ctx context.Context, board string, claim ClaimOptions, wait time.Duration, opts ...WriteOption) (Acted[ClaimedTicket], error) {
	body := reviewNextRequest{ProcessID: claim.ProcessID, ProcessStartedAt: claim.ProcessStartedAt, WaitMS: wait.Milliseconds()}
	return write[ClaimedTicket](ctx, c, http.MethodPost, body, c.timeout+max(wait, 0), opts, "boards", board, "review-next")
}

func (c *Client) ApproveTicket(ctx context.Context, id string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, nil, 0, opts, "tickets", id, "approve")
}

func (c *Client) RequestChanges(ctx context.Context, id, comment string, opts ...WriteOption) (Acted[Ticket], error) {
	return write[Ticket](ctx, c, http.MethodPost, requestChangesRequest{Comment: comment}, 0, opts, "tickets", id, "request-changes")
}
