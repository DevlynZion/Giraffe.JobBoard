package client

import (
	"context"
	"net/http"
	"testing"
)

func TestEpicRequests(t *testing.T) {
	const epic = `{"data":{"id":"GJ-E3","description":"Why","revision":2,"progress":{"finished":7,"total":12,"percent":58}},"acted_as":"alice"}`
	ctx := context.Background()
	branch, base, empty := "epic/login", "main", ""
	acting := func(got Acted[Epic], err error) error {
		if got.ActedAs != "alice" || got.Data.ID != "GJ-E3" || got.Data.Description != "Why" {
			t.Errorf("answer = %+v", got)
		}
		return err
	}
	for _, tc := range []struct {
		name, answer, method, target, body string
		call                               func(*Client) error
	}{
		{"create", epic, "POST", "/api/v1/boards/GJ/epics", `{"title":"Login","confirm_possible_secret":true}`, func(c *Client) error {
			return acting(c.CreateEpic(ctx, "GJ", NewEpic{Title: "Login", ConfirmPossibleSecret: true}))
		}},
		{"show", epic, "GET", "/api/v1/epics/GJ-E3", "", func(c *Client) error {
			got, err := c.Epic(ctx, "GJ-E3")
			if got.Progress.Percent == nil || *got.Progress.Percent != 58 {
				t.Errorf("epic = %+v", got)
			}
			return err
		}},
		{"list", `{"data":[{"id":"GJ-E3"}],"next_cursor":"more"}`, "GET", "/api/v1/boards/GJ/epics?cursor=c&limit=5", "", func(c *Client) error {
			got, err := c.Epics(ctx, "GJ", PageOptions{Limit: 5, Cursor: "c"})
			if len(got.Items) != 1 || got.NextCursor != "more" {
				t.Errorf("page = %+v", got)
			}
			return err
		}},
		{"edit clears the description", epic, "PATCH", "/api/v1/epics/GJ-E3", `{"revision":1,"description":""}`, func(c *Client) error {
			return acting(c.EditEpic(ctx, "GJ-E3", EpicEdit{Revision: 1, Description: &empty}))
		}},
		{"set the branch", epic, "PUT", "/api/v1/epics/GJ-E3/branch", `{"branch":"epic/login","base_branch":"main"}`, func(c *Client) error {
			return acting(c.SetEpicBranch(ctx, "GJ-E3", EpicBranch{Branch: &branch, BaseBranch: &base}))
		}},
		{"remove the branch", epic, "PUT", "/api/v1/epics/GJ-E3/branch", `{"branch":null}`, func(c *Client) error {
			return acting(c.SetEpicBranch(ctx, "GJ-E3", EpicBranch{}))
		}},
		{"close", epic, "POST", "/api/v1/epics/GJ-E3/close", `{"confirm_open_tickets":true}`, func(c *Client) error {
			return acting(c.CloseEpic(ctx, "GJ-E3", true))
		}},
		{"reopen", epic, "POST", "/api/v1/epics/GJ-E3/reopen", "", func(c *Client) error {
			return acting(c.ReopenEpic(ctx, "GJ-E3"))
		}},
		{"add a ticket", ticketAnswer, "PUT", "/api/v1/tickets/GJ-1/epic", `{"epic":"GJ-E3"}`, func(c *Client) error {
			_, err := c.AddToEpic(ctx, "GJ-1", "GJ-E3")
			return err
		}},
		{"remove a ticket", ticketAnswer, "PUT", "/api/v1/tickets/GJ-1/epic", `{"epic":null}`, func(c *Client) error {
			_, err := c.RemoveFromEpic(ctx, "GJ-1")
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
			if got.method != tc.method || got.target != tc.target || got.body != tc.body {
				t.Errorf("request = %s %s %s\nwant %s %s %s", got.method, got.target, got.body, tc.method, tc.target, tc.body)
			}
			if hasKey := got.header.Get(HeaderIdempotencyKey) != ""; hasKey != (tc.method != http.MethodGet) {
				t.Errorf("request key sent = %v", hasKey)
			}
		})
	}
}
