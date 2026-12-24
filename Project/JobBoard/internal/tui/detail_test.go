package tui

import (
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func withTicket(id string) *fakeAPI {
	api := oneInEach()
	api.details[id] = client.Ticket{
		ID: id, Title: "Fix login", Column: "backlog", Priority: "high", Description: "Line one\n\n<b>raw</b>\tend",
		Epic:        &client.TicketEpic{ID: "GJ-E1", Title: "Login"},
		BlockedBy:   []client.RelatedTicket{{ID: "GJ-3", Title: "Three"}},
		CommentPage: &client.CommentPage{Items: []client.Comment{{ID: 1, Author: "alice", Body: "First", CreatedAt: testNow}}},
	}
	api.history = []client.HistoryEntry{
		{At: testNow, Actor: &client.Person{Name: "alice", Kind: "human"}, Interface: "web", Action: "ticket.edit", Message: "Changed the title"},
		{At: testNow, Interface: "system", Action: "ticket.close", Field: "close_reason"},
	}
	return api
}

func TestEnterOpensTheTicketAndEscGoesBack(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	h.requests()
	h.keys("down", "enter")
	h.wantRequests("ticket GJ-1; history GJ-1")
	h.m.height = 60
	h.want("GJ-1  Fix login", "Priority: high", "Epic: GJ-E1  Login", "Blocked by: GJ-3 Three", "  <b>raw</b>    end", "Comments (1)", "    First",
		"2026-12-24 12:00  alice (human) via web: Changed the title", "system via system: ticket.close close_reason", "esc back")
	h.keys("esc")
	h.wantAt("GJ-1")
	h.want("▾ Backlog (1)")
}

func TestAllCommentPagesAreRead(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	h.api.details["GJ-1"].CommentPage.NextCursor = "+1"
	h.requests()
	h.open("GJ-1")
	h.wantRequests("ticket GJ-1; comments GJ-1; comments GJ-1+2; history GJ-1")
	h.m.height = 60
	h.want("Comments (2)", "Second")
}

func TestTheDetailPaneScrolls(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	long := h.api.details["GJ-1"]
	long.Description = strings.Repeat("word\n", 50) + "the end"
	h.api.details["GJ-1"] = long
	h.open("GJ-1")
	h.wantNot("the end")
	h.keys("pgdown", "pgdown", "down")
	h.want("the end")
	h.wantNot("Priority: high")
	h.event("ticket", `{"id":"GJ-1"}`)
	h.fire()
	h.want("the end")
	h.keys("pgup", "pgup", "pgup")
	h.want("Priority: high")
}

func TestAChangeReloadsTheOpenTicketItConcerns(t *testing.T) {
	for _, tc := range []struct {
		entity, change string
		reload         bool
	}{
		{"ticket", `{"id":"GJ-1"}`, true}, {"claim", `{"id":"GJ-1"}`, true}, {"comment", `{"id":7,"ticket":"GJ-1"}`, true},
		{"ticket", `{"id":"GJ-3"}`, true}, {"epic", `{"id":"GJ-E1"}`, true},
		{"ticket", `{"id":"GJ-4","blocked_by":["GJ-2","GJ-1"]}`, true}, {"ticket", `{"id":"GJ-9","column":"ready","epic":"GJ-E1","blocked_by":["GJ-1"]}`, true},
		{"ticket", `{"assignee":null,"revision":4}`, true}, {"board", `{"default_branch":"trunk"}`, true}, {"board", `{"clearout.run":{"clearout":1}}`, true},
		{"pull_request", `{"state":"merged"}`, true},
		{"ticket", `{"id":"GJ-4"}`, false}, {"ticket", `{"id":"GJ-4","blocked_by":["GJ-2"]}`, false},
		{"comment", `{"id":7,"ticket":"GJ-3"}`, false}, {"epic", `{"id":"GJ-E2"}`, false},
	} {
		h := newHarness(t, withTicket("GJ-1"))
		h.open("GJ-1")
		h.requests()
		h.event(tc.entity, tc.change)
		if len(h.timers) > 0 {
			h.fire()
		}
		if got := strings.Contains(h.requests(), "ticket GJ-1"); got != tc.reload {
			t.Errorf("%s %s reloaded the ticket: %v, want %v", tc.entity, tc.change, got, tc.reload)
		}
	}
}

func TestARelationChangedWhileTheTicketLoadsReloadsIt(t *testing.T) {
	for entity, change := range map[string]string{"ticket": `{"id":"GJ-3","title":"New"}`, "epic": `{"id":"GJ-E1","title":"New"}`} {
		h := newHarness(t, withTicket("GJ-1"))
		loading := h.m.openDetail("GJ-1")
		h.event(entity, change)
		h.run(loading)
		h.requests()
		for len(h.timers) > 0 {
			h.fire()
		}
		if got := h.requests(); !strings.Contains(got, "ticket GJ-1") {
			t.Errorf("%s %s while loading: requests = %q, want the ticket again", entity, change, got)
		}
	}
}

func TestTheOpenTicketKeepsItsPullRequestsInDone(t *testing.T) {
	api := withTicket("GJ-1")
	seven, eight := client.PullRequestStatus{Owner: "o", Repo: "r", Number: 7}, client.PullRequestStatus{Owner: "o", Repo: "r", Number: 8}
	api.tickets[0].PullRequests = []client.PullRequestStatus{seven, eight}
	open := api.details["GJ-1"]
	open.Links = []client.Link{{Kind: "pr", PullRequest: &client.PullRequest{Owner: "o", Repo: "r", Number: 7}}, {Kind: "pr", PullRequest: &client.PullRequest{Owner: "o", Repo: "r", Number: 8}}}
	api.details["GJ-1"] = open
	h := newHarness(t, api)
	h.open("GJ-1")
	h.want("Pull request: o/r PR #7", "Pull request: o/r PR #8")
	api.tickets[0].Column = "done"
	open.Column, open.Links = "done", open.Links[1:]
	api.details["GJ-1"] = open
	h.event("ticket", `{"id":"GJ-1","column":"done"}`)
	h.fire()
	h.want("Column: Done", "Pull request: o/r PR #8")
	h.wantNot("PR #7")
}

func TestARefusedTicketConcernsOnlyItsPane(t *testing.T) {
	for name, tc := range map[string]struct {
		err  *client.Error
		want string
	}{
		"404":     {answered(404, contract.NotFound), "GJ-1 is no longer available to you."},
		"403":     {answered(403, contract.Forbidden), "GJ-1 is no longer available to you."},
		"410":     {answered(410, "gone"), "GJ-1 is no longer available to you."},
		"another": {answered(400, contract.InvalidInput), "GJ-1 cannot be shown: invalid_input"},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, withTicket("GJ-1"))
			h.api.fail["ticket"] = tc.err
			h.open("GJ-1")
			h.want(tc.want)
			h.wantNot("Connection lost")
			h.wantWritable(true)
			h.requests()
			h.event("comment", `{"ticket":"GJ-1"}`)
			h.fire()
			h.wantRequests("")
			h.drop(lost)
			h.fire()
			h.wantWritable(true)
			h.want(tc.want)
			delete(h.api.fail, "ticket")
			h.keys("r")
			h.want("Fix login")
		})
	}
}

