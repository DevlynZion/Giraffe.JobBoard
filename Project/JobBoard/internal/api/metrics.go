package api

import (
	"bytes"
	"errors"
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/metrics"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	metricsPath = "/metrics"
	statusPath  = APIPrefix + "/status"
)

var errMetricsNotConfigured = errors.New("api: the metrics service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Handle(Route{Method: http.MethodGet, Pattern: metricsPath, Handler: metricsHandler(deps), LoopbackOpen: true})
		r.Get(statusPath, statusHandler(deps))
	})
}

type requestCountView struct {
	Class        string `json:"class"`
	Requests     uint64 `json:"requests"`
	ClientErrors uint64 `json:"client_errors"`
	ServerErrors uint64 `json:"server_errors"`
}

type answerBucketView struct {
	UpToMS int64  `json:"up_to_ms"`
	Count  uint64 `json:"count"`
}

type claimNextStatusView struct {
	Waiting   int                `json:"waiting"`
	Answers   uint64             `json:"answers"`
	AverageMS float64            `json:"average_ms"`
	Buckets   []answerBucketView `json:"buckets"`
}

type staleClaimsView struct {
	LastHour uint64 `json:"last_hour"`
	Total    uint64 `json:"total"`
}

type reviewStatusView struct {
	Waiting          int64  `json:"waiting"`
	OldestEnteredAt  string `json:"oldest_entered_at,omitempty"`
	OldestAgeSeconds int64  `json:"oldest_age_seconds"`
}

type githubBudgetView struct {
	Limit     int64  `json:"limit,omitempty"`
	Remaining int64  `json:"remaining"`
	ResetAt   string `json:"reset_at,omitempty"`
}

type lastBackupView struct {
	StartedAt  string `json:"started_at"`
	AgeSeconds int64  `json:"age_seconds"`
}

type clientVersionView struct {
	Version string `json:"version"`
	Tokens  int64  `json:"tokens"`
}

type statusView struct {
	Health         healthView          `json:"health"`
	CountingSince  string              `json:"counting_since"`
	Requests       []requestCountView  `json:"requests"`
	ClaimNext      claimNextStatusView `json:"claim_next"`
	LostClaimRaces uint64              `json:"lost_claim_races"`
	StaleClaims    staleClaimsView     `json:"stale_claims"`
	Review         reviewStatusView    `json:"review"`
	Enrollments    uint64              `json:"enrollments"`
	FailedSignIns  uint64              `json:"failed_sign_ins"`
	GitHub         *githubBudgetView   `json:"github,omitempty"`
	LastBackup     *lastBackupView     `json:"last_backup,omitempty"`
	ClientVersions []clientVersionView `json:"client_versions"`
}

func viewStatus(r metrics.Report) statusView {
	out := statusView{
		Health:         viewHealth(r.Health),
		CountingSince:  formatTime(r.Since),
		Requests:       []requestCountView{},
		ClaimNext:      claimNextStatusView{Waiting: r.ClaimNextWaiting, Answers: r.ClaimNext.Count, Buckets: []answerBucketView{}},
		LostClaimRaces: r.LostClaimRaces,
		StaleClaims:    staleClaimsView{LastHour: r.StaleClaimsLastHour, Total: r.StaleClaims},
		Review:         reviewStatusView{Waiting: r.Review.Waiting, OldestEnteredAt: optionalTimestamp(r.Review.Oldest), OldestAgeSeconds: wholeSeconds(r.ReviewOldestAge())},
		Enrollments:    r.Enrollments,
		FailedSignIns:  r.FailedSignIns,
		ClientVersions: []clientVersionView{},
	}
	for _, c := range r.Requests {
		out.Requests = append(out.Requests, requestCountView{Class: string(c.Class), Requests: c.Requests, ClientErrors: c.ClientErrors, ServerErrors: c.ServerErrors})
	}
	for _, b := range r.ClaimNext.Buckets {
		out.ClaimNext.Buckets = append(out.ClaimNext.Buckets, answerBucketView{UpToMS: b.UpTo.Milliseconds(), Count: b.Count})
	}
	if r.ClaimNext.Count > 0 {
		out.ClaimNext.AverageMS = r.ClaimNext.Sum.Seconds() * 1000 / float64(r.ClaimNext.Count)
	}
	if r.GitHub != nil {
		out.GitHub = &githubBudgetView{Limit: r.GitHub.Limit, Remaining: r.GitHub.Remaining, ResetAt: optionalTimestamp(r.GitHub.ResetAt)}
	}
	if !r.LastBackup.IsZero() {
		out.LastBackup = &lastBackupView{StartedAt: formatTime(r.LastBackup), AgeSeconds: wholeSeconds(r.LastBackupAge())}
	}
	for _, v := range r.ClientVersions {
		out.ClientVersions = append(out.ClientVersions, clientVersionView{Version: v.Version, Tokens: v.Tokens})
	}
	return out
}

func wholeSeconds(d time.Duration) int64 {
	return int64(d / time.Second)
}

func statusHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := PrincipalFrom(r)
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Metrics == nil {
			WriteError(w, r, errMetricsNotConfigured)
			return
		}
		report, err := deps.Metrics.Status(r.Context(), principal)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewStatus(report))
	}
}

func metricsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if deps.Metrics == nil {
			WriteError(w, r, errMetricsNotConfigured)
			return
		}
		if !fromLoopback(r) {
			principal, _ := PrincipalFrom(r)
			if err := deps.Metrics.CanView(r.Context(), principal); err != nil {
				WriteError(w, r, err)
				return
			}
		}
		report, err := deps.Metrics.Report(r.Context())
		if err != nil {
			WriteError(w, r, err)
			return
		}
		var text bytes.Buffer
		if err := report.WriteText(&text); err != nil {
			WriteError(w, r, err)
			return
		}
		w.Header().Set("Content-Type", metrics.ContentType)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(text.Bytes())
	}
}
