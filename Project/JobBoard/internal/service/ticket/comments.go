package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	ActionCommentAdd    = "comment.add"
	ActionCommentEdit   = "comment.edit"
	ActionCommentRemove = "comment.remove"
)

const FieldComment = "comment"

var errCommentEmpty = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldComment, Reason: "must not be empty"})

type Comment struct {
	ID        int64
	Ticket    string
	Author    string
	Body      string
	Revision  int64
	CreatedAt time.Time
	EditedAt  time.Time
	RemovedAt time.Time
	RemovedBy string

	RedactedAt      time.Time
	RedactedBy      string
	RedactionReason string
}

type CommentPage struct {
	Comments   []Comment
	NextCursor string
}

type CommentText struct {
	Body                  string
	ConfirmPossibleSecret bool
}

type ClaimToucher interface {
	Touch(w *write.W, ticketID, accountID, itime int64) error
}

type commentValue struct {
	ID   int64         `json:"id"`
	Body write.BlobRef `json:"body"`
}

func (s *Service) TouchClaims(c ClaimToucher) {
	s.claims = c
}

func (s *Service) AddComment(ctx context.Context, a Actor, id string, text CommentText) (Comment, error) {
	key, number, err := ParseRef(id)
	if err != nil {
		return Comment{}, err
	}
	if err := checkCommentBody(text.Body); err != nil {
		return Comment{}, err
	}
	open := func(w *write.W) (*editor, error) {
		return openEditor(w, a.Principal, key, number)
	}
	return s.changeComment(ctx, a, open, func(e *editor) (int64, error) {
		return e.addComment(text)
	})
}

func (s *Service) EditComment(ctx context.Context, a Actor, id int64, text CommentText, baseRevision int64) (Comment, error) {
	if err := checkCommentBody(text.Body); err != nil {
		return Comment{}, err
	}
	return s.changeComment(ctx, a, commentTicket(a, id), func(e *editor) (int64, error) {
		return id, e.editComment(id, text, baseRevision)
	})
}

func (s *Service) RemoveComment(ctx context.Context, a Actor, id int64) (Comment, error) {
	return s.changeComment(ctx, a, commentTicket(a, id), func(e *editor) (int64, error) {
		return id, e.removeComment(id)
	})
}

func (s *Service) ListComments(ctx context.Context, accountID int64, id string, page Page) (CommentPage, error) {
	if accountID == 0 {
		return CommentPage{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return CommentPage{}, err
	}
	limit, err := page.RowLimit()
	if err != nil {
		return CommentPage{}, err
	}
	after, err := page.after(pageKey{})
	if err != nil {
		return CommentPage{}, err
	}
	var out CommentPage
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		row, err := memberTicket(ctx, q, accountID, key, number)
		if err != nil {
			return err
		}
		if out, err = listComments(ctx, q, row.ID, Ref(key, number), limit, after); err != nil {
			return fmt.Errorf("ticket: read %s: %w", Ref(key, number), err)
		}
		return nil
	})
	return out, err
}

func listComments(ctx context.Context, q *store.Queries, ticketID int64, ref string, limit int, after pageKey) (CommentPage, error) {
	rows, err := q.ListTicketComments(ctx, db.ListTicketCommentsParams{
		TicketID:       ticketID,
		AfterCreatedAt: after.at,
		AfterID:        after.id,
		MaxRows:        int64(limit) + 1,
	})
	if err != nil {
		return CommentPage{}, fmt.Errorf("comments: %w", err)
	}
	var out CommentPage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		out.NextCursor = pageKey{at: last.CreatedAt, id: last.ID}.cursor()
	}
	out.Comments = make([]Comment, 0, len(rows))
	for _, row := range rows {
		out.Comments = append(out.Comments, commentOf(ref, db.GetCommentRow(row)))
	}
	return out, nil
}

