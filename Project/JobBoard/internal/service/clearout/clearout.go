package clearout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionRun   = "clearout.run"
	ActionUndo  = "clearout.undo"
	ActionPurge = "clearout.purge"

	EventRun  = "clearout"
	EventUndo = "clearout.undo"

	BackupMaxAge = 24 * time.Hour
)

var (
	errNotConfigured = errors.New("clearout: the clear-out has no backup service or instance clock")
	errNoBoard       = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
	errNoClearout    = errs.With(errs.ErrNotFound, errs.Details{Field: "clearout", Reason: "no such clear-out"})
	errNothing       = errs.With(errs.ErrConflict, errs.Details{Field: FieldClosedBefore, Reason: "there is nothing to clear out"})
	errNoBackup      = errs.With(errs.ErrConflict, errs.Details{Field: "step_up", Reason: "the step-up was approved while the call ran, before a backup was made sure of; repeat the call"})
)

type Counts struct {
	Tickets int64 `json:"tickets"`
	Epics   int64 `json:"epics"`
}

type Preview struct {
	Board       string
	Cutoff      Cutoff
	Counts      Counts
	Oldest      time.Time
	Newest      time.Time
	Description string
}

type Clearout struct {
	ID           int64         `json:"id"`
	Board        string        `json:"board"`
	ClosedBefore time.Time     `json:"closed_before"`
	Counts       Counts        `json:"counts"`
	CreatedAt    time.Time     `json:"created_at"`
	Grace        time.Duration `json:"grace"`
	UndoneAt     time.Time     `json:"undone_at"`
}

type Service struct {
	Now func() time.Time

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
	backups  *backup.Service
	itime    func() int64
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service, backups *backup.Service, itime func() int64) *Service {
	return &Service{Now: time.Now, store: st, pipeline: p, stepUps: stepUps, backups: backups, itime: itime}
}

type runParams struct {
	Board        string `json:"board"`
	ClosedBefore string `json:"closed_before,omitempty"`
	Counts
}

type undoParams struct {
	Clearout int64 `json:"clearout"`
}

type summary struct {
	Clearout     int64  `json:"clearout"`
	ClosedBefore string `json:"closed_before,omitempty"`
	Counts
}

func (s *Service) Preview(ctx context.Context, p auth.Principal, boardKey string, choice Choice) (Preview, error) {
	if err := s.authorize(ctx, p); err != nil {
		return Preview{}, err
	}
	cutoff, err := choice.Resolve(s.Now())
	if err != nil {
		return Preview{}, err
	}
	var out Preview
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		_, out, err = preview(ctx, q, p.AccountID, boardKey, cutoff)
		return err
	})
	return out, err
}

func (s *Service) Run(ctx context.Context, a stepup.Actor, boardKey string, cutoff Cutoff, expected Counts) (Clearout, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return Clearout{}, err
	}
	backupID, err := s.ensureBackup(ctx, a, boardKey, cutoff, expected)
	if err != nil {
		return Clearout{}, err
	}
	itime := s.itime()
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionRun, func(ctx context.Context, q *store.Queries) (stepup.Plan[Clearout], error) {
		boardID, p, err := confirmed(ctx, q, a.Principal.AccountID, boardKey, cutoff, expected)
		if err != nil {
			return stepup.Plan[Clearout]{}, err
		}
		return stepup.Plan[Clearout]{
			Params:      runParams{Board: p.Board, ClosedBefore: stamp(cutoff), Counts: p.Counts},
			Description: p.Description,
			Apply: func(w *write.W) (Clearout, error) {
				if backupID == 0 {
					return Clearout{}, errNoBackup
				}
				return s.hide(w, a, boardID, backupID, itime, p)
			},
		}, nil
	})
}

func (s *Service) ensureBackup(ctx context.Context, a stepup.Actor, boardKey string, cutoff Cutoff, expected Counts) (int64, error) {
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" || s.stepUps == nil {
		return 0, nil
	}
	current, err := s.stepUps.Get(ctx, a.Principal.AccountID, stepUpID)
	if errors.Is(err, errs.ErrNotFound) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	if current.Status != stepup.StatusApproved || current.Action != ActionRun {
		return 0, nil
	}
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		_, _, err := confirmed(ctx, q, a.Principal.AccountID, boardKey, cutoff, expected)
		return err
	})
	if err != nil {
		return 0, err
	}
	b, err := s.backups.EnsureRecent(ctx, BackupMaxAge)
	if err != nil {
		return 0, fmt.Errorf("clearout: back up first: %w", err)
	}
	return b.ID, nil
}