func TestMissingHistoryLeavesTheRest(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	h.api.fail["history"] = answered(404, contract.NotFound)
	h.open("GJ-1")
	h.m.height = 60
	h.want("Fix login", "The history is not available.")
	h.wantWritable(true)
}

func TestLosingTheConnectionWhileReadingATicket(t *testing.T) {
	for _, part := range []string{"ticket", "history"} {
		h := newHarness(t, withTicket("GJ-1"))
		h.api.fail[part] = lost
		h.open("GJ-1")
		h.wantWritable(false)
		h.want("Connection lost", "GJ-1 is not loaded")
		delete(h.api.fail, part)
		h.fire()
		h.wantWritable(true)
		h.want("Fix login")
	}
	h := newHarness(t, withTicket("GJ-1"))
	h.api.fail["ticket"] = answered(401, contract.IdentityNotResolved)
	h.open("GJ-1")
	h.want("You are no longer signed in")
	h.wantWritable(false)
}

func TestATicketOpenedWhileDisconnectedLoadsLater(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	h.drop(lost)
	h.requests()
	h.open("GJ-1")
	h.wantRequests("")
	h.want("GJ-1 is not loaded")
	h.fire()
	h.want("Fix login")
}

func TestAnAnswerForAnotherTicketIsIgnored(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Title: "Of another ticket"}
	first := h.m.openDetail("GJ-1")
	second := h.m.openDetail("GJ-2")
	h.run(first)
	h.wantNot("Fix login")
	h.run(second)
	h.want("Of another ticket")
}
