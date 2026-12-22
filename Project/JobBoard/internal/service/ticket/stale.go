package ticket

import (
	"database/sql"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/rank"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const FieldAttentionReason = "attention_reason"

type StaleWork struct {
	BoardID  int64
	TicketID int64
	EpicID   int64
	Ref      string
	Approved bool
	Reason   string
}

func ReturnStale(w *write.W, work StaleWork) (Column, error) {
	ctx, q := w.Context(), w.Queries()
	to := Ready
	if !work.Approved {
		to = Backlog
	}
	last, err := q.LastOtherTicketRank(ctx, db.LastOtherTicketRankParams{BoardID: work.BoardID, Stage: string(to), MovingID: work.TicketID})
	if err != nil {
		return "", fmt.Errorf("ticket: read the last rank in %s for %s: %w", to, work.Ref, err)
	}
	position, err := rank.Between(last, "")
	if err != nil {
		return "", fmt.Errorf("ticket: rank %s after %q: %w", work.Ref, last, err)
	}
	affected, err := q.ReturnStaleTicket(ctx, db.ReturnStaleTicketParams{
		Stage:           string(to),
		TicketRank:      position,
		AttentionReason: sql.NullString{String: work.Reason, Valid: true},
		UpdatedAt:       w.Now().UnixMilli(),
		ID:              work.TicketID,
	})
	if err != nil {
		return "", fmt.Errorf("ticket: return %s to %s: %w", work.Ref, to, err)
	}
	if affected != 1 {
		return "", fmt.Errorf("%w: %s", errEditMoved, work.Ref)
	}
	if err := OnStageChange(w, work.TicketID, InProgress, to, false); err != nil {
		return "", err
	}
	revision, err := w.BumpRevision(work.TicketID)
	if err != nil {
		return "", err
	}
	event := map[string]any{
		"id":                 work.Ref,
		"revision":           revision,
		FieldColumn:          to,
		FieldRank:            position,
		FieldAttention:       true,
		FieldAttentionReason: work.Reason,
	}
	if work.EpicID != 0 {
		event[fieldEpicID] = work.EpicID
	}
	return to, w.Event(work.BoardID, write.EntityTicket, work.TicketID, event)
}
