package api

import (
	"context"
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errReviewsNotConfigured = errors.New("api: the review service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/review", handOverHandler(deps))
		r.Post(APIPrefix+"/tickets/{id}/approve", approveHandler(deps))
		r.Post(APIPrefix+"/tickets/{id}/request-changes", requestChangesHandler(deps))
	})
}

type requestChangesRequest struct {
	Comment               string `json:"comment"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

func handOverHandler(deps Deps) http.HandlerFunc {
	return reviewHandler(deps, func(ctx context.Context, a ticket.Actor, id string, _ struct{}) (ticket.Ticket, error) {
		return deps.Reviews.HandOverToReview(ctx, a, id)
	})
}

func approveHandler(deps Deps) http.HandlerFunc {
	return reviewHandler(deps, func(ctx context.Context, a ticket.Actor, id string, _ struct{}) (ticket.Ticket, error) {
		return deps.Reviews.Approve(ctx, a, id)
	})
}

func requestChangesHandler(deps Deps) http.HandlerFunc {
	return reviewHandler(deps, func(ctx context.Context, a ticket.Actor, id string, req requestChangesRequest) (ticket.Ticket, error) {
		return deps.Reviews.RequestChanges(ctx, a, id, ticket.CommentText{Body: req.Comment, ConfirmPossibleSecret: req.ConfirmPossibleSecret})
	})
}

func reviewHandler[T any](deps Deps, act func(ctx context.Context, a ticket.Actor, id string, req T) (ticket.Ticket, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Reviews == nil {
			WriteError(w, r, errReviewsNotConfigured)
			return
		}
		var req T
		raw, err := decodeOptionalBody(r, &req)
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
		t, err := act(r.Context(), actor, r.PathValue("id"), req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}
