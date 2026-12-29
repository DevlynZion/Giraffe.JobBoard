package clearout

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const RecentRows = 20

type Recent struct {
	Clearout
	CreatedBy string
	UndoneBy  string
	UndoLeft  time.Duration
}

func (r Recent) Undoable() bool {
	return r.UndoLeft > 0
}

func (s *Service) Recent(ctx context.Context, p auth.Principal, boardKey string) ([]Recent, error) {
	if err := s.authorize(ctx, p); err != nil {
		return nil, err
	}
	itime := s.itime()
	var out []Recent
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		board, err := q.GetMemberBoard(ctx, db.GetMemberBoardParams{Key: strings.TrimSpace(boardKey), AccountID: p.AccountID})
		if errors.Is(err, sql.ErrNoRows) {
			return errNoBoard
		}
		if err != nil {
			return fmt.Errorf("clearout: read the board: %w", err)
		}
		rows, err := q.ListRecentClearouts(ctx, db.ListRecentClearoutsParams{BoardID: board.ID, MaxRows: RecentRows})
		if err != nil {
			return fmt.Errorf("clearout: list the recent ones: %w", err)
		}
		for _, row := range rows {
			out = append(out, recentFromRow(board.Key, row, itime))
		}
		return nil
	})
	return out, err
}

func recentFromRow(board string, row db.ListRecentClearoutsRow, itime int64) Recent {
	r := Recent{
		Clearout: Clearout{
			ID:        row.ID,
			Board:     board,
			Counts:    Counts{Tickets: row.TicketCount, Epics: row.EpicCount},
			CreatedAt: time.UnixMilli(row.CreatedAt).UTC(),
		},
		CreatedBy: row.CreatedByName,
		UndoneBy:  row.UndoneByName,
	}
	if row.ClosedBeforeAt.Valid {
		r.ClosedBefore = time.UnixMilli(row.ClosedBeforeAt.Int64).UTC()
	}
	if row.UndoneAt.Valid {
		r.UndoneAt = time.UnixMilli(row.UndoneAt.Int64).UTC()
		return r
	}
	r.UndoLeft = time.Duration(max(row.PurgeAfterItime-itime, 0)) * time.Millisecond
	return r
}
