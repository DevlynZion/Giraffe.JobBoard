package client

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func TestEndpointRequests(t *testing.T) {
	const claimed = `{"data":{"ticket":{"id":"GJ-1"},"session_id":"s1","heartbeat_interval_ms":60000,"warnings":["branch_mismatch"]},"acted_as":"alice"}`
	const list = `{"data":[{"id":"GJ-1"}],"next_cursor":"more"}`
	ctx := context.Background()
	empty, yes := "", true
	started := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, answer, method, target, body string
		call                               func(*Client) error
	}{
		{"create", ticketAnswer, "POST", "/api/v1/boards/GJ/tickets", `{"title":"One","priority":"high"}`, func(c *Client) error {
			_, err := c.CreateTicket(ctx, "GJ", NewTicket{Title: "One", Priority: "high"})
			return err
		}},
		{"show", ticketAnswer, "GET", "/api/v1/tickets/GJ-1", "", func(c *Client) error {
			got, err := c.Ticket(ctx, "GJ-1")
			if got.CreatedAt.IsZero() {
				t.Error("created_at was not decoded")
			}
			return err
		}},
		{"comments", `{"data":[{"id":7,"author":"alice"}],"next_cursor":"more"}`, "GET", "/api/v1/tickets/GJ-1/comments?cursor=c&limit=5", "", func(c *Client) error {
			got, err := c.Comments(ctx, "GJ-1", PageOptions{Limit: 5, Cursor: "c"})
			if len(got.Items) != 1 || got.Items[0].Author != "alice" || got.NextCursor != "more" {
				t.Errorf("comments = %+v", got)
			}
			return err
		}},
		{"history", `{"data":[{"id":7,"at":"2026-12-23T10:00:00Z","actor":{"name":"alice","kind":"human"},"action":"ticket.edit"}]}`, "GET", "/api/v1/tickets/GJ-1/history?limit=5", "", func(c *Client) error {
			got, err := c.History(ctx, "GJ-1", PageOptions{Limit: 5})
			if len(got.Items) != 1 || !got.Items[0].At.Equal(started) || *got.Items[0].Actor != (Person{Name: "alice", Kind: "human"}) {
				t.Errorf("history = %+v", got)
			}
			return err
		}},
		{"activity", `{"data":[{"id":7,"at":"2026-12-23T10:00:00Z","epic":"GJ-E1","action":"epic.edit","old_value":{"blob":"ab"}}],"next_cursor":"more"}`, "GET", "/api/v1/boards/GJ/activity?cursor=c&epic=GJ-E1&limit=5", "", func(c *Client) error {
			got, err := c.Activity(ctx, "GJ", ActivityFilter{Epic: "GJ-E1"}, PageOptions{Limit: 5, Cursor: "c"})
			if len(got.Items) != 1 || !got.Items[0].At.Equal(started) || got.Items[0].Epic != "GJ-E1" || string(got.Items[0].OldValue) != `{"blob":"ab"}` || got.NextCursor != "more" {
				t.Errorf("activity = %+v", got)
			}
			return err
		}},
		{"edit clears a field", ticketAnswer, "PATCH", "/api/v1/tickets/GJ-1", `{"revision":3,"assignee":""}`, func(c *Client) error {
			_, err := c.EditTicket(ctx, "GJ-1", TicketEdit{Revision: 3, Assignee: &empty})
			return err
		}},
		{"move", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/move", `{"to":"ready","position":{"top":true}}`, func(c *Client) error {
			_, err := c.MoveTicket(ctx, "GJ-1", TicketMove{To: "ready", Position: &Position{Top: true}})
			return err
		}},
		{"check enrollment", `{"data":{"board":"GJ","status":"active","expires_at":"2026-12-23T10:00:00Z","max_uses":50,"use_count":3}}`, "POST", "/api/v1/enroll/check", `{"credential":"jbe_1"}`, func(c *Client) error {
			got, err := c.CheckEnrollment(ctx, "jbe_1")
			if got != (CheckedEnrollment{Board: "GJ", Status: EnrollmentActive, ExpiresAt: started, MaxUses: 50, UseCount: 3}) {
				t.Errorf("checked = %+v", got)
			}
			return err
		}},
		{"list", list, "GET", "/api/v1/boards/GJ/tickets?blocked=true&column=ready&column=review&cursor=c&limit=5&q=a+b", "", func(c *Client) error {
			got, err := c.Tickets(ctx, "GJ", TicketFilter{Columns: []string{"ready", "review"}, Text: "a b", Blocked: &yes}, PageOptions{Limit: 5, Cursor: "c"})
			if len(got.Items) != 1 || got.NextCursor != "more" {
				t.Errorf("page = %+v", got)
			}
			return err
		}},
		{"close", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/close", `{"reason":"duplicate","confirm_possible_secret":true}`, func(c *Client) error {
			_, err := c.CloseTicket(ctx, "GJ-1", TicketClosing{Reason: "duplicate", ConfirmPossibleSecret: true})
			return err
		}},
		{"reopen", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/reopen", `{"to":"ready"}`, func(c *Client) error {
			_, err := c.ReopenTicket(ctx, "GJ-1", "ready")
			return err
		}},
		{"archive", `{"data":[{"id":"GJ-1","closed_at":"2026-12-23T10:00:00Z"}],"next_cursor":"more"}`, "GET", "/api/v1/boards/GJ/archive?cursor=c&limit=5&q=a+b", "", func(c *Client) error {
			got, err := c.ArchivedTickets(ctx, "GJ", TicketFilter{Text: "a b"}, PageOptions{Limit: 5, Cursor: "c"})
			if len(got.Items) != 1 || !got.Items[0].ClosedAt.Equal(started) || got.NextCursor != "more" {
				t.Errorf("page = %+v", got)
			}
			return err
		}},
		{"claim", claimed, "POST", "/api/v1/tickets/GJ-1/claim", `{"branch":"b","process_id":7,"process_started_at":"2026-12-23T10:00:00Z"}`, func(c *Client) error {
			got, err := c.ClaimTicket(ctx, "GJ-1", ClaimOptions{Branch: "b", ProcessID: 7, ProcessStartedAt: started})
			if got.Data.SessionID != "s1" || got.Data.Ticket.ID != "GJ-1" || len(got.Data.Warnings) != 1 {
				t.Errorf("claimed = %+v", got)
			}
			return err
		}},
		{"claim without options", claimed, "POST", "/api/v1/tickets/GJ-1/claim", `{}`, func(c *Client) error {
			_, err := c.ClaimTicket(ctx, "GJ-1", ClaimOptions{})
			return err
		}},
		{"release", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/release", `{"to":"backlog"}`, func(c *Client) error {
			_, err := c.ReleaseTicket(ctx, "GJ-1", "backlog")
			return err
		}},
		{"claim-next", claimed, "POST", "/api/v1/boards/GJ/claim-next", `{"branch":"b","epic":"GJ-E1","only_mine":true,"wait_ms":1500}`, func(c *Client) error {
			_, err := c.ClaimNext(ctx, "GJ", NextFilter{Epic: "GJ-E1", OnlyMine: true}, ClaimOptions{Branch: "b"}, 1500*time.Millisecond)
			return err
		}},
		{"agent session", `{"data":{"session_id":"s1","state":"ended","end_reason":"stale"}}`, "GET", "/api/v1/sessions/s1", "", func(c *Client) error {
			got, err := c.AgentSession(ctx, "s1")
			if got.State == SessionActive || got.EndReason != "stale" {
				t.Errorf("session = %+v", got)
			}
			return err
		}},
		{"heartbeat", `{"data":{"interval_ms":300000,"stale_timeout_ms":1800000},"acted_as":"robot"}`, "POST", "/api/v1/sessions/s1/heartbeat", "", func(c *Client) error {
			got, err := c.SendHeartbeat(ctx, "s1")
			if got.Data.IntervalMS != 300000 || got.Data.StaleTimeoutMS != 1800000 {
				t.Errorf("heartbeat = %+v", got)
			}
			return err
		}},
		{"end the agent session", `{"data":{"session_id":"s1","state":"ended"}}`, "POST", "/api/v1/sessions/s1/end", `{"reason":"session_ended"}`, func(c *Client) error {
			_, err := c.EndAgentSession(ctx, "s1")
			return err
		}},
		{"take over", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/takeover", `{"confirm":true}`, func(c *Client) error {
			_, err := c.TakeOverTicket(ctx, "GJ-1", true)
			return err
		}},
		{"hand over to review", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/review", "", func(c *Client) error {
			_, err := c.HandOverToReview(ctx, "GJ-1")
			return err
		}},
		{"review-next", claimed, "POST", "/api/v1/boards/GJ/review-next", `{"process_id":7,"process_started_at":"2026-12-23T10:00:00Z","wait_ms":1500}`, func(c *Client) error {
			_, err := c.ReviewNext(ctx, "GJ", ClaimOptions{Branch: "b", ProcessID: 7, ProcessStartedAt: started}, 1500*time.Millisecond)
			return err
		}},
		{"approve", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/approve", "", func(c *Client) error {
			_, err := c.ApproveTicket(ctx, "GJ-1")
			return err
		}},
		{"request changes", ticketAnswer, "POST", "/api/v1/tickets/GJ-1/request-changes", `{"comment":"Add a test"}`, func(c *Client) error {
			_, err := c.RequestChanges(ctx, "GJ-1", "Add a test")
			return err
		}},
		{"instance status", `{"data":{"name":"Home","profile":"solo","maintenance":false,"github_configured":true,"restored_at":"2026-12-23T10:00:00Z"}}`, "GET", "/api/v1/instance", "", func(c *Client) error {
			got, err := c.InstanceStatus(ctx)
			if !got.RestoredAt.Equal(started) || !got.GitHubConfigured {
				t.Errorf("status = %+v", got)
			}
			return err
		}},
		{"next", list, "GET", "/api/v1/boards/GJ/next?limit=2&only_mine=true", "", func(c *Client) error {
			got, err := c.NextTickets(ctx, "GJ", NextFilter{OnlyMine: true}, 2)
			if len(got) != 1 {
				t.Errorf("next = %+v", got)
			}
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

func TestClaimNextOutlivesTheDefaultTimeoutWhileWaiting(t *testing.T) {
	f := newFakeInstance(t, func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		answer(http.StatusOK, `{"data":{"ticket":{"id":"GJ-1"}}}`)(w, r)
	})
	c, _ := newTestClient(t, f.URL)
	c.timeout = 100 * time.Millisecond
	if _, err := c.ClaimNext(context.Background(), "GJ", NextFilter{}, ClaimOptions{}, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	f.expect(t, 1)
}

func TestIDsCannotReachAnotherEndpoint(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusOK, ticketAnswer))
	c, _ := newTestClient(t, f.URL)
	ctx := context.Background()
	for _, id := range []string{"", ".", ".."} {
		_, err := c.Ticket(ctx, id)
		wantCode(t, err, contract.InvalidInput)
		_, err = c.ReleaseTicket(ctx, id, "")
		wantCode(t, err, contract.InvalidInput)
	}
	f.expect(t, 0)
	if _, err := c.Ticket(ctx, "../boards?x"); err != nil {
		t.Fatal(err)
	}
	if got := f.expect(t, 1)[0].target; got != "/api/v1/tickets/..%2Fboards%3Fx" {
		t.Errorf("target = %q", got)
	}
}

func TestHealthSendsNoToken(t *testing.T) {
	f := newFakeInstance(t, answer(http.StatusOK, `{"status":"ok"}`), answer(http.StatusOK, `{}`))
	c, _ := newTestClient(t, f.URL)
	got, err := c.Health(context.Background())
	if err != nil || got.Status != "ok" {
		t.Fatalf("health = %+v, %v", got, err)
	}
	if h := f.expect(t, 1)[0].header; h.Get(HeaderAuthorization) != "" || h.Get(HeaderTokenSource) != "" {
		t.Error("the health check sent the token")
	}
	_, err = c.Health(context.Background())
	wantCode(t, err, contract.ConnectionError)
}
