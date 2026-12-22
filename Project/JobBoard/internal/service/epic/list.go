package epic

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

var errPageCursor = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldCursor, Reason: "is not a cursor returned by this list"})

type ListPage struct {
	Epics      []Summary
	NextCursor string
}

type listKey struct {
	closed    int64
	updatedAt int64
	id        int64
}

func (k listKey) cursor() string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%d.%d.%d", k.closed, k.updatedAt, k.id))
}

func listAfter(cursor string) (listKey, error) {
	if cursor == "" {
		return listKey{updatedAt: math.MaxInt64, id: math.MaxInt64}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return listKey{}, errPageCursor
	}
	var k listKey
	if _, err := fmt.Sscanf(string(raw), "%d.%d.%d", &k.closed, &k.updatedAt, &k.id); err != nil || k.cursor() != cursor {
		return listKey{}, errPageCursor
	}
	return k, nil
}

func (s *Service) List(ctx context.Context, accountID int64, boardKey string, page ticket.Page) (ListPage, error) {
	if accountID == 0 {
		return ListPage{}, errs.ErrIdentityNotResolved
	}
	limit, err := page.RowLimit()
	if err != nil {
		return ListPage{}, err
	}
	after, err := listAfter(page.Cursor)
	if err != nil {
		return ListPage{}, err
	}
	var out ListPage
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(boardKey)))
		if err != nil {
			return err
		}
		found, err := q.ListBoardEpics(ctx, db.ListBoardEpicsParams{
			BoardID:         b.ID,
			AfterClosed:     after.closed,
			BeforeUpdatedAt: after.updatedAt,
			BeforeID:        after.id,
			MaxRows:         int64(limit) + 1,
		})
		if err != nil {
			return fmt.Errorf("epic: list the epics of %s: %w", b.Key, err)
		}
		if len(found) > limit {
			found = found[:limit]
			last := found[limit-1]
			key := listKey{updatedAt: last.UpdatedAt, id: last.ID}
			if State(last.State) == Closed {
				key.closed = 1
			}
			out.NextCursor = key.cursor()
		}
		rows := make([]db.GetMemberEpicRow, len(found))
		for i, row := range found {
			rows[i] = db.GetMemberEpicRow(row)
		}
		out.Epics, err = summaries(ctx, q, rows)
		return err
	})
	if err != nil {
		return ListPage{}, err
	}
	return out, nil
}
