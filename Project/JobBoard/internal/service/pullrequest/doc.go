// Package pullrequest keeps the cached status of the pull requests that tickets link (Design §10.2;
// Database-Design §9.1). Only pull requests of the repository the board is linked to are synchronised.
//
// Sync answers one ticket's pull requests for a member of its board. It asks GitHub only when one of
// them has a status older than MinInterval and the board's last sync, failed ones included, is that
// old too; otherwise it answers from the cache and says when a sync is possible again. One question
// covers up to github.MaxPullRequests pull requests: the ticket's own first, then the board's other
// open ones, so the next ticket finds its status in the cache. Syncs of one repository run one at a
// time, and a request that waited looks at the cache again before it asks, so concurrent requests cost
// one call. An agent's request does not call GitHub below the budget reserve; a human's does. Each
// account may start only so many calls a minute (Limiter).
//
// RunScheduled is the scheduler job: per board, at the interval of pr_sync_interval_ms, for open pull
// requests only, never below the budget reserve, and one board per run. It waits for GitHub, so it must
// run as a background job. When its context is cancelled it ends without recording a failure.
//
// RunGateway is the job of the GitHub gateway (Design §10.3). In polling mode it synchronises the open
// pull requests of every linked board, without those from forks, at the interval that
// github.Budget.PollInterval gives. It is a background job too, and a stopped poll is no failure. Wait
// holds a request until the state, checks or review decision of a ticket's pull requests differ from
// what the caller saw. It never calls GitHub, and when the gateway is off, paused, failing or not
// watching the ticket's pull requests, it answers github_unavailable with the interval at which the
// caller may ask GitHub itself.
//
// GitHub is asked outside any transaction. A failure keeps the last status and only records why and,
// after a rate limit, when to try again. A changed status is written with one pull_request event per
// board that links it, naming the tickets; it is no change to a ticket, so it has no history entry.
package pullrequest