func (s *Service) hide(w *write.W, a stepup.Actor, boardID, backupID, itime int64, p Preview) (Clearout, error) {
	ctx, q := w.Context(), w.Queries()
	grace, err := graceMS(ctx, q)
	if err != nil {
		return Clearout{}, err
	}
	step, err := q.GetStepUp(ctx, strings.TrimSpace(a.StepUpID))
	if err != nil {
		return Clearout{}, fmt.Errorf("clearout: read the step-up: %w", err)
	}
	before := p.Cutoff.before()
	id, err := q.InsertClearout(ctx, db.InsertClearoutParams{
		BoardID:         boardID,
		ClosedBeforeAt:  sql.NullInt64{Int64: before, Valid: !p.Cutoff.All()},
		StepUpID:        nullInt(step.ID),
		BackupID:        nullInt(backupID),
		TicketCount:     p.Counts.Tickets,
		EpicCount:       p.Counts.Epics,
		CreatedAt:       w.Now().UnixMilli(),
		CreatedBy:       nullInt(w.Meta().ActorID),
		PurgeAfterItime: itime + grace,
	})
	if err != nil {
		return Clearout{}, fmt.Errorf("clearout: insert: %w", err)
	}
	beforeAt := sql.NullInt64{Int64: before, Valid: true}
	epics, err := q.HideClearedEpics(ctx, db.HideClearedEpicsParams{ClearoutID: nullInt(id), BoardID: boardID, BeforeAt: beforeAt})
	if err != nil {
		return Clearout{}, fmt.Errorf("clearout: hide the epics: %w", err)
	}
	tickets, err := q.HideClearedTickets(ctx, db.HideClearedTicketsParams{ClearoutID: nullInt(id), BoardID: boardID, BeforeAt: beforeAt})
	if err != nil {
		return Clearout{}, fmt.Errorf("clearout: hide the tickets: %w", err)
	}
	if hidden := (Counts{Tickets: tickets, Epics: epics}); hidden != p.Counts {
		return Clearout{}, fmt.Errorf("clearout: hid %+v, not the %+v of the preview", hidden, p.Counts)
	}
	if err := q.RecountClearedBlockers(ctx, db.RecountClearedBlockersParams{ClearoutID: nullInt(id)}); err != nil {
		return Clearout{}, fmt.Errorf("clearout: recount the unfinished blockers: %w", err)
	}
	details := summary{Clearout: id, ClosedBefore: stamp(p.Cutoff), Counts: p.Counts}
	message := fmt.Sprintf("Cleared out %s, %s", p.Counts, scope(p.Cutoff))
	if err := s.record(w, a, boardID, p.Board, ActionRun, EventRun, message, details); err != nil {
		return Clearout{}, err
	}
	return Clearout{
		ID:           id,
		Board:        p.Board,
		ClosedBefore: p.Cutoff.at,
		Counts:       p.Counts,
		CreatedAt:    w.Now().UTC(),
		Grace:        time.Duration(grace) * time.Millisecond,
	}, nil
}

func (s *Service) Undo(ctx context.Context, a stepup.Actor, id int64) (Clearout, error) {
	return s.undo(ctx, a, id, func(string) bool { return true })
}

func (s *Service) UndoOnBoard(ctx context.Context, a stepup.Actor, boardKey string, id int64) (Clearout, error) {
	return s.undo(ctx, a, id, func(key string) bool { return key == boardKey })
}

func (s *Service) undo(ctx context.Context, a stepup.Actor, id int64, onBoard func(boardKey string) bool) (Clearout, error) {
	if err := s.authorize(ctx, a.Principal); err != nil {
		return Clearout{}, err
	}
	itime := s.itime()
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionUndo, func(ctx context.Context, q *store.Queries) (stepup.Plan[Clearout], error) {
		row, err := undoable(ctx, q, a.Principal.AccountID, id, itime, onBoard)
		if err != nil {
			return stepup.Plan[Clearout]{}, err
		}
		counts := Counts{Tickets: row.TicketCount, Epics: row.EpicCount}
		return stepup.Plan[Clearout]{
			Params:      undoParams{Clearout: id},
			Description: fmt.Sprintf("Undo clear-out %d on board %s: bring back %s", id, row.BoardKey, counts),
			Apply:       func(w *write.W) (Clearout, error) { return s.restore(w, a, row, counts) },
		}, nil
	})
}

