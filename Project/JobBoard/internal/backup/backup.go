package backup

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionCreate = "backup.create"
	EventCreate  = "backup.create"

	clockSlack = time.Minute

	interrupted = "the instance stopped before the backup finished"
)

type Kind string

const (
	KindScheduled   Kind = "scheduled"
	KindPreClearout Kind = "pre_clearout"
	KindPreUpgrade  Kind = "pre_upgrade"
	KindManual      Kind = "manual"
)

type Backup struct {
	ID            int64
	Kind          Kind
	Path          string
	StartedAt     time.Time
	FinishedAt    time.Time
	SizeBytes     int64
	SHA256        []byte
	SchemaVersion int64
	Epoch         int64
	Error         string
}

func (b Backup) Succeeded() bool {
	return !b.FinishedAt.IsZero() && b.Error == ""
}

type Service struct {
	Now    func() time.Time
	Logger *slog.Logger

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
	location location
	busy     chan struct{}
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service, dataDir, root string) *Service {
	return &Service{
		Now:      time.Now,
		Logger:   slog.Default(),
		store:    st,
		pipeline: p,
		stepUps:  stepUps,
		location: location{dataDir: dataDir, root: root},
		busy:     make(chan struct{}, 1),
	}
}

func (s *Service) Take(ctx context.Context, kind Kind) (Backup, error) {
	if err := s.acquire(ctx); err != nil {
		return Backup{}, err
	}
	defer s.release()
	return s.take(ctx, kind)
}

func (s *Service) EnsureRecent(ctx context.Context, maxAge time.Duration) (Backup, error) {
	if err := s.acquire(ctx); err != nil {
		return Backup{}, err
	}
	defer s.release()
	backups, err := s.list(ctx)
	if err != nil {
		return Backup{}, err
	}
	now := s.Now()
	for _, b := range backups {
		age := now.Sub(b.StartedAt)
		if b.Succeeded() && age >= 0 && age <= maxAge && s.present(b) {
			return b, nil
		}
	}
	return s.take(ctx, KindPreClearout)
}

func (s *Service) Run(ctx context.Context, _ int64) (bool, error) {
	select {
	case s.busy <- struct{}{}:
	default:
		return false, nil
	}
	defer s.release()
	now := s.Now()
	var instance db.Instance
	var schedule any
	var rows []db.Backup
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if instance, err = q.GetInstance(ctx); err != nil {
			return err
		}
		if schedule, err = settings.Resolve(ctx, q, 0, settings.BackupSchedule); err != nil {
			return err
		}
		rows, err = q.ListBackups(ctx)
		return err
	})
	if err != nil {
		return false, fmt.Errorf("backup: read the schedule: %w", err)
	}
	name, ok := schedule.(string)
	if !ok {
		return false, fmt.Errorf("backup: %s holds %T, not a string", settings.BackupSchedule, schedule)
	}
	if instance.Maintenance != 0 || !due(name, now, time.UnixMilli(instance.CreatedAt), fromRows(rows)) {
		return false, nil
	}
	_, err = s.take(ctx, KindScheduled)
	return false, err
}

type started struct {
	ID int64 `json:"id"`
}

type createParams struct {
	Kind Kind `json:"kind"`
}

func (s *Service) Create(ctx context.Context, a stepup.Actor) (Backup, error) {
	if err := authz.Can(ctx, a.Principal, authz.TakeBackup, authz.Target{StepUpConfirmed: true}); err != nil {
		return Backup{}, err
	}
	if strings.TrimSpace(a.StepUpID) != "" {
		if err := s.acquire(ctx); err != nil {
			return Backup{}, err
		}
		defer s.release()
	}
	at, path := s.location.free(s.Now(), KindManual)
	begun, err := stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionCreate, func(context.Context, *store.Queries) (stepup.Plan[started], error) {
		return stepup.Plan[started]{
			Params:      createParams{Kind: KindManual},
			Description: "Take a backup of the whole instance now, into " + s.location.root,
			Apply: func(w *write.W) (started, error) {
				b, err := insert(w, KindManual, at, path)
				if err != nil {
					return started{}, err
				}
				return started{ID: b.ID}, s.recordCreate(w, a, b)
			},
		}, nil
	})
	if err != nil {
		return Backup{}, err
	}
	b, err := s.get(ctx, begun.ID)
	if err != nil {
		return Backup{}, err
	}
	if b.FinishedAt.IsZero() {
		if b, err = s.complete(ctx, b); err != nil && b.Error == "" {
			return Backup{}, err
		}
	}
	if b.Error != "" {
		return Backup{}, errs.With(errs.ErrInternal, errs.Details{Reason: fmt.Sprintf("backup %d failed; the list of backups shows why", b.ID)})
	}
	return b, nil
}

