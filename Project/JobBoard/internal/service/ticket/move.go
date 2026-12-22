package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/rank"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	FieldTo       = "to"
	FieldPosition = "position"
	FieldRank     = "rank"
)

var (
	errMoveTo   = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldTo, Reason: "must be backlog, ready, in_progress, review or done"})
	errPosition = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPosition, Reason: "must name exactly one of before, after, top or bottom"})
	errUseClaim = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldTo, Reason: "a ticket enters In Progress only with a claim; use claim"})
)

type Position struct {
	Before string
	After  string
	Top    bool
	Bottom bool
}

type Leave struct {
	BoardID       int64
	TicketID      int64
	EpicID        int64
	Ref           string
	From          Column
	To            Column
	Closed        bool
	SentBack      bool
	Itime         int64
	AgentApproved bool
}

type LeaveHook func(w *write.W, l Leave) error

type place struct {
	Position
	key    string
	number int64
}

func (s *Service) OnLeave(hook LeaveHook) {
	s.leaveHooks = append(s.leaveHooks, hook)
}

func (s *Service) onLeave(w *write.W, l Leave) error {
	for _, hook := range s.leaveHooks {
		if err := hook(w, l); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) Move(ctx context.Context, a Actor, id string, to string, position *Position) (Ticket, error) {
	if a.Principal.AccountID == 0 {
		return Ticket{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return Ticket{}, err
	}
	column, err := parseColumn(to)
	if err != nil {
		return Ticket{}, err
	}
	at, err := parsePosition(position)
	if err != nil {
		return Ticket{}, err
	}
	itime := s.instanceTime()
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		e, err := openEditor(w, a.Principal, key, number)
		if err != nil {
			return write.Result{}, err
		}
		if err := e.checkMove(column); err != nil {
			return write.Result{}, err
		}
		if e.next.rank, err = e.movedRank(column, at); err != nil {
			return write.Result{}, err
		}
		e.next.column = column
		if e.next.column != e.old.column || e.next.rank != e.old.rank {
			if err := s.saveMove(e, itime); err != nil {
				return write.Result{}, err
			}
		}
		if err := s.touchClaim(e, itime.Int64); err != nil {
			return write.Result{}, err
		}
		t, err := load(ctx, q, a.Principal.AccountID, key, number)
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

func (s *Service) instanceTime() sql.NullInt64 {
	if s.itime == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: s.itime(), Valid: true}
}

func parseColumn(s string) (Column, error) {
	switch c := Column(strings.ToLower(strings.TrimSpace(s))); c {
	case Backlog, Ready, InProgress, Review, Done:
		return c, nil
	}
	return "", errMoveTo
}

func parsePosition(p *Position) (*place, error) {
	if p == nil {
		return nil, nil
	}
	named := 0
	for _, set := range []bool{p.Before != "", p.After != "", p.Top, p.Bottom} {
		if set {
			named++
		}
	}
	if named != 1 {
		return nil, errPosition
	}
	at := &place{Position: *p}
	if p.Top || p.Bottom {
		return at, nil
	}
	key, number, err := ParseRef(p.Before + p.After)
	if err != nil {
		d, _ := errs.DetailsOf(err)
		return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPosition, Reason: d.Reason})
	}
	at.key, at.number = key, number
	return at, nil
}

func (e *editor) checkMove(to Column) error {
	if err := authz.Can(e.ctx, e.p, authz.MoveTicket, e.target); err != nil {
		return err
	}
	if e.row.Closed == 1 {
		return errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: fmt.Sprintf("%s is closed; reopen it instead of moving it", e.ref)})
	}
	if h := e.target.Hold; to != Done && e.p.Kind == auth.KindAgent && h.ReviewerID == e.p.AccountID && h.HolderID != e.p.AccountID {
		return errs.With(errs.ErrForbidden, errs.Details{Field: FieldTo, Holder: h.HolderName, Reason: "a reviewer finishes the review of " + e.ref + " with approve or request changes, not with a move"})
	}
	if to == e.old.column {
		return nil
	}
	switch to {
	case Ready:
		return authz.Can(e.ctx, e.p, authz.ApproveIntoReady, e.target)
	case InProgress:
		return errUseClaim
	case Done:
		if e.old.column == Review {
			return e.checkReviewApproval()
		}
	}
	return nil
}

func ReviewModel(ctx context.Context, q *store.Queries, boardID int64) (authz.ReviewModel, error) {
	v, err := settings.Resolve(ctx, q, boardID, settings.ReviewModel)
	if err != nil {
		return "", err
	}
	model, ok := v.(string)
	if !ok {
		return "", fmt.Errorf("ticket: setting %s holds %T, not text", settings.ReviewModel, v)
	}
	return authz.ReviewModel(model), nil
}

