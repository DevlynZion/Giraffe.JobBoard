package board

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionDelete = "board.delete"
	EventDelete  = "board.delete"
)

func (s *Service) Delete(ctx context.Context, a Actor, key string) (Board, error) {
	return s.admin(ctx, a, ActionDelete, func(ctx context.Context, q *store.Queries) (stepup.Plan[Board], error) {
		current, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return stepup.Plan[Board]{}, err
		}
		if err := checkEmpty(ctx, q, current); err != nil {
			return stepup.Plan[Board]{}, err
		}
		return stepup.Plan[Board]{
			Params:      boardParams{Board: current.Key},
			Description: fmt.Sprintf("Delete board %s %q for good; its key is never used again", current.Key, current.Name),
			Apply:       func(w *write.W) (Board, error) { return current, s.remove(w, a, current) },
		}, nil
	})
}

func checkEmpty(ctx context.Context, q *store.Queries, b Board) error {
	n, err := q.CountBoardTickets(ctx, b.ID)
	if err != nil {
		return fmt.Errorf("board: count the tickets of %s: %w", b.Key, err)
	}
	if n.Tickets == 0 {
		return nil
	}
	reason := fmt.Sprintf("%s still has tickets; close them and clear them out first", b.Key)
	if n.Tickets == n.Cleared {
		reason = fmt.Sprintf("%s has cleared-out tickets that are not purged yet; delete it after the purge", b.Key)
	}
	return errs.With(errs.ErrConflict, errs.Details{Field: "board", Reason: reason})
}

func (s *Service) remove(w *write.W, a Actor, b Board) error {
	ctx, meta := w.Context(), w.Meta()
	at, by := w.Now().UnixMilli(), nullInt(meta.ActorID)
	n, err := w.Queries().DeleteBoard(ctx, db.DeleteBoardParams{DeletedAt: nullInt(at), DeletedBy: by, UpdatedAt: at, UpdatedBy: by, ID: b.ID})
	if err != nil {
		return fmt.Errorf("board: delete: %w", err)
	}
	if n != 1 {
		return errNoBoard
	}
	err = w.Activity(write.ActivityEntry{
		BoardID: b.ID,
		Action:  ActionDelete,
		Message: fmt.Sprintf("Deleted board %s %q", b.Key, b.Name),
	})
	if err != nil {
		return err
	}
	if err := w.Event(b.ID, write.EntityBoard, b.ID, map[string]bool{"deleted": true}); err != nil {
		return err
	}
	details, err := json.Marshal(map[string]string{"name": b.Name})
	if err != nil {
		return fmt.Errorf("board: event details: %w", err)
	}
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       EventDelete,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    a.SourceIP,
			BoardKey:    b.Key,
			Details:     details,
		})
	})
}
