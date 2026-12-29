package api

import (
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/pullrequest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errPullRequestsNotConfigured = errs.With(errs.ErrInternal, errs.Details{Reason: "the pull request service is not configured"})

func init() {
	Register(func(r *Router) {
		r.Post(APIPrefix+"/tickets/{id}/pr-sync", syncPullRequestsHandler(r.Deps()))
		r.LongPoll(http.MethodPost, APIPrefix+"/tickets/{id}/pr-wait", waitForPullRequestsHandler(r.Deps()))
	})
}

type pullRequestSyncView struct {
	Ticket       string                  `json:"ticket"`
	Outcome      string                  `json:"outcome"`
	NextSyncAt   string                  `json:"next_sync_at,omitempty"`
	PullRequests []syncedPullRequestView `json:"pull_requests"`
}

type syncedPullRequestView struct {
	pullRequestStatusView
	HeadRef         string  `json:"head_ref,omitempty"`
	BaseRef         string  `json:"base_ref,omitempty"`
	HeadFromFork    bool    `json:"head_from_fork,omitempty"`
	GitHubUpdatedAt string  `json:"github_updated_at,omitempty"`
	SyncedAt        *string `json:"synced_at"`
	AgeSeconds      *int64  `json:"age_seconds"`
	InRepository    bool    `json:"in_linked_repository"`
	LastError       string  `json:"last_error,omitempty"`
	RetryAfterAt    string  `json:"retry_after_at,omitempty"`
}

type pullRequestWaitRequest struct {
	WaitMS int64  `json:"wait_ms"`
	Since  string `json:"since"`
}

type pullRequestWaitView struct {
	Ticket       string                  `json:"ticket"`
	Changed      bool                    `json:"changed"`
	Since        string                  `json:"since"`
	PullRequests []syncedPullRequestView `json:"pull_requests"`
}

func viewPullRequestSync(result pullrequest.Result) pullRequestSyncView {
	return pullRequestSyncView{
		Ticket:       result.Ticket,
		Outcome:      string(result.Outcome),
		NextSyncAt:   optionalTimestamp(result.NextSyncAt),
		PullRequests: viewSyncedPullRequests(result.PullRequests),
	}
}

func viewSyncedPullRequests(statuses []pullrequest.Status) []syncedPullRequestView {
	views := make([]syncedPullRequestView, 0, len(statuses))
	for _, p := range statuses {
		pull := syncedPullRequestView{
			pullRequestStatusView: viewPullRequest(p.PullRequestStatus),
			HeadRef:               p.HeadRef,
			BaseRef:               p.BaseRef,
			HeadFromFork:          p.FromFork,
			GitHubUpdatedAt:       optionalTimestamp(p.GitHubUpdatedAt),
			InRepository:          p.InRepository,
			LastError:             p.LastError,
			RetryAfterAt:          optionalTimestamp(p.RetryAfterAt),
		}
		if !p.SyncedAt.IsZero() {
			at, age := timestamp(p.SyncedAt), int64(p.Age.Seconds())
			pull.SyncedAt, pull.AgeSeconds = &at, &age
		}
		views = append(views, pull)
	}
	return views
}

func syncPullRequestsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		if deps.PullRequests == nil {
			WriteError(w, r, errPullRequestsNotConfigured)
			return
		}
		result, err := deps.PullRequests.Sync(r.Context(), principal, write.InterfaceAPI, r.PathValue("id"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewPullRequestSync(result), principal.Name)
	}
}

func waitForPullRequestsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		if deps.PullRequests == nil {
			WriteError(w, r, errPullRequestsNotConfigured)
			return
		}
		var req pullRequestWaitRequest
		if _, err := decodeOptionalBody(r, &req); err != nil {
			WriteError(w, r, err)
			return
		}
		wait := time.Duration(min(max(req.WaitMS, -1), pullrequest.MaxWait.Milliseconds()+1)) * time.Millisecond
		if wait > LongPollWait {
			extendDeadlines(w, min(wait, pullrequest.MaxWait))
		}
		result, err := deps.PullRequests.Wait(r.Context(), principal, r.PathValue("id"), req.Since, wait)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, pullRequestWaitView{
			Ticket:       result.Ticket,
			Changed:      result.Changed,
			Since:        result.Since,
			PullRequests: viewSyncedPullRequests(result.PullRequests),
		}, principal.Name)
	}
}
