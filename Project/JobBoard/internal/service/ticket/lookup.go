package ticket

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type BoardRef struct {
	ID  int64
	Key string
}

func (s *Service) Read(ctx context.Context, fn func(q *store.Queries) error) error {
	return s.store.ReadTx(ctx, fn)
}

func FindBoard(ctx context.Context, q *store.Queries, accountID int64, key string) (BoardRef, error) {
	b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(key)))
	if err != nil {
		return BoardRef{}, err
	}
	return BoardRef{ID: b.id, Key: b.key}, nil
}

func FindEpicID(ctx context.Context, q *store.Queries, b BoardRef, ref string) (sql.NullInt64, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return sql.NullInt64{}, nil
	}
	number, err := epicNumber(b.Key, ref)
	if err != nil {
		return sql.NullInt64{}, err
	}
	id, err := q.GetBoardEpicID(ctx, db.GetBoardEpicIDParams{BoardID: b.ID, Number: number})
	return foundID(id, err, FieldEpic, fmt.Sprintf("board %s has no epic %s", b.Key, strings.ToUpper(ref)))
}

func ListByID(ctx context.Context, q *store.Queries, b BoardRef, ids []int64) ([]ListedTicket, error) {
	found, err := q.ListTicketsByID(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("ticket: list tickets of %s: %w", b.Key, err)
	}
	byID := make(map[int64]db.ListColumnTicketsRow, len(found))
	for _, row := range found {
		byID[row.ID] = db.ListColumnTicketsRow(row)
	}
	rows := make([]db.ListColumnTicketsRow, 0, len(ids))
	for _, id := range ids {
		if row, ok := byID[id]; ok {
			rows = append(rows, row)
		}
	}
	return listedTickets(ctx, q, ticketBoard{id: b.ID, key: b.Key}, rows)
}

func (o *Opened) RecordBranch(branch string) error {
	e := o.editor
	if branch == "" || e.old.branch != "" {
		return nil
	}
	if err := e.applyBranches(patchInput{branch: &branch}); err != nil {
		return err
	}
	return e.save()
}
