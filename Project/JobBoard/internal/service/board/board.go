package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	MaxNameRunes  = 200
	DefaultBranch = "main"

	ActionCreate    = "board.create"
	ActionUpdate    = "board.update"
	ActionArchive   = "board.archive"
	ActionRestore   = "board.restore"
	ActionAddMember = "board.add_member"
)

type Board struct {
	ID               int64
	Key              string
	Name             string
	DefaultBranch    string
	NextTicketNumber int64
	Archived         bool
	ArchivedAt       time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

func (b Board) KeyEditable() bool {
	return b.NextTicketNumber <= 1
}

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
	SourceIP  string
}

type Changes struct {
	Key           *string
	Name          *string
	DefaultBranch *string
}

var (
	errNoBoard       = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
	errNoAccount     = errs.With(errs.ErrNotFound, errs.Details{Field: "account", Reason: "no such account"})
	errKeyTaken      = errs.With(errs.ErrInvalidInput, errs.Details{Field: "key", Reason: "this board key is or was used by another board; keys are never reused"})
	errKeyLocked     = errs.With(errs.ErrConflict, errs.Details{Field: "key", Reason: "the board key cannot change once the board has had a ticket"})
	errNotHuman      = errs.With(errs.ErrForbidden, errs.Details{Reason: "creating and changing boards is for human accounts only"})
	errNoAdmin       = errs.With(errs.ErrForbidden, errs.Details{Reason: "this token has no administrative scope; use a token from the credential store"})
	errNothing       = errs.With(errs.ErrInvalidInput, errs.Details{Reason: "nothing to change"})
	errArchived      = errs.With(errs.ErrConflict, errs.Details{Field: "board", Reason: "the board is already archived"})
	errNotArchived   = errs.With(errs.ErrConflict, errs.Details{Field: "board", Reason: "the board is not archived"})
	errNoKeys        = errs.With(errs.ErrInvalidInput, errs.Details{Field: "repo_name", Reason: "no free board key can be made from this name"})
	errNotConfigured = errors.New("board: step-up confirmation is not configured")
)

type Service struct {
	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service) *Service {
	return &Service{store: st, pipeline: p, stepUps: stepUps}
}

type plan[T any] struct {
	params      any
	description string
	apply       func(w *write.W) (T, error)
}

type createParams struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
}

func (s *Service) Create(ctx context.Context, a Actor, key, name, defaultBranch string) (Board, error) {
	return s.admin(ctx, a, ActionCreate, func(ctx context.Context, q *store.Queries) (plan[Board], error) {
		params, err := createInput(key, name, defaultBranch)
		if err != nil {
			return plan[Board]{}, err
		}
		if err := s.checkKeyFree(ctx, q, params.Key, 0); err != nil {
			return plan[Board]{}, err
		}
		return plan[Board]{
			params:      params,
			description: fmt.Sprintf("Create board %s %q with default branch %s", params.Key, params.Name, params.DefaultBranch),
			apply:       func(w *write.W) (Board, error) { return create(w, params) },
		}, nil
	})
}

func create(w *write.W, params createParams) (Board, error) {
	ctx, q := w.Context(), w.Queries()
	at := w.Now().UnixMilli()
	by := nullInt(w.Meta().ActorID)
	id, err := q.InsertBoard(ctx, db.InsertBoardParams{
		Key:           params.Key,
		Name:          params.Name,
		DefaultBranch: params.DefaultBranch,
		CreatedAt:     at,
		CreatedBy:     by,
		UpdatedAt:     at,
		UpdatedBy:     by,
	})
	if err != nil {
		return Board{}, fmt.Errorf("board: insert: %w", err)
	}
	if err := q.AddHumansToBoard(ctx, db.AddHumansToBoardParams{BoardID: id, AddedAt: at, AddedBy: by}); err != nil {
		return Board{}, fmt.Errorf("board: add human members: %w", err)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  id,
		Action:   ActionCreate,
		NewValue: params,
		Message:  fmt.Sprintf("Created board %s %q", params.Key, params.Name),
	})
	if err != nil {
		return Board{}, err
	}
	if err := w.Event(id, write.EntityBoard, id, params); err != nil {
		return Board{}, err
	}
	return getByID(ctx, q, id)
}

