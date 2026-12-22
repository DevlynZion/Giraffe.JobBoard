package review

import (
	"context"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

func (s *Service) ReviewNext(ctx context.Context, a ticket.Actor, boardKey string, opts claim.Options, wait time.Duration) (claim.Claimed, error) {
	opts, err := opts.Clean()
	if err != nil {
		return claim.Claimed{}, err
	}
	return s.claims.WaitForReview(ctx, a.Principal, boardKey, wait, func() (claim.Claimed, error) {
		return s.claims.Write(ctx, a, func(w *write.W, itime int64) (claim.Claimed, error) {
			return s.takeReview(w, a.Principal, boardKey, opts, itime)
		})
	})
}

func (s *Service) takeReview(w *write.W, p auth.Principal, boardKey string, opts claim.Options, itime int64) (claim.Claimed, error) {
	ctx, q := w.Context(), w.Queries()
	b, err := ticket.FindBoard(ctx, q, p.AccountID, boardKey)
	if err != nil {
		return claim.Claimed{}, err
	}
	model, err := ticket.ReviewModel(ctx, q, b.ID)
	if err != nil {
		return claim.Claimed{}, err
	}
	if err := checkMayTakeReviews(ctx, p, b, model); err != nil {
		return claim.Claimed{}, err
	}
	if err := claim.CheckLimit(w, p, b); err != nil {
		return claim.Claimed{}, err
	}
	params := db.ListNextReviewsParams{BoardID: b.ID, ReviewerID: p.AccountID, MaxRows: 1}
	if model == authz.ReviewAgent {
		params.IncludeAgentApproved = 1
	}
	found, err := q.ListNextReviews(ctx, params)
	if err != nil {
		return claim.Claimed{}, fmt.Errorf("review: find the next ticket to review on %s: %w", b.Key, err)
	}
	if len(found) == 0 {
		return claim.Claimed{}, errs.With(errs.ErrNoWork, errs.Details{Reason: fmt.Sprintf("no ticket on board %s waits for a review by %s", b.Key, p.Name)})
	}
	return s.claims.StartReview(w, p, ticket.Ref(b.Key, found[0].Number), opts, itime)
}

func checkMayTakeReviews(ctx context.Context, p auth.Principal, b ticket.BoardRef, model authz.ReviewModel) error {
	if model == authz.ReviewHuman {
		return errs.With(errs.ErrReviewNotEnabled, errs.Details{Reason: fmt.Sprintf("the review model of board %s is human: only humans review, without review-next", b.Key)})
	}
	if p.Kind == auth.KindHuman {
		return errs.With(errs.ErrForbidden, errs.Details{Reason: "review-next is for agents; humans approve or request changes without a review claim"})
	}
	return authz.Can(ctx, p, authz.ReviewNext, authz.Target{Member: true, ReviewModel: model})
}
