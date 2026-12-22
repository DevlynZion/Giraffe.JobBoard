package epic

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionCreate = "epic.create"
	ActionEdit   = "epic.edit"
	ActionClose  = ticket.ActionCloseEpic
	ActionReopen = "epic.reopen"
	ActionDelete = "epic.delete"
)

const (
	FieldEpic               = "epic"
	FieldTitle              = "title"
	FieldDescription        = "description"
	FieldColour             = "colour"
	FieldState              = "state"
	FieldConfirmOpenTickets = "confirm_open_tickets"
)

type State string

const (
	Open   State = "open"
	Closed State = "closed"
)

var Palette = [12]string{"blue", "orange", "green", "red", "purple", "teal", "pink", "yellow", "indigo", "lime", "brown", "cyan"}

var (
	errNoBoard = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
	errMoved   = errors.New("epic: the epic changed during the write")
)

type Progress struct {
	Backlog    int64
	Ready      int64
	InProgress int64
	Review     int64
	Done       int64
	Closed     int64
	Total      int64
	Blocked    int64
	Flagged    int64
}

func (p Progress) Finished() int64 {
	return p.Done + p.Closed
}

func (p Progress) Percent() (percent int64, ok bool) {
	if p.Total == 0 {
		return 0, false
	}
	return p.Finished() * 100 / p.Total, true
}

type Summary struct {
	ID          int64
	Ref         string
	BoardID     int64
	BoardKey    string
	Number      int64
	Title       string
	Colour      string
	State       State
	Branch      string
	BaseBranch  string
	MergeTicket *MergeTicket
	Progress    Progress
	Revision    int64
	CreatedAt   time.Time
	CreatedBy   string
	UpdatedAt   time.Time
	UpdatedBy   string
	ClosedAt    time.Time
	ClosedBy    string
}

type Epic struct {
	Summary
	Description     string
	DescriptionBlob []byte `json:"-"`
}

type Service struct {
	store    *store.Store
	pipeline *write.Pipeline
	tickets  *ticket.Service
	stepUps  *stepup.Service
}

func New(st *store.Store, p *write.Pipeline, tickets *ticket.Service, stepUps *stepup.Service) *Service {
	return &Service{store: st, pipeline: p, tickets: tickets, stepUps: stepUps}
}

func (s *Service) Show(ctx context.Context, accountID int64, id string) (Epic, error) {
	if accountID == 0 {
		return Epic{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ticket.ParseEpicRef(id)
	if err != nil {
		return Epic{}, err
	}
	var e Epic
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		e, err = load(ctx, q, accountID, key, number)
		return err
	})
	return e, err
}

func (s *Service) SetTicketEpic(ctx context.Context, a ticket.Actor, ticketID, epicID string) (ticket.Ticket, error) {
	return s.tickets.SetEpic(ctx, a, ticketID, epicID)
}