func undoable(ctx context.Context, q *store.Queries, accountID, id, itime int64, onBoard func(boardKey string) bool) (db.GetMemberClearoutRow, error) {
	row, err := q.GetMemberClearout(ctx, db.GetMemberClearoutParams{ID: id, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return row, errNoClearout
	}
	if err != nil {
		return row, fmt.Errorf("clearout: read clear-out %d: %w", id, err)
	}
	if !onBoard(row.BoardKey) {
		return db.GetMemberClearoutRow{}, errNoClearout
	}
	const graceOver = "the grace period is over, so the tickets are permanently deleted"
	switch {
	case row.UndoneAt.Valid:
		return row, tooLate("the clear-out is already undone")
	case row.PurgedAt.Valid || itime >= row.PurgeAfterItime:
		return row, tooLate(graceOver)
	}
	left, err := q.CountClearedRows(ctx, nullInt(id))
	if err != nil {
		return row, fmt.Errorf("clearout: count what clear-out %d still hides: %w", id, err)
	}
	if left.Tickets != row.TicketCount || left.Epics != row.EpicCount {
		return row, tooLate(graceOver)
	}
	return row, nil
}

func (s *Service) restore(w *write.W, a stepup.Actor, row db.GetMemberClearoutRow, counts Counts) (Clearout, error) {
	ctx, q := w.Context(), w.Queries()
	id := nullInt(row.ID)
	n, err := q.UndoClearout(ctx, db.UndoClearoutParams{UndoneAt: nullInt(w.Now().UnixMilli()), UndoneBy: nullInt(w.Meta().ActorID), ID: row.ID})
	if err != nil {
		return Clearout{}, fmt.Errorf("clearout: undo: %w", err)
	}
	if n != 1 {
		return Clearout{}, tooLate("the clear-out is already undone or purged")
	}
	if err := q.RecountClearedBlockers(ctx, db.RecountClearedBlockersParams{RestoringID: id, ClearoutID: id}); err != nil {
		return Clearout{}, fmt.Errorf("clearout: recount the unfinished blockers: %w", err)
	}
	if err := q.RestoreClearedEpics(ctx, id); err != nil {
		return Clearout{}, fmt.Errorf("clearout: bring back the epics: %w", err)
	}
	if err := q.RestoreClearedTickets(ctx, id); err != nil {
		return Clearout{}, fmt.Errorf("clearout: bring back the tickets: %w", err)
	}
	details := summary{Clearout: row.ID, Counts: counts}
	message := fmt.Sprintf("Undid clear-out %d: brought back %s", row.ID, counts)
	if err := s.record(w, a, row.BoardID, row.BoardKey, ActionUndo, EventUndo, message, details); err != nil {
		return Clearout{}, err
	}
	out := Clearout{
		ID:        row.ID,
		Board:     row.BoardKey,
		Counts:    counts,
		CreatedAt: time.UnixMilli(row.CreatedAt).UTC(),
		UndoneAt:  w.Now().UTC(),
	}
	if row.ClosedBeforeAt.Valid {
		out.ClosedBefore = time.UnixMilli(row.ClosedBeforeAt.Int64).UTC()
	}
	return out, nil
}

func (s *Service) record(w *write.W, a stepup.Actor, boardID int64, boardKey, action, event, message string, details summary) error {
	if err := w.Activity(write.ActivityEntry{BoardID: boardID, Action: action, NewValue: details, Message: message}); err != nil {
		return err
	}
	if err := w.Event(boardID, write.EntityBoard, boardID, map[string]any{action: details}); err != nil {
		return err
	}
	raw, err := json.Marshal(details)
	if err != nil {
		return fmt.Errorf("clearout: event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       event,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    a.SourceIP,
			BoardKey:    boardKey,
			Details:     raw,
		})
	})
}

