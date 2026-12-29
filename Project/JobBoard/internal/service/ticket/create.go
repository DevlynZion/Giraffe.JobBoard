package ticket

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/rank"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/secretscan"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const maxNumberAttempts = 5

var (
	errNoBoard     = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
	errColumn      = errs.With(errs.ErrInvalidInput, errs.Details{Field: "column", Reason: "a new ticket starts in backlog or ready"})
	errPriority    = errs.With(errs.ErrInvalidInput, errs.Details{Field: "priority", Reason: "must be urgent, high, medium or low"})
	errTitleLines  = errs.With(errs.ErrInvalidInput, errs.Details{Field: "title", Reason: "must be one line"})
	errCounterBusy = errs.With(errs.ErrConflict, errs.Details{Field: "board", Reason: "the board's ticket counter kept moving; try again"})
	errNumberMoved = errors.New("ticket: the board's ticket counter moved")
	errBadPriority = errors.New("ticket: stored priority is out of range")
	errBadDefault  = errors.New("ticket: default_priority setting is not a priority")
)

type input struct {
	title       string
	description string
	priority    Priority
	column      Column
	epic        string
	branch      string
	baseBranch  string
	merge       bool
	confirm     bool
}

type ticketBoard struct {
	id               int64
	key              string
	defaultBranch    string
	nextTicketNumber int64
	triage           bool
}

type created struct {
	ID          string         `json:"id"`
	Title       string         `json:"title"`
	Description *write.BlobRef `json:"description,omitempty"`
	Column      Column         `json:"column"`
	Priority    Priority       `json:"priority"`
	Rank        string         `json:"rank"`
	Epic        string         `json:"epic,omitempty"`
}

type createdEvent struct {
	created
	EpicID int64 `json:"epic_id,omitempty"`
}

func (s *Service) Create(ctx context.Context, a Actor, boardKey string, f Fields) (Ticket, error) {
	if a.Principal.AccountID == 0 {
		return Ticket{}, errs.ErrIdentityNotResolved
	}
	in, err := createInput(f)
	if err != nil {
		return Ticket{}, err
	}
	key := strings.ToUpper(strings.TrimSpace(boardKey))
	var t Ticket
	err = s.WithNumber(ctx, a.Principal.AccountID, key, func(mark int64) error {
		var err error
		t, err = s.create(ctx, a, key, in, mark)
		return err
	})
	return t, err
}

func (s *Service) WithNumber(ctx context.Context, accountID int64, boardKey string, fn func(mark int64) error) error {
	return s.WithNumbers(ctx, accountID, boardKey, 1, fn)
}

func (s *Service) WithNumbers(ctx context.Context, accountID int64, boardKey string, count int64, fn func(mark int64) error) error {
	for range maxNumberAttempts {
		var b ticketBoard
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			b, err = memberBoard(ctx, q, accountID, boardKey)
			return err
		})
		if err != nil {
			return err
		}
		mark, err := s.store.ReserveNumber(ctx, b.key, store.CounterTicket, b.nextTicketNumber+count-1)
		if err != nil {
			return fmt.Errorf("ticket: reserve a number: %w", err)
		}
		if err := fn(mark); !errors.Is(err, errNumberMoved) {
			return err
		}
	}
	return errCounterBusy
}

func (s *Service) create(ctx context.Context, a Actor, key string, in input, mark int64) (Ticket, error) {
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		b, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return write.Result{}, err
		}
		if b.nextTicketNumber > mark {
			return write.Result{}, errNumberMoved
		}
		priority, err := checkCreate(ctx, q, a.Principal, b, in)
		if err != nil {
			return write.Result{}, err
		}
		epic, err := createEpic(ctx, q, a.Principal, b, in.epic)
		if err != nil {
			return write.Result{}, err
		}
		id, err := insert(w, b, in, priority, epic)
		if err != nil {
			return write.Result{}, err
		}
		if err := joinMerge(w, a.Principal, b, epic, id, Ref(b.key, b.nextTicketNumber)); err != nil {
			return write.Result{}, err
		}
		t, err := load(ctx, q, a.Principal.AccountID, b.key, b.nextTicketNumber)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(t)
		if err != nil {
			return write.Result{}, fmt.Errorf("ticket: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return Ticket{}, err
	}
	var t Ticket
	if err := json.Unmarshal(result.Response, &t); err != nil {
		return Ticket{}, fmt.Errorf("ticket: decode result: %w", err)
	}
	return t, nil
}

