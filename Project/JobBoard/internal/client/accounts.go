package client

import (
	"context"
	"net/http"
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

func (c *Client) WhoAmI(ctx context.Context) (Identity, error) {
	return get[Identity](ctx, c, nil, "whoami")
}

func (c *Client) Enroll(ctx context.Context, enrollment Enrollment) (Enrolled, error) {
	withoutToken := func(req *call) { req.public = true }
	enrolled, err := write[Enrolled](ctx, c, http.MethodPost, enrollment, 0, []WriteOption{withoutToken}, "enroll")
	return enrolled.Data, err
}
