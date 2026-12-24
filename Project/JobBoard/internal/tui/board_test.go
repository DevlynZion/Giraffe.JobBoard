package tui

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func TestTicketsAreGroupedByColumnWithDoneFolded(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.wantRequests("events ; board; tickets backlog,ready,in_progress,review")
	var headings []string
	for line := range strings.SplitSeq(shown(h.m), "\n") {
		if strings.HasPrefix(line, "▾") || strings.HasPrefix(line, "▸") {
			headings = append(headings, line)
		}
	}
	if want := []string{"▾ Backlog (1)", "▾ Ready (1)", "▾ In Progress (1)", "▾ Review (1)", "▸ Done"}; !slices.Equal(headings, want) {
		t.Errorf("headings = %q, want %q", headings, want)
	}
	h.wantNot("GJ-5")
	h.wantWritable(true)
}

func TestArrowKeysMoveBetweenRowsAndGroups(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.wantAt("backlog")
	for _, step := range []struct{ key, at string }{
		{"up", "backlog"}, {"down", "GJ-1"}, {"down", "ready"}, {"down", "GJ-2"}, {"up", "ready"}, {"down", "GJ-2"},
		{"left", "ready"}, {"left", "backlog"}, {"left", "backlog"}, {"right", "ready"}, {"right", "in_progress"},
		{"end", "done"}, {"right", "done"}, {"down", "done"}, {"home", "backlog"}, {"pgdown", "done"}, {"pgup", "backlog"},
	} {
		h.keys(step.key)
		if got := h.at(); got != step.at {
			t.Fatalf("after %s the cursor is at %s, want %s", step.key, got, step.at)
		}
	}
}

func TestEnterFoldsAGroupAndReadsDoneWhenItIsFirstUnfolded(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.requests()
	h.keys("enter")
	h.want("▸ Backlog (1)")
	h.wantNot("GJ-1")
	h.keys("down")
	h.wantAt("ready")
	h.keys("up", "enter")
	h.want("▾ Backlog (1)", "GJ-1")
	h.wantRequests("")
	h.keys("end", "enter")
	h.want("▾ Done (1)", "GJ-5")
	h.wantRequests("tickets done")
	h.keys("enter", "enter")
	h.wantRequests("")
}

func TestTheCursorStaysOnItsTicket(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.keys("down")
	h.api.tickets = append(many(2, "backlog"), h.api.tickets...)
	h.keys("r")
	h.wantAt("GJ-1")
	h.api.tickets[2].Column = "review"
	h.keys("r")
	h.wantAt("GJ-1")
	h.api.tickets[2].Column = "done"
	h.keys("r")
	h.wantAt("GJ-4")
	h.api.tickets = nil
	h.keys("r")
	h.wantAt("review")
}

func TestTheListScrollsWithTheCursor(t *testing.T) {
	api := oneInEach()
	api.tickets, api.pages = many(40, "ready"), 25
	h := newHarness(t, api)
	h.want("▾ Ready (40)")
	h.wantNot("GJ-139")
	h.wantRequests("events ; board; tickets backlog,ready,in_progress,review; tickets backlog,ready,in_progress,review+more")
	for range 41 {
		h.keys("down")
	}
	h.wantAt("GJ-139")
	h.want("GJ-139")
	h.wantNot("Backlog")
	h.keys("home")
	h.want("Backlog")
	if lines := strings.Count(h.m.screen(), "\n") + 1; lines != 24 {
		t.Errorf("the screen has %d lines, want 24", lines)
	}
}

func TestARowShowsEveryField(t *testing.T) {
	r := newRow(client.ListedTicket{
		ID: "GJ-42", Title: "Fix login", Priority: "urgent", Epic: "GJ-E3", Labels: []string{"bug", "ui"},
		Holder: &client.Person{Name: "claude@x", Kind: "agent"}, Assignee: &client.Person{Name: "alice", Kind: "human"},
		Blocked: true, Attention: true,
		PullRequests: []client.PullRequestStatus{{Number: 7}, {Number: 12, State: "open", Checks: "success", ReviewDecision: "APPROVED", SyncedAt: testNow.Add(-5 * time.Minute)}},
	})
	line := func(width int) string {
		return strings.TrimRight(ansi.Strip(r.render(marksFor(false), testNow, 6, width, false)), " ")
	}
	full := "  GJ-42  !! Fix login  [GJ-E3]  #bug  #ui  held by claude@x (agent)  BLOCKED  ATTENTION  PR #12 open, checks success, approved (synced 5m ago) +1"
	for width, want := range map[int]string{
		200: full,
		110: "  GJ-42  !! Fix login  held by claude@x (agent)  BLOCKED  ATTENTION",
		45:  "  GJ-42  !! Fix login  BLOCKED  ATTENTION",
		18:  "  GJ-42  !! Fix l…",
		5:   "  GJ-",
	} {
		if got := line(width); got != want {
			t.Errorf("width %d: %q, want %q", width, got, want)
		}
	}
	r.who = newRow(client.ListedTicket{Assignee: &client.Person{Name: "alice", Kind: "human"}}).who
	if got := line(200); !strings.Contains(got, "for alice (human)") {
		t.Errorf("assigned row = %q", got)
	}
}

