package client

import (
	"context"
	"net/http"
	"time"
)

const (
	MaxPullRequestWait = 10 * time.Minute

	SyncFetched = "synced"
	SyncCached  = "cached"
	SyncPaused  = "paused"
	SyncFailed  = "failed"

	importTimeout = 11 * time.Minute
)

type LinkedBoard struct {
	Board
	RepositoryDefaultBranch string `json:"repository_default_branch"`
}

type PullRequestSync struct {
	Ticket       string              `json:"ticket"`
	Outcome      string              `json:"outcome"`
	NextSyncAt   time.Time           `json:"next_sync_at,omitzero"`
	PullRequests []SyncedPullRequest `json:"pull_requests"`
}

type PullRequestWait struct {
	Ticket       string              `json:"ticket"`
	Changed      bool                `json:"changed"`
	Since        string              `json:"since"`
	PullRequests []SyncedPullRequest `json:"pull_requests"`
}

type SyncedPullRequest struct {
	Owner              string     `json:"owner"`
	Repo               string     `json:"repo"`
	Number             int64      `json:"number"`
	State              string     `json:"state,omitempty"`
	Draft              bool       `json:"draft,omitempty"`
	ReviewDecision     string     `json:"review_decision,omitempty"`
	Checks             string     `json:"checks,omitempty"`
	HeadRef            string     `json:"head_ref,omitempty"`
	BaseRef            string     `json:"base_ref,omitempty"`
	HeadFromFork       bool       `json:"head_from_fork,omitempty"`
	GitHubUpdatedAt    time.Time  `json:"github_updated_at,omitzero"`
	SyncedAt           *time.Time `json:"synced_at"`
	AgeSeconds         *int64     `json:"age_seconds"`
	InLinkedRepository bool       `json:"in_linked_repository"`
	LastError          string     `json:"last_error,omitempty"`
	RetryAfterAt       time.Time  `json:"retry_after_at,omitzero"`
}

type IssueImport struct {
	Board             string  `json:"board"`
	Repository        string  `json:"repository"`
	Imported          int64   `json:"imported"`
	AlreadyImported   int64   `json:"already_imported"`
	NeedsConfirmation []int64 `json:"needs_confirmation"`
	Complete          bool    `json:"complete"`
}

type linkRepositoryRequest struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

type pullRequestWaitRequest struct {
	WaitMS int64  `json:"wait_ms"`
	Since  string `json:"since,omitempty"`
}

type importIssuesRequest struct {
	ConfirmPossibleSecret bool `json:"confirm_possible_secret,omitempty"`
}

func (c *Client) LinkRepository(ctx context.Context, board, owner, name string, opts ...WriteOption) (Acted[LinkedBoard], error) {
	return write[LinkedBoard](ctx, c, http.MethodPut, linkRepositoryRequest{Owner: owner, Name: name}, 0, opts, "boards", board, "repository")
}

func (c *Client) UnlinkRepository(ctx context.Context, board string, opts ...WriteOption) (Acted[Board], error) {
	return write[Board](ctx, c, http.MethodDelete, nil, 0, opts, "boards", board, "repository")
}

func (c *Client) SyncPullRequests(ctx context.Context, ticket string) (Acted[PullRequestSync], error) {
	return write[PullRequestSync](ctx, c, http.MethodPost, nil, 0, []WriteOption{changesNothing}, "tickets", ticket, "pr-sync")
}

func (c *Client) WaitForPullRequests(ctx context.Context, ticket, since string, wait time.Duration) (Acted[PullRequestWait], error) {
	limit := c.timeout + max(wait, 0)
	ctx, cancel := context.WithTimeout(ctx, limit)
	defer cancel()
	var started time.Time
	body := bodyPerAttempt(func() any {
		left := wait
		if started.IsZero() {
			started = time.Now()
		} else {
			left = max(wait-time.Since(started), 0)
		}
		return pullRequestWaitRequest{WaitMS: left.Milliseconds(), Since: since}
	})
	return write[PullRequestWait](ctx, c, http.MethodPost, body, limit, []WriteOption{changesNothing}, "tickets", ticket, "pr-wait")
}

func (c *Client) ImportIssues(ctx context.Context, board string, confirmPossibleSecret bool, opts ...WriteOption) (Acted[IssueImport], error) {
	return write[IssueImport](ctx, c, http.MethodPost, importIssuesRequest{ConfirmPossibleSecret: confirmPossibleSecret}, importTimeout, opts, "boards", board, "import-issues")
}