func createInput(key, name, defaultBranch string) (createParams, error) {
	p := createParams{Key: strings.TrimSpace(key), Name: strings.TrimSpace(name), DefaultBranch: strings.TrimSpace(defaultBranch)}
	if p.DefaultBranch == "" {
		p.DefaultBranch = DefaultBranch
	}
	if err := checkKey(p.Key); err != nil {
		return createParams{}, err
	}
	if err := checkName(p.Name); err != nil {
		return createParams{}, err
	}
	if err := validate.BranchName("default_branch", p.DefaultBranch); err != nil {
		return createParams{}, err
	}
	return p, nil
}

type updateParams struct {
	Board         string  `json:"board"`
	Key           *string `json:"key,omitempty"`
	Name          *string `json:"name,omitempty"`
	DefaultBranch *string `json:"default_branch,omitempty"`
}

func (s *Service) Update(ctx context.Context, a Actor, key string, c Changes) (Board, error) {
	return s.admin(ctx, a, ActionUpdate, func(ctx context.Context, q *store.Queries) (plan[Board], error) {
		current, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return plan[Board]{}, err
		}
		params, err := s.updateInput(ctx, q, current, c)
		if err != nil {
			return plan[Board]{}, err
		}
		return plan[Board]{
			params:      params,
			description: describeUpdate(params),
			apply:       func(w *write.W) (Board, error) { return update(w, current, params) },
		}, nil
	})
}

func update(w *write.W, before Board, params updateParams) (Board, error) {
	ctx, q := w.Context(), w.Queries()
	after := before
	if params.Key != nil {
		after.Key = *params.Key
	}
	if params.Name != nil {
		after.Name = *params.Name
	}
	if params.DefaultBranch != nil {
		after.DefaultBranch = *params.DefaultBranch
	}
	err := q.UpdateBoard(ctx, db.UpdateBoardParams{
		Key:           after.Key,
		Name:          after.Name,
		DefaultBranch: after.DefaultBranch,
		UpdatedAt:     w.Now().UnixMilli(),
		UpdatedBy:     nullInt(w.Meta().ActorID),
		ID:            before.ID,
	})
	if err != nil {
		return Board{}, fmt.Errorf("board: update: %w", err)
	}
	changed := map[string]string{}
	for _, f := range []struct{ field, old, new string }{
		{"key", before.Key, after.Key},
		{"name", before.Name, after.Name},
		{"default_branch", before.DefaultBranch, after.DefaultBranch},
	} {
		if f.old == f.new {
			continue
		}
		changed[f.field] = f.new
		err := w.Activity(write.ActivityEntry{
			BoardID:  before.ID,
			Action:   ActionUpdate,
			Field:    f.field,
			OldValue: f.old,
			NewValue: f.new,
			Message:  fmt.Sprintf("Changed %s of board %s from %q to %q", strings.ReplaceAll(f.field, "_", " "), before.Key, f.old, f.new),
		})
		if err != nil {
			return Board{}, err
		}
	}
	if err := w.Event(before.ID, write.EntityBoard, before.ID, changed); err != nil {
		return Board{}, err
	}
	return getByID(ctx, q, before.ID)
}

func (s *Service) updateInput(ctx context.Context, q *store.Queries, current Board, c Changes) (updateParams, error) {
	params := updateParams{Board: current.Key}
	if c.Key != nil {
		k := strings.TrimSpace(*c.Key)
		if err := checkKey(k); err != nil {
			return updateParams{}, err
		}
		if k != current.Key {
			if !current.KeyEditable() {
				return updateParams{}, errKeyLocked
			}
			if err := s.checkKeyFree(ctx, q, k, current.ID); err != nil {
				return updateParams{}, err
			}
			params.Key = &k
		}
	}
	if c.Name != nil {
		n := strings.TrimSpace(*c.Name)
		if err := checkName(n); err != nil {
			return updateParams{}, err
		}
		if n != current.Name {
			params.Name = &n
		}
	}
	if c.DefaultBranch != nil {
		b := strings.TrimSpace(*c.DefaultBranch)
		if err := validate.BranchName("default_branch", b); err != nil {
			return updateParams{}, err
		}
		if b != current.DefaultBranch {
			params.DefaultBranch = &b
		}
	}
	if params.Key == nil && params.Name == nil && params.DefaultBranch == nil {
		return updateParams{}, errNothing
	}
	return params, nil
}

