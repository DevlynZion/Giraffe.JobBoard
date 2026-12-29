package board

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	ActionLinkRepository   = "board.link_repository"
	ActionUnlinkRepository = "board.unlink_repository"

	RepositoryHost = "github.com"

	lookupTimeout = 20 * time.Second
)

var (
	errNoGitHub  = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "this instance has no GitHub App; its operator sets one with jobboard server github set-app"})
	errNoRepo    = errs.With(errs.ErrNotFound, errs.Details{Field: "repository", Reason: "GitHub shows this instance no such repository; check the name and that the GitHub App is installed on it"})
	errAppFailed = errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: "GitHub refuses the instance's GitHub App; its operator checks the App's key and IDs and sets them with jobboard server github set-app"})
	errLinked    = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "the board is already linked to this repository"})
	errNotLinked = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "the board is not linked to a repository"})
)

type Repositories interface {
	Repository(ctx context.Context, owner, name string) (github.Repository, error)
}

type Linked struct {
	Board                   Board
	RepositoryDefaultBranch string
}

type storedLink struct {
	Board                   storedBoard `json:"board"`
	RepositoryDefaultBranch string      `json:"repository_default_branch"`
}

type linkParams struct {
	Board                   string `json:"board"`
	Requested               string `json:"requested"`
	Owner                   string `json:"owner"`
	Name                    string `json:"name"`
	GitHubID                int64  `json:"github_id"`
	RepositoryDefaultBranch string `json:"repository_default_branch"`
	DefaultBranch           string `json:"default_branch"`
	Replaces                string `json:"replaces"`
	ReplacesGitHubID        int64  `json:"replaces_github_id"`
}

func (p linkParams) repository() string {
	return p.Owner + "/" + p.Name
}

func (s *Service) LinkRepository(ctx context.Context, a Actor, key, owner, name string) (Linked, error) {
	if err := checkAdmin(a.Principal); err != nil {
		return Linked{}, err
	}
	owner, name = strings.TrimSpace(owner), strings.TrimSpace(name)
	if err := validate.GitHubRepository(owner, name); err != nil {
		return Linked{}, err
	}
	found, err := s.repositoryToLink(ctx, a, key, owner, name)
	if err != nil {
		return Linked{}, err
	}
	out, err := stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionLinkRepository, func(ctx context.Context, q *store.Queries) (stepup.Plan[storedLink], error) {
		current, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return stepup.Plan[storedLink]{}, err
		}
		params := linkParams{
			Board:                   current.Key,
			Requested:               owner + "/" + name,
			Owner:                   found.Owner,
			Name:                    found.Name,
			GitHubID:                found.ID,
			RepositoryDefaultBranch: found.DefaultBranch,
			DefaultBranch:           current.DefaultBranch,
			Replaces:                current.Repository,
			ReplacesGitHubID:        current.RepositoryID,
		}
		if current.KeyEditable() {
			params.DefaultBranch = found.DefaultBranch
		}
		if found.ID != 0 && current.RepositoryID == found.ID && current.Repository == params.repository() && current.DefaultBranch == params.DefaultBranch {
			return stepup.Plan[storedLink]{}, errLinked
		}
		return stepup.Plan[storedLink]{
			Params:      params,
			Description: describeLink(current, params),
			Apply: func(w *write.W) (storedLink, error) {
				b, err := link(w, current, params)
				return storedLink{Board: stored(b), RepositoryDefaultBranch: params.RepositoryDefaultBranch}, err
			},
		}, nil
	})
	if err != nil {
		return Linked{}, err
	}
	return Linked{Board: out.Board.board(), RepositoryDefaultBranch: out.RepositoryDefaultBranch}, nil
}

