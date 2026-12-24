package metrics

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	MaxWriterStall       = 5 * time.Second
	StorageFailureWindow = 5 * time.Minute

	healthTimeout = 2 * time.Second
)

var maxBackupAge = map[string]time.Duration{
	"hourly": 48 * time.Hour,
	"daily":  48 * time.Hour,
	"weekly": 8 * 24 * time.Hour,
}

const (
	StatusOK       = "ok"
	StatusDegraded = "degraded"
)

const (
	ReasonBackupOverdue   = "backup_overdue"
	ReasonWriterStuck     = "writer_stuck"
	ReasonStorageFailing  = "storage_failing"
	ReasonStoreUnreadable = "store_unreadable"
)

type Waiting interface {
	ParkedClaimNext() int
}

type Service struct {
	Now     func() time.Time
	Logger  *slog.Logger
	Waiting Waiting

	store    *store.Store
	registry *Registry
}

type Health struct {
	Status  string
	Reasons []string
}

type backupState struct {
	last     time.Time
	created  time.Time
	schedule string
}

type Review struct {
	Waiting int64
	Oldest  time.Time
}

type GitHubBudget struct {
	Limit     int64
	Remaining int64
	ResetAt   time.Time
}

type ClientVersion struct {
	Version string
	Tokens  int64
}

type Report struct {
	At time.Time
	Health
	Counts
	ClaimNextWaiting int
	Review           Review
	GitHub           *GitHubBudget
	LastBackup       time.Time
	ClientVersions   []ClientVersion
}

func NewService(st *store.Store, registry *Registry) *Service {
	return &Service{Now: time.Now, Logger: slog.Default(), store: st, registry: registry}
}

func (s *Service) Registry() *Registry {
	if s == nil {
		return nil
	}
	return s.registry
}

func (s *Service) CanView(ctx context.Context, p auth.Principal) error {
	return authz.Can(ctx, p, authz.ViewStatus, authz.Target{})
}

func (s *Service) Status(ctx context.Context, p auth.Principal) (Report, error) {
	if err := s.CanView(ctx, p); err != nil {
		return Report{}, err
	}
	return s.Report(ctx)
}

func (s *Service) Health(caller context.Context) Health {
	ctx, cancel := context.WithTimeout(caller, healthTimeout)
	defer cancel()
	now := s.Now()
	var backups backupState
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		backups, err = readBackupState(ctx, q, now)
		return err
	})
	if err != nil {
		if caller.Err() == nil {
			s.Logger.ErrorContext(ctx, "the health check cannot read the task store", "error", err)
		}
		return s.health(now, ReasonStoreUnreadable)
	}
	return s.health(now, backups.reasons(now)...)
}

func (s *Service) Report(ctx context.Context) (Report, error) {
	now := s.Now()
	out := Report{At: now, Counts: s.registry.Counts()}
	var backups backupState
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if backups, err = readBackupState(ctx, q, now); err != nil {
			return err
		}
		review, err := q.CountTicketsInReview(ctx)
		if err != nil {
			return fmt.Errorf("metrics: count the tickets in review: %w", err)
		}
		out.Review = Review{Waiting: review.Waiting, Oldest: fromMillis(review.OldestEnteredAt)}
		if out.GitHub, err = githubBudget(ctx, q); err != nil {
			return err
		}
		versions, err := q.ListClientVersionsInUse(ctx, now.UnixMilli())
		if err != nil {
			return fmt.Errorf("metrics: list the client versions: %w", err)
		}
		for _, v := range versions {
			out.ClientVersions = append(out.ClientVersions, ClientVersion{Version: v.Version, Tokens: v.Tokens})
		}
		return nil
	})
	if err != nil {
		return Report{}, err
	}
	out.LastBackup = backups.last
	out.Health = s.health(now, backups.reasons(now)...)
	if s.Waiting != nil {
		out.ClaimNextWaiting = s.Waiting.ParkedClaimNext()
	}
	return out, nil
}

func (s *Service) health(now time.Time, reasons ...string) Health {
	if s.store.LongestWrite(now) > MaxWriterStall {
		reasons = append(reasons, ReasonWriterStuck)
	}
	if failed := s.store.LastStorageFailure(); !failed.IsZero() && now.Sub(failed) <= StorageFailureWindow {
		reasons = append(reasons, ReasonStorageFailing)
	}
	if len(reasons) > 0 {
		return Health{Status: StatusDegraded, Reasons: reasons}
	}
	return Health{Status: StatusOK}
}

func (b backupState) reasons(now time.Time) []string {
	since := b.last
	if since.IsZero() {
		since = b.created
	}
	if limit, on := maxBackupAge[b.schedule]; on && now.Sub(since) > limit {
		return []string{ReasonBackupOverdue}
	}
	return nil
}

func readBackupState(ctx context.Context, q *store.Queries, now time.Time) (backupState, error) {
	instance, err := q.GetInstance(ctx)
	if err != nil {
		return backupState{}, fmt.Errorf("metrics: read the instance: %w", err)
	}
	started, err := q.GetLastSuccessfulBackupStart(ctx, now.UnixMilli())
	if err != nil {
		return backupState{}, fmt.Errorf("metrics: read the last backup: %w", err)
	}
	value, err := settings.Resolve(ctx, q, 0, settings.BackupSchedule)
	if err != nil {
		return backupState{}, fmt.Errorf("metrics: read the backup schedule: %w", err)
	}
	schedule, ok := value.(string)
	if !ok {
		return backupState{}, fmt.Errorf("metrics: %s holds %T, not a string", settings.BackupSchedule, value)
	}
	return backupState{last: fromMillis(started), created: time.UnixMilli(instance.CreatedAt).UTC(), schedule: schedule}, nil
}

func githubBudget(ctx context.Context, q *store.Queries) (*GitHubBudget, error) {
	row, err := q.GetGithubBudget(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("metrics: read the GitHub budget: %w", err)
	}
	if !row.RateRemaining.Valid {
		return nil, nil
	}
	return &GitHubBudget{Limit: row.RateLimit.Int64, Remaining: row.RateRemaining.Int64, ResetAt: fromMillis(row.RateResetAt.Int64)}, nil
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms).UTC()
}
