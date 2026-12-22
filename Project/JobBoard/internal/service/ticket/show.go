package ticket

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

func (s *Service) Show(ctx context.Context, accountID int64, id string) (Ticket, error) {
	if accountID == 0 {
		return Ticket{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ParseRef(id)
	if err != nil {
		return Ticket{}, err
	}
	var t Ticket
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if t, err = load(ctx, q, accountID, key, number); err != nil {
			return err
		}
		page, err := listComments(ctx, q, t.ID, t.Ref, DefaultPageLimit, pageKey{})
		if err != nil {
			return fmt.Errorf("ticket: read %s: %w", t.Ref, err)
		}
		t.CommentPage = &page
		return nil
	})
	return t, err
}

type loader struct {
	ctx   context.Context
	q     *store.Queries
	names map[int64]string
}

func memberTicket(ctx context.Context, q *store.Queries, accountID int64, key string, number int64) (db.GetMemberTicketRow, error) {
	row, err := q.GetMemberTicket(ctx, db.GetMemberTicketParams{Key: key, TicketNumber: number, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return db.GetMemberTicketRow{}, errs.With(errs.ErrNotFound, errs.Details{Field: "ticket", Reason: "no such ticket " + Ref(key, number)})
	}
	if err != nil {
		return db.GetMemberTicketRow{}, fmt.Errorf("ticket: read %s: %w", Ref(key, number), err)
	}
	return row, nil
}

func load(ctx context.Context, q *store.Queries, accountID int64, key string, number int64) (Ticket, error) {
	row, err := memberTicket(ctx, q, accountID, key, number)
	if err != nil {
		return Ticket{}, err
	}
	l := &loader{ctx: ctx, q: q, names: map[int64]string{}}
	return l.ticket(row)
}

func (l *loader) ticket(row db.GetMemberTicketRow) (Ticket, error) {
	priority := priorityAt(row.Priority)
	if priority == "" {
		return Ticket{}, fmt.Errorf("%w: %d", errBadPriority, row.Priority)
	}
	t := Ticket{
		ID:                 row.ID,
		Ref:                Ref(row.BoardKey, row.Number),
		BoardID:            row.BoardID,
		BoardKey:           row.BoardKey,
		Number:             row.Number,
		Title:              row.Title,
		Column:             Column(row.Stage),
		Closed:             row.Closed == 1,
		CloseReason:        row.CloseReason.String,
		Priority:           priority,
		Rank:               row.Rank,
		MergeTicket:        row.IsMergeTicket == 1,
		Branch:             row.Branch.String,
		BaseBranch:         row.BaseBranch.String,
		BaseBranchSource:   row.BaseBranchSource,
		UnfinishedBlockers: row.UnfinishedBlockers,
		Attention:          row.Attention == 1,
		AttentionReason:    row.AttentionReason.String,
		ApprovedAt:         optionalTime(row.ApprovedAt),
		Revision:           row.Revision,
		CreatedAt:          millis(row.CreatedAt),
		UpdatedAt:          millis(row.UpdatedAt),
		DoneAt:             optionalTime(row.DoneAt),
		ClosedAt:           optionalTime(row.ClosedAt),
	}
	if t.BaseBranch == "" {
		t.BaseBranch = row.BoardDefaultBranch
	}
	steps := []func() error{
		func() error { return l.description(&t, row.DescriptionBlob) },
		func() error { return l.people(&t, row) },
		func() error { return l.holds(&t) },
		func() error { return l.epic(&t, row.EpicID) },
		func() error { return l.catalogue(&t, row.AiProductID, row.AiModelID) },
		func() error { return l.lists(&t) },
		func() error { return l.dependencies(&t) },
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return Ticket{}, fmt.Errorf("ticket: read %s: %w", t.Ref, err)
		}
	}
	return t, nil
}

func (l *loader) description(t *Ticket, hash []byte) error {
	if len(hash) == 0 {
		return nil
	}
	content, err := l.q.GetTicketText(l.ctx, hash)
	if err != nil {
		return fmt.Errorf("description: %w", err)
	}
	t.Description = content
	return nil
}

func (l *loader) people(t *Ticket, row db.GetMemberTicketRow) error {
	for _, p := range []struct {
		id  sql.NullInt64
		out *string
	}{
		{row.AssigneeID, &t.Assignee},
		{row.AuthorID, &t.Author},
		{row.ApprovedBy, &t.ApprovedBy},
		{row.CreatedBy, &t.CreatedBy},
		{row.UpdatedBy, &t.UpdatedBy},
		{row.ClosedBy, &t.ClosedBy},
	} {
		name, err := l.name(p.id)
		if err != nil {
			return err
		}
		*p.out = name
	}
	return nil
}