func (s *Service) repositoryToLink(ctx context.Context, a Actor, key, owner, name string) (github.Repository, error) {
	if s.stepUps != nil && strings.TrimSpace(a.StepUpID) != "" {
		return s.confirmedRepository(ctx, a)
	}
	if _, err := s.Get(ctx, a.Principal.AccountID, key); err != nil {
		return github.Repository{}, err
	}
	if s.Repositories == nil {
		return github.Repository{}, errNoGitHub
	}
	lookup, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	found, err := s.Repositories.Repository(lookup, owner, name)
	if err != nil {
		return github.Repository{}, lookupError(err)
	}
	if err := validate.GitHubRepository(found.Owner, found.Name); err != nil {
		return github.Repository{}, err
	}
	return found, validate.BranchName("default_branch", found.DefaultBranch)
}

func (s *Service) confirmedRepository(ctx context.Context, a Actor) (github.Repository, error) {
	confirmed, err := s.stepUps.Get(ctx, a.Principal.AccountID, strings.TrimSpace(a.StepUpID))
	if contract.CodeOf(err) == contract.NotFound || err == nil && confirmed.Action != ActionLinkRepository {
		return github.Repository{}, nil
	}
	if err != nil {
		return github.Repository{}, err
	}
	var params linkParams
	if err := json.Unmarshal(confirmed.Params, &params); err != nil {
		return github.Repository{}, fmt.Errorf("board: read the confirmed repository: %w", err)
	}
	return github.Repository{ID: params.GitHubID, Owner: params.Owner, Name: params.Name, DefaultBranch: params.RepositoryDefaultBranch}, nil
}

func lookupError(err error) error {
	var limit *github.RateLimitError
	var status *github.StatusError
	var network *url.Error
	switch {
	case errors.Is(err, github.ErrNotConfigured):
		return errNoGitHub
	case errors.As(err, &limit):
		return errs.With(errs.ErrGitHubUnavailable, errs.Details{
			Reason:     "GitHub limits the calls of this instance; the next one is possible at " + limit.RetryAt.UTC().Format(time.RFC3339),
			RetryAfter: max(time.Until(limit.RetryAt), time.Second),
		})
	case errors.Is(err, github.ErrAppRefused):
		return errAppFailed
	case errors.As(err, &status):
		switch status.Status {
		case http.StatusUnauthorized:
			return errAppFailed
		case http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons:
			return errNoRepo
		}
		return errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: fmt.Sprintf("GitHub answered with status %d; try again later", status.Status)})
	case errors.Is(err, context.DeadlineExceeded):
		return errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: "GitHub did not answer in time; try again later"})
	case errors.Is(err, github.ErrBadAnswer):
		return errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: "GitHub gave an incomplete or unusable answer; try again later"})
	case errors.As(err, &network):
		return errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: "GitHub cannot be reached: " + network.Err.Error()})
	}
	return err
}

func describeLink(current Board, p linkParams) string {
	var what string
	switch {
	case current.Repository == "":
		what = fmt.Sprintf("Link board %s to the GitHub repository %s", p.Board, p.repository())
	case current.RepositoryID == p.GitHubID && current.Repository == p.repository():
		what = fmt.Sprintf("Keep board %s linked to the GitHub repository %s", p.Board, p.repository())
	case current.RepositoryID == p.GitHubID:
		what = fmt.Sprintf("Update the name of the GitHub repository linked to board %s from %s to %s", p.Board, current.Repository, p.repository())
	case current.Repository == p.repository():
		what = fmt.Sprintf("Link board %s to the GitHub repository that is now named %s instead of the one linked before", p.Board, p.repository())
	default:
		what = fmt.Sprintf("Link board %s to the GitHub repository %s instead of %s", p.Board, p.repository(), current.Repository)
	}
	switch {
	case p.DefaultBranch != current.DefaultBranch:
		return fmt.Sprintf("%s and change the board's default branch from %s to %s", what, current.DefaultBranch, p.DefaultBranch)
	case p.DefaultBranch != p.RepositoryDefaultBranch:
		return fmt.Sprintf("%s. The repository's default branch is %s; the board keeps %s, because it already had tickets", what, p.RepositoryDefaultBranch, p.DefaultBranch)
	}
	return fmt.Sprintf("%s. The default branch stays %s", what, p.DefaultBranch)
}

