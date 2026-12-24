package ticket

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionRequestChanges = "review.request_changes"
	ActionAgentApprove   = "review.approve"
)

const (
	FieldAgentApprovedBy = "agent_approved_by"
	FieldAgentApprovedAt = "agent_approved_at"
)

func CheckComment(text CommentText) error {
	return checkCommentBody(text.Body)
}

func (o *Opened) HandOver(itime int64) error {
	return o.moveTo(Review, itime)
}

func (o *Opened) Approve(itime int64) error {
	if err := o.checkInReview("approve"); err != nil {
		return err
	}
	target, err := o.editor.reviewTarget()
	if err != nil {
		return err
	}
	if target.ReviewModel == authz.ReviewMixed && o.editor.p.Kind == auth.KindAgent {
		return o.recordAgentApproval(target)
	}
	if err := o.Can(authz.MoveTicket); err != nil {
		return err
	}
	if err := authz.Can(o.editor.ctx, o.editor.p, authz.ApproveReview, target); err != nil {
		return err
	}
	return o.moveTo(Done, itime)
}

func (o *Opened) recordAgentApproval(target authz.Target) error {
	e := o.editor
	if err := authz.Can(e.ctx, e.p, authz.ApproveReview, target); err != nil {
		return err
	}
	if err := e.checkMergeBlockers(); err != nil {
		return err
	}
	err := o.service.onLeave(e.w, Leave{BoardID: e.board.id, TicketID: e.row.ID, EpicID: e.row.EpicID.Int64, Ref: e.ref, From: Review, To: Review, AgentApproved: true})
	if err != nil {
		return err
	}
	now, by := e.w.Now(), nullInt(e.p.AccountID)
	affected, err := e.q.RecordAgentApproval(e.ctx, db.RecordAgentApprovalParams{
		AgentApprovedAt: nullInt(now.UnixMilli()),
		AgentApprovedBy: by,
		UpdatedAt:       now.UnixMilli(),
		UpdatedBy:       by,
		ID:              e.row.ID,
	})
	if err != nil {
		return fmt.Errorf("ticket: record the approval of %s: %w", e.ref, err)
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
		Action:   ActionAgentApprove,
		Field:    FieldAgentApprovedBy,
		NewValue: e.p.Name,
		Message:  fmt.Sprintf("%s approved %s, which waits in Review for a human", e.p.Name, e.ref),
	})
	if err != nil {
		return err
	}
	return e.event(map[string]any{
		"id":                 e.ref,
		"revision":           revision,
		FieldAgentApprovedBy: e.p.Name,
		FieldAgentApprovedAt: now.UTC().Format(time.RFC3339Nano),
	})
}

func (o *Opened) CanRequestChanges() error {
	if err := o.checkInReview("request changes on"); err != nil {
		return err
	}
	e := o.editor
	target, err := e.reviewTarget()
	if err != nil {
		return err
	}
	return authz.Can(e.ctx, e.p, authz.RequestChanges, target)
}

func (o *Opened) AddComment(text CommentText) error {
	_, err := o.editor.addComment(text)
	return err
}

func (o *Opened) ReturnForChanges(itime int64) error {
	return o.sendBack(InProgress, "", itime)
}

func (o *Opened) ReturnWithoutAuthor(reason string, itime int64) error {
	return o.sendBack(Ready, reason, itime)
}

func (o *Opened) checkInReview(what string) error {
	e := o.editor
	if e.row.Closed == 1 {
		return errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: fmt.Sprintf("%s is closed; you cannot %s it", e.ref, what)})
	}
	if e.old.column != Review {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldColumn, Reason: fmt.Sprintf("%s is in %s; you can %s only a ticket in review", e.ref, e.old.column, what)})
	}
	return nil
}

func (o *Opened) moveTo(to Column, itime int64) error {
	e := o.editor
	if err := e.checkMove(to); err != nil {
		return err
	}
	position, err := e.movedRank(to, nil)
	if err != nil {
		return err
	}
	e.next.column, e.next.rank = to, position
	return o.service.saveMove(e, sql.NullInt64{Int64: itime, Valid: true})
}

func (o *Opened) sendBack(to Column, attention string, itime int64) error {
	e := o.editor
	now, by := e.w.Now().UnixMilli(), nullInt(e.p.AccountID)
	params := db.SendTicketBackParams{
		Attention:       e.row.Attention,
		AttentionReason: e.row.AttentionReason,
		ApprovedAt:      e.row.ApprovedAt,
		ApprovedBy:      e.row.ApprovedBy,
		UpdatedAt:       now,
		UpdatedBy:       by,
		ID:              e.row.ID,
	}
	if attention != "" {
		params.Attention, params.AttentionReason = 1, sql.NullString{String: attention, Valid: true}
	}
	if to == Ready {
		err := o.Can(authz.ApproveIntoReady)
		switch {
		case err == nil:
			params.ApprovedAt, params.ApprovedBy = nullInt(now), by
		case !errors.Is(err, errs.ErrForbidden):
			return err
		case !e.row.ApprovedAt.Valid:
			to = Backlog
		}
	}
	position, err := e.movedRank(to, nil)
	if err != nil {
		return err
	}
	e.next.column, e.next.rank = to, position
	params.Stage, params.TicketRank = string(to), position
	err = o.service.onLeave(e.w, Leave{BoardID: e.board.id, TicketID: e.row.ID, EpicID: e.row.EpicID.Int64, Ref: e.ref, From: Review, To: to, SentBack: true, Itime: itime})
	if err != nil {
		return err
	}
	affected, err := e.q.SendTicketBack(e.ctx, params)
	if err != nil {
		return fmt.Errorf("ticket: send %s back: %w", e.ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, e.ref)
	}
	if err := OnStageChange(e.w, e.row.ID, Review, to, false); err != nil {
		return err
	}
	return e.recordSentBack(attention)
}

func (e *editor) recordSentBack(attention string) error {
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	to := e.next.column
	message := fmt.Sprintf("%s requested changes on %s, which went back to %s", e.p.Name, e.ref, columnName(to))
	event := map[string]any{"id": e.ref, "revision": revision, FieldColumn: to, FieldRank: e.next.rank}
	if attention != "" {
		message += ": " + attention
		event[FieldAttention], event[FieldAttentionReason] = true, attention
	}
	err = e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   ActionRequestChanges,
		Field:    FieldColumn,
		OldValue: Review,
		NewValue: to,
		Message:  message,
	})
	if err != nil {
		return err
	}
	return e.event(event)
}
