package instance

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	TickInterval         = time.Second
	MaxTickAdvance       = 2 * TickInterval
	DefaultGraceDuration = 30 * time.Minute
	ProfileSolo          = "solo"
	ProfileTeam          = "team"
)

type Service struct {
	Now           func() time.Time
	GraceDuration func() time.Duration

	store  *store.Store
	mu     sync.Mutex
	loaded bool
	row    db.Instance
}

type Started struct {
	Created       bool
	BootstrapCode string
}

func New(st *store.Store) *Service {
	return &Service{
		Now:           time.Now,
		GraceDuration: func() time.Duration { return DefaultGraceDuration },
		store:         st,
	}
}

func (s *Service) Init(ctx context.Context, profile, name string) (Started, error) {
	if profile != ProfileSolo && profile != ProfileTeam {
		return Started{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "profile", Reason: "must be solo or team"})
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return Started{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "name", Reason: "must not be empty"})
	}
	uid, err := newUUID()
	if err != nil {
		return Started{}, err
	}
	code := rand.Text()
	hash := sha256.Sum256([]byte(code))
	now := s.Now().UnixMilli()

	s.mu.Lock()
	defer s.mu.Unlock()
	var created bool
	var row db.Instance
	err = s.store.WriteTx(ctx, func(q *store.Queries) error {
		inserted, err := q.InsertInstance(ctx, db.InsertInstanceParams{
			InstanceUid:       uid,
			Name:              name,
			Profile:           profile,
			ClockSavedAt:      now,
			BootstrapCodeHash: hash[:],
			CreatedAt:         now,
		})
		if err != nil {
			return fmt.Errorf("instance: create row: %w", err)
		}
		created = inserted == 1
		row, err = q.GetInstance(ctx)
		if err != nil {
			return fmt.Errorf("instance: read row: %w", err)
		}
		row.GraceUntilItime = row.ClockItime + s.graceMillis()
		if err := q.SetInstanceGrace(ctx, row.GraceUntilItime); err != nil {
			return fmt.Errorf("instance: set grace deadline: %w", err)
		}
		return nil
	})
	if err != nil {
		return Started{}, err
	}
	s.row = row
	s.loaded = true
	if !created {
		return Started{}, nil
	}
	return Started{Created: true, BootstrapCode: code}, nil
}

func (s *Service) Tick(ctx context.Context, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireLoaded(); err != nil {
		return err
	}
	nowMillis := now.UnixMilli()
	itime := s.row.ClockItime
	if s.row.Maintenance == 0 {
		itime += advanceMillis(nowMillis - s.row.ClockSavedAt)
	}
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		return q.SaveInstanceClock(ctx, db.SaveInstanceClockParams{ClockItime: itime, ClockSavedAt: nowMillis})
	})
	if err != nil {
		return fmt.Errorf("instance: save clock: %w", err)
	}
	s.row.ClockItime = itime
	s.row.ClockSavedAt = nowMillis
	return nil
}

func (s *Service) SetMaintenance(ctx context.Context, on bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.requireLoaded(); err != nil {
		return err
	}
	flag := int64(0)
	if on {
		flag = 1
	}
	grace := s.row.GraceUntilItime
	if !on && s.row.Maintenance == 1 {
		grace = s.row.ClockItime + s.graceMillis()
	}
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		return q.SetInstanceMaintenance(ctx, db.SetInstanceMaintenanceParams{Maintenance: flag, GraceUntilItime: grace})
	})
	if err != nil {
		return fmt.Errorf("instance: set maintenance: %w", err)
	}
	s.row.Maintenance = flag
	s.row.GraceUntilItime = grace
	return nil
}

func (s *Service) NowITime() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row.ClockItime
}

func (s *Service) GraceUntilITime() int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row.GraceUntilItime
}

func (s *Service) InGrace() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row.ClockItime < s.row.GraceUntilItime
}

func (s *Service) BootstrapPendingAtInit() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.row.BootstrapCodeHash) > 0
}

func (s *Service) Maintenance() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row.Maintenance == 1
}

func (s *Service) requireLoaded() error {
	if !s.loaded {
		return errs.With(errs.ErrInternal, errs.Details{Reason: "instance clock used before Init"})
	}
	return nil
}

func (s *Service) graceMillis() int64 {
	grace := DefaultGraceDuration
	if s.GraceDuration != nil {
		grace = s.GraceDuration()
	}
	return max(grace.Milliseconds(), 0)
}

func advanceMillis(elapsed int64) int64 {
	return min(max(elapsed, 0), MaxTickAdvance.Milliseconds())
}

func newUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("instance: random uid: %w", err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
