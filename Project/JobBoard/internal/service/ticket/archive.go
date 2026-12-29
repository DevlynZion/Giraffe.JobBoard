package ticket

import (
	"context"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type ArchivedTicket struct {
	Ref         string
	Number      int64
	Title       string
	Column      Column
	Priority    Priority
	CloseReason string
	DoneAt      time.Time
	ClosedAt    time.Time
	ClosedBy    string
}

type ArchivePage struct {
	Tickets    []ArchivedTicket
	NextCursor string
}

func (s *Service) ArchiveList(ctx context.Context, accountID int64, boardKey string, filter Filter, page Page) (ArchivePage, error) {
	if accountID == 0 {
		return ArchivePage{}, errs.ErrIdentityNotResolved
	}
	limit, err := page.RowLimit()
	if err != nil {
		return ArchivePage{}, err
	}
	before, err := page.after(pageKey{at: math.MaxInt64, id: math.MaxInt64})
	if err != nil {
		return ArchivePage{}, err
	}
	in, err := filter.parse(boardColumns)
	if err != nil {
		return ArchivePage{}, err
	}
	stages := ""
	if len(in.columns) > 0 {
		stages = "," + joinColumns(in.columns, ",") + ","
	}
	var out ArchivePage
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(boardKey)))
		if err != nil {
			return err
		}
		ids, err := in.resolve(ctx, q, b)
		if err != nil {
			return err
		}
		rows, err := q.ListArchivedTickets(ctx, db.ListArchivedTicketsParams{
			BoardID:        b.id,
			BeforeClosedAt: nullInt(before.at),
			BeforeID:       before.id,
			Stages:         stages,
			LabelName:      in.label,
			Priority:       in.priority,
			AssigneeID:     ids.assignee,
			HolderID:       ids.holder,
			AiProductID:    ids.product,
			EpicID:         ids.epic,
			NoOpenEpic:     in.noOpenEpic,
			Blocked:        in.blocked,
			Flagged:        in.flagged,
			Search:         in.search,
			MaxRows:        int64(limit) + 1,
		})
		if err != nil {
			return fmt.Errorf("ticket: list the archive of %s: %w", b.key, err)
		}
		if len(rows) > limit {
			rows = rows[:limit]
			last := rows[limit-1]
			out.NextCursor = pageKey{at: last.ClosedAt.Int64, id: last.ID}.cursor()
		}
		out.Tickets = make([]ArchivedTicket, 0, len(rows))
		for _, row := range rows {
			priority := priorityAt(row.Priority)
			if priority == "" {
				return fmt.Errorf("%w: %d", errBadPriority, row.Priority)
			}
			out.Tickets = append(out.Tickets, ArchivedTicket{
				Ref:         Ref(b.key, row.Number),
				Number:      row.Number,
				Title:       row.Title,
				Column:      Column(row.Stage),
				Priority:    priority,
				CloseReason: row.CloseReason.String,
				DoneAt:      optionalTime(row.DoneAt),
				ClosedAt:    optionalTime(row.ClosedAt),
				ClosedBy:    row.ClosedByName.String,
			})
		}
		return nil
	})
	if err != nil {
		return ArchivePage{}, err
	}
	return out, nil
}
