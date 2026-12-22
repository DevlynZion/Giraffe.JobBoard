package review

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const accountActive = "active"

type Service struct {
	claims *claim.Service
}

func New(claims *claim.Service) *Service {
	return &Service{claims: claims}
}

func (s *Service) HandOverToReview(ctx context.Context, a ticket.Actor, id string) (ticket.Ticket, error) {
	return s.claims.Change(ctx, a, id, func(_ *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (ticket.Ticket, error) {
		if t.Closed || t.Column != ticket.InProgress || t.Claim == nil {
			return ticket.Ticket{}, errs.With(errs.ErrConflict, errs.Details{Field: ticket.FieldColumn, Reason: t.Ref + " is not claimed work in In Progress, so there is nothing to hand over to review"})
		}
		if err := o.HandOver(itime); err != nil {
			return ticket.Ticket{}, err
		}
		return o.Load()
	})
}

func (s *Service) Approve(ctx context.Context, a ticket.Actor, id string) (ticket.Ticket, error) {
	return s.claims.Change(ctx, a, id, func(_ *write.W, o *ticket.Opened, _ ticket.Ticket, itime int64) (ticket.Ticket, error) {
		if err := o.Approve(itime); err != nil {
			return ticket.Ticket{}, err
		}
		return o.Load()
	})
}

func (s *Service) RequestChanges(ctx context.Context, a ticket.Actor, id string, comment ticket.CommentText) (ticket.Ticket, error) {
	if err := ticket.CheckComment(comment); err != nil {
		return ticket.Ticket{}, err
	}
	return s.claims.Change(ctx, a, id, func(w *write.W, o *ticket.Opened, t ticket.Ticket, itime int64) (ticket.Ticket, error) {
		if err := o.CanRequestChanges(); err != nil {
			return ticket.Ticket{}, err
		}
		missing, err := missingAuthor(w, t)
		if err != nil {
			return ticket.Ticket{}, err
		}
		if missing == "" {
			if err := claim.CheckBlocked(t); err != nil {
				return ticket.Ticket{}, err
			}
		}
		if err := o.AddComment(comment); err != nil {
			return ticket.Ticket{}, err
		}
		if missing == "" {
			err = o.ReturnForChanges(itime)
		} else {
			err = o.ReturnWithoutAuthor(missing, itime)
		}
		if err != nil {
			return ticket.Ticket{}, err
		}
		return o.Load()
	})
}

func missingAuthor(w *write.W, t ticket.Ticket) (string, error) {
	h, err := w.Queries().GetClaimHolder(w.Context(), t.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return "Changes were requested, but no author holds the ticket", nil
	}
	if err != nil {
		return "", fmt.Errorf("review: read the author of %s: %w", t.Ref, err)
	}
	if h.AccountState != accountActive {
		return fmt.Sprintf("Changes were requested, but the account of its author %s is disabled", h.Name), nil
	}
	return "", nil
}
