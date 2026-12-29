package pullrequest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/githuberr"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

type run struct {
	board     board
	ticketID  int64
	scheduled bool
	gateway   bool
	freshFor  time.Duration
	meta      write.Meta
	mayAsk    func(context.Context) error
}

type failure struct {
	reason  string
	retryAt time.Time
}

func (s *Service) RunScheduled(ctx context.Context, _ int64) (bool, error) {
	if s.GitHub == nil {
		return false, nil
	}
	due, err := s.boardsDue(ctx)
	if err != nil {
		return false, err
	}
	for i, b := range due {
		release, free := s.tryTurn(b.repository.GitHubID)
		if !free {
			continue
		}
		asked, err := s.sync(ctx, run{board: b, scheduled: true, meta: write.Meta{Interface: write.InterfaceSystem}, mayAsk: s.checkReserve})
		release()
		switch {
		case recorded(err):
			s.Logger.Warn("scheduled pull request sync failed", "board", b.key, "error", err)
			return false, nil
		case errors.Is(err, errReserve), errors.Is(err, githuberr.ErrNoApp):
			s.Logger.Debug("scheduled pull request sync paused", "board", b.key, "reason", err)
			return false, nil
		case err != nil:
			return false, err
		case asked:
			return i+1 < len(due), nil
		}
	}
	return false, nil
}

var errReserve = errors.New("pullrequest: the GitHub budget is below its reserve")

func (s *Service) boardsDue(ctx context.Context) ([]board, error) {
	def, _ := settings.Lookup(settings.PRSyncInterval)
	interval, ok := def.Default.(int64)
	if !ok {
		return nil, fmt.Errorf("pullrequest: the default of %s is %T, not a number", settings.PRSyncInterval, def.Default)
	}
	var due []board
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		rows, err := q.ListBoardsDueForPullRequestSync(ctx, db.ListBoardsDueForPullRequestSyncParams{DefaultIntervalMs: interval, Now: s.Now().UnixMilli()})
		for _, row := range rows {
			due = append(due, board{id: row.ID, key: row.Key, repository: ticket.NewLinkedRepository(row.RepoGithubID, row.RepoOwner, row.RepoName)})
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("pullrequest: list the boards to synchronise: %w", err)
	}
	return due, nil
}

func (s *Service) sync(ctx context.Context, r run) (asked bool, err error) {
	if err := s.attach(ctx, r); err != nil {
		return false, err
	}
	pulls, err := s.toSync(ctx, r)
	if err != nil {
		return false, err
	}
	for batch := range slices.Chunk(pulls, github.MaxPullRequests) {
		if err := r.mayAsk(ctx); err != nil {
			return asked, err
		}
		asked = true
		if err := s.syncBatch(ctx, r, batch); err != nil || !r.scheduled {
			return asked, err
		}
	}
	return asked, nil
}

func (s *Service) attach(ctx context.Context, r run) error {
	repository := r.board.repository
	params := db.ListUnattachedPullRequestLinksParams{BoardID: r.board.id, RepoGithubID: repository.GitHubID, UrlPrefix: repository.PullRequestPrefix()}
	var links []db.ListUnattachedPullRequestLinksRow
	list := func(q *store.Queries) error {
		var err error
		if links, err = q.ListUnattachedPullRequestLinks(ctx, params); err != nil {
			return fmt.Errorf("pullrequest: list the new links of board %s: %w", r.board.key, err)
		}
		return nil
	}
	if err := s.store.ReadTx(ctx, list); err != nil || len(links) == 0 {
		return err
	}
	_, err := s.pipeline.Do(ctx, r.meta, func(w *write.W) (write.Result, error) {
		q := w.Queries()
		if err := list(q); err != nil {
			return write.Result{}, err
		}
		for _, link := range links {
			id, err := ticket.AttachPullRequest(ctx, q, repository, link.Value)
			if err != nil {
				return write.Result{}, err
			}
			if !id.Valid {
				continue
			}
			if err := q.SetLinkPullRequest(ctx, db.SetLinkPullRequestParams{PullRequestID: id, ID: link.ID}); err != nil {
				return write.Result{}, fmt.Errorf("pullrequest: attach link %d: %w", link.ID, err)
			}
		}
		return write.Result{}, nil
	})
	return err
}

