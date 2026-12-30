package events

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const DefaultReplayPage = 500

var ErrPruned = errors.New("events: missed events were pruned during the replay")

type Feed struct {
	store *store.Store
	hub   *Hub
	page  int
}

type Selector struct {
	Ticket string
	Epic   string
}

type Stream struct {
	BoardID  int64
	BoardKey string
	Filter   Filter
	Live     <-chan Event
	cancel   func()
}

type Resume struct {
	Head    int64
	After   int64
	Replay  bool
	Refresh bool
}

func NewFeed(s *store.Store, h *Hub) *Feed {
	return &Feed{store: s, hub: h, page: DefaultReplayPage}
}

func (f *Feed) Open(ctx context.Context, accountID int64, boardKey string, sel Selector) (*Stream, error) {
	if sel.Ticket != "" && sel.Epic != "" {
		return nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: "ticket", Reason: "give ticket or epic, not both"})
	}
	var stream Stream
	err := f.store.ReadTx(ctx, func(q *store.Queries) error {
		board, err := q.GetMemberEventBoard(ctx, db.GetMemberEventBoardParams{Key: boardKey, AccountID: accountID})
		if errors.Is(err, sql.ErrNoRows) {
			return errNoBoard(boardKey)
		}
		if err != nil {
			return fmt.Errorf("events: read board: %w", err)
		}
		stream.BoardID, stream.BoardKey = board.ID, board.Key
		stream.Filter, err = resolveFilter(ctx, q, board.ID, board.Key, sel)
		return err
	})
	if err != nil {
		return nil, err
	}
	stream.Live, stream.cancel = f.hub.Subscribe(stream.BoardID, stream.Filter)
	return &stream, nil
}

func (f *Feed) CheckMember(ctx context.Context, accountID int64, s *Stream) error {
	return f.store.ReadTx(ctx, func(q *store.Queries) error {
		board, err := q.GetMemberEventBoard(ctx, db.GetMemberEventBoardParams{Key: s.BoardKey, AccountID: accountID})
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("events: check member: %w", err)
		}
		if err != nil || board.ID != s.BoardID {
			return errNoBoard(s.BoardKey)
		}
		return nil
	})
}

func errNoBoard(key string) error {
	return errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "board " + key + " does not exist"})
}

func (s *Stream) Close() {
	if s.cancel != nil {
		s.cancel()
	}
}

func (f *Feed) Resume(ctx context.Context, s *Stream, lastEventID string) (Resume, error) {
	var head, oldest int64
	err := f.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		head, err = q.GetBoardEventHead(ctx, s.BoardID)
		if err != nil {
			return fmt.Errorf("events: read board sequence: %w", err)
		}
		oldest, err = q.GetOldestBoardEventSeq(ctx, s.BoardID)
		if errors.Is(err, sql.ErrNoRows) {
			oldest, err = head+1, nil
		}
		if err != nil {
			return fmt.Errorf("events: read oldest event: %w", err)
		}
		return nil
	})
	if err != nil {
		return Resume{}, err
	}
	f.hub.observeHead(s.BoardID, head)
	lastEventID = strings.TrimSpace(lastEventID)
	if lastEventID == "" {
		return Resume{Head: head}, nil
	}
	last, err := strconv.ParseInt(lastEventID, 10, 64)
	if err != nil || last < 0 || last > head || last+1 < oldest {
		return Resume{Head: head, Refresh: true}, nil
	}
	return Resume{Head: head, After: last, Replay: true}, nil
}

func (f *Feed) Replay(ctx context.Context, s *Stream, after, upTo int64, fn func([]Event) error) error {
	for after < upTo {
		var rows []db.ListBoardEventsAfterRow
		err := f.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			rows, err = q.ListBoardEventsAfter(ctx, db.ListBoardEventsAfterParams{BoardID: s.BoardID, AfterSeq: after, UpToSeq: upTo, MaxRows: int64(f.page)})
			return err
		})
		if err != nil {
			return fmt.Errorf("events: replay: %w", err)
		}
		if len(rows) == 0 {
			return ErrPruned
		}
		batch := make([]Event, 0, len(rows))
		for _, row := range rows {
			if row.Seq != after+1 {
				return ErrPruned
			}
			after = row.Seq
			e := Event{
				BoardID:  s.BoardID,
				Seq:      row.Seq,
				At:       time.UnixMilli(row.At).UTC(),
				Entity:   write.Entity(row.Entity),
				EntityID: row.EntityID,
				Change:   json.RawMessage(row.Change),
			}
			if s.Filter.Matches(e) {
				batch = append(batch, e)
			}
		}
		if len(batch) == 0 {
			continue
		}
		if err := fn(batch); err != nil {
			return err
		}
	}
	return nil
}

func resolveFilter(ctx context.Context, q *store.Queries, boardID int64, boardKey string, sel Selector) (Filter, error) {
	switch {
	case sel.Ticket != "":
		number, ok := parseRef(sel.Ticket, boardKey, "")
		if !ok {
			return Filter{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "ticket", Reason: "expected " + boardKey + "-<number>"})
		}
		id, err := q.GetEventTicketID(ctx, db.GetEventTicketIDParams{BoardID: boardID, Number: number})
		if errors.Is(err, sql.ErrNoRows) {
			return Filter{}, errs.With(errs.ErrNotFound, errs.Details{Field: "ticket", Reason: "ticket " + sel.Ticket + " does not exist"})
		}
		if err != nil {
			return Filter{}, fmt.Errorf("events: read ticket: %w", err)
		}
		return Filter{Entity: write.EntityTicket, ID: id}, nil
	case sel.Epic != "":
		number, ok := parseRef(sel.Epic, boardKey, "E")
		if !ok {
			return Filter{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "epic", Reason: "expected " + boardKey + "-E<number>"})
		}
		id, err := q.GetEventEpicID(ctx, db.GetEventEpicIDParams{BoardID: boardID, Number: number})
		if errors.Is(err, sql.ErrNoRows) {
			return Filter{}, errs.With(errs.ErrNotFound, errs.Details{Field: "epic", Reason: "epic " + sel.Epic + " does not exist"})
		}
		if err != nil {
			return Filter{}, fmt.Errorf("events: read epic: %w", err)
		}
		return Filter{Entity: write.EntityEpic, ID: id}, nil
	}
	return Filter{}, nil
}

func parseRef(ref, boardKey, marker string) (int64, bool) {
	rest, ok := strings.CutPrefix(ref, boardKey+"-"+marker)
	if !ok || rest == "" || rest[0] < '1' || rest[0] > '9' {
		return 0, false
	}
	for _, c := range rest {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(rest, 10, 64)
	return n, err == nil
}
