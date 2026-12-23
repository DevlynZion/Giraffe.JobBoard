package ticket

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const AutoCloseBatch = 100

const reasonAutoClosed = "auto-closed"

func (s *Service) AutoClose(ctx context.Context, now int64) (bool, error) {
	var due []db.ListAutoCloseTicketsRow
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		due, err = dueForAutoClose(ctx, q, now, sql.NullInt64{})
		return err
	})
	if err != nil {
		return false, err
	}
	var failed error
	for _, t := range due {
		if err := ctx.Err(); err != nil {
			return false, errors.Join(failed, err)
		}
		if err := s.autoClose(ctx, t.ID, now); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return len(due) == AutoCloseBatch, failed
}

func (s *Service) autoClose(ctx context.Context, ticketID, now int64) error {
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		due, err := dueForAutoClose(ctx, w.Queries(), now, sql.NullInt64{Int64: ticketID, Valid: true})
		if err != nil || len(due) == 0 {
			return write.Result{}, err
		}
		return write.Result{}, s.saveClose(systemEditor(w, due[0]), reasonAutoClosed)
	})
	return err
}

func dueForAutoClose(ctx context.Context, q *store.Queries, now int64, ticketID sql.NullInt64) ([]db.ListAutoCloseTicketsRow, error) {
	def, _ := settings.Lookup(settings.AutoCloseAfter)
	after, ok := def.Default.(int64)
	if !ok {
		return nil, fmt.Errorf("ticket: the default of %s is %T, not a number", settings.AutoCloseAfter, def.Default)
	}
	due, err := q.ListAutoCloseTickets(ctx, db.ListAutoCloseTicketsParams{NowItime: now, DefaultAfterMs: after, TicketID: ticketID, MaxRows: AutoCloseBatch})
	if err != nil {
		return nil, fmt.Errorf("ticket: list the tickets to auto-close: %w", err)
	}
	return due, nil
}

func systemEditor(w *write.W, t db.ListAutoCloseTicketsRow) *editor {
	done := editState{column: Done}
	return &editor{
		w:     w,
		ctx:   w.Context(),
		q:     w.Queries(),
		board: ticketBoard{id: t.BoardID, key: t.BoardKey},
		row:   db.GetMemberTicketRow{ID: t.ID, Number: t.Number, BoardID: t.BoardID, EpicID: t.EpicID, IsMergeTicket: t.IsMergeTicket},
		ref:   Ref(t.BoardKey, t.Number),
		old:   done,
		next:  done,
	}
}
