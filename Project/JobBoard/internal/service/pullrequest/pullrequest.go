package pullrequest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/githuberr"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	MinInterval = time.Minute

	callTimeout = 12 * time.Second
)

type Outcome string

const (
	Synced Outcome = "synced"
	Cached Outcome = "cached"
	Paused Outcome = "paused"
	Failed Outcome = "failed"
)

var errNotLinked = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "the board is not linked to a repository; a human links it in the board's settings"})

type GitHub interface {
	PullRequests(ctx context.Context, repositoryID int64, owner, name string, numbers []int64) ([]github.PullRequestAnswer, error)
}

type Budget interface {
	AllowScheduled(ctx context.Context) (bool, error)
	PollInterval(ctx context.Context) (interval time.Duration, allowed bool, err error)
}

type Limiter interface {
	AllowPullRequestSync(accountID int64) error
}

type Status struct {
	ticket.PullRequestStatus
	HeadRef         string
	BaseRef         string
	FromFork        bool
	GitHubUpdatedAt time.Time
	Age             time.Duration
	InRepository    bool
	LastError       string
	RetryAfterAt    time.Time
}

type Result struct {
	Ticket       string
	Outcome      Outcome
	NextSyncAt   time.Time
	PullRequests []Status
}

type Service struct {
	Now     func() time.Time
	GitHub  GitHub
	Budget  Budget
	Limiter Limiter
	Logger  *slog.Logger

	store    *store.Store
	pipeline *write.Pipeline
	waiters  *events.Waiters
	polled   map[int64]time.Time
	noApp    atomic.Bool

	mu    sync.Mutex
	turns map[int64]chan struct{}
}

func New(st *store.Store, p *write.Pipeline) *Service {
	return &Service{
		Now:      time.Now,
		Logger:   slog.New(slog.DiscardHandler),
		store:    st,
		pipeline: p,
		waiters:  events.NewWaiters(st, nil),
		polled:   map[int64]time.Time{},
		turns:    map[int64]chan struct{}{},
	}
}

func (s *Service) WaitWith(waiters *events.Waiters) {
	s.waiters = waiters
}

type view struct {
	ticketID   int64
	ref        string
	board      board
	archived   bool
	lastSync   time.Time
	pulls      []Status
	nextSyncAt time.Time
	now        time.Time
}

type board struct {
	id         int64
	key        string
	repository ticket.LinkedRepository
}

func (s *Service) Sync(ctx context.Context, p auth.Principal, via write.Interface, id string) (Result, error) {
	if p.AccountID == 0 {
		return Result{}, errs.ErrIdentityNotResolved
	}
	key, number, err := ticket.ParseRef(id)
	if err != nil {
		return Result{}, err
	}
	v, err := s.read(ctx, p.AccountID, key, number)
	if err != nil {
		return Result{}, err
	}
	if err := authz.Can(ctx, p, authz.SyncPR, authz.Target{Member: true}); err != nil {
		return Result{}, err
	}
	if len(v.pulls) > 0 && v.board.repository.GitHubID == 0 {
		return Result{}, errNotLinked
	}
	if !v.due() {
		return v.result(Cached), nil
	}
	if s.GitHub == nil {
		return Result{}, githuberr.ErrNoApp
	}
	release, err := s.waitTurn(ctx, v.board.repository.GitHubID)
	if err != nil {
		return Result{}, err
	}
	defer release()
	if v, err = s.read(ctx, p.AccountID, key, number); err != nil {
		return Result{}, err
	}
	if !v.due() {
		return v.result(Cached), nil
	}
	ctx = context.WithoutCancel(ctx)
	r := run{
		board:    v.board,
		ticketID: v.ticketID,
		meta:     write.Meta{ActorID: p.AccountID, TokenID: p.TokenID, Interface: via},
		mayAsk:   func(ctx context.Context) error { return s.mayAsk(ctx, p) },
	}
	asked, err := s.sync(ctx, r)
	if errors.Is(err, errReserve) {
		return v.result(Paused), nil
	}
	if err != nil && !recorded(err) {
		return Result{}, err
	}
	if v, err = s.read(ctx, p.AccountID, key, number); err != nil {
		return Result{}, err
	}
	if !asked {
		return v.result(Cached), nil
	}
	return v.result(Synced), nil
}

func (s *Service) mayAsk(ctx context.Context, p auth.Principal) error {
	if p.Kind != auth.KindHuman {
		if err := s.checkReserve(ctx); err != nil {
			return err
		}
	}
	if s.Limiter == nil {
		return nil
	}
	return s.Limiter.AllowPullRequestSync(p.AccountID)
}

func (s *Service) checkReserve(ctx context.Context) error {
	if s.Budget == nil {
		return nil
	}
	allowed, err := s.Budget.AllowScheduled(ctx)
	if err == nil && !allowed {
		return errReserve
	}
	return err
}

