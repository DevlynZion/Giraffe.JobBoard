package pullrequest

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	MaxWait          = 10 * time.Minute
	FallbackInterval = time.Minute

	FieldWaitMS = "wait_ms"

	stateOpen = "open"
	noAppText = "the instance has no GitHub App"
)

var (
	errNoPullRequest = errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: "the ticket links no pull request; link one first"})
	errNoneOpen      = errs.With(errs.ErrConflict, errs.Details{Field: "ticket", Reason: "none of the ticket's pull requests is open, so there is nothing to wait for"})
)

type WaitResult struct {
	Ticket       string
	Changed      bool
	Since        string
	PullRequests []Status
}

func (s *Service) Wait(ctx context.Context, p auth.Principal, id, since string, wait time.Duration) (WaitResult, error) {
	if p.AccountID == 0 {
		return WaitResult{}, errs.ErrIdentityNotResolved
	}
	if wait < 0 || wait > MaxWait {
		return WaitResult{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: FieldWaitMS, Reason: fmt.Sprintf("must be from 0 to %d", MaxWait.Milliseconds())})
	}
	key, number, err := ticket.ParseRef(id)
	if err != nil {
		return WaitResult{}, err
	}
	v, err := s.read(ctx, p.AccountID, key, number)
	if err != nil {
		return WaitResult{}, err
	}
	if err := authz.Can(ctx, p, authz.SyncPR, authz.Target{Member: true}); err != nil {
		return WaitResult{}, err
	}
	waiting, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	waiter := s.waiters.JoinPullRequests(v.board.id, v.ticketID)
	defer waiter.Leave()
	for expired := wait == 0; ; {
		_, paused := s.pollInterval(ctx)
		if errors.Is(paused, errGatewayOff) {
			return WaitResult{}, fallBack("the GitHub gateway of this instance is off")
		}
		if v, err = s.read(ctx, p.AccountID, key, number); err != nil {
			return WaitResult{}, err
		}
		mark := v.mark()
		if since == "" {
			since = mark
		}
		result := WaitResult{Ticket: v.ref, Changed: mark != since, Since: mark, PullRequests: v.pulls}
		if result.Changed {
			return result, nil
		}
		if err := v.checkWatched(); err != nil {
			return WaitResult{}, err
		}
		if err := s.checkPolling(paused); err != nil {
			return WaitResult{}, err
		}
		if expired {
			return result, nil
		}
		expired = !waiter.Park(waiting)
		if err := ctx.Err(); err != nil {
			return WaitResult{}, err
		}
		if err := s.store.ReadTx(ctx, func(q *store.Queries) error { return instance.CheckStillAllowed(ctx, q, p) }); err != nil {
			return WaitResult{}, err
		}
	}
}

func (s *Service) checkPolling(paused error) error {
	switch {
	case errors.Is(paused, errReserve):
		return fallBack("GitHub limits the calls of this instance, or its budget is down to the reserve")
	case paused != nil:
		return paused
	case s.GitHub == nil || s.noApp.Load():
		return fallBack(noAppText)
	}
	return nil
}

func fallBack(reason string) error {
	return errs.With(errs.ErrGitHubUnavailable, errs.Details{
		Reason:           fmt.Sprintf("%s; ask GitHub directly, at most once every %d seconds", reason, int(FallbackInterval.Seconds())),
		FallbackInterval: FallbackInterval,
	})
}

func (v view) checkWatched() error {
	if len(v.pulls) == 0 {
		return errNoPullRequest
	}
	if v.archived || !slices.ContainsFunc(v.pulls, Status.watched) {
		return fallBack("the gateway watches none of the ticket's pull requests: it follows those of the repository linked to an active board, except from forks")
	}
	open := false
	for _, p := range v.pulls {
		if !p.watched() || !p.SyncedAt.IsZero() && p.State != stateOpen {
			continue
		}
		if p.LastError != "" {
			return fallBack(p.LastError)
		}
		open = true
	}
	if !open {
		return errNoneOpen
	}
	return nil
}

func (p Status) watched() bool {
	return p.InRepository && !p.FromFork
}

func (v view) mark() string {
	h := sha256.New()
	for _, p := range v.pulls {
		if p.watched() && !p.SyncedAt.IsZero() {
			_, _ = fmt.Fprintf(h, "%d %s %s %s\n", p.Number, p.State, p.Checks, p.ReviewDecision)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}
