package ticket

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	fieldEpicID     = "epic_id"
	epicStateClosed = "closed"
)

type boardEpic struct {
	id          int64
	ref         string
	branch      string
	mergeID     int64
	mergeNumber int64
}

func ParseEpicRef(id string) (string, int64, error) {
	key, digits, ok := strings.Cut(strings.ToUpper(strings.TrimSpace(id)), "-E")
	if ok {
		if key, number, err := ParseRef(key + "-" + digits); err == nil {
			return key, number, nil
		}
	}
	return "", 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldEpic, Reason: fmt.Sprintf("%q is not an epic ID; expected <KEY>-E<number>, e.g. GJ-E3", id)})
}

func CheckSecrets(confirm bool, title, description string) error {
	return checkSecrets(input{title: title, description: description, confirm: confirm})
}

func (s *Service) SetEpic(ctx context.Context, a Actor, id, epic string) (Ticket, error) {
	epic = strings.TrimSpace(epic)
	return s.changeTicket(ctx, a, id, func(e *editor) error {
		for _, action := range []authz.Action{authz.ChangeEpicMembership, authz.EditTicket} {
			if err := authz.Can(e.ctx, e.p, action, e.target); err != nil {
				return err
			}
		}
		return e.setEpic(epic)
	})
}

func (s *Service) CloseWithEpic(w *write.W, p auth.Principal, boardKey string, number int64, epic string) error {
	e, err := openEditor(w, p, boardKey, number)
	if err != nil {
		return err
	}
	if err := authz.Can(e.ctx, e.p, authz.CloseTicket, e.target); err != nil {
		return err
	}
	if err := e.checkMergeBlockers(); err != nil {
		return err
	}
	e.withEpic = true
	return s.saveClose(e, "closed with epic "+epic)
}

func createEpic(ctx context.Context, q *store.Queries, p auth.Principal, b ticketBoard, ref string) (boardEpic, error) {
	if ref == "" {
		return boardEpic{}, nil
	}
	if err := authz.Can(ctx, p, authz.ChangeEpicMembership, authz.Target{Member: true, Triage: b.triage}); err != nil {
		return boardEpic{}, err
	}
	epic, closed, err := findEpic(ctx, q, b, ref)
	if err != nil {
		return boardEpic{}, err
	}
	if closed {
		return boardEpic{}, epicClosed(epic.ref)
	}
	return epic, nil
}

func findEpic(ctx context.Context, q *store.Queries, b ticketBoard, ref string) (epic boardEpic, closed bool, err error) {
	number, err := epicNumber(b.key, ref)
	if err != nil {
		return boardEpic{}, false, err
	}
	row, err := q.GetBoardEpic(ctx, db.GetBoardEpicParams{BoardID: b.id, Number: number})
	if errors.Is(err, sql.ErrNoRows) {
		return boardEpic{}, false, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldEpic, Reason: fmt.Sprintf("board %s has no epic %s", b.key, EpicRef(b.key, number))})
	}
	if err != nil {
		return boardEpic{}, false, fmt.Errorf("ticket: read epic %s: %w", EpicRef(b.key, number), err)
	}
	epic = boardEpic{id: row.ID, ref: EpicRef(b.key, number), branch: row.Branch.String, mergeID: row.MergeTicketID.Int64, mergeNumber: row.MergeTicketNumber.Int64}
	return epic, row.State == epicStateClosed, nil
}

func epicClosed(ref string) error {
	return errs.With(errs.ErrConflict, errs.Details{Field: FieldEpic, Reason: ref + " is closed; reopen it before adding tickets"})
}

