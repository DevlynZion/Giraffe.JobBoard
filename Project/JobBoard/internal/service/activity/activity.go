package activity

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	FieldTicket = "ticket"
	FieldEpic   = "epic"
)

var (
	errPageCursor = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldCursor, Reason: "is not a cursor returned by this list"})
	errBoth       = errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldTicket, Reason: "give ticket or epic, not both"})
)

type Filter struct {
	Ticket string
	Epic   string
}

type Entry struct {
	ticket.HistoryEntry
	Ticket string
	Epic   string
}

type Page struct {
	Entries    []Entry
	NextCursor string
}

type Service struct {
	store *store.Store
}

func New(st *store.Store) *Service {
	return &Service{store: st}
}

func (s *Service) List(ctx context.Context, p auth.Principal, boardKey string, filter Filter, page ticket.Page) (Page, error) {
	if p.AccountID == 0 {
		return Page{}, errs.ErrIdentityNotResolved
	}
	filter = Filter{Ticket: strings.TrimSpace(filter.Ticket), Epic: strings.TrimSpace(filter.Epic)}
	if filter.Ticket != "" && filter.Epic != "" {
		return Page{}, errBoth
	}
	limit, err := page.RowLimit()
	if err != nil {
		return Page{}, err
	}
	before, err := idBefore(page.Cursor)
	if err != nil {
		return Page{}, err
	}
	var board ticket.BoardRef
	var rows []db.ListBoardActivityRow
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if board, err = ticket.FindBoard(ctx, q, p.AccountID, boardKey); err != nil {
			return err
		}
		rows, err = read(ctx, q, p.AccountID, board, filter, before, int64(limit)+1)
		return err
	})
	if err != nil {
		return Page{}, err
	}
	var out Page
	if len(rows) > limit {
		rows = rows[:limit]
		out.NextCursor = cursor(rows[limit-1].ID)
	}
	out.Entries = make([]Entry, 0, len(rows))
	for _, row := range rows {
		out.Entries = append(out.Entries, entry(board.Key, row))
	}
	return out, nil
}

func read(ctx context.Context, q *store.Queries, accountID int64, board ticket.BoardRef, filter Filter, before, limit int64) ([]db.ListBoardActivityRow, error) {
	var rows []db.ListBoardActivityRow
	var err error
	switch {
	case filter.Ticket != "":
		id, findErr := ticketID(ctx, q, accountID, board, filter.Ticket)
		if findErr != nil {
			return nil, findErr
		}
		var found []db.ListTicketActivityRow
		found, err = q.ListTicketActivity(ctx, db.ListTicketActivityParams{TicketID: known(id), BeforeID: before, MaxRows: limit})
		for _, row := range found {
			rows = append(rows, db.ListBoardActivityRow(row))
		}
	case filter.Epic != "":
		id, findErr := epicID(ctx, q, board, filter.Epic)
		if findErr != nil {
			return nil, findErr
		}
		var found []db.ListEpicActivityRow
		found, err = q.ListEpicActivity(ctx, db.ListEpicActivityParams{EpicID: known(id), BeforeID: before, MaxRows: limit})
		for _, row := range found {
			rows = append(rows, db.ListBoardActivityRow(row))
		}
	default:
		rows, err = q.ListBoardActivity(ctx, db.ListBoardActivityParams{BoardID: known(board.ID), BeforeID: before, MaxRows: limit})
	}
	if err != nil {
		return nil, fmt.Errorf("activity: read the history of board %s: %w", board.Key, err)
	}
	return rows, nil
}

func ticketID(ctx context.Context, q *store.Queries, accountID int64, board ticket.BoardRef, ref string) (int64, error) {
	key, number, err := ticket.ParseRef(ref)
	if err != nil {
		return 0, err
	}
	if key != board.Key {
		return 0, elsewhere(FieldTicket, ref, board.Key+"-<number>")
	}
	row, err := q.GetMemberTicket(ctx, db.GetMemberTicketParams{Key: key, TicketNumber: number, AccountID: accountID})
	return row.ID, found(err, FieldTicket, ticket.Ref(key, number))
}

func epicID(ctx context.Context, q *store.Queries, board ticket.BoardRef, ref string) (int64, error) {
	key, number, err := ticket.ParseEpicRef(ref)
	if err != nil {
		return 0, err
	}
	if key != board.Key {
		return 0, elsewhere(FieldEpic, ref, board.Key+"-E<number>")
	}
	row, err := q.GetBoardEpic(ctx, db.GetBoardEpicParams{BoardID: board.ID, Number: number})
	return row.ID, found(err, FieldEpic, ticket.EpicRef(key, number))
}

func elsewhere(field, ref, expected string) error {
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: field, Reason: fmt.Sprintf("%q is not on this board; expected %s", ref, expected)})
}

func found(err error, field, ref string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrNotFound, errs.Details{Field: field, Reason: "no such " + field + " " + ref})
	}
	if err != nil {
		return fmt.Errorf("activity: read %s: %w", ref, err)
	}
	return nil
}

func entry(boardKey string, row db.ListBoardActivityRow) Entry {
	e := Entry{HistoryEntry: ticket.HistoryEntry{
		ID:        row.ID,
		At:        time.UnixMilli(row.At).UTC(),
		Interface: row.Interface,
		Action:    row.Action,
		Field:     row.Field.String,
		Message:   row.Message.String,
		Redacted:  row.RedactedAt.Valid,
	}}
	if row.ActorName.Valid {
		e.Actor = &ticket.Person{Name: row.ActorName.String, Kind: row.ActorKind.String}
	}
	if row.OldValue.Valid {
		e.OldValue = json.RawMessage(row.OldValue.String)
	}
	if row.NewValue.Valid {
		e.NewValue = json.RawMessage(row.NewValue.String)
	}
	switch {
	case row.TicketNumber.Valid:
		e.Ticket = ticket.Ref(boardKey, row.TicketNumber.Int64)
	case row.EpicNumber.Valid:
		e.Epic = ticket.EpicRef(boardKey, row.EpicNumber.Int64)
	}
	return e
}

func known(id int64) sql.NullInt64 {
	return sql.NullInt64{Int64: id, Valid: true}
}

func cursor(id int64) string {
	return base64.RawURLEncoding.EncodeToString(strconv.AppendInt(nil, id, 10))
}

func idBefore(raw string) (int64, error) {
	if raw == "" {
		return math.MaxInt64, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		return 0, errPageCursor
	}
	id, err := strconv.ParseInt(string(decoded), 10, 64)
	if err != nil || id < 1 || cursor(id) != raw {
		return 0, errPageCursor
	}
	return id, nil
}