func (s *Service) toSync(ctx context.Context, r run) ([]db.ListPullRequestsToSyncRow, error) {
	var pulls []db.ListPullRequestsToSyncRow
	now := s.Now()
	freshFor := r.freshFor
	if freshFor == 0 {
		freshFor = MinInterval
	}
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		pulls, err = q.ListPullRequestsToSync(ctx, db.ListPullRequestsToSyncParams{
			BoardID:      r.board.id,
			RepoGithubID: r.board.repository.GitHubID,
			TicketID:     r.ticketID,
			FreshAfter:   now.Add(-freshFor).UnixMilli(),
			SkipForks:    flag(r.gateway),
			Now:          now.UnixMilli(),
		})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("pullrequest: list the pull requests of board %s: %w", r.board.key, err)
	}
	return pulls, nil
}

func (s *Service) syncBatch(ctx context.Context, r run, pulls []db.ListPullRequestsToSyncRow) error {
	numbers := make([]int64, len(pulls))
	for i, p := range pulls {
		numbers[i] = p.Number
	}
	call, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	repository := r.board.repository
	answers, err := s.GitHub.PullRequests(call, repository.GitHubID, repository.Owner, repository.Name, numbers)
	if err != nil {
		if stopped := ctx.Err(); stopped != nil {
			return fmt.Errorf("pullrequest: the sync of board %s was stopped: %w", r.board.key, stopped)
		}
		failed := s.explain(repository, 0, err)
		if !recorded(failed) {
			return failed
		}
		if err := s.saveFailure(ctx, r, pulls, failed, err); err != nil {
			return err
		}
		return failed
	}
	if len(answers) != len(pulls) {
		return fmt.Errorf("pullrequest: %d answers for %d pull requests", len(answers), len(pulls))
	}
	return s.saveAnswers(ctx, r, pulls, answers)
}

func recorded(err error) bool {
	return err != nil && contract.CodeOf(err) == contract.GitHubUnavailable
}

func (s *Service) explain(r ticket.LinkedRepository, number int64, err error) error {
	name := r.Owner + "/" + r.Name
	reason := ""
	switch {
	case errors.Is(err, github.ErrNoRepository):
		reason = fmt.Sprintf("GitHub shows this instance no repository %s; check that the GitHub App is installed on it, or link the board again", name)
	case errors.Is(err, github.ErrOtherRepository):
		reason = fmt.Sprintf("the name %s now belongs to another repository than the one the board is linked to; link the board again", name)
	case errors.Is(err, github.ErrNoPullRequest):
		reason = fmt.Sprintf("GitHub shows this instance no pull request %d in %s", number, name)
	default:
		return githuberr.Of(err)
	}
	return errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: reason})
}

func newFailure(explained, cause error) failure {
	details, _ := errs.DetailsOf(explained)
	f := failure{reason: details.Reason}
	if f.reason == "" {
		f.reason = "the status could not be fetched"
	}
	var limit *github.RateLimitError
	if errors.As(cause, &limit) {
		f.retryAt = limit.RetryAt
	}
	return f
}

func (s *Service) save(ctx context.Context, r run, apply func(w *write.W) error) error {
	_, err := s.pipeline.Do(ctx, r.meta, func(w *write.W) (write.Result, error) {
		if err := apply(w); err != nil {
			return write.Result{}, err
		}
		if r.gateway {
			return write.Result{}, nil
		}
		q, at := w.Queries(), nullTime(s.Now())
		if err := q.SaveBoardPullRequestSync(ctx, db.SaveBoardPullRequestSyncParams{LastPrSyncAt: at, ID: r.board.id}); err != nil {
			return write.Result{}, fmt.Errorf("pullrequest: save the sync of board %s: %w", r.board.key, err)
		}
		if r.scheduled {
			if err := q.SaveScheduledPullRequestSync(ctx, at); err != nil {
				return write.Result{}, fmt.Errorf("pullrequest: save the scheduled sync: %w", err)
			}
		}
		return write.Result{}, nil
	})
	return err
}

func (s *Service) saveFailure(ctx context.Context, r run, pulls []db.ListPullRequestsToSyncRow, explained, cause error) error {
	f := newFailure(explained, cause)
	return s.save(ctx, r, func(w *write.W) error {
		for _, p := range pulls {
			if err := fail(w, p, f); err != nil {
				return err
			}
		}
		return nil
	})
}

