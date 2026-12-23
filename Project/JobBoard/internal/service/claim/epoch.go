package claim

import (
	"database/sql"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const EndEpoch = "epoch"

func EndForNewEpoch(w *write.W, epoch int64) error {
	ctx, q := w.Context(), w.Queries()
	err := q.EndOpenAgentSessions(ctx, db.EndOpenAgentSessionsParams{
		EndedAt:   sql.NullInt64{Int64: w.Now().UnixMilli(), Valid: true},
		EndReason: sql.NullString{String: EndEpoch, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("claim: end the agent sessions: %w", err)
	}
	claims, err := q.ListLiveClaims(ctx)
	if err != nil {
		return fmt.Errorf("claim: list the claims: %w", err)
	}
	for _, c := range claims {
		err := returnWork(w, ticket.StaleWork{
			BoardID:  c.BoardID,
			TicketID: c.TicketID,
			EpicID:   c.EpicID.Int64,
			Ref:      ticket.Ref(c.BoardKey, c.TicketNumber),
			Approved: c.ApprovedAt.Valid,
			Reason:   "Instance restored from a backup, which ended the claim of " + c.HolderName,
		}, ActionRelease)
		if err != nil {
			return err
		}
	}
	reviews, err := q.ListReviewClaims(ctx)
	if err != nil {
		return fmt.Errorf("claim: list the review claims: %w", err)
	}
	for _, r := range reviews {
		l := ticket.Leave{BoardID: r.BoardID, TicketID: r.TicketID, EpicID: r.EpicID.Int64, Ref: ticket.Ref(r.BoardKey, r.TicketNumber)}
		err := dropReview(w, l, r.HolderName, ActionRelease, "Instance restored from a backup, which ended the review claim of "+r.HolderName)
		if err != nil {
			return err
		}
	}
	if err := q.MoveReviewHoldsToEpoch(ctx, epoch); err != nil {
		return fmt.Errorf("claim: keep the review holds: %w", err)
	}
	return nil
}
