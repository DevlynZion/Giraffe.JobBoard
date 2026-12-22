package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const fieldWaitMS = "wait_ms"

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/boards/{key}/claim-next", claimNextHandler(deps))
		r.Get(APIPrefix+"/boards/{key}/next", nextHandler(deps))
	})
}

type claimNextRequest struct {
	claimTicketRequest
	Epic     string `json:"epic"`
	OnlyMine bool   `json:"only_mine"`
	WaitMS   int64  `json:"wait_ms"`
}

func claimNextHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := claimCaller(w, r, deps)
		if !ok {
			return
		}
		var req claimNextRequest
		raw, err := decodeOptionalBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if req.WaitMS < 0 {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: fieldWaitMS, Reason: "must be 0 or more"}))
			return
		}
		opts, err := req.options()
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		c, err := deps.Claims.ClaimNext(r.Context(), actor, r.PathValue("key"), claim.NextFilter{Epic: req.Epic, OnlyMine: req.OnlyMine}, opts)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewClaimed(c), principal.Name)
	}
}

func nextHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := claimCaller(w, r, deps)
		if !ok {
			return
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		query := r.URL.Query()
		var filter claim.NextFilter
		if filter.Epic, err = singleQuery(query, ticket.FieldEpic); err != nil {
			WriteError(w, r, err)
			return
		}
		onlyMine, err := boolQuery(query, claim.FieldOnlyMine)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		filter.OnlyMine = onlyMine != nil && *onlyMine
		tickets, err := deps.Claims.Next(r.Context(), principal, r.PathValue("key"), filter, page.Limit)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewListed(tickets))
	}
}
