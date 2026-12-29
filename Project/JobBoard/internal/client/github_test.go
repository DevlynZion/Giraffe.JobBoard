package client

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestGitHubRequests(t *testing.T) {
	const item = `{"data":{},"acted_as":"alice"}`
	ctx := context.Background()
	confirmed := WithStepUp("S1")
	for _, tc := range []struct {
		name, answer, method, target, body, stepUp string
		call                                       func(*Client) error
	}{
		{"link", `{"data":{"key":"GJ","repository_default_branch":"main"}}`, "PUT", "/api/v1/boards/GJ/repository", `{"owner":"o","name":"r"}`, "S1", func(c *Client) error {
			got, err := c.LinkRepository(ctx, "GJ", "o", "r", confirmed)
			if got.Data.Key != "GJ" || got.Data.RepositoryDefaultBranch != "main" {
				t.Errorf("linked = %+v", got)
			}
			return err
		}},
		{"unlink", item, "DELETE", "/api/v1/boards/GJ/repository", "", "S1", func(c *Client) error {
			_, err := c.UnlinkRepository(ctx, "GJ", confirmed)
			return err
		}},
		{"import", item, "POST", "/api/v1/boards/GJ/import-issues", `{"confirm_possible_secret":true}`, "S1", func(c *Client) error {
			_, err := c.ImportIssues(ctx, "GJ", true, confirmed)
			return err
		}},
		{"sync", item, "POST", "/api/v1/tickets/GJ-1/pr-sync", "", "", func(c *Client) error {
			_, err := c.SyncPullRequests(ctx, "GJ-1")
			return err
		}},
		{"wait", item, "POST", "/api/v1/tickets/GJ-1/pr-wait", `{"wait_ms":1500,"since":"a"}`, "", func(c *Client) error {
			_, err := c.WaitForPullRequests(ctx, "GJ-1", "a", 1500*time.Millisecond)
			return err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeInstance(t, answer(http.StatusOK, tc.answer))
			c, _ := newTestClient(t, f.URL)
			if err := tc.call(c); err != nil {
				t.Fatal(err)
			}
			got := f.expect(t, 1)[0]
			if got.method != tc.method || got.target != tc.target || got.body != tc.body || got.header.Get(HeaderStepUp) != tc.stepUp {
				t.Errorf("request = %s %s %s [%s]\nwant %s %s %s [%s]", got.method, got.target, got.body, got.header.Get(HeaderStepUp), tc.method, tc.target, tc.body, tc.stepUp)
			}
			if got.header.Get(HeaderIdempotencyKey) == "" {
				t.Error("no request key was sent")
			}
		})
	}
}

func TestAWaitForPullRequestsOutlivesTheDefaultTimeout(t *testing.T) {
	f := newFakeInstance(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		answer(http.StatusOK, `{"data":{"ticket":"GJ-1"}}`)(w, r)
	})
	c, _ := newTestClient(t, f.URL)
	c.timeout = 100 * time.Millisecond
	if _, err := c.WaitForPullRequests(context.Background(), "GJ-1", "", 5*time.Second); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 1)
}

func TestALostAnswerOfACallThatChangesNothingIsAConnectionError(t *testing.T) {
	lost := answer(http.StatusBadGateway, "<html>")
	for name, call := range map[string]func(*Client) error{
		"sync": func(c *Client) error {
			_, err := c.SyncPullRequests(context.Background(), "GJ-1")
			return err
		},
		"wait": func(c *Client) error {
			_, err := c.WaitForPullRequests(context.Background(), "GJ-1", "", 0)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeInstance(t, lost, lost, lost, lost)
			c, _ := newTestClient(t, f.URL)
			wantCode(t, call(c), contract.ConnectionError)
			f.expect(t, 4)
		})
	}
}