func TestPriorityMarks(t *testing.T) {
	for priority, want := range map[string]string{"urgent": "!!", "high": "! ", "medium": "- ", "low": ". ", "later": "  "} {
		r := newRow(client.ListedTicket{ID: "GJ-1", Title: "T", Priority: priority})
		if got, whole := ansi.Strip(r.render(marksFor(true), testNow, 4, 80, false)), "  GJ-1 "+want+" T"; got != whole {
			t.Errorf("%s = %q, want %q", priority, got, whole)
		}
	}
}

func TestAnOldPullRequestStatusIsNotShownAsCurrent(t *testing.T) {
	for _, tc := range []struct {
		pull client.PullRequestStatus
		want string
	}{
		{client.PullRequestStatus{Number: 1}, "PR #1 not synced"},
		{client.PullRequestStatus{Number: 1, State: "open", Draft: true, Checks: "none", SyncedAt: testNow}, "PR #1 draft (synced just now)"},
		{client.PullRequestStatus{Number: 1, State: "open", SyncedAt: testNow.Add(-time.Hour)}, "PR #1 open (synced 1h ago)"},
		{client.PullRequestStatus{Number: 1, State: "open", ReviewDecision: "CHANGES_REQUESTED", SyncedAt: testNow.Add(-3 * time.Hour)}, "PR #1 was open, changes requested (synced 3h ago)"},
		{client.PullRequestStatus{Number: 1, State: "merged", SyncedAt: testNow.Add(-72 * time.Hour)}, "PR #1 was merged (synced 3d ago)"},
	} {
		if got := pullText(tc.pull, testNow); got != tc.want {
			t.Errorf("%+v = %q, want %q", tc.pull, got, tc.want)
		}
	}
}

func TestHelpAndQuit(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.want("? help", "q quit")
	h.wantNot("previous group")
	h.keys("?")
	h.want("previous group", "page down")
	h.keys("?")
	h.wantNot("previous group")
	stream := h.api.stream
	if _, cmd := h.m.Update(press("q")); cmd == nil || !stream.closed {
		t.Error("q did not close the stream and quit")
	}
}

const hostile = "\x1b]0;owned\x07\x1b[2JA\u202eB\nC\x9b31m"

func TestAllTextIsSanitised(t *testing.T) {
	api := oneInEach()
	api.tickets = []client.ListedTicket{{
		ID: "GJ-1" + hostile, Title: hostile, Column: "backlog", Priority: hostile, Epic: hostile, Labels: []string{hostile},
		Holder:       &client.Person{Name: hostile, Kind: hostile},
		PullRequests: []client.PullRequestStatus{{Owner: hostile, Repo: hostile, Number: 1, State: hostile, Checks: hostile, ReviewDecision: hostile, SyncedAt: testNow}},
	}}
	related := []client.RelatedTicket{{ID: hostile, Title: hostile}}
	entry := &client.CatalogueEntry{Name: hostile}
	hold := &client.TicketHold{Holder: hostile}
	api.details[newRow(api.tickets[0]).id] = client.Ticket{
		ID: hostile, Title: hostile, Description: hostile, Column: "backlog", Closed: true, CloseReason: hostile, Priority: hostile,
		Assignee: hostile, Author: hostile, Claim: hold, ReviewClaim: hold, Epic: &client.TicketEpic{ID: hostile, Title: hostile},
		Branch: hostile, BaseBranch: hostile, AIAgent: entry, AIModel: entry, Labels: []string{hostile}, BlockedBy: related, Blocks: related,
		Links: []client.Link{{Kind: hostile, Value: hostile}}, Subtasks: client.Subtasks{Items: []client.Subtask{{Text: hostile}}},
		Attention: true, AttentionReason: hostile, CreatedAt: testNow, CreatedBy: hostile, ClosedAt: testNow, ClosedBy: hostile,
		CommentPage: &client.CommentPage{Items: []client.Comment{{Author: hostile, Body: hostile, Removed: true, RemovedBy: hostile}}},
	}
	api.history = []client.HistoryEntry{{At: testNow, Actor: &client.Person{Name: hostile, Kind: hostile}, Interface: hostile, Message: hostile}, {At: testNow, Action: hostile, Field: hostile}}
	h := newHarness(t, api)
	h.m.board.Name, h.m.instance = hostile, hostile
	h.m.width, h.m.height = 300, 80
	check := func(name string) {
		t.Helper()
		screen := h.m.screen()
		for _, bad := range []string{"\x1b]", "\x1b[2J", "\u202e", "\x07", "\x9b", "\u009b", "owned"} {
			if strings.Contains(screen, bad) {
				t.Errorf("the %s shows %q", name, bad)
			}
		}
		if !strings.Contains(screen, "AB") {
			t.Errorf("the %s lost the text itself", name)
		}
	}
	check("board")
	h.keys("down", "enter")
	h.want("History", "Comments (1)")
	check("detail pane")
	h.api.fail["ticket"] = &client.Error{Code: "strange", Status: 400, Message: "AB" + hostile}
	h.keys("r")
	check("refusal of the ticket")
	h.m.detail = nil
	h.drop(&client.Error{Code: "strange", Status: 400, Message: "AB" + hostile})
	check("refusal of the board")
}
