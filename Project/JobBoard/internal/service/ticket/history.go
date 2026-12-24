package ticket

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type HistoryEntry struct {
	ID        int64
	At        time.Time
	Actor     *Person
	Interface string
	Action    string
	Field     string
	OldValue  json.RawMessage
	NewValue  json.RawMessage
	Message   string
	Redacted  bool
}

type HistoryPage struct {
	Entries    []HistoryEntry
	NextCursor string
}

func (s *Service) History(ctx context.Context, accountID int64, id string, page Page) (HistoryPage, error) {
	if accountID == 0 {
		return HistoryPage{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return HistoryPage{}, err
	}
	limit, err := page.RowLimit()
	if err != nil {
		return HistoryPage{}, err
	}
	before, err := page.after(pageKey{id: math.MaxInt64})
	if err != nil {
		return HistoryPage{}, err
	}
	var rows []db.ListTicketHistoryRow
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		t, err := memberTicket(ctx, q, accountID, key, number)
		if err != nil {
			return err
		}
		rows, err = q.ListTicketHistory(ctx, db.ListTicketHistoryParams{TicketID: nullInt(t.ID), BeforeID: before.id, MaxRows: int64(limit) + 1})
		if err != nil {
			return fmt.Errorf("ticket: read the history of %s: %w", Ref(key, number), err)
		}
		return nil
	})
	if err != nil {
		return HistoryPage{}, err
	}
	var out HistoryPage
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = pageKey{at: rows[limit-1].At, id: rows[limit-1].ID}.cursor()
	}
	for _, row := range rows {
		out.Entries = append(out.Entries, historyEntry(row))
	}
	return out, nil
}

func historyEntry(row db.ListTicketHistoryRow) HistoryEntry {
	e := HistoryEntry{
		ID:        row.ID,
		At:        time.UnixMilli(row.At).UTC(),
		Interface: row.Interface,
		Action:    row.Action,
		Field:     row.Field.String,
		Message:   row.Message.String,
		Redacted:  row.RedactedAt.Valid,
	}
	if row.ActorName.Valid {
		e.Actor = &Person{Name: row.ActorName.String, Kind: row.ActorKind.String}
	}
	if row.OldValue.Valid {
		e.OldValue = json.RawMessage(row.OldValue.String)
	}
	if row.NewValue.Valid {
		e.NewValue = json.RawMessage(row.NewValue.String)
	}
	return e
}
