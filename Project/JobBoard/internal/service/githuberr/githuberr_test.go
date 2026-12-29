package githuberr

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func TestOf(t *testing.T) {
	for name, tc := range map[string]struct {
		err    error
		code   contract.Code
		reason string
	}{
		"no App":         {fmt.Errorf("wrapped: %w", github.ErrNotConfigured), contract.Conflict, "has no GitHub App"},
		"App refused":    {fmt.Errorf("%w: %w", github.ErrAppRefused, &github.StatusError{Status: http.StatusNotFound}), contract.GitHubUnavailable, "refuses the instance's GitHub App"},
		"token refused":  {&github.StatusError{Status: http.StatusUnauthorized}, contract.GitHubUnavailable, "refuses the instance's GitHub App"},
		"GitHub is down": {&github.StatusError{Status: http.StatusBadGateway}, contract.GitHubUnavailable, "status 502"},
		"query refused":  {github.GraphQLErrors{{Message: "Resource not accessible"}, {}}, contract.GitHubUnavailable, "Resource not accessible (and 1 more)"},
		"no answer":      {fmt.Errorf("github: %w", context.DeadlineExceeded), contract.GitHubUnavailable, "did not answer in time"},
		"no network":     {fmt.Errorf("github: %w", &url.Error{Op: "Post", URL: "https://api.github.com", Err: errors.New("no such host")}), contract.GitHubUnavailable, "cannot be reached: no such host"},
		"rate limit":     {&github.RateLimitError{RetryAt: time.Now().Add(time.Hour)}, contract.GitHubUnavailable, "limits the calls"},
		"bad answer":     {fmt.Errorf("%w: cut off", github.ErrBadAnswer), contract.GitHubUnavailable, "unusable answer"},
		"anything else":  {errors.New("disk full"), contract.Internal, ""},
	} {
		got := Of(tc.err)
		d, _ := errs.DetailsOf(got)
		if contract.CodeOf(got) != tc.code || !strings.Contains(d.Reason, tc.reason) {
			t.Errorf("%s: %v, want %s with %q", name, got, tc.code, tc.reason)
		}
		if limited := name == "rate limit"; limited != (d.RetryAfter > 59*time.Minute) {
			t.Errorf("%s: retry after %s", name, d.RetryAfter)
		}
	}
}