func fail(w *write.W, p db.ListPullRequestsToSyncRow, f failure) error {
	err := w.Queries().SavePullRequestFailure(w.Context(), db.SavePullRequestFailureParams{LastError: nullText(f.reason), RetryAfterAt: nullTime(f.retryAt), ID: p.ID})
	if err != nil {
		return fmt.Errorf("pullrequest: save the failed sync of pull request %d: %w", p.Number, err)
	}
	return nil
}

func (s *Service) saveAnswers(ctx context.Context, r run, pulls []db.ListPullRequestsToSyncRow, answers []github.PullRequestAnswer) error {
	return s.save(ctx, r, func(w *write.W) error {
		at := s.Now()
		changes := map[int64]map[string]any{}
		for i, p := range pulls {
			got := answers[i]
			if got.Err != nil {
				if err := fail(w, p, newFailure(s.explain(r.board.repository, p.Number, got.Err), got.Err)); err != nil {
					return err
				}
				continue
			}
			err := w.Queries().SavePullRequestStatus(w.Context(), db.SavePullRequestStatusParams{
				State:           got.State,
				Draft:           flag(got.Draft),
				ReviewDecision:  nullText(got.ReviewDecision),
				ChecksStatus:    got.Checks,
				HeadRef:         nullText(got.HeadRef),
				BaseRef:         nullText(got.BaseRef),
				HeadFromFork:    flag(got.FromFork),
				GithubUpdatedAt: nullTime(got.UpdatedAt),
				SyncedAt:        nullTime(at),
				ID:              p.ID,
			})
			if err != nil {
				return fmt.Errorf("pullrequest: save the status of pull request %d: %w", p.Number, err)
			}
			if changed := changedFields(p, got.PullRequest); len(changed) > 0 {
				changed["number"] = p.Number
				changed["synced_at"] = at.UTC().Format(time.RFC3339Nano)
				changes[p.ID] = changed
			}
		}
		return announce(w, changes)
	})
}

func changedFields(old db.ListPullRequestsToSyncRow, got github.PullRequest) map[string]any {
	changed := map[string]any{}
	first := !old.SyncedAt.Valid
	note := func(field string, differs bool, value any) {
		if first || differs {
			changed[field] = value
		}
	}
	note("state", old.State != got.State, got.State)
	note("draft", old.Draft != flag(got.Draft), got.Draft)
	note("review_decision", old.ReviewDecision.String != got.ReviewDecision, got.ReviewDecision)
	note("checks", old.ChecksStatus != got.Checks, got.Checks)
	note("head_ref", old.HeadRef.String != got.HeadRef, got.HeadRef)
	note("base_ref", old.BaseRef.String != got.BaseRef, got.BaseRef)
	note("head_from_fork", old.HeadFromFork != flag(got.FromFork), got.FromFork)
	return changed
}

func announce(w *write.W, changes map[int64]map[string]any) error {
	if len(changes) == 0 {
		return nil
	}
	ids := make([]sql.NullInt64, 0, len(changes))
	for id := range changes {
		ids = append(ids, sql.NullInt64{Int64: id, Valid: true})
	}
	links, err := w.Queries().ListPullRequestTickets(w.Context(), ids)
	if err != nil {
		return fmt.Errorf("pullrequest: list the tickets of the changed pull requests: %w", err)
	}
	type target struct{ board, pull int64 }
	tickets := map[target][]int64{}
	var order []target
	for _, l := range links {
		at := target{l.BoardID, l.PullRequestID.Int64}
		if _, known := tickets[at]; !known {
			order = append(order, at)
		}
		tickets[at] = append(tickets[at], l.TicketID)
	}
	for _, at := range order {
		change := changes[at.pull]
		change["ticket_ids"] = tickets[at]
		if err := w.Event(at.board, write.EntityPullRequest, at.pull, change); err != nil {
			return err
		}
	}
	return nil
}

func flag(on bool) int64 {
	if on {
		return 1
	}
	return 0
}

func nullText(v string) sql.NullString {
	return sql.NullString{String: v, Valid: v != ""}
}

func nullTime(t time.Time) sql.NullInt64 {
	return sql.NullInt64{Int64: t.UnixMilli(), Valid: !t.IsZero()}
}