func checkCreate(ctx context.Context, q *store.Queries, p auth.Principal, b ticketBoard, in input) (Priority, error) {
	target, err := boardTarget(ctx, q, b)
	if err != nil {
		return "", err
	}
	if err := authz.Can(ctx, p, authz.CreateInBacklog, target); err != nil {
		return "", err
	}
	fallback, err := defaultPriority(ctx, q, b.id)
	if err != nil {
		return "", err
	}
	priority := in.priority
	if priority == "" {
		priority = fallback
	}
	if in.column == Ready {
		if err := authz.Can(ctx, p, authz.CreateInReady, target); err != nil {
			return "", err
		}
	}
	if priority.raised() && priority.level() < fallback.level() {
		if err := authz.Can(ctx, p, authz.RaisePriority, target); err != nil {
			return "", err
		}
	}
	if err := checkSecrets(in); err != nil {
		return "", err
	}
	return priority, nil
}

func boardTarget(ctx context.Context, q *store.Queries, b ticketBoard) (authz.Target, error) {
	approve, err := boolSetting(ctx, q, b.id, settings.PolicyAgentsApproveReady)
	if err != nil {
		return authz.Target{}, err
	}
	raise, err := boolSetting(ctx, q, b.id, settings.PolicyAgentsRaisePrio)
	if err != nil {
		return authz.Target{}, err
	}
	return authz.Target{
		Member:   true,
		Triage:   b.triage,
		Policies: authz.Policies{AgentsApproveReady: approve, AgentsRaisePriority: raise},
	}, nil
}

func boolSetting(ctx context.Context, q *store.Queries, boardID int64, key string) (bool, error) {
	v, err := settings.Resolve(ctx, q, boardID, key)
	if err != nil {
		return false, err
	}
	b, ok := v.(bool)
	if !ok {
		return false, fmt.Errorf("ticket: setting %s holds %T, not a switch", key, v)
	}
	return b, nil
}

func defaultPriority(ctx context.Context, q *store.Queries, boardID int64) (Priority, error) {
	v, err := settings.Resolve(ctx, q, boardID, settings.DefaultPriority)
	if err != nil {
		return "", err
	}
	s, _ := v.(string)
	p, ok := ParsePriority(s)
	if !ok {
		return "", fmt.Errorf("%w: %v", errBadDefault, v)
	}
	return p, nil
}

type fieldText struct {
	field string
	value string
}

func checkSecrets(in input) error {
	return checkSecretTexts(in.confirm, fieldText{"title", in.title}, fieldText{"description", in.description})
}

func checkSecretTexts(confirm bool, texts ...fieldText) error {
	if confirm {
		return nil
	}
	for _, text := range texts {
		findings := secretscan.Scan(text.value)
		if len(findings) == 0 {
			continue
		}
		found := make([]string, len(findings))
		for i, f := range findings {
			found[i] = f.String()
		}
		return errs.With(errs.ErrPossibleSecret, errs.Details{
			Field:  text.field,
			Reason: fmt.Sprintf("the %s looks like it contains a credential (%s); remove it, or confirm the possible secret to save it anyway", text.field, strings.Join(found, ", ")),
		})
	}
	return nil
}

