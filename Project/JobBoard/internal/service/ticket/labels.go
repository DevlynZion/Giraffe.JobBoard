package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const FieldLabels = "labels"

func (s *Service) AddLabel(ctx context.Context, a Actor, id, name string) (Ticket, error) {
	return s.changeLabel(ctx, a, id, name, (*editor).addLabel)
}

func (s *Service) RemoveLabel(ctx context.Context, a Actor, id, name string) (Ticket, error) {
	return s.changeLabel(ctx, a, id, name, (*editor).removeLabel)
}

func (s *Service) ListLabels(ctx context.Context, accountID int64, boardKey string) ([]string, error) {
	if accountID == 0 {
		return nil, errs.ErrIdentityNotResolved
	}
	var names []string
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(boardKey)))
		if err != nil {
			return err
		}
		names, err = q.ListBoardLabels(ctx, b.id)
		if err != nil {
			return fmt.Errorf("ticket: list labels of %s: %w", b.key, err)
		}
		return nil
	})
	return names, err
}

func (s *Service) changeLabel(ctx context.Context, a Actor, id, name string, change func(*editor, string) error) (Ticket, error) {
	if a.Principal.AccountID == 0 {
		return Ticket{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return Ticket{}, err
	}
	name = strings.TrimSpace(name)
	if err := validate.LabelName(name); err != nil {
		return Ticket{}, err
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		e, err := openEditor(w, a.Principal, key, number)
		if err != nil {
			return write.Result{}, err
		}
		if err := authz.Can(e.ctx, a.Principal, authz.EditTicket, e.target); err != nil {
			return write.Result{}, err
		}
		if err := change(e, name); err != nil {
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

func (e *editor) addLabel(name string) error {
	_, err := e.q.GetTicketLabel(e.ctx, db.GetTicketLabelParams{TicketID: e.row.ID, Name: name})
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return fmt.Errorf("ticket: read label %q of %s: %w", name, e.ref, err)
	}
	labels, err := e.q.ListTicketLabels(e.ctx, e.row.ID)
	if err != nil {
		return fmt.Errorf("ticket: list labels of %s: %w", e.ref, err)
	}
	if err := validate.LabelCount(len(labels) + 1); err != nil {
		return err
	}
	at, by := e.w.Now().UnixMilli(), nullInt(e.p.AccountID)
	err = e.q.EnsureLabel(e.ctx, db.EnsureLabelParams{BoardID: e.board.id, Name: name, CreatedAt: at, CreatedBy: by})
	if err != nil {
		return fmt.Errorf("ticket: create label %q: %w", name, err)
	}
	label, err := e.q.GetBoardLabel(e.ctx, db.GetBoardLabelParams{BoardID: e.board.id, Name: name})
	if err != nil {
		return fmt.Errorf("ticket: read label %q: %w", name, err)
	}
	err = e.q.InsertTicketLabel(e.ctx, db.InsertTicketLabelParams{TicketID: e.row.ID, LabelID: label.ID, AddedAt: at, AddedBy: by})
	if err != nil {
		return fmt.Errorf("ticket: add label %q to %s: %w", label.Name, e.ref, err)
	}
	return e.recordLabel(nil, label.Name, fmt.Sprintf("Added the label %q to %s", label.Name, e.ref))
}

func (e *editor) removeLabel(name string) error {
	label, err := e.q.GetTicketLabel(e.ctx, db.GetTicketLabelParams{TicketID: e.row.ID, Name: name})
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrNotFound, errs.Details{Field: "label", Reason: fmt.Sprintf("%s has no label %q", e.ref, name)})
	}
	if err != nil {
		return fmt.Errorf("ticket: read label %q of %s: %w", name, e.ref, err)
	}
	err = e.q.DeleteTicketLabel(e.ctx, db.DeleteTicketLabelParams{TicketID: e.row.ID, LabelID: label.ID})
	if err != nil {
		return fmt.Errorf("ticket: remove label %q from %s: %w", label.Name, e.ref, err)
	}
	return e.recordLabel(label.Name, nil, fmt.Sprintf("Removed the label %q from %s", label.Name, e.ref))
}

func (e *editor) recordLabel(oldValue, newValue any, message string) error {
	err := e.q.TouchLabelledTicket(e.ctx, db.TouchLabelledTicketParams{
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
	labels, err := e.q.ListTicketLabels(e.ctx, e.row.ID)
	if err != nil {
		return fmt.Errorf("ticket: list labels of %s: %w", e.ref, err)
	}
	err = e.w.Activity(write.ActivityEntry{
		BoardID:  e.board.id,
		TicketID: e.row.ID,
		Action:   ActionEdit,
		Field:    FieldLabels,
		OldValue: oldValue,
		NewValue: newValue,
		Message:  message,
	})
	if err != nil {
		return err
	}
	return e.w.Event(e.board.id, write.EntityTicket, e.row.ID, map[string]any{"id": e.ref, "revision": revision, FieldLabels: labels})
}
