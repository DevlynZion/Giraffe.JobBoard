package client

import (
	"context"
	"net/http"
	"testing"
)

func TestCollaborationRequests(t *testing.T) {
	const item = `{"data":{"id":7,"text":"One","revision":2,"value":"feat/x"},"acted_as":"alice"}`
	ctx := context.Background()
	for _, tc := range []struct {
		name, answer, method, target, body string
		call                               func(*Client) (string, error)
	}{
		{"add a comment", item, "POST", "/api/v1/tickets/GJ-1/comments", `{"body":"Hi","confirm_possible_secret":true}`, func(c *Client) (string, error) {
			got, err := c.AddComment(ctx, "GJ-1", CommentText{Body: "Hi", ConfirmPossibleSecret: true})
			if got.Data.ID != 7 || got.Data.Revision != 2 {
				t.Errorf("comment = %+v", got.Data)
			}
			return got.ActedAs, err
		}},
		{"edit a comment", item, "PATCH", "/api/v1/comments/7", `{"revision":1,"body":"Hi"}`, func(c *Client) (string, error) {
			got, err := c.EditComment(ctx, 7, CommentEdit{Revision: 1, CommentText: CommentText{Body: "Hi"}})
			return got.ActedAs, err
		}},
		{"remove a comment", item, "DELETE", "/api/v1/comments/7", "", func(c *Client) (string, error) {
			got, err := c.RemoveComment(ctx, 7)
			return got.ActedAs, err
		}},
		{"add a subtask", item, "POST", "/api/v1/tickets/GJ-1/subtasks", `{"text":"One"}`, func(c *Client) (string, error) {
			got, err := c.AddSubtask(ctx, "GJ-1", NewSubtask{Text: "One"})
			if got.Data.ID != 7 || got.Data.Text != "One" {
				t.Errorf("subtask = %+v", got.Data)
			}
			return got.ActedAs, err
		}},
		{"check a subtask", item, "PATCH", "/api/v1/subtasks/7", `{"done":true}`, func(c *Client) (string, error) {
			got, err := c.SetSubtaskDone(ctx, 7, true)
			return got.ActedAs, err
		}},
		{"uncheck a subtask", item, "PATCH", "/api/v1/subtasks/7", `{"done":false}`, func(c *Client) (string, error) {
			got, err := c.SetSubtaskDone(ctx, 7, false)
			return got.ActedAs, err
		}},
		{"remove a subtask", item, "DELETE", "/api/v1/subtasks/7", "", func(c *Client) (string, error) {
			got, err := c.RemoveSubtask(ctx, 7)
			return got.ActedAs, err
		}},
		{"add a label", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/labels", `{"name":"area/cli","confirm_possible_secret":true}`, func(c *Client) (string, error) {
			got, err := c.AddLabel(ctx, "GJ-1", NewLabel{Name: "area/cli", ConfirmPossibleSecret: true})
			return got.ActedAs, err
		}},
		{"remove a label", ticketAnswer, "DELETE", "/api/v1/tickets/GJ-1/labels/area%2Fcli%20x", "", func(c *Client) (string, error) {
			got, err := c.RemoveLabel(ctx, "GJ-1", "area/cli x")
			return got.ActedAs, err
		}},
		{"add a link", item, "POST", "/api/v1/tickets/GJ-1/links", `{"kind":"branch","value":"feat/x"}`, func(c *Client) (string, error) {
			got, err := c.AddLink(ctx, "GJ-1", NewLink{Kind: LinkBranch, Value: "feat/x"})
			if got.Data.ID != 7 || got.Data.Value != "feat/x" {
				t.Errorf("link = %+v", got.Data)
			}
			return got.ActedAs, err
		}},
		{"remove a link", item, "DELETE", "/api/v1/links/7", "", func(c *Client) (string, error) {
			got, err := c.RemoveLink(ctx, 7)
			return got.ActedAs, err
		}},
		{"add a dependency", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/dependencies", `{"blocker":"GJ-2"}`, func(c *Client) (string, error) {
			got, err := c.AddDependency(ctx, "GJ-1", "GJ-2")
			return got.ActedAs, err
		}},
		{"remove a dependency", ticketAnswer, "DELETE", "/api/v1/tickets/GJ-1/dependencies/GJ-2", "", func(c *Client) (string, error) {
			got, err := c.RemoveDependency(ctx, "GJ-1", "GJ-2")
			return got.ActedAs, err
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFakeInstance(t, answer(http.StatusOK, tc.answer))
			c, _ := newTestClient(t, f.URL)
			actedAs, err := tc.call(c)
			if err != nil || actedAs != "alice" {
				t.Fatalf("acted as %q, %v", actedAs, err)
			}
			got := f.expect(t, 1)[0]
			if got.method != tc.method || got.target != tc.target || got.body != tc.body {
				t.Errorf("request = %s %s %s\nwant %s %s %s", got.method, got.target, got.body, tc.method, tc.target, tc.body)
			}
			if got.header.Get(HeaderIdempotencyKey) == "" {
				t.Error("no request key sent")
			}
		})
	}
}