func describeUpdate(p updateParams) string {
	var parts []string
	if p.Key != nil {
		parts = append(parts, "key to "+*p.Key)
	}
	if p.Name != nil {
		parts = append(parts, fmt.Sprintf("name to %q", *p.Name))
	}
	if p.DefaultBranch != nil {
		parts = append(parts, "default branch to "+*p.DefaultBranch)
	}
	return "Change board " + p.Board + ": " + strings.Join(parts, ", ")
}

type boardParams struct {
	Board string `json:"board"`
}

func (s *Service) Archive(ctx context.Context, a Actor, key string) (Board, error) {
	return s.setArchived(ctx, a, key, true)
}

func (s *Service) Restore(ctx context.Context, a Actor, key string) (Board, error) {
	return s.setArchived(ctx, a, key, false)
}

func (s *Service) setArchived(ctx context.Context, a Actor, key string, archive bool) (Board, error) {
	action, verb := ActionRestore, "Restore"
	if archive {
		action, verb = ActionArchive, "Archive"
	}
	return s.admin(ctx, a, action, func(ctx context.Context, q *store.Queries) (plan[Board], error) {
		current, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return plan[Board]{}, err
		}
		if err := checkArchiveState(current, archive); err != nil {
			return plan[Board]{}, err
		}
		return plan[Board]{
			params:      boardParams{Board: current.Key},
			description: fmt.Sprintf("%s board %s %q", verb, current.Key, current.Name),
			apply:       func(w *write.W) (Board, error) { return setArchived(w, current, action, verb, archive) },
		}, nil
	})
}

func setArchived(w *write.W, current Board, action, verb string, archive bool) (Board, error) {
	ctx, q := w.Context(), w.Queries()
	at := w.Now().UnixMilli()
	by := nullInt(w.Meta().ActorID)
	var err error
	if archive {
		_, err = q.ArchiveBoard(ctx, db.ArchiveBoardParams{ArchivedAt: sql.NullInt64{Int64: at, Valid: true}, ArchivedBy: by, UpdatedAt: at, UpdatedBy: by, ID: current.ID})
	} else {
		_, err = q.RestoreBoard(ctx, db.RestoreBoardParams{UpdatedAt: at, UpdatedBy: by, ID: current.ID})
	}
	if err != nil {
		return Board{}, fmt.Errorf("board: %s: %w", strings.ToLower(verb), err)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  current.ID,
		Action:   action,
		Field:    "archived",
		OldValue: !archive,
		NewValue: archive,
		Message:  fmt.Sprintf("%sd board %s", verb, current.Key),
	})
	if err != nil {
		return Board{}, err
	}
	if err := w.Event(current.ID, write.EntityBoard, current.ID, map[string]bool{"archived": archive}); err != nil {
		return Board{}, err
	}
	return getByID(ctx, q, current.ID)
}

func checkArchiveState(b Board, archive bool) error {
	switch {
	case archive && b.Archived:
		return errArchived
	case !archive && !b.Archived:
		return errNotArchived
	}
	return nil
}

func (s *Service) admin(ctx context.Context, a Actor, action string, prepare func(context.Context, *store.Queries) (plan[Board], error)) (Board, error) {
	if err := checkAdmin(a.Principal); err != nil {
		return Board{}, err
	}
	out, err := confirm(ctx, s, a, action, func(ctx context.Context, q *store.Queries) (plan[storedBoard], error) {
		p, err := prepare(ctx, q)
		if err != nil {
			return plan[storedBoard]{}, err
		}
		return plan[storedBoard]{
			params:      p.params,
			description: p.description,
			apply: func(w *write.W) (storedBoard, error) {
				b, err := p.apply(w)
				if err != nil {
					return storedBoard{}, err
				}
				return stored(b), nil
			},
		}, nil
	})
	if err != nil {
		return Board{}, err
	}
	return out.board(), nil
}