func (s *Service) CreateOnHost(ctx context.Context) (Backup, error) {
	if err := s.acquire(ctx); err != nil {
		return Backup{}, err
	}
	defer s.release()
	at, path := s.location.free(s.Now(), KindManual)
	var b Backup
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceCLI}, func(w *write.W) (write.Result, error) {
		var err error
		if b, err = insert(w, KindManual, at, path); err != nil {
			return write.Result{}, err
		}
		return write.Result{}, s.recordCreate(w, stepup.Actor{}, b)
	})
	if err != nil {
		return Backup{}, err
	}
	return s.complete(ctx, b)
}

func (s *Service) recordCreate(w *write.W, a stepup.Actor, b Backup) error {
	err := w.Activity(write.ActivityEntry{Action: ActionCreate, NewValue: map[string]int64{"backup_id": b.ID}, Message: "Started a manual backup"})
	if err != nil {
		return err
	}
	details, err := json.Marshal(struct {
		BackupID int64 `json:"backup_id"`
		Kind     Kind  `json:"kind"`
		OnHost   bool  `json:"on_host,omitempty"`
	}{BackupID: b.ID, Kind: b.Kind, OnHost: a.Principal.AccountID == 0})
	if err != nil {
		return fmt.Errorf("backup: event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       EventCreate,
			AccountID:   a.Principal.AccountID,
			AccountName: a.Principal.Name,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    a.SourceIP,
			Details:     details,
		})
	})
}

func (s *Service) List(ctx context.Context, p auth.Principal) ([]Backup, error) {
	if err := authz.Can(ctx, p, authz.ViewBackups, authz.Target{}); err != nil {
		return nil, err
	}
	return s.list(ctx)
}

func (s *Service) Latest(ctx context.Context) (Backup, bool, error) {
	backups, err := s.list(ctx)
	if err != nil {
		return Backup{}, false, err
	}
	for _, b := range backups {
		if b.Succeeded() && s.present(b) {
			b.Path, _ = s.location.current(b.Path)
			return b, true, nil
		}
	}
	return Backup{}, false, nil
}

func (s *Service) Recover(ctx context.Context) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	backups, err := s.list(ctx)
	if err != nil {
		return err
	}
	for _, b := range backups {
		if !b.FinishedAt.IsZero() {
			continue
		}
		path, _ := s.location.current(b.Path)
		c, problem := verify(path)
		if problem != nil && !s.location.incomplete(problem) {
			s.Logger.Warn("an unfinished backup cannot be read; it is checked again at the next start", "path", path, "error", problem)
			continue
		}
		at := s.Now()
		if problem == nil {
			at = sumsTime(path, at)
		} else {
			s.Logger.Warn("a backup was interrupted", "path", path, "error", problem)
			if err := s.location.remove(b.Path); err != nil {
				s.Logger.Warn("could not remove an interrupted backup", "path", path, "error", err)
			}
			problem = errors.New(interrupted)
		}
		if _, err := s.finish(ctx, b.ID, at, c, problem); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) RecordPreUpgrades(ctx context.Context, justTaken string) error {
	if err := s.acquire(ctx); err != nil {
		return err
	}
	defer s.release()
	folders, err := s.location.preUpgrades(s.Now())
	if err != nil {
		s.Logger.Warn("could not look for pre-upgrade backups", "path", s.location.root, "error", err)
		return nil
	}
	backups, err := s.list(ctx)
	if err != nil {
		return err
	}
	recorded := make(map[string]bool, len(backups))
	for _, b := range backups {
		recorded[filepath.Base(b.Path)] = true
	}
	added := false
	for _, f := range folders {
		if recorded[filepath.Base(f.path)] {
			continue
		}
		ours, err := s.recordPreUpgrade(ctx, f)
		if err != nil {
			return err
		}
		added = added || ours
	}
	if added {
		s.prune(ctx, KindPreUpgrade, justTaken)
	}
	return nil
}