func (s *Service) read(ctx context.Context, accountID int64, key string, number int64) (view, error) {
	v := view{ref: ticket.Ref(key, number), now: s.Now()}
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		row, err := q.GetMemberSyncTicket(ctx, db.GetMemberSyncTicketParams{Key: key, TicketNumber: number, AccountID: accountID})
		if errors.Is(err, sql.ErrNoRows) {
			return errs.With(errs.ErrNotFound, errs.Details{Field: "ticket", Reason: "no such ticket " + v.ref})
		}
		if err != nil {
			return fmt.Errorf("pullrequest: read %s: %w", v.ref, err)
		}
		v.ticketID = row.ID
		v.board = board{id: row.BoardID, key: row.BoardKey, repository: ticket.NewLinkedRepository(row.RepoGithubID, row.RepoOwner, row.RepoName)}
		v.archived = row.ArchivedAt.Valid
		v.lastSync = moment(row.LastPrSyncAt)
		links, err := q.ListTicketPullRequests(ctx, row.ID)
		if err != nil {
			return fmt.Errorf("pullrequest: list the pull requests of %s: %w", v.ref, err)
		}
		for _, link := range links {
			if status, ok := newStatus(link, v.board.repository, v.now); ok {
				v.pulls = append(v.pulls, status)
			}
		}
		return nil
	})
	if err != nil {
		return view{}, err
	}
	v.nextSyncAt = v.next()
	return v, nil
}

func newStatus(row db.ListTicketPullRequestsRow, r ticket.LinkedRepository, now time.Time) (Status, bool) {
	pull, ok := ticket.ParsePullRequest(row.Value)
	if !ok {
		return Status{}, false
	}
	out := Status{PullRequestStatus: ticket.PullRequestStatus{PullRequest: pull}}
	attached := r.GitHubID != 0 && row.RepoGithubID.Int64 == r.GitHubID
	out.InRepository = attached || r.Has(pull)
	if out.InRepository && !attached {
		return out, true
	}
	out.LastError, out.RetryAfterAt = row.LastError.String, moment(row.RetryAfterAt)
	if !row.SyncedAt.Valid {
		return out, true
	}
	out.State = row.State.String
	out.Draft = row.Draft.Int64 == 1
	out.ReviewDecision = row.ReviewDecision.String
	out.Checks = row.ChecksStatus.String
	out.SyncedAt = moment(row.SyncedAt)
	out.HeadRef, out.BaseRef = row.HeadRef.String, row.BaseRef.String
	out.FromFork = row.HeadFromFork.Int64 == 1
	out.GitHubUpdatedAt = moment(row.GithubUpdatedAt)
	out.Age = max(now.Sub(out.SyncedAt), 0)
	return out, true
}

func (v view) next() time.Time {
	var first time.Time
	found := false
	for _, p := range v.pulls {
		if !p.InRepository {
			continue
		}
		ready := later(cooled(p.SyncedAt, v.now), p.RetryAfterAt)
		if !found || ready.Before(first) {
			first, found = ready, true
		}
	}
	if !found {
		return time.Time{}
	}
	return later(cooled(v.lastSync, v.now), first)
}

func (v view) due() bool {
	for _, p := range v.pulls {
		if p.InRepository {
			return !v.nextSyncAt.After(v.now)
		}
	}
	return false
}

func (v view) result(outcome Outcome) Result {
	r := Result{Ticket: v.ref, Outcome: outcome, PullRequests: v.pulls}
	if v.nextSyncAt.After(v.now) {
		r.NextSyncAt = v.nextSyncAt
	}
	for _, p := range v.pulls {
		if p.InRepository && p.LastError != "" && outcome != Paused {
			r.Outcome = Failed
		}
	}
	return r
}

func cooled(at, now time.Time) time.Time {
	if at.IsZero() || at.After(now) {
		return time.Time{}
	}
	return at.Add(MinInterval)
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func moment(v sql.NullInt64) time.Time {
	if !v.Valid {
		return time.Time{}
	}
	return time.UnixMilli(v.Int64).UTC()
}

func (s *Service) turn(repositoryID int64) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	turn, ok := s.turns[repositoryID]
	if !ok {
		turn = make(chan struct{}, 1)
		s.turns[repositoryID] = turn
	}
	return turn
}

func (s *Service) waitTurn(ctx context.Context, repositoryID int64) (func(), error) {
	turn := s.turn(repositoryID)
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, nil
	case <-ctx.Done():
		return nil, githuberr.Of(fmt.Errorf("pullrequest: wait for the running sync: %w", ctx.Err()))
	}
}

func (s *Service) tryTurn(repositoryID int64) (func(), bool) {
	turn := s.turn(repositoryID)
	select {
	case turn <- struct{}{}:
		return func() { <-turn }, true
	default:
		return nil, false
	}
}