func commentOf(ref string, row db.GetCommentRow) Comment {
	return Comment{
		ID:        row.ID,
		Ticket:    ref,
		Author:    row.Author,
		Body:      row.Body,
		Revision:  row.Revision,
		CreatedAt: millis(row.CreatedAt),
		EditedAt:  optionalTime(row.EditedAt),
		RemovedAt: optionalTime(row.RemovedAt),
		RemovedBy: row.RemovedByName.String,

		RedactedAt:      optionalTime(row.RedactedAt),
		RedactedBy:      row.RedactedByName.String,
		RedactionReason: row.RedactionReason.String,
	}
}

func checkCommentBody(body string) error {
	if err := validate.Comment(body); err != nil {
		return err
	}
	if strings.TrimSpace(body) == "" {
		return errCommentEmpty
	}
	return nil
}

func noComment(id int64) error {
	return errs.With(errs.ErrNotFound, errs.Details{Field: FieldComment, Reason: fmt.Sprintf("no such comment %d", id)})
}

func commentTicket(a Actor, id int64) func(*write.W) (*editor, error) {
	return func(w *write.W) (*editor, error) {
		t, err := w.Queries().GetMemberCommentTicket(w.Context(), db.GetMemberCommentTicketParams{ID: id, AccountID: a.Principal.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, noComment(id)
		}
		if err != nil {
			return nil, fmt.Errorf("ticket: read comment %d: %w", id, err)
		}
		return openEditor(w, a.Principal, t.BoardKey, t.Number)
	}
}

func (s *Service) changeComment(ctx context.Context, a Actor, open func(*write.W) (*editor, error), change func(*editor) (int64, error)) (Comment, error) {
	if a.Principal.AccountID == 0 {
		return Comment{}, errs.ErrIdentityNotResolved
	}
	itime := s.instanceTime().Int64
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		e, err := open(w)
		if err != nil {
			return write.Result{}, err
		}
		if err := authz.Can(e.ctx, a.Principal, authz.Comment, e.target); err != nil {
			return write.Result{}, err
		}
		id, err := change(e)
		if err != nil {
			return write.Result{}, err
		}
		if err := s.touchClaim(e, itime); err != nil {
			return write.Result{}, err
		}
		row, err := e.comment(id)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(commentOf(e.ref, row))
		if err != nil {
			return write.Result{}, fmt.Errorf("ticket: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Comment{}, err
	}
	var c Comment
	if err := json.Unmarshal(result.Response, &c); err != nil {
		return Comment{}, fmt.Errorf("ticket: decode result: %w", err)
	}
	return c, nil
}

func (s *Service) touchClaim(e *editor, itime int64) error {
	h := e.target.Hold
	holds := h.Kind == authz.HoldClaim && h.HolderID == e.p.AccountID
	if s.claims == nil || !holds && h.ReviewerID != e.p.AccountID {
		return nil
	}
	if err := s.claims.Touch(e.w, e.row.ID, e.p.AccountID, itime); err != nil {
		return fmt.Errorf("ticket: touch the claim of %s: %w", e.ref, err)
	}
	return nil
}

func (e *editor) comment(id int64) (db.GetCommentRow, error) {
	row, err := e.q.GetComment(e.ctx, id)
	if err != nil {
		return db.GetCommentRow{}, fmt.Errorf("ticket: read comment %d of %s: %w", id, e.ref, err)
	}
	return row, nil
}

func (e *editor) addComment(text CommentText) (int64, error) {
	hash, err := e.commentBlob(text)
	if err != nil {
		return 0, err
	}
	id, err := e.q.InsertComment(e.ctx, db.InsertCommentParams{
		TicketID:  e.row.ID,
		AccountID: e.p.AccountID,
		BodyBlob:  hash,
		CreatedAt: e.w.Now().UnixMilli(),
	})
	if err != nil {
		return 0, fmt.Errorf("ticket: add a comment to %s: %w", e.ref, err)
	}
	value := commentValue{ID: id, Body: write.Blob(hash)}
	return id, e.recordComment(id, ActionCommentAdd, nil, value, fmt.Sprintf("Added comment %d to %s", id, e.ref), map[string]any{
		"author":   e.p.Name,
		"body":     value.Body,
		"revision": 1,
	})
}

func (e *editor) editComment(id int64, text CommentText, base int64) error {
	c, err := e.comment(id)
	if err != nil {
		return err
	}
	if c.AccountID != e.p.AccountID {
		return errs.With(errs.ErrForbidden, errs.Details{Field: FieldComment, Reason: fmt.Sprintf("only its author, %s, may edit comment %d", c.Author, id)})
	}
	if c.RemovedAt.Valid || c.RedactedAt.Valid {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldComment, Reason: fmt.Sprintf("comment %d was removed or redacted and can no longer be edited", id)})
	}
	if base != c.Revision {
		reason := fmt.Sprintf("comment %d is at revision %d, but the edit is based on revision %d; read the comment again and reapply the change", id, c.Revision, base)
		if base == 0 {
			reason = fmt.Sprintf("a comment edit must name the comment's current revision; comment %d is at revision %d", id, c.Revision)
		}
		return errs.With(errs.ErrConflict, errs.Details{Field: "revision", Reason: reason, Revision: c.Revision})
	}
	if text.Body == c.Body {
		return nil
	}
	hash, err := e.commentBlob(text)
	if err != nil {
		return err
	}
	err = e.q.UpdateCommentBody(e.ctx, db.UpdateCommentBodyParams{BodyBlob: hash, EditedAt: nullInt(e.w.Now().UnixMilli()), ID: id})
	if err != nil {
		return fmt.Errorf("ticket: edit comment %d of %s: %w", id, e.ref, err)
	}
	oldValue := commentValue{ID: id, Body: write.Blob(c.BodyBlob)}
	newValue := commentValue{ID: id, Body: write.Blob(hash)}
	return e.recordComment(id, ActionCommentEdit, oldValue, newValue, fmt.Sprintf("Edited comment %d of %s", id, e.ref), map[string]any{
		"body":     newValue.Body,
		"revision": c.Revision + 1,
	})
}