func (e *editor) setEpic(ref string) error {
	var next boardEpic
	var closed bool
	var err error
	if ref != "" {
		if next, closed, err = findEpic(e.ctx, e.q, e.board, ref); err != nil {
			return err
		}
	}
	if next.id == e.row.EpicID.Int64 {
		return nil
	}
	if e.row.IsMergeTicket == 1 {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldEpic, Reason: e.ref + " is the merge ticket of its epic and cannot leave it"})
	}
	if closed {
		return epicClosed(next.ref)
	}
	if err := checkJoinMerge(e, next); err != nil {
		return err
	}
	var old boardEpic
	if e.row.EpicID.Valid {
		row, err := e.q.GetTicketEpic(e.ctx, e.row.EpicID.Int64)
		if err != nil {
			return fmt.Errorf("ticket: read the epic of %s: %w", e.ref, err)
		}
		old = boardEpic{id: e.row.EpicID.Int64, ref: EpicRef(e.board.key, row.Number), mergeID: row.MergeTicketID.Int64, mergeNumber: row.MergeTicketNumber.Int64}
	}
	err = e.q.SetTicketEpic(e.ctx, db.SetTicketEpicParams{
		EpicID:    nullInt(next.id),
		UpdatedAt: e.w.Now().UnixMilli(),
		UpdatedBy: nullInt(e.p.AccountID),
		ID:        e.row.ID,
	})
	if err != nil {
		return fmt.Errorf("ticket: set the epic of %s: %w", e.ref, err)
	}
	if e.inheritBaseBranch(next.branch); len(e.changes) > 0 {
		err := e.q.SetTicketBaseBranch(e.ctx, db.SetTicketBaseBranchParams{
			BaseBranch:       sql.NullString{String: e.next.baseBranch, Valid: true},
			BaseBranchSource: e.next.baseBranchSource,
			ID:               e.row.ID,
		})
		if err != nil {
			return fmt.Errorf("ticket: set the base branch of %s: %w", e.ref, err)
		}
	}
	if err := e.recordEpic(old, next); err != nil {
		return err
	}
	if err := leaveMerge(e.w, e.p, e.board, old, e.row.ID, e.ref); err != nil {
		return err
	}
	return joinMerge(e.w, e.p, e.board, next, e.row.ID, e.ref)
}

func (e *editor) recordEpic(old, next boardEpic) error {
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	entry := write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		EpicID:   next.id,
		Action:   ActionEdit,
		Field:    FieldEpic,
		OldValue: optional(old.ref),
		NewValue: optional(next.ref),
	}
	switch {
	case next.id == 0:
		entry.EpicID = old.id
		entry.Message = fmt.Sprintf("Removed %s from %s", e.ref, old.ref)
	case old.id == 0:
		entry.Message = fmt.Sprintf("Added %s to %s", e.ref, next.ref)
	default:
		entry.Message = fmt.Sprintf("Moved %s from %s to %s", e.ref, old.ref, next.ref)
	}
	if err := e.w.Activity(entry); err != nil {
		return err
	}
	for _, c := range e.changes {
		err := e.w.Activity(write.ActivityEntry{BoardID: e.board.id, TicketID: e.row.ID, Action: ActionEdit, Field: c.field, OldValue: c.oldValue, NewValue: c.newValue, Message: c.message})
		if err != nil {
			return err
		}
	}
	for _, epic := range []boardEpic{old, next} {
		if epic.id == 0 {
			continue
		}
		if err := touchEpic(e.w, epic.id); err != nil {
			return err
		}
		change := map[string]any{"id": e.ref, "revision": revision, FieldEpic: optional(next.ref), fieldEpicID: epic.id}
		for _, c := range e.changes {
			change[c.field] = c.newValue
		}
		if err := e.w.Event(e.board.id, write.EntityTicket, e.row.ID, change); err != nil {
			return err
		}
	}
	return nil
}

func (e *editor) event(change map[string]any) error {
	if e.row.EpicID.Valid {
		change[fieldEpicID] = e.row.EpicID.Int64
	}
	return e.w.Event(e.board.id, write.EntityTicket, e.row.ID, change)
}

func touchEpic(w *write.W, epicID int64) error {
	if epicID == 0 {
		return nil
	}
	err := w.Queries().TouchEpic(w.Context(), db.TouchEpicParams{UpdatedAt: w.Now().UnixMilli(), UpdatedBy: nullInt(w.Meta().ActorID), ID: epicID})
	if err != nil {
		return fmt.Errorf("ticket: update epic %d: %w", epicID, err)
	}
	return nil
}