func (s *Service) authorize(ctx context.Context, p auth.Principal) error {
	if err := authz.Can(ctx, p, authz.ClearOut, authz.Target{Member: true, StepUpConfirmed: true}); err != nil {
		return err
	}
	if s.itime == nil || s.backups == nil {
		return errNotConfigured
	}
	return nil
}

func confirmed(ctx context.Context, q *store.Queries, accountID int64, boardKey string, cutoff Cutoff, expected Counts) (int64, Preview, error) {
	boardID, p, err := preview(ctx, q, accountID, boardKey, cutoff)
	if err != nil {
		return 0, Preview{}, err
	}
	if p.Counts != expected {
		return 0, Preview{}, errs.With(errs.ErrConflict, errs.Details{Field: "expected", Reason: fmt.Sprintf("the clear-out would now remove %s, not %s; preview it again", p.Counts, expected)})
	}
	if p.Counts == (Counts{}) {
		return 0, Preview{}, errNothing
	}
	return boardID, p, nil
}

func preview(ctx context.Context, q *store.Queries, accountID int64, boardKey string, cutoff Cutoff) (int64, Preview, error) {
	board, err := q.GetMemberBoard(ctx, db.GetMemberBoardParams{Key: strings.TrimSpace(boardKey), AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, Preview{}, errNoBoard
	}
	if err != nil {
		return 0, Preview{}, fmt.Errorf("clearout: read the board: %w", err)
	}
	beforeAt := sql.NullInt64{Int64: cutoff.before(), Valid: true}
	tickets, err := q.PreviewClearoutTickets(ctx, db.PreviewClearoutTicketsParams{BoardID: board.ID, BeforeAt: beforeAt})
	if err != nil {
		return 0, Preview{}, fmt.Errorf("clearout: count the tickets: %w", err)
	}
	epics, err := q.PreviewClearoutEpics(ctx, db.PreviewClearoutEpicsParams{BoardID: board.ID, BeforeAt: beforeAt})
	if err != nil {
		return 0, Preview{}, fmt.Errorf("clearout: count the epics: %w", err)
	}
	p := Preview{Board: board.Key, Cutoff: cutoff, Counts: Counts{Tickets: tickets.Tickets, Epics: epics.Epics}}
	p.Description = fmt.Sprintf("Clear out %s on board %s, %s", p.Counts, p.Board, scope(cutoff))
	if tickets.Tickets > 0 {
		p.widen(tickets.OldestAt, tickets.NewestAt)
	}
	if epics.Epics > 0 {
		p.widen(epics.OldestAt, epics.NewestAt)
	}
	return board.ID, p, nil
}

func (p *Preview) widen(oldest, newest int64) {
	if at := time.UnixMilli(oldest).UTC(); p.Oldest.IsZero() || at.Before(p.Oldest) {
		p.Oldest = at
	}
	if at := time.UnixMilli(newest).UTC(); p.Newest.IsZero() || at.After(p.Newest) {
		p.Newest = at
	}
}

func (c Counts) String() string {
	tickets, epics := plural(c.Tickets, "closed ticket"), plural(c.Epics, "closed epic")
	switch {
	case c.Epics == 0:
		return tickets
	case c.Tickets == 0:
		return epics
	}
	return tickets + " and " + epics
}

func plural(n int64, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func scope(c Cutoff) string {
	if c.All() {
		return "whenever they were closed"
	}
	return "closed before " + c.String()
}

func stamp(c Cutoff) string {
	if c.All() {
		return ""
	}
	return c.at.Format(time.RFC3339)
}

func graceMS(ctx context.Context, q *store.Queries) (int64, error) {
	v, err := settings.Resolve(ctx, q, 0, settings.ClearoutGrace)
	if err != nil {
		return 0, err
	}
	ms, ok := v.(int64)
	if !ok {
		return 0, fmt.Errorf("clearout: %s holds %T, not a number", settings.ClearoutGrace, v)
	}
	return ms, nil
}

func tooLate(reason string) error {
	return errs.With(errs.ErrConflict, errs.Details{Field: "clearout", Reason: reason})
}

func nullInt(v int64) sql.NullInt64 {
	return sql.NullInt64{Int64: v, Valid: v != 0}
}
