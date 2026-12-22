package epic

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const maxNumberAttempts = 5

var (
	errTitleLines    = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldTitle, Reason: "must be one line"})
	errNothingToEdit = errs.With(errs.ErrInvalidInput, errs.Details{Reason: "the edit names no field to change"})
	errCounterBusy   = errs.With(errs.ErrConflict, errs.Details{Field: "board", Reason: "the board's epic counter kept moving; try again"})
	errNumberMoved   = errors.New("epic: the board's epic counter moved")
)

type Fields struct {
	Title                 string
	Description           string
	Colour                string
	ConfirmPossibleSecret bool
}

type Patch struct {
	Title                 *string
	Description           *string
	Colour                *string
	ConfirmPossibleSecret bool
}

type created struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description *write.BlobRef `json:"description,omitempty"`
	Colour      string         `json:"colour"`
	State       State          `json:"state"`
}

func (s *Service) Create(ctx context.Context, a ticket.Actor, boardKey string, f Fields) (Epic, error) {
	if a.Principal.AccountID == 0 {
		return Epic{}, errs.ErrIdentityNotResolved
	}
	f, err := f.normal()
	if err != nil {
		return Epic{}, err
	}
	key := strings.ToUpper(strings.TrimSpace(boardKey))
	for range maxNumberAttempts {
		var b db.GetEpicBoardRow
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			b, err = memberBoard(ctx, q, a.Principal.AccountID, key)
			return err
		})
		if err != nil {
			return Epic{}, err
		}
		mark, err := s.store.ReserveNumber(ctx, b.Key, store.CounterEpic, b.NextEpicNumber)
		if err != nil {
			return Epic{}, fmt.Errorf("epic: reserve a number: %w", err)
		}
		e, err := s.create(ctx, a, key, f, mark)
		if errors.Is(err, errNumberMoved) {
			continue
		}
		return e, err
	}
	return Epic{}, errCounterBusy
}

func (f Fields) normal() (Fields, error) {
	var err error
	if f.Title, err = normalTitle(f.Title); err != nil {
		return Fields{}, err
	}
	if f.Description, err = normalDescription(f.Description); err != nil {
		return Fields{}, err
	}
	if strings.TrimSpace(f.Colour) == "" {
		f.Colour = ""
		return f, nil
	}
	f.Colour, err = parseColour(f.Colour)
	return f, err
}

func normalTitle(s string) (string, error) {
	title := strings.TrimSpace(s)
	if err := validate.Title(title); err != nil {
		return "", err
	}
	if strings.ContainsAny(title, "\r\n") {
		return "", errTitleLines
	}
	return title, nil
}

func normalDescription(s string) (string, error) {
	if strings.TrimSpace(s) == "" {
		return "", nil
	}
	return s, validate.Description(s)
}

func memberBoard(ctx context.Context, q *store.Queries, accountID int64, key string) (db.GetEpicBoardRow, error) {
	b, err := q.GetEpicBoard(ctx, db.GetEpicBoardParams{Key: key, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return db.GetEpicBoardRow{}, errNoBoard
	}
	if err != nil {
		return db.GetEpicBoardRow{}, fmt.Errorf("epic: read board: %w", err)
	}
	return b, nil
}

func (s *Service) create(ctx context.Context, a ticket.Actor, key string, f Fields, mark int64) (Epic, error) {
	return s.do(ctx, a, func(w *write.W) (Epic, error) {
		ctx, q := w.Context(), w.Queries()
		b, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return Epic{}, err
		}
		if b.NextEpicNumber > mark {
			return Epic{}, errNumberMoved
		}
		if err := can(ctx, a.Principal, authz.CreateEpic); err != nil {
			return Epic{}, err
		}
		if err := ticket.CheckSecrets(f.ConfirmPossibleSecret, f.Title, f.Description); err != nil {
			return Epic{}, err
		}
		if err := insert(w, b, f); err != nil {
			return Epic{}, err
		}
		return load(ctx, q, a.Principal.AccountID, b.Key, b.NextEpicNumber)
	})
}

func insert(w *write.W, b db.GetEpicBoardRow, f Fields) error {
	ctx, q := w.Context(), w.Queries()
	value := created{ID: ticket.EpicRef(b.Key, b.NextEpicNumber), Title: f.Title, Colour: f.Colour, State: Open}
	if value.Colour == "" {
		value.Colour = Palette[(b.NextEpicNumber-1)%int64(len(Palette))]
	}
	blob, err := putDescription(w, f.Description)
	if err != nil {
		return err
	}
	if blob != nil {
		ref := write.Blob(blob)
		value.Description = &ref
	}
	taken, err := q.TakeEpicNumber(ctx, db.TakeEpicNumberParams{ID: b.ID, NextEpicNumber: b.NextEpicNumber})
	if err != nil {
		return fmt.Errorf("epic: take number: %w", err)
	}
	if taken != 1 {
		return errNumberMoved
	}
	at, by := w.Now().UnixMilli(), nullInt(w.Meta().ActorID)
	id, err := q.InsertEpic(ctx, db.InsertEpicParams{
		BoardID:         b.ID,
		Number:          b.NextEpicNumber,
		Title:           f.Title,
		DescriptionBlob: blob,
		Colour:          sql.NullString{String: value.Colour, Valid: true},
		CreatedAt:       at,
		CreatedBy:       by,
		UpdatedAt:       at,
		UpdatedBy:       by,
	})
	if err != nil {
		return fmt.Errorf("epic: insert: %w", err)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  b.ID,
		EpicID:   id,
		Action:   ActionCreate,
		NewValue: value,
		Message:  fmt.Sprintf("Created epic %s %q", value.ID, f.Title),
	})
	if err != nil {
		return err
	}
	return w.Event(b.ID, write.EntityEpic, id, value)
}