func (s *Service) recordPreUpgrade(ctx context.Context, f folder) (bool, error) {
	c, problem := verify(f.path)
	var info store.CopyInfo
	if problem == nil {
		info, problem = store.InspectCopy(ctx, f.path)
	}
	if problem != nil {
		s.Logger.Warn("a pre-upgrade backup cannot be read, so it is not listed", "path", f.path, "error", problem)
		return false, nil
	}
	ours := false
	b, err := s.begin(ctx, func(w *write.W) (Backup, error) {
		instance, err := w.Queries().GetInstance(w.Context())
		if err != nil {
			return Backup{}, fmt.Errorf("backup: read the instance: %w", err)
		}
		if ours = instance.InstanceUid == info.InstanceUID; !ours {
			return Backup{}, nil
		}
		return insertRow(w, KindPreUpgrade, f.started, f.path, info.SchemaVersion, info.Epoch)
	})
	if err != nil || !ours {
		return false, err
	}
	if _, err := s.finish(ctx, b.ID, sumsTime(f.path, f.started), c, nil); err != nil {
		return false, err
	}
	s.Logger.Info("backup taken", "kind", KindPreUpgrade, "path", f.path, "size_bytes", c.size)
	return true, nil
}

func (s *Service) take(ctx context.Context, kind Kind) (Backup, error) {
	at, path := s.location.free(s.Now(), kind)
	b, err := s.begin(ctx, func(w *write.W) (Backup, error) {
		return insert(w, kind, at, path)
	})
	if err != nil {
		return Backup{}, err
	}
	return s.complete(ctx, b)
}

func (s *Service) begin(ctx context.Context, insert func(w *write.W) (Backup, error)) (Backup, error) {
	var b Backup
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		var err error
		b, err = insert(w)
		return write.Result{}, err
	})
	return b, err
}

func insert(w *write.W, kind Kind, at time.Time, path string) (Backup, error) {
	version, err := w.Queries().HighestSchemaVersion(w.Context())
	if err != nil {
		return Backup{}, fmt.Errorf("backup: read the schema version: %w", err)
	}
	instance, err := w.Queries().GetInstance(w.Context())
	if err != nil {
		return Backup{}, fmt.Errorf("backup: read the epoch: %w", err)
	}
	return insertRow(w, kind, at, path, version, instance.Epoch)
}

func insertRow(w *write.W, kind Kind, at time.Time, path string, schemaVersion, epoch int64) (Backup, error) {
	row, err := w.Queries().InsertBackup(w.Context(), db.InsertBackupParams{
		Kind:          string(kind),
		Path:          path,
		StartedAt:     at.UnixMilli(),
		SchemaVersion: schemaVersion,
		Epoch:         epoch,
	})
	if err != nil {
		return Backup{}, fmt.Errorf("backup: insert: %w", err)
	}
	return fromRow(row), nil
}

func (s *Service) complete(ctx context.Context, b Backup) (Backup, error) {
	ctx = context.WithoutCancel(ctx)
	c, problem := s.location.write(ctx, b.Path)
	done, err := s.finish(ctx, b.ID, s.Now(), c, problem)
	if problem != nil {
		s.Logger.Error("backup failed", "kind", b.Kind, "path", b.Path, "error", problem)
		s.prune(ctx, b.Kind, b.Path)
		return done, errors.Join(fmt.Errorf("backup: %s: %w", b.Path, problem), err)
	}
	if err != nil {
		return Backup{}, err
	}
	s.Logger.Info("backup taken", "kind", b.Kind, "path", b.Path, "size_bytes", c.size)
	s.prune(ctx, b.Kind, b.Path)
	return done, nil
}

func (s *Service) finish(ctx context.Context, id int64, at time.Time, c contents, problem error) (Backup, error) {
	params := db.FinishBackupParams{ID: id, FinishedAt: sql.NullInt64{Int64: at.UnixMilli(), Valid: true}}
	if problem != nil {
		params.Error = sql.NullString{String: problem.Error(), Valid: true}
	} else {
		params.SizeBytes = sql.NullInt64{Int64: c.size, Valid: true}
		params.Sha256 = c.sha256()
	}
	var b Backup
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		row, err := w.Queries().FinishBackup(w.Context(), params)
		b = fromRow(row)
		return write.Result{}, err
	})
	if err != nil {
		return Backup{}, fmt.Errorf("backup: record the result: %w", err)
	}
	return b, nil
}

