package ticket

import (
	"database/sql"
	"errors"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const FieldAttention = "attention"

type Opened struct {
	service *Service
	editor  *editor
}

func (s *Service) Open(w *write.W, p auth.Principal, id string) (*Opened, error) {
	key, number, err := ParseRef(id)
	if err != nil {
		return nil, err
	}
	e, err := openEditor(w, p, key, number)
	if err != nil {
		return nil, err
	}
	return &Opened{service: s, editor: e}, nil
}

func (o *Opened) Load() (Ticket, error) {
	e := o.editor
	return load(e.ctx, e.q, e.p.AccountID, e.board.key, e.row.Number)
}

func (o *Opened) Can(action authz.Action) error {
	return authz.Can(o.editor.ctx, o.editor.p, action, o.editor.target)
}

func (o *Opened) StartWork(branch string) error {
	e := o.editor
	position, err := e.movedRank(InProgress, nil)
	if err != nil {
		return err
	}
	e.next.column, e.next.rank = InProgress, position
	if e.next.branch == "" {
		e.next.branch = branch
	}
	err = o.service.onLeave(e.w, Leave{BoardID: e.board.id, TicketID: e.row.ID, Ref: e.ref, From: e.old.column, To: InProgress})
	if err != nil {
		return err
	}
	affected, err := e.q.StartTicketWork(e.ctx, db.StartTicketWorkParams{
		TicketRank: e.next.rank,
		Branch:     sql.NullString{String: e.next.branch, Valid: e.next.branch != ""},
		UpdatedAt:  e.w.Now().UnixMilli(),
		UpdatedBy:  nullInt(e.p.AccountID),
		ID:         e.row.ID,
		Revision:   e.row.Revision,
	})
	if err != nil {
		return fmt.Errorf("ticket: start work on %s: %w", e.ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, e.ref)
	}
	return e.recordStart()
}

func (e *editor) recordStart() error {
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	event := map[string]any{"id": e.ref, "revision": revision, FieldColumn: e.next.column, FieldRank: e.next.rank}
	if e.row.Attention == 1 {
		event[FieldAttention] = false
	}
	if e.next.branch != e.old.branch {
		event[FieldBranch] = e.next.branch
		err := e.w.Activity(write.ActivityEntry{
			BoardID:  e.board.id,
			TicketID: e.row.ID,
			Action:   ActionEdit,
			Field:    FieldBranch,
			OldValue: optional(e.old.branch),
			NewValue: e.next.branch,
			Message:  fmt.Sprintf("Set the branch of %s to %s", e.ref, e.next.branch),
		})
		if err != nil {
			return err
		}
	}
	return e.w.Event(e.board.id, write.EntityTicket, e.row.ID, event)
}

func (o *Opened) StopWork(to Column, itime int64) error {
	e := o.editor
	if e.old.column != InProgress || e.row.Closed == 1 {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldColumn, Reason: fmt.Sprintf("%s is not in In Progress, so its claim cannot be released; move it instead", e.ref)})
	}
	if to == InProgress || to == Review {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldTo, Reason: "a released ticket goes to ready, backlog or done"})
	}
	if to == Ready && !e.row.ApprovedAt.Valid {
		err := o.Can(authz.ApproveIntoReady)
		if errors.Is(err, errs.ErrForbidden) {
			return errs.With(errs.ErrForbidden, errs.Details{Field: FieldTo, Reason: fmt.Sprintf("%s was changed since it was approved, so only a human or an agent that may approve tickets can release it to ready; release it to backlog instead", e.ref)})
		}
		if err != nil {
			return err
		}
	}
	position, err := e.movedRank(to, nil)
	if err != nil {
		return err
	}
	e.next.column, e.next.rank = to, position
	return o.service.saveMove(e, sql.NullInt64{Int64: itime, Valid: true})
}