func putDescription(w *write.W, description string) ([]byte, error) {
	if description == "" {
		return nil, nil
	}
	return w.PutText(description)
}

func (s *Service) Edit(ctx context.Context, a ticket.Actor, id string, p Patch, baseRevision int64) (Epic, error) {
	p, err := p.normal()
	if err != nil {
		return Epic{}, err
	}
	return s.change(ctx, a, id, authz.EditEpic, func(w *write.W, e Epic) error {
		if (p.Title != nil || p.Description != nil) && baseRevision != e.Revision {
			return staleRevision(e, baseRevision)
		}
		return edit(w, e, p)
	})
}

func (p Patch) normal() (Patch, error) {
	if p.Title == nil && p.Description == nil && p.Colour == nil {
		return Patch{}, errNothingToEdit
	}
	for _, field := range []struct {
		value  **string
		normal func(string) (string, error)
	}{
		{&p.Title, normalTitle},
		{&p.Description, normalDescription},
		{&p.Colour, parseColour},
	} {
		if *field.value == nil {
			continue
		}
		v, err := field.normal(**field.value)
		if err != nil {
			return Patch{}, err
		}
		*field.value = &v
	}
	return p, nil
}

func staleRevision(e Epic, base int64) error {
	reason := fmt.Sprintf("%s is at revision %d, but the edit is based on revision %d; read the epic again and reapply the change", e.Ref, e.Revision, base)
	if base == 0 {
		reason = fmt.Sprintf("a title or description edit must name the epic's current revision; %s is at revision %d", e.Ref, e.Revision)
	}
	return errs.With(errs.ErrConflict, errs.Details{Field: "revision", Reason: reason, Revision: e.Revision})
}

func edit(w *write.W, e Epic, p Patch) error {
	next := e
	var entries []write.ActivityEntry
	var newTitle, newDescription string
	if p.Title != nil && *p.Title != e.Title {
		next.Title, newTitle = *p.Title, *p.Title
		entries = append(entries, write.ActivityEntry{
			Field: FieldTitle, OldValue: e.Title, NewValue: next.Title,
			Message: fmt.Sprintf("Changed the title of %s to %q", e.Ref, next.Title),
		})
	}
	if p.Description != nil && *p.Description != e.Description {
		next.Description, newDescription = *p.Description, *p.Description
	}
	if err := ticket.CheckSecrets(p.ConfirmPossibleSecret, newTitle, newDescription); err != nil {
		return err
	}
	if next.Description != e.Description {
		blob, err := putDescription(w, next.Description)
		if err != nil {
			return err
		}
		next.DescriptionBlob = blob
		message := "Changed the description of " + e.Ref
		if blob == nil {
			message = "Cleared the description of " + e.Ref
		}
		entries = append(entries, write.ActivityEntry{
			Field: FieldDescription, OldValue: blobValue(e.DescriptionBlob), NewValue: blobValue(blob), Message: message,
		})
	}
	if p.Colour != nil && *p.Colour != e.Colour {
		next.Colour = *p.Colour
		entries = append(entries, write.ActivityEntry{
			Field: FieldColour, OldValue: e.Colour, NewValue: next.Colour,
			Message: fmt.Sprintf("Changed the colour of %s from %s to %s", e.Ref, e.Colour, next.Colour),
		})
	}
	if len(entries) == 0 {
		return nil
	}
	affected, err := w.Queries().UpdateEpicFields(w.Context(), db.UpdateEpicFieldsParams{
		Title:           next.Title,
		DescriptionBlob: next.DescriptionBlob,
		Colour:          sql.NullString{String: next.Colour, Valid: next.Colour != ""},
		UpdatedAt:       w.Now().UnixMilli(),
		UpdatedBy:       nullInt(w.Meta().ActorID),
		ID:              e.ID,
		Revision:        e.Revision,
	})
	if err := oneRow(e, affected, err); err != nil {
		return err
	}
	return recordEdit(w, e, entries, map[string]any{})
}

func recordEdit(w *write.W, e Epic, entries []write.ActivityEntry, change map[string]any) error {
	change["id"], change["revision"] = e.Ref, e.Revision+1
	for _, entry := range entries {
		entry.BoardID, entry.EpicID, entry.Action = e.BoardID, e.ID, ActionEdit
		if err := w.Activity(entry); err != nil {
			return err
		}
		change[entry.Field] = entry.NewValue
	}
	return w.Event(e.BoardID, write.EntityEpic, e.ID, change)
}

func blobValue(hash []byte) any {
	if len(hash) == 0 {
		return nil
	}
	return write.Blob(hash)
}

func oneRow(e Epic, affected int64, err error) error {
	if err != nil {
		return fmt.Errorf("epic: write %s: %w", e.Ref, err)
	}
	if affected != 1 {
		return fmt.Errorf("%w: %s", errMoved, e.Ref)
	}
	return nil
}
