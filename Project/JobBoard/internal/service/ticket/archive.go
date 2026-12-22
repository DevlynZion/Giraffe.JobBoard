package ticket

import (
	"context"
	"encoding/base64"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	DefaultPageLimit = 50
	MaxPageLimit     = 200
)

const (
	FieldLimit  = "limit"
	FieldCursor = "cursor"
)

var (
	errPageLimit  = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldLimit, Reason: fmt.Sprintf("must be a whole number from 1 to %d", MaxPageLimit)})
	errPageCursor = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldCursor, Reason: "is not a cursor returned by this list"})
)

type Page struct {
	Limit  int
	Cursor string
}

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

type archiveKey struct {
	closedAt int64
	id       int64
}

func (s *Service) ArchiveList(ctx context.Context, accountID int64, boardKey string, page Page) (ArchivePage, error) {
	if accountID == 0 {
		return ArchivePage{}, errs.ErrIdentityNotResolved
	}
	limit := page.Limit
	if limit == 0 {
		limit = DefaultPageLimit
	}
	if limit < 1 || limit > MaxPageLimit {
		return ArchivePage{}, errPageLimit
	}
	before, err := parseArchiveCursor(page.Cursor)
	if err != nil {
		return ArchivePage{}, err
	}
	var out ArchivePage
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(boardKey)))
		if err != nil {
			return err
		}
		rows, err := q.ListArchivedTickets(ctx, db.ListArchivedTicketsParams{
			BoardID:        b.id,
			BeforeClosedAt: nullInt(before.closedAt),
			BeforeID:       before.id,
			MaxRows:        int64(limit) + 1,
		})
		if err != nil {
			return fmt.Errorf("ticket: list the archive of %s: %w", b.key, err)
		}
		if len(rows) > limit {
			rows = rows[:limit]
			last := rows[limit-1]
			out.NextCursor = archiveKey{closedAt: last.ClosedAt.Int64, id: last.ID}.cursor()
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

func (k archiveKey) cursor() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(k.closedAt, 10) + "." + strconv.FormatInt(k.id, 10)))
}

func parseArchiveCursor(cursor string) (archiveKey, error) {
	if cursor == "" {
		return archiveKey{closedAt: math.MaxInt64, id: math.MaxInt64}, nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return archiveKey{}, errPageCursor
	}
	closedAt, id, ok := strings.Cut(string(raw), ".")
	if !ok {
		return archiveKey{}, errPageCursor
	}
	var k archiveKey
	if k.closedAt, err = strconv.ParseInt(closedAt, 10, 64); err != nil || k.closedAt < 1 {
		return archiveKey{}, errPageCursor
	}
	if k.id, err = strconv.ParseInt(id, 10, 64); err != nil || k.id < 1 {
		return archiveKey{}, errPageCursor
	}
	return k, nil
}