func link(w *write.W, before Board, p linkParams) (Board, error) {
	ctx, q := w.Context(), w.Queries()
	err := q.LinkBoardRepository(ctx, db.LinkBoardRepositoryParams{
		RepoHost:      sql.NullString{String: RepositoryHost, Valid: true},
		RepoOwner:     sql.NullString{String: p.Owner, Valid: true},
		RepoName:      sql.NullString{String: p.Name, Valid: true},
		RepoGithubID:  nullInt(p.GitHubID),
		DefaultBranch: p.DefaultBranch,
		UpdatedAt:     w.Now().UnixMilli(),
		UpdatedBy:     nullInt(w.Meta().ActorID),
		ID:            before.ID,
	})
	if err != nil {
		return Board{}, fmt.Errorf("board: link repository: %w", err)
	}
	changed := map[string]string{}
	if before.RepositoryID != p.GitHubID || before.Repository != p.repository() {
		changed["repository"] = p.repository()
		entry := write.ActivityEntry{
			BoardID:  before.ID,
			Action:   ActionLinkRepository,
			Field:    "repository",
			NewValue: p.repository(),
			Message:  fmt.Sprintf("Linked board %s to the GitHub repository %s", before.Key, p.repository()),
		}
		if before.Repository != "" {
			entry.OldValue = before.Repository
		}
		if err := w.Activity(entry); err != nil {
			return Board{}, err
		}
	}
	if before.DefaultBranch != p.DefaultBranch {
		changed["default_branch"] = p.DefaultBranch
		err := w.Activity(write.ActivityEntry{
			BoardID:  before.ID,
			Action:   ActionLinkRepository,
			Field:    "default_branch",
			OldValue: before.DefaultBranch,
			NewValue: p.DefaultBranch,
			Message:  fmt.Sprintf("Changed default branch of board %s from %q to %q, the default branch of %s", before.Key, before.DefaultBranch, p.DefaultBranch, p.repository()),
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

type unlinkParams struct {
	Board      string `json:"board"`
	Repository string `json:"repository"`
}

func (s *Service) UnlinkRepository(ctx context.Context, a Actor, key string) (Board, error) {
	return s.admin(ctx, a, ActionUnlinkRepository, func(ctx context.Context, q *store.Queries) (stepup.Plan[Board], error) {
		current, err := memberBoard(ctx, q, a.Principal.AccountID, key)
		if err != nil {
			return stepup.Plan[Board]{}, err
		}
		if current.Repository == "" {
			return stepup.Plan[Board]{}, errNotLinked
		}
		return stepup.Plan[Board]{
			Params:      unlinkParams{Board: current.Key, Repository: current.Repository},
			Description: fmt.Sprintf("Unlink board %s from the GitHub repository %s. The default branch stays %s", current.Key, current.Repository, current.DefaultBranch),
			Apply:       func(w *write.W) (Board, error) { return unlink(w, current) },
		}, nil
	})
}

func unlink(w *write.W, before Board) (Board, error) {
	ctx, q := w.Context(), w.Queries()
	err := q.UnlinkBoardRepository(ctx, db.UnlinkBoardRepositoryParams{UpdatedAt: w.Now().UnixMilli(), UpdatedBy: nullInt(w.Meta().ActorID), ID: before.ID})
	if err != nil {
		return Board{}, fmt.Errorf("board: unlink repository: %w", err)
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  before.ID,
		Action:   ActionUnlinkRepository,
		Field:    "repository",
		OldValue: before.Repository,
		Message:  fmt.Sprintf("Unlinked board %s from the GitHub repository %s", before.Key, before.Repository),
	})
	if err != nil {
		return Board{}, err
	}
	if err := w.Event(before.ID, write.EntityBoard, before.ID, map[string]any{"repository": nil}); err != nil {
		return Board{}, err
	}
	return getByID(ctx, q, before.ID)
}
