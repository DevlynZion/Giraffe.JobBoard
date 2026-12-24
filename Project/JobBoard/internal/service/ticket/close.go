package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	ActionClose  = "ticket.close"
	ActionReopen = "ticket.reopen"
)

const (
	FieldClosed      = "closed"
	FieldCloseReason = "close_reason"
)

type Closing struct {
	Reason                string
	ConfirmPossibleSecret bool
}

func (s *Service) Close(ctx context.Context, a Actor, id string, c Closing) (Ticket, error) {
	reason := strings.TrimSpace(c.Reason)
	if reason != "" {
		if err := validate.CloseReason(reason); err != nil {
			return Ticket{}, err
		}
		if err := checkSecretTexts(c.ConfirmPossibleSecret, fieldText{FieldCloseReason, reason}); err != nil {
			return Ticket{}, err
		}
	}
	return s.changeTicket(ctx, a, id, func(e *editor) error {
		if err := authz.Can(e.ctx, e.p, authz.CloseTicket, e.target); err != nil {
			return err
		}
		if e.row.Closed == 1 {
			return errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: e.ref + " is already closed"})
		}
		if err := e.checkMergeBlockers(); err != nil {
			return err
		}
		return s.saveClose(e, reason)
	})
}

func (s *Service) Reopen(ctx context.Context, a Actor, id, to string) (Ticket, error) {
	column := Backlog
	if strings.TrimSpace(to) != "" {
		var err error
		if column, err = parseColumn(to); err != nil {
			return Ticket{}, err
		}
	}
	doneItime := s.instanceTime()
	return s.changeTicket(ctx, a, id, func(e *editor) error {
		if err := e.checkReopen(column); err != nil {
			return err
		}
		var err error
		if e.next.rank, err = e.movedRank(column, &place{Position: Position{Bottom: true}}); err != nil {
			return err
		}
		e.next.column = column
		return e.saveReopen(doneItime)
	})
}

func (s *Service) changeTicket(ctx context.Context, a Actor, id string, change func(*editor) error) (Ticket, error) {
	if a.Principal.AccountID == 0 {
		return Ticket{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return Ticket{}, err
	}
	itime := s.instanceTime().Int64
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		e, err := openEditor(w, a.Principal, key, number)
		if err != nil {
			return write.Result{}, err
		}
		if err := change(e); err != nil {
			return write.Result{}, err
		}
		if err := s.touchClaim(e, itime); err != nil {
			return write.Result{}, err
		}
		t, err := load(e.ctx, e.q, a.Principal.AccountID, key, number)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(t)
		if err != nil {
			return write.Result{}, fmt.Errorf("ticket: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Ticket{}, err
	}
	var t Ticket
	if err := json.Unmarshal(result.Response, &t); err != nil {
		return Ticket{}, fmt.Errorf("ticket: decode result: %w", err)
	}
	return t, nil
}

func (s *Service) saveClose(e *editor, reason string) error {
	column := e.old.column
	if err := s.onLeave(e.w, Leave{BoardID: e.board.id, TicketID: e.row.ID, EpicID: e.row.EpicID.Int64, Ref: e.ref, From: column, To: column, Closed: true}); err != nil {
		return err
	}
	now, by := e.w.Now().UnixMilli(), nullInt(e.p.AccountID)
	affected, err := e.q.CloseTicket(e.ctx, db.CloseTicketParams{
		CloseReason: sql.NullString{String: reason, Valid: reason != ""},
		ClosedAt:    sql.NullInt64{Int64: now, Valid: true},
		ClosedBy:    by,
		UpdatedAt:   now,
		UpdatedBy:   by,
		ID:          e.row.ID,
	})
	if err != nil {
		return fmt.Errorf("ticket: close %s: %w", e.ref, err)
	}
	entry := write.ActivityEntry{Action: ActionClose, Message: "Closed " + e.ref}
	change := map[string]any{FieldClosed: true, FieldCloseReason: reason}
	if reason != "" {
		entry.Field, entry.NewValue = FieldCloseReason, reason
		entry.Message += ": " + reason
	}
	if err := e.recordClosed(affected, entry, change); err != nil || e.withEpic {
		return err
	}
	return e.closeMergedEpic()
}

func (e *editor) checkReopen(to Column) error {
	if err := authz.Can(e.ctx, e.p, authz.MoveTicket, e.target); err != nil {
		return err
	}
	if e.row.Closed == 0 {
		return errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: e.ref + " is not closed"})
	}
	switch to {
	case Ready:
		return authz.Can(e.ctx, e.p, authz.ApproveIntoReady, e.target)
	case InProgress:
		return errUseClaim
	case Done:
		if err := e.checkMergeBlockers(); err != nil {
			return err
		}
		if e.old.column == Review {
			return e.checkReviewApproval()
		}
	}
	return nil
}

func (e *editor) checkReviewApproval() error {
	target, err := e.reviewTarget()
	if err != nil {
		return err
	}
	if err := authz.Can(e.ctx, e.p, authz.ApproveReview, target); err != nil {
		return err
	}
	if target.ReviewModel == authz.ReviewMixed && e.p.Kind != auth.KindHuman {
		return errs.With(errs.ErrForbidden, errs.Details{Field: FieldTo, Reason: "this board's review model is mixed: record your approval with approve; the ticket then waits in Review until a human approves it"})
	}
	return nil
}

func (e *editor) saveReopen(doneItime sql.NullInt64) error {
	to := e.next.column
	now, by := e.w.Now().UnixMilli(), nullInt(e.p.AccountID)
	params := db.ReopenTicketParams{
		Stage:           string(to),
		TicketRank:      e.next.rank,
		ApprovedAt:      e.row.ApprovedAt,
		ApprovedBy:      e.row.ApprovedBy,
		ReviewEnteredAt: e.row.ReviewEnteredAt,
		UpdatedAt:       now,
		UpdatedBy:       by,
		ID:              e.row.ID,
	}
	switch to {
	case Ready:
		params.ApprovedAt, params.ApprovedBy = sql.NullInt64{Int64: now, Valid: true}, by
	case Review:
		params.ReviewEnteredAt = nullInt(now)
	case Done:
		params.DoneAt, params.DoneItime = sql.NullInt64{Int64: now, Valid: true}, doneItime
	}
	affected, err := e.q.ReopenTicket(e.ctx, params)
	if err != nil {
		return fmt.Errorf("ticket: reopen %s: %w", e.ref, err)
	}
	entry := write.ActivityEntry{
		Action:   ActionReopen,
		Field:    FieldColumn,
		OldValue: e.old.column,
		NewValue: to,
		Message:  fmt.Sprintf("Reopened %s in %s", e.ref, columnName(to)),
	}
	return e.recordClosed(affected, entry, map[string]any{FieldClosed: false, FieldColumn: to, FieldRank: e.next.rank})
}

func (e *editor) recordClosed(affected int64, entry write.ActivityEntry, change map[string]any) error {
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, e.ref)
	}
	if err := OnStageChange(e.w, e.row.ID, e.old.column, e.next.column, true); err != nil {
		return err
	}
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	entry.BoardID, entry.TicketID = e.board.id, e.row.ID
	if err := e.w.Activity(entry); err != nil {
		return err
	}
	change["id"], change["revision"] = e.ref, revision
	return e.event(change)
}
