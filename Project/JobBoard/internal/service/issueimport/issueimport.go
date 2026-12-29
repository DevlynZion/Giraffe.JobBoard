package issueimport

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/githuberr"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	ActionImport = "board.import_issues"

	readTimeout = 5 * time.Minute
	batchSize   = 25
)

var (
	errNotConfigured = errors.New("issueimport: GitHub is not configured")

	errNoBoard   = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})
	errNotLinked = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "the board is not linked to a GitHub repository"})
	errNoRepo    = errs.With(errs.ErrNotFound, errs.Details{Field: "repository", Reason: "GitHub shows this instance no such repository; check that the GitHub App is still installed on it"})
	errOtherRepo = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "on GitHub the name of the linked repository now belongs to another repository; link the board again"})
	errMoved     = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "the confirmation or the board's repository changed during the call; repeat it"})
	errNoIssues  = errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: "GitHub does not show this instance the issues of the repository; check that they are turned on there and that the GitHub App has read access to issues"})
)

type GitHub interface {
	Repository(ctx context.Context, owner, name string) (github.Repository, error)
	OpenIssues(ctx context.Context, owner, name string, page int) (github.IssuePage, error)
}

type Budget interface {
	AllowScheduled(ctx context.Context) (bool, error)
}

type Service struct {
	GitHub GitHub
	Budget Budget

	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
	tickets  *ticket.Service
}

type Result struct {
	Board             string  `json:"board"`
	Repository        string  `json:"repository"`
	Imported          int     `json:"imported"`
	AlreadyImported   int     `json:"already_imported"`
	NeedsConfirmation []int64 `json:"needs_confirmation"`
	Complete          bool    `json:"complete"`
}

