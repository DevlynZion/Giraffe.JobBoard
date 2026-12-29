package web

import (
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

func (s *Site) clearAttention(c *ticketCall) error {
	_, err := s.deps.Tickets.ClearAttention(c.ctx, c.actor, c.ref)
	return err
}

func (s *Site) claimTicket(c *ticketCall) error {
	_, err := s.deps.Claims.Claim(c.ctx, c.actor, c.ref, claim.Options{})
	return err
}

func (s *Site) releaseTicket(c *ticketCall) error {
	_, err := s.deps.Claims.Release(c.ctx, c.actor, c.ref, c.form.Get(ticket.FieldTo))
	return err
}

func (s *Site) takeOverTicket(c *ticketCall) error {
	_, err := s.deps.Claims.Takeover(c.ctx, c.actor, c.ref, c.confirmed())
	return err
}

func (s *Site) handOverTicket(c *ticketCall) error {
	_, err := s.deps.Reviews.HandOverToReview(c.ctx, c.actor, c.ref)
	return err
}

func (s *Site) approveTicket(c *ticketCall) error {
	_, err := s.deps.Reviews.Approve(c.ctx, c.actor, c.ref)
	return err
}

func (s *Site) requestChanges(c *ticketCall) error {
	_, err := s.deps.Reviews.RequestChanges(c.ctx, c.actor, c.ref, c.comment())
	return err
}

func (s *Site) closeTicket(c *ticketCall) error {
	_, err := s.deps.Tickets.Close(c.ctx, c.actor, c.ref, ticket.Closing{Reason: c.form.Get("reason"), ConfirmPossibleSecret: c.confirmed()})
	return err
}

func (s *Site) reopenTicket(c *ticketCall) error {
	_, err := s.deps.Tickets.Reopen(c.ctx, c.actor, c.ref, c.form.Get(ticket.FieldTo))
	return err
}
