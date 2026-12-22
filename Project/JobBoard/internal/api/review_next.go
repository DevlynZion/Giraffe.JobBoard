package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func init() {
	Register(func(r *Router) {
		r.LongPoll(http.MethodPost, APIPrefix+"/boards/{key}/review-next", reviewNextHandler(r.Deps()))
	})
}

type reviewNextRequest struct {
	ProcessID        int64  `json:"process_id"`
	ProcessStartedAt string `json:"process_started_at"`
	WaitMS           int64  `json:"wait_ms"`
}

func reviewNextHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := claimCaller(w, r, deps)
		if !ok {
			return
		}
		if deps.Reviews == nil {
			WriteError(w, r, errReviewsNotConfigured)
			return
		}
		var req reviewNextRequest
		raw, err := decodeOptionalBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if req.WaitMS < 0 {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: fieldWaitMS, Reason: "must be 0 or more"}))
			return
		}
		opts, err := claimTicketRequest{ProcessID: req.ProcessID, ProcessStartedAt: req.ProcessStartedAt}.options()
		if err != nil {
			WriteError(w, r, err)
			return
		}
		wait, err := deps.Claims.BoundWait(r.Context(), req.WaitMS)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if wait > LongPollWait {
			extendDeadlines(w, wait)
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		c, err := deps.Reviews.ReviewNext(r.Context(), actor, r.PathValue("key"), opts, wait)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewClaimed(c), principal.Name)
	}
}