type importParams struct {
	Board                 string `json:"board"`
	Repository            string `json:"repository"`
	GitHubID              int64  `json:"github_id"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type linkedBoard struct {
	id       int64
	key      string
	owner    string
	name     string
	gitHubID int64
}

type reading struct {
	repository github.Repository
	issues     []github.Issue
	complete   bool
}

func New(st *store.Store, p *write.Pipeline, stepUps *stepup.Service, tickets *ticket.Service) *Service {
	return &Service{store: st, pipeline: p, stepUps: stepUps, tickets: tickets}
}

func (s *Service) Run(ctx context.Context, a stepup.Actor, boardKey string, confirmSecrets bool) (Result, error) {
	if err := authz.Can(ctx, a.Principal, authz.ChangeBoardSettings, authz.Target{Member: true, StepUpConfirmed: true}); err != nil {
		return Result{}, err
	}
	if s.GitHub == nil || s.Budget == nil {
		return Result{}, errNotConfigured
	}
	boardKey = strings.ToUpper(strings.TrimSpace(boardKey))
	b, approved, err := s.approved(ctx, a, boardKey, confirmSecrets)
	if err != nil {
		return Result{}, err
	}
	var done *Result
	if approved {
		if done, err = s.importOpen(ctx, a, b, confirmSecrets); err != nil {
			return Result{}, err
		}
	}
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionImport, func(ctx context.Context, q *store.Queries) (stepup.Plan[Result], error) {
		b, err := linked(ctx, q, a.Principal.AccountID, boardKey)
		if err != nil {
			return stepup.Plan[Result]{}, err
		}
		return stepup.Plan[Result]{
			Params:      b.params(confirmSecrets),
			Description: describe(b, confirmSecrets),
			Apply: func(w *write.W) (Result, error) {
				if done == nil {
					return Result{}, errMoved
				}
				return *done, w.Activity(write.ActivityEntry{
					BoardID:  b.id,
					Action:   ActionImport,
					NewValue: *done,
					Message:  fmt.Sprintf("Imported %d open issues of the GitHub repository %s into board %s", done.Imported, done.Repository, done.Board),
				})
			},
		}, nil
	})
}

func describe(b linkedBoard, confirmSecrets bool) string {
	text := fmt.Sprintf("Import the open issues of the GitHub repository %s into the Backlog of board %s", b.repository(), b.key)
	if confirmSecrets {
		text += ", also those that look like they contain a credential"
	}
	return text
}

func (s *Service) approved(ctx context.Context, a stepup.Actor, boardKey string, confirmSecrets bool) (linkedBoard, bool, error) {
	id := strings.TrimSpace(a.StepUpID)
	if id == "" || s.stepUps == nil {
		return linkedBoard{}, false, nil
	}
	current, err := s.stepUps.Get(ctx, a.Principal.AccountID, id)
	if errors.Is(err, errs.ErrNotFound) {
		return linkedBoard{}, false, nil
	}
	if err != nil {
		return linkedBoard{}, false, err
	}
	if current.Status != stepup.StatusApproved || current.Action != ActionImport {
		return linkedBoard{}, false, nil
	}
	var b linkedBoard
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		b, err = linked(ctx, q, a.Principal.AccountID, boardKey)
		return err
	})
	if err != nil {
		return linkedBoard{}, false, err
	}
	params, err := stepup.Canonical(b.params(confirmSecrets))
	return b, err == nil && params == string(current.Params), err
}

func (s *Service) importOpen(ctx context.Context, a stepup.Actor, b linkedBoard, confirmSecrets bool) (*Result, error) {
	read, err := s.ask(ctx, b)
	if err != nil {
		return nil, err
	}
	out := &Result{Board: b.key, Repository: read.repository.Owner + "/" + read.repository.Name, NeedsConfirmation: []int64{}, Complete: read.complete}
	var known map[int64]bool
	err = s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		known, err = importedIssues(ctx, q, b, read.repository)
		return err
	})
	if err != nil {
		return nil, err
	}
	missing := slices.DeleteFunc(read.issues, func(issue github.Issue) bool { return known[issue.Number] })
	out.AlreadyImported = len(read.issues) - len(missing)
	for batch := range slices.Chunk(missing, batchSize) {
		var made Result
		err := s.tickets.WithNumbers(ctx, a.Principal.AccountID, b.key, int64(len(batch)), func(mark int64) error {
			var err error
			made, err = s.write(ctx, a, read.repository, b.key, batch, confirmSecrets, mark)
			return err
		})
		if err != nil {
			return nil, err
		}
		out.Imported += made.Imported
		out.AlreadyImported += made.AlreadyImported
		out.NeedsConfirmation = append(out.NeedsConfirmation, made.NeedsConfirmation...)
	}
	return out, nil
}

func (s *Service) ask(ctx context.Context, b linkedBoard) (reading, error) {
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	repository, err := s.GitHub.Repository(ctx, b.owner, b.name)
	if err != nil {
		return reading{}, gitHubError(err, errNoRepo)
	}
	if repository.ID != b.gitHubID {
		return reading{}, errOtherRepo
	}
	read := reading{repository: repository}
	seen := map[int64]bool{}
	for page := 1; ; page++ {
		found, err := s.GitHub.OpenIssues(ctx, repository.Owner, repository.Name, page)
		if err != nil {
			return reading{}, gitHubError(err, errNoIssues)
		}
		for _, issue := range found.Issues {
			if !seen[issue.Number] {
				seen[issue.Number] = true
				read.issues = append(read.issues, issue)
			}
		}
		if !found.More {
			read.complete = true
			return read, nil
		}
		allowed, err := s.Budget.AllowScheduled(ctx)
		if err != nil {
			return reading{}, err
		}
		if !allowed {
			return read, nil
		}
	}
}

func gitHubError(err, notShown error) error {
	var status *github.StatusError
	if !errors.Is(err, github.ErrAppRefused) && errors.As(err, &status) {
		switch status.Status {
		case http.StatusForbidden, http.StatusNotFound, http.StatusGone, http.StatusUnavailableForLegalReasons:
			return notShown
		}
	}
	return githuberr.Of(err)
}

func (s *Service) write(ctx context.Context, a stepup.Actor, repository github.Repository, boardKey string, issues []github.Issue, confirmSecrets bool, mark int64) (Result, error) {
	var out Result
	meta := write.Meta{ActorID: a.Principal.AccountID, TokenID: a.Principal.TokenID, SessionID: a.Principal.SessionID, Interface: a.Meta.Interface}
	_, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		b, err := linked(w.Context(), w.Queries(), a.Principal.AccountID, boardKey)
		if err != nil {
			return write.Result{}, err
		}
		if b.gitHubID != repository.ID {
			return write.Result{}, errMoved
		}
		known, err := importedIssues(w.Context(), w.Queries(), b, repository)
		if err != nil {
			return write.Result{}, err
		}
		for _, issue := range issues {
			if known[issue.Number] {
				out.AlreadyImported++
				continue
			}
			item := fit(issue, issueURL(repository, issue.Number))
			item.ConfirmPossibleSecret = confirmSecrets
			err := s.tickets.CreateImported(w, a.Principal, b.key, mark, item)
			if errors.Is(err, errs.ErrPossibleSecret) {
				out.NeedsConfirmation = append(out.NeedsConfirmation, issue.Number)
				continue
			}
			if err != nil {
				return write.Result{}, fmt.Errorf("issueimport: issue %d: %w", issue.Number, err)
			}
			out.Imported++
		}
		return write.Result{}, nil
	})
	return out, err
}

func (b linkedBoard) params(confirmSecrets bool) importParams {
	return importParams{Board: b.key, Repository: b.repository(), GitHubID: b.gitHubID, ConfirmPossibleSecret: confirmSecrets}
}

func (b linkedBoard) repository() string {
	return b.owner + "/" + b.name
}

func linked(ctx context.Context, q *store.Queries, accountID int64, key string) (linkedBoard, error) {
	row, err := q.GetMemberBoard(ctx, db.GetMemberBoardParams{Key: key, AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return linkedBoard{}, errNoBoard
	}
	if err != nil {
		return linkedBoard{}, fmt.Errorf("issueimport: read the board: %w", err)
	}
	if !row.RepoName.Valid {
		return linkedBoard{}, errNotLinked
	}
	return linkedBoard{id: row.ID, key: row.Key, owner: row.RepoOwner.String, name: row.RepoName.String, gitHubID: row.RepoGithubID.Int64}, nil
}

func importedIssues(ctx context.Context, q *store.Queries, b linkedBoard, repository github.Repository) (map[int64]bool, error) {
	values, err := q.ListBoardIssueLinks(ctx, b.id)
	if err != nil {
		return nil, fmt.Errorf("issueimport: list the issue links: %w", err)
	}
	known := map[int64]bool{}
	for _, value := range values {
		name, number, ok := parseIssueURL(value)
		if ok && (strings.EqualFold(name, b.repository()) || strings.EqualFold(name, repository.Owner+"/"+repository.Name)) {
			known[number] = true
		}
	}
	return known, nil
}
