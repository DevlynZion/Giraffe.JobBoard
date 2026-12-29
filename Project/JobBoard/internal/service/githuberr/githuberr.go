package githuberr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

var (
	ErrNoApp = errs.With(errs.ErrConflict, errs.Details{Field: "repository", Reason: "this instance has no GitHub App; its operator sets one with jobboard server github set-app"})

	errAppFailed = unavailable("GitHub refuses the instance's GitHub App; its operator checks the App's key and IDs and sets them with jobboard server github set-app")
)

func Of(err error) error {
	var limit *github.RateLimitError
	var status *github.StatusError
	var refused github.GraphQLErrors
	var network *url.Error
	switch {
	case errors.Is(err, github.ErrNotConfigured):
		return ErrNoApp
	case errors.As(err, &limit):
		return errs.With(errs.ErrGitHubUnavailable, errs.Details{
			Reason:     "GitHub limits the calls of this instance; the next one is possible at " + limit.RetryAt.UTC().Format(time.RFC3339),
			RetryAfter: max(time.Until(limit.RetryAt), time.Second),
		})
	case errors.Is(err, github.ErrAppRefused):
		return errAppFailed
	case errors.As(err, &status):
		if status.Status == http.StatusUnauthorized {
			return errAppFailed
		}
		return unavailable(fmt.Sprintf("GitHub answered with status %d; try again later", status.Status))
	case errors.As(err, &refused):
		return unavailable("GitHub did not answer the whole question: " + refused.Reason())
	case errors.Is(err, context.DeadlineExceeded):
		return unavailable("GitHub did not answer in time; try again later")
	case errors.Is(err, github.ErrBadAnswer):
		return unavailable("GitHub gave an incomplete or unusable answer; try again later")
	case errors.As(err, &network):
		return unavailable("GitHub cannot be reached: " + network.Err.Error())
	}
	return err
}

func unavailable(reason string) error {
	return errs.With(errs.ErrGitHubUnavailable, errs.Details{Reason: reason})
}
