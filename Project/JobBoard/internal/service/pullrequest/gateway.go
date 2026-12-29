package pullrequest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/githuberr"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const gatewayPolling = "polling"

var errGatewayOff = errors.New("pullrequest: the GitHub gateway is off")

func (s *Service) RunGateway(ctx context.Context, _ int64) (bool, error) {
	if s.GitHub == nil {
		return false, nil
	}
	err := s.pollBoards(ctx)
	if errors.Is(err, errGatewayOff) || errors.Is(err, errReserve) || errors.Is(err, githuberr.ErrNoApp) {
		s.waiters.WakePullRequests()
		return false, nil
	}
	return false, err
}

func (s *Service) pollBoards(ctx context.Context) error {
	if _, err := s.pollInterval(ctx); err != nil {
		return err
	}
	boards, err := s.boardsToPoll(ctx)
	if err != nil {
		return err
	}
	for _, b := range boards {
		interval, err := s.pollInterval(ctx)
		if err != nil {
			return err
		}
		if now := s.Now(); now.Before(s.polled[b.id].Add(interval)) && !s.polled[b.id].After(now) {
			continue
		}
		if err := s.pollBoard(ctx, b, interval); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) pollBoard(ctx context.Context, b board, interval time.Duration) error {
	release, free := s.tryTurn(b.repository.GitHubID)
	if !free {
		return nil
	}
	asked, err := s.sync(ctx, run{
		board:     b,
		scheduled: true,
		gateway:   true,
		freshFor:  interval / 2,
		meta:      write.Meta{Interface: write.InterfaceSystem},
		mayAsk:    s.checkReserve,
	})
	release()
	if asked {
		s.noApp.Store(errors.Is(err, githuberr.ErrNoApp))
	}
	switch {
	case recorded(err):
		s.Logger.Warn("polling pull requests failed", "board", b.key, "error", err)
	case err != nil:
		return err
	}
	s.polled[b.id] = s.Now()
	if asked {
		s.waiters.WakeBoardPullRequests(b.id)
	}
	return nil
}

func (s *Service) pollInterval(ctx context.Context) (time.Duration, error) {
	var mode any
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		mode, err = settings.Resolve(ctx, q, 0, settings.GitHubGatewayMode)
		return err
	})
	switch {
	case err != nil:
		return 0, fmt.Errorf("pullrequest: read the mode of the GitHub gateway: %w", err)
	case mode != gatewayPolling:
		return 0, errGatewayOff
	case s.Budget == nil:
		return github.PollShortest, nil
	}
	interval, allowed, err := s.Budget.PollInterval(ctx)
	if err == nil && !allowed {
		err = errReserve
	}
	return interval, err
}

func (s *Service) boardsToPoll(ctx context.Context) ([]board, error) {
	var boards []board
	listed := map[int64]bool{}
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		rows, err := q.ListBoardsToPoll(ctx)
		for _, row := range rows {
			boards = append(boards, board{id: row.ID, key: row.Key, repository: ticket.NewLinkedRepository(row.RepoGithubID, row.RepoOwner, row.RepoName)})
			listed[row.ID] = true
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("pullrequest: list the boards to poll: %w", err)
	}
	maps.DeleteFunc(s.polled, func(id int64, _ time.Time) bool { return !listed[id] })
	return boards, nil
}
