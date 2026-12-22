package ticket

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	FieldBlocker   = "blocker"
	FieldBlockedBy = "blocked_by"
)

func (s *Service) AddDependency(ctx context.Context, a Actor, id, blocker string) (Ticket, error) {
	return s.changeDependency(ctx, a, id, blocker, (*editor).addDependency)
}

func (s *Service) RemoveDependency(ctx context.Context, a Actor, id, blocker string) (Ticket, error) {
	return s.changeDependency(ctx, a, id, blocker, (*editor).removeDependency)
}

func OnStageChange(w *write.W, ticketID int64, from, to Column, closedChange bool) error {
	if !closedChange && (from == to || from != Done && to != Done) {
		return nil
	}
	return recountBlockers(w, ticketID)
}

func recountBlockers(w *write.W, ticketID int64) error {
	if err := w.Queries().RecountUnfinishedBlockers(w.Context(), ticketID); err != nil {
		return fmt.Errorf("ticket: recount the unfinished blockers around ticket %d: %w", ticketID, err)
	}
	return nil
}

func (s *Service) changeDependency(ctx context.Context, a Actor, id, blocker string, change func(*editor, string, int64) error) (Ticket, error) {
	key, number, err := ParseRef(blocker)
	if err != nil {
		d, _ := errs.DetailsOf(err)
		return Ticket{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldBlocker, Reason: d.Reason})
	}
	return s.changeTicket(ctx, a, id, func(e *editor) error {
		if err := authz.Can(e.ctx, e.p, authz.ChangeDependencies, e.target); err != nil {
			return err
		}
		return change(e, key, number)
	})
}

func (e *editor) addDependency(key string, number int64) error {
	ref := Ref(key, number)
	if ref == e.ref {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldBlocker, Reason: "a ticket cannot be blocked by itself"})
	}
	if key != e.board.key {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldBlocker, Reason: fmt.Sprintf("%s is not on board %s; a ticket can be blocked only by tickets on its own board", ref, e.board.key)})
	}
	_, err := e.q.GetTicketBlocker(e.ctx, db.GetTicketBlockerParams{TicketID: e.row.ID, BlockerNumber: number})
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("ticket: read blocker %s of %s: %w", ref, e.ref, err)
	}
	blocker, err := memberTicket(e.ctx, e.q, e.p.AccountID, key, number)
	if errors.Is(err, errs.ErrNotFound) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldBlocker, Reason: "no such ticket " + ref})
	}
	if err != nil {
		return err
	}
	cycle, err := e.q.DependsOn(e.ctx, db.DependsOnParams{TicketID: blocker.ID, UpstreamID: e.row.ID})
	if err != nil {
		return fmt.Errorf("ticket: check %s for a dependency cycle: %w", ref, err)
	}
	if cycle == 1 {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldBlocker, Reason: fmt.Sprintf("%s is itself blocked by %s, directly or through other tickets, so this would make a cycle", ref, e.ref)})
	}
	err = e.q.InsertDependency(e.ctx, db.InsertDependencyParams{
		TicketID:  e.row.ID,
		BlockerID: blocker.ID,
		BoardID:   e.board.id,
		CreatedAt: e.w.Now().UnixMilli(),
		CreatedBy: nullInt(e.p.AccountID),
	})
	if err != nil {
		return fmt.Errorf("ticket: add blocker %s to %s: %w", ref, e.ref, err)
	}
	return e.recordDependency(nil, ref, fmt.Sprintf("Marked %s as blocked by %s", e.ref, ref))
}

func (e *editor) removeDependency(key string, number int64) error {
	if e.old.column == Ready && e.row.Closed == 0 {
		if err := authz.Can(e.ctx, e.p, authz.ApproveIntoReady, e.target); err != nil {
			return err
		}
	}
	ref := Ref(key, number)
	missing := errs.With(errs.ErrNotFound, errs.Details{Field: FieldBlocker, Reason: fmt.Sprintf("%s is not blocked by %s", e.ref, ref)})
	if key != e.board.key {
		return missing
	}
	blocker, err := e.q.GetTicketBlocker(e.ctx, db.GetTicketBlockerParams{TicketID: e.row.ID, BlockerNumber: number})
	if errors.Is(err, sql.ErrNoRows) {
		return missing
	}
	if err != nil {
		return fmt.Errorf("ticket: read blocker %s of %s: %w", ref, e.ref, err)
	}
	if blocker.Automatic == 1 {
		return errs.With(errs.ErrForbidden, errs.Details{Field: FieldBlocker, Reason: fmt.Sprintf("the epic keeps %s blocked by %s automatically; this dependency cannot be removed by hand", e.ref, ref)})
	}
	err = e.q.DeleteDependency(e.ctx, db.DeleteDependencyParams{TicketID: e.row.ID, BlockerID: blocker.BlockerID})
	if err != nil {
		return fmt.Errorf("ticket: remove blocker %s from %s: %w", ref, e.ref, err)
	}
	return e.recordDependency(ref, nil, fmt.Sprintf("Removed the blocker %s from %s", ref, e.ref))
}

func (e *editor) recordDependency(oldValue, newValue any, message string) error {
	if err := recountBlockers(e.w, e.row.ID); err != nil {
		return err
	}
	blockers, err := e.q.ListTicketBlockers(e.ctx, e.row.ID)
	if err != nil {
		return fmt.Errorf("ticket: list blockers of %s: %w", e.ref, err)
	}
	refs := make([]string, len(blockers))
	for i, b := range blockers {
		refs[i] = Ref(e.board.key, b.Number)
	}
	return e.recordItem(FieldBlockedBy, oldValue, newValue, message, refs)
}
