package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/rank"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	FieldSubtask  = "subtask"
	FieldSubtasks = "subtasks"
)

type Subtask struct {
	ID       int64  `json:"id"`
	Text     string `json:"text"`
	Done     bool   `json:"done"`
	Position string `json:"position"`
}

type SubtaskText struct {
	Text                  string
	ConfirmPossibleSecret bool
}

type SubtaskPosition struct {
	Before int64
	After  int64
	Top    bool
	Bottom bool
}

type subtaskChange func(e *editor, items []Subtask) (Subtask, error)

func (s *Service) AddSubtask(ctx context.Context, a Actor, id string, text SubtaskText, position *SubtaskPosition) (Subtask, error) {
	key, number, err := ParseRef(id)
	if err != nil {
		return Subtask{}, err
	}
	if text.Text, err = subtaskText(text.Text); err != nil {
		return Subtask{}, err
	}
	at := SubtaskPosition{Bottom: true}
	if position != nil {
		at = *position
	}
	if err := at.check(); err != nil {
		return Subtask{}, err
	}
	open := func(w *write.W) (*editor, error) {
		return openEditor(w, a.Principal, key, number)
	}
	return s.changeSubtasks(ctx, a, open, func(e *editor, items []Subtask) (Subtask, error) {
		return e.addSubtask(items, text, at)
	})
}

func (s *Service) SetSubtaskDone(ctx context.Context, a Actor, id int64, done bool) (Subtask, error) {
	return s.changeSubtask(ctx, a, id, func(e *editor, items []Subtask, i int) (Subtask, error) {
		next := items[i]
		next.Done = done
		verb := "Checked"
		if !done {
			verb = "Unchecked"
		}
		return e.updateSubtask(items[i], next, fmt.Sprintf("%s the subtask %q of %s", verb, next.Text, e.ref))
	})
}

func (s *Service) EditSubtask(ctx context.Context, a Actor, id int64, text SubtaskText) (Subtask, error) {
	value, err := subtaskText(text.Text)
	if err != nil {
		return Subtask{}, err
	}
	return s.changeSubtask(ctx, a, id, func(e *editor, items []Subtask, i int) (Subtask, error) {
		next := items[i]
		if next.Text == value {
			return next, nil
		}
		if err := checkSecretTexts(text.ConfirmPossibleSecret, fieldText{FieldSubtask, value}); err != nil {
			return Subtask{}, err
		}
		next.Text = value
		return e.updateSubtask(items[i], next, fmt.Sprintf("Changed a subtask of %s to %q", e.ref, value))
	})
}

func (s *Service) MoveSubtask(ctx context.Context, a Actor, id int64, position SubtaskPosition) (Subtask, error) {
	if err := position.check(); err != nil {
		return Subtask{}, err
	}
	return s.changeSubtask(ctx, a, id, func(e *editor, items []Subtask, i int) (Subtask, error) {
		next := items[i]
		if position.Before == id || position.After == id {
			return Subtask{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPosition, Reason: "a subtask cannot be placed before or after itself"})
		}
		others := slices.Delete(slices.Clone(items), i, i+1)
		index, err := e.subtaskIndex(others, position)
		if err != nil {
			return Subtask{}, err
		}
		if index == i {
			return next, nil
		}
		if next.Position, err = positionAt(others, index); err != nil {
			return Subtask{}, err
		}
		return e.updateSubtask(items[i], next, fmt.Sprintf("Reordered the subtask %q of %s", next.Text, e.ref))
	})
}

func (s *Service) RemoveSubtask(ctx context.Context, a Actor, id int64) (Subtask, error) {
	return s.changeSubtask(ctx, a, id, func(e *editor, items []Subtask, i int) (Subtask, error) {
		removed := items[i]
		if err := e.q.DeleteSubtask(e.ctx, id); err != nil {
			return Subtask{}, fmt.Errorf("ticket: remove subtask %d of %s: %w", id, e.ref, err)
		}
		return removed, e.recordSubtask(removed, nil, fmt.Sprintf("Removed the subtask %q from %s", removed.Text, e.ref))
	})
}

func subtaskText(s string) (string, error) {
	s = strings.TrimSpace(s)
	return s, validate.SubtaskText(s)
}

func (p SubtaskPosition) check() error {
	named := 0
	for _, set := range []bool{p.Before != 0, p.After != 0, p.Top, p.Bottom} {
		if set {
			named++
		}
	}
	if named != 1 {
		return errPosition
	}
	return nil
}