func (s *Service) prune(ctx context.Context, kind Kind, justTaken string) {
	if err := s.pruneKind(ctx, kind, justTaken); err != nil {
		s.Logger.Warn("could not remove old backups", "kind", kind, "error", err)
	}
}

func (s *Service) pruneKind(ctx context.Context, kind Kind, justTaken string) error {
	var keep any
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		keep, err = settings.Resolve(ctx, q, 0, settings.BackupKeep)
		return err
	})
	if err != nil {
		return err
	}
	limit, ok := keep.(int64)
	if !ok {
		return fmt.Errorf("backup: %s holds %T, not a number", settings.BackupKeep, keep)
	}
	backups, err := s.list(ctx)
	if err != nil {
		return err
	}
	var failed error
	for _, b := range expired(backups, kind, limit, s.Now().Add(clockSlack), justTaken) {
		if err := s.delete(ctx, b); err != nil {
			failed = errors.Join(failed, err)
		}
	}
	return failed
}

func expired(newestFirst []Backup, kind Kind, keep int64, latest time.Time, justTaken string) []Backup {
	rank := func(b Backup) int {
		switch {
		case filepath.Base(b.Path) == filepath.Base(justTaken):
			return 0
		case b.StartedAt.After(latest):
			return 2
		default:
			return 1
		}
	}
	newestFirst = slices.Clone(newestFirst)
	slices.SortStableFunc(newestFirst, func(a, b Backup) int { return cmp.Compare(rank(a), rank(b)) })
	var out []Backup
	var good, bad int64
	for _, b := range newestFirst {
		if b.Kind != kind || b.FinishedAt.IsZero() {
			continue
		}
		count := &good
		if b.Error != "" {
			count = &bad
		}
		if *count++; *count > keep {
			out = append(out, b)
		}
	}
	return out
}

func (s *Service) delete(ctx context.Context, b Backup) error {
	if err := s.location.remove(b.Path); err != nil {
		return err
	}
	_, err := s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		return write.Result{}, w.Queries().DeleteBackup(w.Context(), b.ID)
	})
	if err != nil {
		return fmt.Errorf("backup: delete backup %d: %w", b.ID, err)
	}
	return nil
}

func (s *Service) present(b Backup) bool {
	path, ok := s.location.current(b.Path)
	if !ok {
		return false
	}
	for _, name := range []string{store.TaskFileName, store.SecurityFileName, SumsFileName} {
		if _, err := os.Stat(filepath.Join(path, name)); err != nil {
			return false
		}
	}
	return true
}

func (s *Service) list(ctx context.Context) ([]Backup, error) {
	var rows []db.Backup
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		rows, err = q.ListBackups(ctx)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("backup: list: %w", err)
	}
	return fromRows(rows), nil
}

func (s *Service) get(ctx context.Context, id int64) (Backup, error) {
	var row db.Backup
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetBackup(ctx, id)
		return err
	})
	if errors.Is(err, sql.ErrNoRows) {
		return Backup{}, errs.With(errs.ErrNotFound, errs.Details{Field: "backup", Reason: fmt.Sprintf("backup %d is no longer kept", id)})
	}
	if err != nil {
		return Backup{}, fmt.Errorf("backup: read: %w", err)
	}
	return fromRow(row), nil
}

func (s *Service) acquire(ctx context.Context) error {
	select {
	case s.busy <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) release() {
	<-s.busy
}

func sumsTime(path string, fallback time.Time) time.Time {
	info, err := os.Stat(filepath.Join(path, SumsFileName))
	if err != nil {
		return fallback
	}
	return info.ModTime()
}

func fromRows(rows []db.Backup) []Backup {
	backups := make([]Backup, 0, len(rows))
	for _, row := range rows {
		backups = append(backups, fromRow(row))
	}
	return backups
}

func fromRow(row db.Backup) Backup {
	b := Backup{
		ID:            row.ID,
		Kind:          Kind(row.Kind),
		Path:          row.Path,
		StartedAt:     time.UnixMilli(row.StartedAt).UTC(),
		SizeBytes:     row.SizeBytes.Int64,
		SHA256:        row.Sha256,
		SchemaVersion: row.SchemaVersion,
		Epoch:         row.Epoch,
		Error:         row.Error.String,
	}
	if row.FinishedAt.Valid {
		b.FinishedAt = time.UnixMilli(row.FinishedAt.Int64).UTC()
	}
	return b
}