func (l *loader) name(id sql.NullInt64) (string, error) {
	if !id.Valid {
		return "", nil
	}
	if name, ok := l.names[id.Int64]; ok {
		return name, nil
	}
	name, err := l.q.GetTicketAccountName(l.ctx, id.Int64)
	if err != nil {
		return "", fmt.Errorf("account %d: %w", id.Int64, err)
	}
	l.names[id.Int64] = name
	return name, nil
}

func (l *loader) holds(t *Ticket) error {
	hold, err := l.q.GetTicketHold(l.ctx, t.ID)
	switch {
	case err == nil:
		t.Claim = &Hold{Kind: hold.Kind, Holder: hold.Name, HolderID: hold.AccountID, ClaimedAt: millis(hold.ClaimedAt)}
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("claim: %w", err)
	}
	reviewer, err := l.q.GetTicketReviewer(l.ctx, t.ID)
	switch {
	case err == nil:
		t.Reviewer = &Hold{Kind: "review", Holder: reviewer.Name, HolderID: reviewer.AccountID, ClaimedAt: millis(reviewer.ClaimedAt)}
	case !errors.Is(err, sql.ErrNoRows):
		return fmt.Errorf("review claim: %w", err)
	}
	return nil
}

func (l *loader) epic(t *Ticket, id sql.NullInt64) error {
	if !id.Valid {
		return nil
	}
	e, err := l.q.GetTicketEpic(l.ctx, id.Int64)
	if err != nil {
		return fmt.Errorf("epic: %w", err)
	}
	t.Epic = &Epic{Ref: t.BoardKey + "-E" + strconv.FormatInt(e.Number, 10), Number: e.Number, Title: e.Title}
	return nil
}

func (l *loader) catalogue(t *Ticket, product, model sql.NullInt64) error {
	if product.Valid {
		p, err := l.q.GetTicketAIProduct(l.ctx, product.Int64)
		if err != nil {
			return fmt.Errorf("AI agent: %w", err)
		}
		t.AIAgent = &CatalogueEntry{Key: p.ProductKey, Name: p.DisplayName}
	}
	if model.Valid {
		m, err := l.q.GetTicketAIModel(l.ctx, model.Int64)
		if err != nil {
			return fmt.Errorf("AI model: %w", err)
		}
		t.AIModel = &CatalogueEntry{Key: m.ModelKey, Name: m.DisplayName}
	}
	return nil
}

func (l *loader) lists(t *Ticket) error {
	labels, err := l.q.ListTicketLabels(l.ctx, t.ID)
	if err != nil {
		return fmt.Errorf("labels: %w", err)
	}
	t.Labels = labels
	links, err := l.q.ListTicketLinks(l.ctx, t.ID)
	if err != nil {
		return fmt.Errorf("links: %w", err)
	}
	t.Links = make([]Link, 0, len(links))
	for _, link := range links {
		t.Links = append(t.Links, Link{Kind: link.Kind, Value: link.Value})
	}
	subtasks, err := listSubtasks(l.ctx, l.q, t.ID)
	if err != nil {
		return err
	}
	t.Subtasks = Subtasks{Total: int64(len(subtasks)), Items: subtasks}
	for _, s := range subtasks {
		if s.Done {
			t.Subtasks.Done++
		}
	}
	comments, err := l.q.CountTicketComments(l.ctx, t.ID)
	if err != nil {
		return fmt.Errorf("comments: %w", err)
	}
	t.Comments = comments
	return nil
}

func (l *loader) dependencies(t *Ticket) error {
	blockers, err := l.q.ListTicketBlockers(l.ctx, t.ID)
	if err != nil {
		return fmt.Errorf("blockers: %w", err)
	}
	t.BlockedBy = make([]Related, 0, len(blockers))
	for _, b := range blockers {
		t.BlockedBy = append(t.BlockedBy, related(t.BoardKey, b.Number, b.Title, b.Stage, b.Closed))
	}
	blocks, err := l.q.ListTicketBlocks(l.ctx, t.ID)
	if err != nil {
		return fmt.Errorf("blocked tickets: %w", err)
	}
	t.Blocks = make([]Related, 0, len(blocks))
	for _, b := range blocks {
		t.Blocks = append(t.Blocks, related(t.BoardKey, b.Number, b.Title, b.Stage, b.Closed))
	}
	return nil
}

func related(boardKey string, number int64, title, stage string, closed int64) Related {
	r := Related{Ref: Ref(boardKey, number), Number: number, Title: title, Column: Column(stage), Closed: closed == 1}
	r.Finished = r.Closed || r.Column == Done
	return r
}

func optionalTime(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return millis(v.Int64)
}