func confirm[T any](ctx context.Context, s *Service, a Actor, action string, prepare func(context.Context, *store.Queries) (plan[T], error)) (T, error) {
	var none, out T
	if s.stepUps == nil {
		return none, errNotConfigured
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var p plan[T]
		err := s.read(ctx, func(q *store.Queries) error {
			var err error
			p, err = prepare(ctx, q)
			return err
		})
		if err != nil {
			return none, err
		}
		return none, s.stepUps.Demand(ctx, a.Principal, action, p.params, p.description)
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	meta.SessionID = a.Principal.SessionID
	result, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		p, err := prepare(w.Context(), w.Queries())
		if err != nil {
			return write.Result{}, err
		}
		if err := s.stepUps.Consume(w, stepUpID, action, p.params); err != nil {
			return write.Result{}, err
		}
		applied, err := p.apply(w)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(applied)
		if err != nil {
			return write.Result{}, fmt.Errorf("board: encode result: %w", err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return none, err
	}
	if err := json.Unmarshal(result.Response, &out); err != nil {
		return none, fmt.Errorf("board: decode result: %w", err)
	}
	return out, nil
}

func memberBoard(ctx context.Context, q *store.Queries, accountID int64, key string) (Board, error) {
	row, err := q.GetMemberBoard(ctx, db.GetMemberBoardParams{Key: strings.TrimSpace(key), AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return Board{}, errNoBoard
	}
	if err != nil {
		return Board{}, fmt.Errorf("board: read: %w", err)
	}
	return fromRow(row), nil
}

type storedBoard struct {
	ID               int64  `json:"id"`
	Key              string `json:"key"`
	Name             string `json:"name"`
	DefaultBranch    string `json:"default_branch"`
	NextTicketNumber int64  `json:"next_ticket_number"`
	ArchivedAt       int64  `json:"archived_at,omitempty"`
	CreatedAt        int64  `json:"created_at"`
	UpdatedAt        int64  `json:"updated_at"`
}

func stored(b Board) storedBoard {
	s := storedBoard{
		ID:               b.ID,
		Key:              b.Key,
		Name:             b.Name,
		DefaultBranch:    b.DefaultBranch,
		NextTicketNumber: b.NextTicketNumber,
		CreatedAt:        b.CreatedAt.UnixMilli(),
		UpdatedAt:        b.UpdatedAt.UnixMilli(),
	}
	if b.Archived {
		s.ArchivedAt = b.ArchivedAt.UnixMilli()
	}
	return s
}

func (s storedBoard) board() Board {
	b := Board{
		ID:               s.ID,
		Key:              s.Key,
		Name:             s.Name,
		DefaultBranch:    s.DefaultBranch,
		NextTicketNumber: s.NextTicketNumber,
		Archived:         s.ArchivedAt != 0,
		CreatedAt:        time.UnixMilli(s.CreatedAt).UTC(),
		UpdatedAt:        time.UnixMilli(s.UpdatedAt).UTC(),
	}
	if b.Archived {
		b.ArchivedAt = time.UnixMilli(s.ArchivedAt).UTC()
	}
	return b
}

func checkAdmin(p auth.Principal) error {
	switch {
	case p.AccountID == 0:
		return errs.ErrIdentityNotResolved
	case p.Kind != auth.KindHuman:
		return errNotHuman
	case !p.CanAdminister():
		return errNoAdmin
	}
	return nil
}

func checkName(name string) error {
	switch {
	case !utf8.ValidString(name):
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "must be valid UTF-8"})
	case name == "":
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "must not be empty"})
	case utf8.RuneCountInString(name) > MaxNameRunes:
		return errs.With(errs.ErrTooLarge, errs.Details{Field: "name", Reason: fmt.Sprintf("must be at most %d characters", MaxNameRunes)})
	}
	return nil
}

func (s *Service) checkKeyFree(ctx context.Context, q *store.Queries, key string, boardID int64) error {
	used, err := q.BoardKeyUsedByOther(ctx, db.BoardKeyUsedByOtherParams{Key: key, BoardID: boardID})
	if err != nil {
		return fmt.Errorf("board: check key: %w", err)
	}
	if used {
		return errKeyTaken
	}
	own, err := q.BoardKeyReserved(ctx, key)
	if err != nil {
		return fmt.Errorf("board: check key: %w", err)
	}
	if own {
		return nil
	}
	marked, err := s.highWaterKeys(ctx)
	if err != nil {
		return err
	}
	if marked[key] {
		return errKeyTaken
	}
	return nil
}

