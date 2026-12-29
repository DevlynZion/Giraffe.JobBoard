package ticket

import (
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

var errTooManyNumbers = errs.With(errs.ErrInvalidInput, errs.Details{Field: "ticket", Reason: fmt.Sprintf("at most %d tickets can be asked for at once", MaxPageLimit)})

type Person struct {
	Name string
	Kind string
}

type ListedTicket struct {
	Ref        string
	Number     int64
	Title      string
	Column     Column
	Closed     bool
	Priority   Priority
	Place      Place
	Labels     []string
	Epic       string
	EpicTitle  string
	EpicColour string
	Holder     *Person
	Assignee   *Person
	Blocked    bool
	Attention  bool
	AIAgent    string
	AIModel    string

	PullRequests []PullRequestStatus
}

type Place struct {
	Priority  int64
	Rank      string
	CreatedAt int64
	ID        int64
}

type ListPage struct {
	Tickets    []ListedTicket
	NextCursor string
}

type listKey struct {
	section   Column
	priority  int64
	createdAt int64
	id        int64
	rank      string
}

func startOf(section Column) listKey {
	return listKey{section: section, priority: -1}
}

func (k listKey) cursor() string {
	return base64.RawURLEncoding.EncodeToString(fmt.Appendf(nil, "%s.%d.%d.%d.%s", k.section, k.priority, k.createdAt, k.id, k.rank))
}

func listAfter(cursor string, sections []Column) (listKey, error) {
	if cursor == "" {
		return startOf(sections[0]), nil
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return listKey{}, errPageCursor
	}
	parts := strings.Split(string(raw), ".")
	if len(parts) != 5 || parts[4] == "" || !slices.Contains(sections, Column(parts[0])) {
		return listKey{}, errPageCursor
	}
	k := listKey{section: Column(parts[0]), rank: parts[4]}
	for i, out := range []*int64{&k.priority, &k.createdAt, &k.id} {
		if *out, err = strconv.ParseInt(parts[i+1], 10, 64); err != nil || *out < 0 {
			return listKey{}, errPageCursor
		}
	}
	return k, nil
}

func (s *Service) List(ctx context.Context, accountID int64, boardKey string, filter Filter, page Page) (ListPage, error) {
	if accountID == 0 {
		return ListPage{}, errs.ErrIdentityNotResolved
	}
	limit, err := page.RowLimit()
	if err != nil {
		return ListPage{}, err
	}
	in, err := filter.parse(allSections)
	if err != nil {
		return ListPage{}, err
	}
	if len(in.columns) == 0 {
		in.columns = openSections
	}
	after, err := listAfter(page.Cursor, in.columns)
	if err != nil {
		return ListPage{}, err
	}
	var out ListPage
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(boardKey)))
		if err != nil {
			return err
		}
		if page.Limit == 0 {
			if limit, err = defaultListLimit(ctx, q); err != nil {
				return err
			}
		}
		ids, err := in.resolve(ctx, q, b)
		if err != nil {
			return err
		}
		rows, err := listRows(ctx, q, b, in, ids, after, limit+1)
		if err != nil {
			return fmt.Errorf("ticket: list %s: %w", b.key, err)
		}
		if len(rows) > limit {
			rows = rows[:limit]
			out.NextCursor = rowKey(rows[limit-1]).cursor()
		}
		out.Tickets, err = listedTickets(ctx, q, b, rows)
		return err
	})
	if err != nil {
		return ListPage{}, err
	}
	return out, nil
}

func (s *Service) ListOpen(ctx context.Context, accountID int64, boardKey string, filter Filter, numbers []int64) ([]ListedTicket, error) {
	if accountID == 0 {
		return nil, errs.ErrIdentityNotResolved
	}
	if len(numbers) > MaxPageLimit {
		return nil, errTooManyNumbers
	}
	in, err := filter.parse(nil)
	if err != nil {
		return nil, err
	}
	var out []ListedTicket
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		b, err := memberBoard(ctx, q, accountID, strings.ToUpper(strings.TrimSpace(boardKey)))
		if err != nil {
			return err
		}
		ids, err := in.resolve(ctx, q, b)
		if err != nil {
			return err
		}
		found, err := q.ListOpenTicketsByNumber(ctx, db.ListOpenTicketsByNumberParams{
			BoardID:       b.id,
			LabelName:     in.label,
			Priority:      in.priority,
			AssigneeID:    ids.assignee,
			HolderID:      ids.holder,
			AiProductID:   ids.product,
			EpicID:        ids.epic,
			NoOpenEpic:    in.noOpenEpic,
			Blocked:       in.blocked,
			Flagged:       in.flagged,
			Search:        in.search,
			TicketNumbers: numbers,
		})
		if err != nil {
			return fmt.Errorf("ticket: list tickets of %s by number: %w", b.key, err)
		}
		rows := make([]db.ListColumnTicketsRow, len(found))
		for i, row := range found {
			rows[i] = db.ListColumnTicketsRow(row)
		}
		out, err = listedTickets(ctx, q, b, rows)
		return err
	})
	return out, err
}