func (e *editor) removeComment(id int64) error {
	c, err := e.comment(id)
	if err != nil {
		return err
	}
	if c.AccountID != e.p.AccountID && e.p.Kind != auth.KindHuman {
		return errs.With(errs.ErrForbidden, errs.Details{Field: FieldComment, Reason: fmt.Sprintf("only its author, %s, or a human may remove comment %d", c.Author, id)})
	}
	if c.RemovedAt.Valid {
		return errs.With(errs.ErrConflict, errs.Details{Field: FieldComment, Reason: fmt.Sprintf("comment %d is already removed", id)})
	}
	at := e.w.Now()
	err = e.q.RemoveComment(e.ctx, db.RemoveCommentParams{RemovedAt: nullInt(at.UnixMilli()), RemovedBy: nullInt(e.p.AccountID), ID: id})
	if err != nil {
		return fmt.Errorf("ticket: remove comment %d of %s: %w", id, e.ref, err)
	}
	oldValue := commentValue{ID: id, Body: write.Blob(c.BodyBlob)}
	return e.recordComment(id, ActionCommentRemove, oldValue, nil, fmt.Sprintf("Removed comment %d by %s from %s", id, c.Author, e.ref), map[string]any{
		"removed_at": at.UTC().Format(time.RFC3339Nano),
		"removed_by": e.p.Name,
		"revision":   c.Revision + 1,
	})
}

func (e *editor) commentBlob(text CommentText) ([]byte, error) {
	if err := checkSecretTexts(text.ConfirmPossibleSecret, fieldText{FieldComment, text.Body}); err != nil {
		return nil, err
	}
	return e.w.PutText(text.Body)
}

func (e *editor) recordComment(id int64, action string, oldValue, newValue any, message string, change map[string]any) error {
	err := e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   action,
		Field:    FieldComment,
		OldValue: oldValue,
		NewValue: newValue,
		Message:  message,
	})
	if err != nil {
		return err
	}
	change["id"], change["ticket"], change["ticket_id"] = id, e.ref, e.row.ID
	return e.w.Event(e.board.id, write.EntityComment, id, change)
}