func (s *Service) highWaterKeys(ctx context.Context) (map[string]bool, error) {
	keys := map[string]bool{}
	err := s.store.SecurityRead(ctx, func(sec *store.Security) error {
		marks, err := sec.HighWaters(ctx)
		for _, m := range marks {
			keys[m.BoardKey] = true
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("board: read used keys: %w", err)
	}
	return keys, nil
}

func (s *Service) Get(ctx context.Context, accountID int64, key string) (Board, error) {
	var b Board
	err := s.read(ctx, func(q *store.Queries) error {
		var err error
		b, err = memberBoard(ctx, q, accountID, key)
		return err
	})
	return b, err
}

func (s *Service) List(ctx context.Context, accountID int64, archived bool) ([]Board, error) {
	var rows []db.Board
	err := s.read(ctx, func(q *store.Queries) error {
		var err error
		rows, err = q.ListMemberBoards(ctx, db.ListMemberBoardsParams{AccountID: accountID, Archived: boolInt(archived)})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("board: list: %w", err)
	}
	boards := make([]Board, 0, len(rows))
	for _, row := range rows {
		boards = append(boards, fromRow(row))
	}
	return boards, nil
}

func (s *Service) SuggestKey(ctx context.Context, repoName string) (string, error) {
	var keys []string
	err := s.read(ctx, func(q *store.Queries) error {
		var err error
		keys, err = q.ListAllBoardKeys(ctx)
		return err
	})
	if err != nil {
		return "", fmt.Errorf("board: list keys: %w", err)
	}
	taken, err := s.highWaterKeys(ctx)
	if err != nil {
		return "", err
	}
	for _, k := range keys {
		taken[k] = true
	}
	key, ok := SuggestKeyFrom(repoName, func(k string) bool { return taken[k] })
	if !ok {
		return "", errNoKeys
	}
	return key, nil
}

func (s *Service) AddMember(ctx context.Context, boardID, accountID int64, by write.Meta) error {
	_, err := s.pipeline.Do(ctx, by, func(w *write.W) (write.Result, error) {
		added, err := AddMember(w, boardID, accountID)
		if err != nil || !added {
			return write.Result{}, err
		}
		account, err := w.Queries().GetBoardAccount(w.Context(), accountID)
		if err != nil {
			return write.Result{}, fmt.Errorf("board: read member: %w", err)
		}
		err = w.Activity(write.ActivityEntry{
			BoardID:  boardID,
			Action:   ActionAddMember,
			Field:    "members",
			NewValue: account.Name,
			Message:  "Added " + account.Name + " (" + account.Kind + ") to the board",
		})
		return write.Result{}, err
	})
	return err
}

func AddMember(w *write.W, boardID, accountID int64) (bool, error) {
	ctx, q := w.Context(), w.Queries()
	if _, err := getByID(ctx, q, boardID); err != nil {
		return false, err
	}
	if _, err := q.GetBoardAccount(ctx, accountID); errors.Is(err, sql.ErrNoRows) {
		return false, errNoAccount
	} else if err != nil {
		return false, fmt.Errorf("board: read account: %w", err)
	}
	n, err := q.AddBoardMember(ctx, db.AddBoardMemberParams{
		BoardID:   boardID,
		AccountID: accountID,
		AddedAt:   w.Now().UnixMilli(),
		AddedBy:   nullInt(w.Meta().ActorID),
	})
	if err != nil {
		return false, fmt.Errorf("board: add member: %w", err)
	}
	return n > 0, nil
}

func AddToAllBoards(w *write.W, accountID int64) error {
	err := w.Queries().AddAccountToAllBoards(w.Context(), db.AddAccountToAllBoardsParams{
		AccountID: accountID,
		AddedAt:   w.Now().UnixMilli(),
		AddedBy:   nullInt(w.Meta().ActorID),
	})
	if err != nil {
		return fmt.Errorf("board: add to all boards: %w", err)
	}
	return nil
}

func getByID(ctx context.Context, q *store.Queries, id int64) (Board, error) {
	row, err := q.GetBoardByID(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return Board{}, errNoBoard
	}
	if err != nil {
		return Board{}, fmt.Errorf("board: read: %w", err)
	}
	return fromRow(row), nil
}

func (s *Service) read(ctx context.Context, fn func(q *store.Queries) error) error {
	return s.store.ReadTx(ctx, fn)
}

func fromRow(row db.Board) Board {
	b := Board{
		ID:               row.ID,
		Key:              row.Key,
		Name:             row.Name,
		DefaultBranch:    row.DefaultBranch,
		NextTicketNumber: row.NextTicketNumber,
		Archived:         row.ArchivedAt.Valid,
		CreatedAt:        time.UnixMilli(row.CreatedAt).UTC(),
		UpdatedAt:        time.UnixMilli(row.UpdatedAt).UTC(),
	}
	if row.ArchivedAt.Valid {
		b.ArchivedAt = time.UnixMilli(row.ArchivedAt.Int64).UTC()
	}
	return b
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}

func boolInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}
