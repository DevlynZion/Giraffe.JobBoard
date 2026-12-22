package epic

import (
	"context"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

func (s *Service) Close(ctx context.Context, a ticket.Actor, id string, confirmOpenTickets bool) (Epic, error) {
	return s.change(ctx, a, id, authz.CloseEpic, func(w *write.W, e Epic) error {
		if e.State == Closed {
			return stateConflict(e.Ref + " is already closed")
		}
		if err := s.closeTickets(w, a, e, confirmOpenTickets); err != nil {
			return err
		}
		at, by := w.Now().UnixMilli(), nullInt(a.Principal.AccountID)
		affected, err := w.Queries().CloseEpic(w.Context(), db.CloseEpicParams{ClosedAt: nullInt(at), ClosedBy: by, UpdatedAt: at, UpdatedBy: by, ID: e.ID})
		if err := oneRow(e, affected, err); err != nil {
			return err
		}
		return recordState(w, e, ActionClose, Closed, "Closed epic "+e.Ref)
	})
}

func (s *Service) closeTickets(w *write.W, a ticket.Actor, e Epic, confirmed bool) error {
	tickets, err := w.Queries().ListOpenEpicTickets(w.Context(), nullInt(e.ID))
	if err != nil {
		return fmt.Errorf("epic: list the open tickets of %s: %w", e.Ref, err)
	}
	if len(tickets) == 0 {
		return nil
	}
	if err := can(w.Context(), a.Principal, authz.CloseEpicWithOpenTickets); err != nil {
		return err
	}
	var held []string
	for _, t := range tickets {
		if t.Held == 1 {
			held = append(held, ticket.Ref(e.BoardKey, t.Number))
		}
	}
	if len(held) > 0 {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldEpic, Reason: fmt.Sprintf("%s cannot be closed while tickets are claimed or in Review: %s", e.Ref, strings.Join(held, ", "))})
	}
	if !confirmed {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldConfirmOpenTickets, Reason: closeWarning(e.Progress)})
	}
	for _, t := range tickets {
		if err := s.tickets.CloseWithEpic(w, a.Principal, e.BoardKey, t.Number, e.Ref); err != nil {
			return err
		}
	}
	return nil
}

func closeWarning(p Progress) string {
	if unfinished := p.Total - p.Finished(); unfinished > 0 {
		return warnAbout(unfinished, p.Total, "not done")
	}
	return warnAbout(p.Done, p.Total, "done but not closed")
}

func warnAbout(n, total int64, what string) string {
	noun, verb := "tickets", "are"
	if total == 1 {
		noun = "ticket"
	}
	if n == 1 {
		verb = "is"
	}
	return fmt.Sprintf("%d of %d %s %s %s. Close anyway?", n, total, noun, verb, what)
}

func (s *Service) Reopen(ctx context.Context, a ticket.Actor, id string) (Epic, error) {
	return s.change(ctx, a, id, authz.EditEpic, func(w *write.W, e Epic) error {
		if e.State == Open {
			return stateConflict(e.Ref + " is not closed")
		}
		affected, err := w.Queries().ReopenEpic(w.Context(), db.ReopenEpicParams{UpdatedAt: w.Now().UnixMilli(), UpdatedBy: nullInt(a.Principal.AccountID), ID: e.ID})
		if err := oneRow(e, affected, err); err != nil {
			return err
		}
		return recordState(w, e, ActionReopen, Open, "Reopened epic "+e.Ref)
	})
}

func stateConflict(reason string) error {
	return errs.With(errs.ErrConflict, errs.Details{Field: FieldEpic, Reason: reason})
}

func recordState(w *write.W, e Epic, action string, next State, message string) error {
	err := w.Activity(write.ActivityEntry{BoardID: e.BoardID, EpicID: e.ID, Action: action, Field: FieldState, OldValue: e.State, NewValue: next, Message: message})
	if err != nil {
		return err
	}
	return w.Event(e.BoardID, write.EntityEpic, e.ID, map[string]any{"id": e.Ref, "revision": e.Revision + 1, FieldState: next})
}

func (s *Service) Delete(ctx context.Context, a ticket.Actor, id string) (Epic, error) {
	if a.Principal.AccountID == 0 {
		return Epic{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ticket.ParseEpicRef(id)
	if err != nil {
		return Epic{}, err
	}
	return s.do(ctx, a, func(w *write.W) (Epic, error) {
		e, err := load(w.Context(), w.Queries(), a.Principal.AccountID, key, number)
		if err != nil {
			return Epic{}, err
		}
		if err := can(w.Context(), a.Principal, authz.EditEpic); err != nil {
			return Epic{}, err
		}
		if err := remove(w, e); err != nil {
			return Epic{}, err
		}
		e.Description = ""
		return e, nil
	})
}

func remove(w *write.W, e Epic) error {
	used, err := w.Queries().EpicHasTickets(w.Context(), nullInt(e.ID))
	if err != nil {
		return fmt.Errorf("epic: count the tickets of %s: %w", e.Ref, err)
	}
	if used == 1 {
		reason := fmt.Sprintf("%s has %d tickets; only an epic without tickets can be deleted", e.Ref, e.Progress.Total)
		if e.Progress.Total == 0 {
			reason = e.Ref + " has cleared-out tickets that are not purged yet; delete it after the purge"
		}
		return stateConflict(reason)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  e.BoardID,
		EpicID:   e.ID,
		Action:   ActionDelete,
		OldValue: created{ID: e.Ref, Title: e.Title, Colour: e.Colour, State: e.State},
		Message:  fmt.Sprintf("Deleted epic %s %q", e.Ref, e.Title),
	})
	if err != nil {
		return err
	}
	if err := w.Event(e.BoardID, write.EntityEpic, e.ID, map[string]any{"id": e.Ref, "deleted": true}); err != nil {
		return err
	}
	if err := w.Queries().VoidStoredResponsesAbout(w.Context(), `"`+e.Ref+`"`); err != nil {
		return fmt.Errorf("epic: forget the stored responses about %s: %w", e.Ref, err)
	}
	affected, err := w.Queries().DeleteEpic(w.Context(), e.ID)
	return oneRow(e, affected, err)
}