func (e *editor) reviewTarget() (authz.Target, error) {
	model, err := ReviewModel(e.ctx, e.q, e.board.id)
	if err != nil {
		return authz.Target{}, err
	}
	target := e.target
	target.ReviewModel = model
	target.AuthorID = e.row.AuthorID.Int64
	return target, nil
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

func (e *editor) movedRank(to Column, at *place) (string, error) {
	if at == nil {
		if to == e.old.column {
			return e.old.rank, nil
		}
		at = &place{Position: Position{Bottom: true}}
	}
	lower, upper, err := e.gap(to, at)
	if err != nil {
		return "", err
	}
	if to == e.old.column && lower < e.old.rank && (upper == "" || e.old.rank < upper) {
		return e.old.rank, nil
	}
	position, err := rank.Between(lower, upper)
	if err != nil {
		return "", fmt.Errorf("ticket: rank %s between %q and %q: %w", e.ref, lower, upper, err)
	}
	return position, nil
}

func (e *editor) gap(to Column, at *place) (lower, upper string, err error) {
	stage := string(to)
	switch {
	case at.Top:
		upper, err = e.q.NextTicketRank(e.ctx, db.NextTicketRankParams{BoardID: e.board.id, Stage: stage, MovingID: e.row.ID})
	case at.Bottom:
		lower, err = e.q.LastOtherTicketRank(e.ctx, db.LastOtherTicketRankParams{BoardID: e.board.id, Stage: stage, MovingID: e.row.ID})
	default:
		anchor, anchorErr := e.anchorRank(to, at)
		if anchorErr != nil {
			return "", "", anchorErr
		}
		if at.Before != "" {
			upper = anchor
			lower, err = e.q.PreviousTicketRank(e.ctx, db.PreviousTicketRankParams{BoardID: e.board.id, Stage: stage, MovingID: e.row.ID, TicketRank: anchor})
		} else {
			lower = anchor
			upper, err = e.q.NextTicketRank(e.ctx, db.NextTicketRankParams{BoardID: e.board.id, Stage: stage, MovingID: e.row.ID, TicketRank: anchor})
		}
	}
	if err != nil {
		return "", "", fmt.Errorf("ticket: read ranks around %s: %w", e.ref, err)
	}
	return lower, upper, nil
}

func (e *editor) anchorRank(to Column, at *place) (string, error) {
	ref := Ref(at.key, at.number)
	if ref == e.ref {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPosition, Reason: "a ticket cannot be placed before or after itself"})
	}
	missing := errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPosition, Reason: fmt.Sprintf("%s is not an open ticket in %s on board %s", ref, columnName(to), e.board.key)})
	if at.key != e.board.key {
		return "", missing
	}
	anchor, err := e.q.GetTicketAtPosition(e.ctx, db.GetTicketAtPositionParams{BoardID: e.board.id, TicketNumber: at.number, Stage: string(to)})
	if errors.Is(err, sql.ErrNoRows) {
		return "", missing
	}
	if err != nil {
		return "", fmt.Errorf("ticket: read %s: %w", ref, err)
	}
	return anchor.Rank, nil
}

func (s *Service) saveMove(e *editor, doneItime sql.NullInt64) error {
	from, to := e.old.column, e.next.column
	now := e.w.Now().UnixMilli()
	by := nullInt(e.p.AccountID)
	params := db.MoveTicketParams{
		Stage:           string(to),
		TicketRank:      e.next.rank,
		ApprovedAt:      e.row.ApprovedAt,
		ApprovedBy:      e.row.ApprovedBy,
		AgentApprovedAt: e.row.AgentApprovedAt,
		AgentApprovedBy: e.row.AgentApprovedBy,
		AuthorID:        e.row.AuthorID,
		ReviewEnteredAt: e.row.ReviewEnteredAt,
		DoneAt:          e.row.DoneAt,
		DoneItime:       e.row.DoneItime,
		UpdatedAt:       now,
		UpdatedBy:       by,
		ID:              e.row.ID,
	}
	if from != to {
		if to == Done {
			if err := e.checkMergeBlockers(); err != nil {
				return err
			}
		}
		if err := s.onLeave(e.w, Leave{BoardID: e.board.id, TicketID: e.row.ID, EpicID: e.row.EpicID.Int64, Ref: e.ref, From: from, To: to}); err != nil {
			return err
		}
		params.DoneAt, params.DoneItime = sql.NullInt64{}, sql.NullInt64{}
		if from == Review {
			params.AgentApprovedAt, params.AgentApprovedBy = sql.NullInt64{}, sql.NullInt64{}
		}
		switch to {
		case Ready:
			err := authz.Can(e.ctx, e.p, authz.ApproveIntoReady, e.target)
			if err == nil {
				params.ApprovedAt, params.ApprovedBy = sql.NullInt64{Int64: now, Valid: true}, by
			} else if !errors.Is(err, errs.ErrForbidden) {
				return err
			}
		case Review:
			params.ReviewEnteredAt = nullInt(now)
			if h := e.target.Hold; h.Kind == authz.HoldClaim {
				params.AuthorID = nullInt(h.HolderID)
			}
		case Done:
			params.DoneAt, params.DoneItime = sql.NullInt64{Int64: now, Valid: true}, doneItime
		}
	}
	affected, err := e.q.MoveTicket(e.ctx, params)
	if err != nil {
		return fmt.Errorf("ticket: move %s: %w", e.ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errEditMoved, e.ref)
	}
	if err := OnStageChange(e.w, e.row.ID, from, to, false); err != nil {
		return err
	}
	return e.recordMove()
}

func (e *editor) recordMove() error {
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	entry := write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   ActionMove,
		Field:    FieldRank,
		OldValue: e.old.rank,
		NewValue: e.next.rank,
		Message:  fmt.Sprintf("Reordered %s in %s", e.ref, columnName(e.next.column)),
	}
	event := map[string]any{"id": e.ref, "revision": revision, FieldRank: e.next.rank}
	if e.next.column != e.old.column {
		entry.Field, entry.OldValue, entry.NewValue = FieldColumn, e.old.column, e.next.column
		entry.Message = fmt.Sprintf("Moved %s from %s to %s", e.ref, columnName(e.old.column), columnName(e.next.column))
		event[FieldColumn] = e.next.column
	}
	if err := e.w.Activity(entry); err != nil {
		return err
	}
	return e.event(event)
}