func insert(w *write.W, b ticketBoard, in input, priority Priority, epic boardEpic) (int64, error) {
	ctx, q := w.Context(), w.Queries()
	at := w.Now().UnixMilli()
	by := nullInt(w.Meta().ActorID)
	var blob []byte
	var blobRef *write.BlobRef
	if in.description != "" {
		hash, err := w.PutText(in.description)
		if err != nil {
			return 0, err
		}
		blob = hash
		ref := write.Blob(hash)
		blobRef = &ref
	}
	position, err := endRank(ctx, q, b.id, in.column)
	if err != nil {
		return 0, err
	}
	taken, err := q.TakeTicketNumber(ctx, db.TakeTicketNumberParams{ID: b.id, NextTicketNumber: b.nextTicketNumber})
	if err != nil {
		return 0, fmt.Errorf("ticket: take number: %w", err)
	}
	if taken != 1 {
		return 0, errNumberMoved
	}
	var approvedAt, approvedBy sql.NullInt64
	if in.column == Ready {
		approvedAt, approvedBy = sql.NullInt64{Int64: at, Valid: true}, by
	}
	base, source := newBaseBranch(b, in, epic)
	id, err := q.InsertTicket(ctx, db.InsertTicketParams{
		BoardID:          b.id,
		Number:           b.nextTicketNumber,
		Title:            in.title,
		DescriptionBlob:  blob,
		Stage:            string(in.column),
		Priority:         priority.level(),
		Rank:             position,
		Branch:           sql.NullString{String: in.branch, Valid: in.branch != ""},
		BaseBranch:       sql.NullString{String: base, Valid: base != ""},
		BaseBranchSource: source,
		EpicID:           nullInt(epic.id),
		IsMergeTicket:    mergeFlag(in.merge),
		ApprovedAt:       approvedAt,
		ApprovedBy:       approvedBy,
		CreatedAt:        at,
		CreatedBy:        by,
		UpdatedAt:        at,
		UpdatedBy:        by,
	})
	if err != nil {
		return 0, fmt.Errorf("ticket: insert: %w", err)
	}
	ref := Ref(b.key, b.nextTicketNumber)
	value := created{ID: ref, Title: in.title, Description: blobRef, Column: in.column, Priority: priority, Rank: position, Epic: epic.ref}
	err = w.Activity(write.ActivityEntry{
		BoardID:  b.id,
		TicketID: id,
		EpicID:   epic.id,
		Action:   ActionCreate,
		NewValue: value,
		Message:  fmt.Sprintf("Created %s %q in %s", ref, in.title, columnName(in.column)),
	})
	if err != nil {
		return 0, err
	}
	if err := touchEpic(w, epic.id); err != nil {
		return 0, err
	}
	return id, w.Event(b.id, write.EntityTicket, id, createdEvent{created: value, EpicID: epic.id})
}

func newBaseBranch(b ticketBoard, in input, epic boardEpic) (branch, source string) {
	switch {
	case in.baseBranch != "":
		return in.baseBranch, sourceManual
	case epic.branch != "":
		return epic.branch, sourceEpic
	}
	return b.defaultBranch, sourceBoard
}

func mergeFlag(merge bool) int64 {
	if merge {
		return 1
	}
	return 0
}

func endRank(ctx context.Context, q *store.Queries, boardID int64, column Column) (string, error) {
	last, err := q.LastTicketRank(ctx, db.LastTicketRankParams{BoardID: boardID, Stage: string(column), MovingID: 0})
	if err != nil {
		return "", fmt.Errorf("ticket: read last rank: %w", err)
	}
	if last == "" {
		return rank.First(), nil
	}
	position, err := rank.Between(last, "")
	if err != nil {
		return "", fmt.Errorf("ticket: rank after %q: %w", last, err)
	}
	return position, nil
}

func columnName(c Column) string {
	switch c {
	case Backlog:
		return "Backlog"
	case Ready:
		return "Ready"
	case InProgress:
		return "In Progress"
	case Review:
		return "Review"
	case Done:
		return "Done"
	}
	return string(c)
}

func createInput(f Fields) (input, error) {
	in := input{title: strings.TrimSpace(f.Title), description: f.Description, epic: strings.TrimSpace(f.Epic), confirm: f.ConfirmPossibleSecret}
	if err := validate.Title(in.title); err != nil {
		return input{}, err
	}
	if strings.ContainsAny(in.title, "\r\n") {
		return input{}, errTitleLines
	}
	if strings.TrimSpace(in.description) == "" {
		in.description = ""
	}
	if err := validate.Description(in.description); err != nil {
		return input{}, err
	}
	switch Column(strings.ToLower(strings.TrimSpace(f.Column))) {
	case "", Backlog:
		in.column = Backlog
	case Ready:
		in.column = Ready
	default:
		return input{}, errColumn
	}
	if strings.TrimSpace(f.Priority) != "" {
		p, ok := ParsePriority(f.Priority)
		if !ok {
			return input{}, errPriority
		}
		in.priority = p
	}
	return in, nil
}

func memberBoard(ctx context.Context, q *store.Queries, accountID int64, key string) (ticketBoard, error) {
	row, err := q.GetTicketBoard(ctx, db.GetTicketBoardParams{Key: key, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return ticketBoard{}, errNoBoard
	}
	if err != nil {
		return ticketBoard{}, fmt.Errorf("ticket: read board: %w", err)
	}
	return ticketBoard{
		id:               row.ID,
		key:              row.Key,
		defaultBranch:    row.DefaultBranch,
		nextTicketNumber: row.NextTicketNumber,
		triage:           row.Triage == 1,
	}, nil
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}