func (s *Service) do(ctx context.Context, a ticket.Actor, fn func(w *write.W) (Epic, error)) (Epic, error) {
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		e, err := fn(w)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(e)
		if err != nil {
			return write.Result{}, fmt.Errorf("epic: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Epic{}, err
	}
	var e Epic
	if err := json.Unmarshal(result.Response, &e); err != nil {
		return Epic{}, fmt.Errorf("epic: decode result: %w", err)
	}
	return e, nil
}

func (s *Service) change(ctx context.Context, a ticket.Actor, id string, action authz.Action, fn func(w *write.W, e Epic) error) (Epic, error) {
	if a.Principal.AccountID == 0 {
		return Epic{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ticket.ParseEpicRef(id)
	if err != nil {
		return Epic{}, err
	}
	return s.do(ctx, a, func(w *write.W) (Epic, error) {
		e, err := load(w.Context(), w.Queries(), a.Principal.AccountID, key, number)
		if err != nil {
			return Epic{}, err
		}
		if err := can(w.Context(), a.Principal, action); err != nil {
			return Epic{}, err
		}
		if err := fn(w, e); err != nil {
			return Epic{}, err
		}
		return load(w.Context(), w.Queries(), a.Principal.AccountID, key, number)
	})
}

func can(ctx context.Context, p auth.Principal, action authz.Action) error {
	return authz.Can(ctx, p, action, authz.Target{Member: true})
}

func load(ctx context.Context, q *store.Queries, accountID int64, key string, number int64) (Epic, error) {
	row, err := q.GetMemberEpic(ctx, db.GetMemberEpicParams{Key: key, EpicNumber: number, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return Epic{}, errs.With(errs.ErrNotFound, errs.Details{Field: FieldEpic, Reason: "no such epic " + ticket.EpicRef(key, number)})
	}
	if err != nil {
		return Epic{}, fmt.Errorf("epic: read %s: %w", ticket.EpicRef(key, number), err)
	}
	found, err := summaries(ctx, q, []db.GetMemberEpicRow{row})
	if err != nil {
		return Epic{}, err
	}
	e := Epic{Summary: found[0], DescriptionBlob: row.DescriptionBlob}
	if len(row.DescriptionBlob) > 0 {
		if e.Description, err = q.GetTicketText(ctx, row.DescriptionBlob); err != nil {
			return Epic{}, fmt.Errorf("epic: read the description of %s: %w", e.Ref, err)
		}
	}
	return e, nil
}

func summaries(ctx context.Context, q *store.Queries, rows []db.GetMemberEpicRow) ([]Summary, error) {
	ids := make([]sql.NullInt64, len(rows))
	for i, row := range rows {
		ids[i] = nullInt(row.ID)
	}
	counts, err := q.CountEpicTickets(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("epic: count tickets: %w", err)
	}
	progress := make(map[int64]Progress, len(rows))
	for _, c := range counts {
		p := progress[c.EpicID.Int64]
		if err := p.add(c); err != nil {
			return nil, err
		}
		progress[c.EpicID.Int64] = p
	}
	out := make([]Summary, len(rows))
	for i, row := range rows {
		out[i] = Summary{
			ID:          row.ID,
			Ref:         ticket.EpicRef(row.BoardKey, row.Number),
			BoardID:     row.BoardID,
			BoardKey:    row.BoardKey,
			Number:      row.Number,
			Title:       row.Title,
			Colour:      row.Colour.String,
			State:       State(row.State),
			Branch:      row.Branch.String,
			BaseBranch:  row.BaseBranch,
			MergeTicket: mergeTicket(row),
			Progress:    progress[row.ID],
			Revision:    row.Revision,
			CreatedAt:   time.UnixMilli(row.CreatedAt).UTC(),
			CreatedBy:   row.CreatedByName.String,
			UpdatedAt:   time.UnixMilli(row.UpdatedAt).UTC(),
			UpdatedBy:   row.UpdatedByName.String,
			ClosedBy:    row.ClosedByName.String,
		}
		if row.ClosedAt.Valid {
			out[i].ClosedAt = time.UnixMilli(row.ClosedAt.Int64).UTC()
		}
	}
	return out, nil
}

func (p *Progress) add(c db.CountEpicTicketsRow) error {
	p.Total += c.Tickets
	p.Blocked += c.Blocked
	p.Flagged += c.Flagged
	if c.Closed == 1 {
		p.Closed += c.Tickets
		return nil
	}
	columns := map[ticket.Column]*int64{
		ticket.Backlog:    &p.Backlog,
		ticket.Ready:      &p.Ready,
		ticket.InProgress: &p.InProgress,
		ticket.Review:     &p.Review,
		ticket.Done:       &p.Done,
	}
	count, ok := columns[ticket.Column(c.Stage)]
	if !ok {
		return fmt.Errorf("epic: unknown column %q", c.Stage)
	}
	*count += c.Tickets
	return nil
}

func parseColour(s string) (string, error) {
	colour := strings.ToLower(strings.TrimSpace(s))
	if !slices.Contains(Palette[:], colour) {
		return "", errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldColour, Reason: "must be one of " + strings.Join(Palette[:], ", ")})
	}
	return colour, nil
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}
