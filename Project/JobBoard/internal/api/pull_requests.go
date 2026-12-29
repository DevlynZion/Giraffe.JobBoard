package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/pullrequest"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errPullRequestsNotConfigured = errs.With(errs.ErrInternal, errs.Details{Reason: "the pull request service is not configured"})

func init() {
	Register(func(r *Router) {
		r.Post(APIPrefix+"/tickets/{id}/pr-sync", syncPullRequestsHandler(r.Deps()))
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

func viewPullRequestSync(result pullrequest.Result) pullRequestSyncView {
	view := pullRequestSyncView{
		Ticket:       result.Ticket,
		Outcome:      string(result.Outcome),
		NextSyncAt:   optionalTimestamp(result.NextSyncAt),
		PullRequests: make([]syncedPullRequestView, 0, len(result.PullRequests)),
	}
	for _, p := range result.PullRequests {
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
		view.PullRequests = append(view.PullRequests, pull)
	}
	return view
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
