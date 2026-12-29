package ticket

import (
	"context"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

func (s *Service) ClearAttention(ctx context.Context, a Actor, id string) (Ticket, error) {
	return s.changeTicket(ctx, a, id, func(e *editor) error {
		if err := authz.Can(e.ctx, e.p, authz.EditTicket, e.target); err != nil {
			return err
		}
		if e.p.Kind != auth.KindHuman {
			return errs.With(errs.ErrForbidden, errs.Details{Field: FieldAttention, Reason: "only a human may clear the attention flag of " + e.ref + "; a claim clears it too"})
		}
		if e.row.Attention == 0 {
			return nil
		}
		return e.clearAttention()
	})
}

func (e *editor) clearAttention() error {
	affected, err := e.q.ClearTicketAttention(e.ctx, db.ClearTicketAttentionParams{
		UpdatedAt: e.w.Now().UnixMilli(),
		UpdatedBy: nullInt(e.p.AccountID),
		ID:        e.row.ID,
		Revision:  e.row.Revision,
	})
	if err != nil {
		return fmt.Errorf("ticket: clear the attention flag of %s: %w", e.ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, e.ref)
	}
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	err = e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   ActionEdit,
		Field:    FieldAttention,
		OldValue: optional(e.row.AttentionReason.String),
		Message:  "Cleared the attention flag of " + e.ref,
	})
	if err != nil {
		return err
	}
	return e.event(map[string]any{"id": e.ref, "revision": revision, FieldAttention: false, FieldAttentionReason: nil})
}