func (s *Service) changeSubtask(ctx context.Context, a Actor, id int64, change func(e *editor, items []Subtask, i int) (Subtask, error)) (Subtask, error) {
	missing := errs.With(errs.ErrNotFound, errs.Details{Field: FieldSubtask, Reason: fmt.Sprintf("no such subtask %d", id)})
	open := func(w *write.W) (*editor, error) {
		t, err := w.Queries().GetMemberSubtaskTicket(w.Context(), db.GetMemberSubtaskTicketParams{ID: id, AccountID: a.Principal.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return nil, missing
		}
		if err != nil {
			return nil, fmt.Errorf("ticket: read subtask %d: %w", id, err)
		}
		return openEditor(w, a.Principal, t.BoardKey, t.Number)
	}
	return s.changeSubtasks(ctx, a, open, func(e *editor, items []Subtask) (Subtask, error) {
		i := subtaskAt(items, id)
		if i < 0 {
			return Subtask{}, missing
		}
		return change(e, items, i)
	})
}

func (s *Service) changeSubtasks(ctx context.Context, a Actor, open func(*write.W) (*editor, error), change subtaskChange) (Subtask, error) {
	if a.Principal.AccountID == 0 {
		return Subtask{}, errs.ErrIdentityNotResolved
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		e, err := open(w)
		if err != nil {
			return write.Result{}, err
		}
		if err := authz.Can(e.ctx, a.Principal, authz.EditTicket, e.target); err != nil {
			return write.Result{}, err
		}
		items, err := listSubtasks(e.ctx, e.q, e.row.ID)
		if err != nil {
			return write.Result{}, err
		}
		changed, err := change(e, items)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(changed)
		if err != nil {
			return write.Result{}, fmt.Errorf("ticket: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Subtask{}, err
	}
	var changed Subtask
	if err := json.Unmarshal(result.Response, &changed); err != nil {
		return Subtask{}, fmt.Errorf("ticket: decode result: %w", err)
	}
	return changed, nil
}

func listSubtasks(ctx context.Context, q *store.Queries, ticketID int64) ([]Subtask, error) {
	rows, err := q.ListTicketSubtasks(ctx, ticketID)
	if err != nil {
		return nil, fmt.Errorf("ticket: list subtasks: %w", err)
	}
	items := make([]Subtask, len(rows))
	for i, r := range rows {
		items[i] = Subtask{ID: r.ID, Text: r.Text, Done: r.Done == 1, Position: r.Position}
	}
	return items, nil
}

func subtaskAt(items []Subtask, id int64) int {
	return slices.IndexFunc(items, func(s Subtask) bool { return s.ID == id })
}

func (e *editor) subtaskIndex(items []Subtask, at SubtaskPosition) (int, error) {
	switch {
	case at.Top:
		return 0, nil
	case at.Bottom:
		return len(items), nil
	}
	anchor, offset := at.Before, 0
	if at.After != 0 {
		anchor, offset = at.After, 1
	}
	i := subtaskAt(items, anchor)
	if i < 0 {
		return 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldPosition, Reason: fmt.Sprintf("%d is not a subtask of %s", anchor, e.ref)})
	}
	return i + offset, nil
}

func positionAt(items []Subtask, index int) (string, error) {
	var lower, upper string
	if index > 0 {
		lower = items[index-1].Position
	}
	if index < len(items) {
		upper = items[index].Position
	}
	position, err := rank.Between(lower, upper)
	if err != nil {
		return "", fmt.Errorf("ticket: subtask position between %q and %q: %w", lower, upper, err)
	}
	return position, nil
}

func (e *editor) addSubtask(items []Subtask, text SubtaskText, at SubtaskPosition) (Subtask, error) {
	if err := validate.SubtaskCount(len(items) + 1); err != nil {
		return Subtask{}, err
	}
	if err := checkSecretTexts(text.ConfirmPossibleSecret, fieldText{FieldSubtask, text.Text}); err != nil {
		return Subtask{}, err
	}
	index, err := e.subtaskIndex(items, at)
	if err != nil {
		return Subtask{}, err
	}
	added := Subtask{Text: text.Text}
	if added.Position, err = positionAt(items, index); err != nil {
		return Subtask{}, err
	}
	now, by := e.w.Now().UnixMilli(), nullInt(e.p.AccountID)
	added.ID, err = e.q.InsertSubtask(e.ctx, db.InsertSubtaskParams{
		TicketID:  e.row.ID,
		Text:      added.Text,
		Position:  added.Position,
		CreatedAt: now,
		CreatedBy: by,
		UpdatedAt: now,
		UpdatedBy: by,
	})
	if err != nil {
		return Subtask{}, fmt.Errorf("ticket: add a subtask to %s: %w", e.ref, err)
	}
	return added, e.recordSubtask(nil, added, fmt.Sprintf("Added the subtask %q to %s", added.Text, e.ref))
}

func (e *editor) updateSubtask(old, next Subtask, message string) (Subtask, error) {
	if next == old {
		return old, nil
	}
	done := int64(0)
	if next.Done {
		done = 1
	}
	err := e.q.UpdateSubtask(e.ctx, db.UpdateSubtaskParams{
		Text:      next.Text,
		Done:      done,
		Position:  next.Position,
		UpdatedAt: e.w.Now().UnixMilli(),
		UpdatedBy: nullInt(e.p.AccountID),
		ID:        next.ID,
	})
	if err != nil {
		return Subtask{}, fmt.Errorf("ticket: update subtask %d of %s: %w", next.ID, e.ref, err)
	}
	return next, e.recordSubtask(old, next, message)
}

func (e *editor) recordSubtask(oldValue, newValue any, message string) error {
	err := e.q.TouchSubtaskTicket(e.ctx, db.TouchSubtaskTicketParams{
		UpdatedAt: e.w.Now().UnixMilli(),
		UpdatedBy: nullInt(e.p.AccountID),
		ID:        e.row.ID,
	})
	if err != nil {
		return fmt.Errorf("ticket: update %s: %w", e.ref, err)
	}
	revision, err := e.w.BumpRevision(e.row.ID)
	if err != nil {
		return err
	}
	items, err := listSubtasks(e.ctx, e.q, e.row.ID)
	if err != nil {
		return err
	}
	err = e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   ActionEdit,
		Field:    FieldSubtasks,
		OldValue: oldValue,
		NewValue: newValue,
		Message:  message,
	})
	if err != nil {
		return err
	}
	return e.w.Event(e.board.id, write.EntityTicket, e.row.ID, map[string]any{"id": e.ref, "revision": revision, FieldSubtasks: items})
}
