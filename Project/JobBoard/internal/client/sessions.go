package client

import (
	"context"
	"net/http"
	"time"
)

const (
	SessionActive = "active"
	SessionEnded  = "session_ended"
)

type AgentSession struct {
	SessionID  string    `json:"session_id"`
	Ticket     string    `json:"ticket"`
	Kind       string    `json:"kind"`
	State      string    `json:"state"`
	LastSeenAt time.Time `json:"last_seen_at,omitzero"`
	EndedAt    time.Time `json:"ended_at,omitzero"`
	EndReason  string    `json:"end_reason,omitempty"`
}

type Heartbeat struct {
	IntervalMS     int64 `json:"interval_ms"`
	StaleTimeoutMS int64 `json:"stale_timeout_ms"`
}

type endSessionRequest struct {
	Reason string `json:"reason"`
}

func (c *Client) AgentSession(ctx context.Context, id string) (AgentSession, error) {
	return get[AgentSession](ctx, c, nil, "sessions", id)
}

func (c *Client) SendHeartbeat(ctx context.Context, id string, opts ...WriteOption) (Acted[Heartbeat], error) {
	return write[Heartbeat](ctx, c, http.MethodPost, nil, 0, opts, "sessions", id, "heartbeat")
}

func (c *Client) EndAgentSession(ctx context.Context, id string, opts ...WriteOption) (Acted[AgentSession], error) {
	return write[AgentSession](ctx, c, http.MethodPost, endSessionRequest{Reason: SessionEnded}, 0, opts, "sessions", id, "end")
}