func defaultListLimit(ctx context.Context, q *store.Queries) (int, error) {
	v, err := settings.Resolve(ctx, q, 0, settings.ListDefaultLimit)
	if err != nil {
		return 0, err
	}
	n, ok := v.(int64)
	if !ok {
		return 0, fmt.Errorf("ticket: setting %s holds %T, not a number", settings.ListDefaultLimit, v)
	}
	return int(min(n, MaxPageLimit)), nil
}

func listRows(ctx context.Context, q *store.Queries, b ticketBoard, in filterInput, ids filterIDs, after listKey, limit int) ([]db.ListColumnTicketsRow, error) {
	var out []db.ListColumnTicketsRow
	for _, section := range in.columns[slices.Index(in.columns, after.section):] {
		if section != after.section {
			after = startOf(section)
		}
		params := db.ListColumnTicketsParams{
			BoardID:        b.id,
			Stage:          string(section),
			AfterPriority:  after.priority,
			AfterRank:      after.rank,
			AfterCreatedAt: after.createdAt,
			AfterID:        after.id,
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
			MaxRows:        int64(limit - len(out)),
		}
		rows, err := sectionRows(ctx, q, section, params)
		if err != nil {
			return nil, err
		}
		if out = append(out, rows...); len(out) >= limit {
			break
		}
	}
	return out, nil
}

func sectionRows(ctx context.Context, q *store.Queries, section Column, p db.ListColumnTicketsParams) ([]db.ListColumnTicketsRow, error) {
	if section != sectionClosed {
		return q.ListColumnTickets(ctx, p)
	}
	closed, err := q.ListClosedTickets(ctx, db.ListClosedTicketsParams{
		BoardID:        p.BoardID,
		AfterPriority:  p.AfterPriority,
		AfterRank:      p.AfterRank,
		AfterCreatedAt: p.AfterCreatedAt,
		AfterID:        p.AfterID,
		LabelName:      p.LabelName,
		Priority:       p.Priority,
		AssigneeID:     p.AssigneeID,
		HolderID:       p.HolderID,
		AiProductID:    p.AiProductID,
		EpicID:         p.EpicID,
		NoOpenEpic:     p.NoOpenEpic,
		Blocked:        p.Blocked,
		Flagged:        p.Flagged,
		Search:         p.Search,
		MaxRows:        p.MaxRows,
	})
	if err != nil {
		return nil, err
	}
	rows := make([]db.ListColumnTicketsRow, len(closed))
	for i, row := range closed {
		rows[i] = db.ListColumnTicketsRow(row)
	}
	return rows, nil
}

func rowKey(row db.ListColumnTicketsRow) listKey {
	k := listKey{section: Column(row.Stage), priority: row.Priority, createdAt: row.CreatedAt, id: row.ID, rank: row.Rank}
	if row.Closed == 1 {
		k.section = sectionClosed
	}
	return k
}

func listedTickets(ctx context.Context, q *store.Queries, b ticketBoard, rows []db.ListColumnTicketsRow) ([]ListedTicket, error) {
	ids := make([]int64, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	labels, err := q.ListLabelsOfTickets(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("ticket: list labels of %s: %w", b.key, err)
	}
	named := make(map[int64][]string, len(rows))
	for _, l := range labels {
		named[l.TicketID] = append(named[l.TicketID], l.Name)
	}
	pulls, err := pullRequestsOf(ctx, q, ids)
	if err != nil {
		return nil, err
	}
	out := make([]ListedTicket, 0, len(rows))
	for _, row := range rows {
		priority := priorityAt(row.Priority)
		if priority == "" {
			return nil, fmt.Errorf("%w: %d", errBadPriority, row.Priority)
		}
		t := ListedTicket{
			Ref:       Ref(b.key, row.Number),
			Number:    row.Number,
			Title:     row.Title,
			Column:    Column(row.Stage),
			Closed:    row.Closed == 1,
			Priority:  priority,
			Place:     Place{Priority: row.Priority, Rank: row.Rank, CreatedAt: row.CreatedAt, ID: row.ID},
			Labels:    named[row.ID],
			Blocked:   row.UnfinishedBlockers > 0,
			Attention: row.Attention == 1,
			AIAgent:   row.ProductKey.String,
			AIModel:   row.ModelKey.String,

			PullRequests: pulls[row.ID],
		}
		if row.EpicNumber.Valid {
			t.Epic = EpicRef(b.key, row.EpicNumber.Int64)
			t.EpicTitle, t.EpicColour = row.EpicTitle.String, row.EpicColour.String
		}
		if row.HolderName.Valid {
			t.Holder = &Person{Name: row.HolderName.String, Kind: row.HolderKind.String}
		}
		if row.AssigneeName.Valid {
			t.Assignee = &Person{Name: row.AssigneeName.String, Kind: row.AssigneeKind.String}
		}
		out = append(out, t)
	}
	return out, nil
}
