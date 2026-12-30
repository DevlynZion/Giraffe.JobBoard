package tui

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func refusal(code contract.Code, details client.Details) *client.Error {
	return &client.Error{Code: code, Status: code.HTTPStatus(), Message: string(code), Details: details}
}

func secret() *client.Error {
	return refusal(contract.PossibleSecret, client.Details{Reason: "it looks like a GitHub token"})
}

func (h *harness) wantColumn(id, want string) {
	h.t.Helper()
	at, ok := h.m.find(id)
	if !ok {
		h.t.Errorf("%s is not on the board, want it in %s", id, want)
	} else if got := h.m.groups[at.group].column; got != want {
		h.t.Errorf("%s is in %s, want %s", id, got, want)
	}
}

func TestShortcutsChangeTheChosenTicket(t *testing.T) {
	for _, tc := range []struct {
		name, id string
		do       func(h *harness)
		requests string
		shown    string
	}{
		{"new", "GJ-2", func(h *harness) { h.keys("n"); h.enter(" Fix login ") }, `create GJ "Fix login" false`, "Created GJ-9 in Backlog."},
		{"edit the title", "GJ-2", func(h *harness) { h.keys("e", "t"); h.enter("New title") }, `ticket GJ-2; edit GJ-2 @3 title="New title"`, "Changed the title of GJ-2."},
		{"edit the description", "GJ-2", func(h *harness) { h.keys("e", "d") }, `ticket GJ-2; edit GJ-2 @3 description="Old text, edited"`, "Changed the description of GJ-2."},
		{"move to a picked column", "GJ-2", func(h *harness) { h.keys("m", "4") }, "move GJ-2 review", "Moved GJ-2 to Review."},
		{"move left", "GJ-2", func(h *harness) { h.keys("[") }, "move GJ-2 backlog", "Moved GJ-2 to Backlog."},
		{"move right", "GJ-3", func(h *harness) { h.keys("]") }, "move GJ-3 review", "Moved GJ-3 to Review."},
		{"claim by moving right", "GJ-2", func(h *harness) { h.keys("]") }, "claim GJ-2", "You claimed GJ-2. Needed attention: tests fail"},
		{"claim by picking", "GJ-4", func(h *harness) { h.keys("m", "3") }, "claim GJ-4", "You claimed GJ-4."},
		{"comment", "GJ-2", func(h *harness) { h.keys("c"); h.enter("Looks good") }, `comment GJ-2 "Looks good" false`, "Commented on GJ-2."},
		{"comment in the editor", "GJ-2", func(h *harness) { h.keys("c"); h.typed("Hello"); h.keys("ctrl+o") }, `comment GJ-2 "Hello, edited" false`, "Commented on GJ-2."},
		{"assign", "GJ-2", func(h *harness) { h.keys("a"); h.enter("bob") }, `ticket GJ-2; edit GJ-2 @0 assignee="bob"`, "GJ-2 is assigned to bob now."},
		{"unassign", "GJ-2", func(h *harness) { h.keys("a"); h.enter("") }, `ticket GJ-2; edit GJ-2 @0 assignee=""`, "GJ-2 is assigned to nobody now."},
		{"priority", "GJ-2", func(h *harness) { h.keys("p", "1") }, `edit GJ-2 @0 priority="urgent"`, "The priority of GJ-2 is urgent now."},
		{"close with a reason", "GJ-2", func(h *harness) { h.keys("x"); h.enter("duplicate") }, `close GJ-2 "duplicate"`, "Closed GJ-2."},
		{"close without a reason", "GJ-2", func(h *harness) { h.keys("x", "enter") }, `close GJ-2 ""`, "Closed GJ-2."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, oneInEach())
			h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Title: "Old", Description: "Old text", Assignee: "alice", Column: "ready", Revision: 3}
			h.m.editor = func(text string, done func(string, error) tea.Msg) tea.Cmd {
				return func() tea.Msg { return done(text+", edited\n", nil) }
			}
			h.choose(tc.id)
			tc.do(h)
			h.wantRequests(tc.requests)
			h.want(tc.shown)
			if h.m.busy || h.m.prompt != nil {
				t.Errorf("busy %v, prompt %+v after the action", h.m.busy, h.m.prompt)
			}
			h.fire()
			if !strings.Contains(h.requests(), "tickets ") {
				t.Error("the board is not read again after the change")
			}
		})
	}
}

func TestAMoveIsShownAtOnceAndPutBackWhenItIsRefused(t *testing.T) {
	since := testNow.Add(-2 * time.Minute)
	for _, tc := range []struct {
		name, id, from, key string
		shownIn             string
		err                 error
		want                string
	}{
		{"claimed by somebody else", "GJ-2", "ready", "]", "in_progress", refusal(contract.AlreadyClaimed, client.Details{Holder: "claude@feat-login", Since: since}), "Claimed by claude@feat-login 2 min ago."},
		{"blocked", "GJ-2", "ready", "]", "in_progress", refusal(contract.Blocked, client.Details{Blockers: []int64{4, 5}, Reason: "GJ-2 waits for GJ-4, GJ-5"}), "Blocked: GJ-2 waits for GJ-4, GJ-5."},
		{"not allowed", "GJ-3", "in_progress", "]", "review", refusal(contract.Forbidden, client.Details{}), "Forbidden."},
		{"no answer", "GJ-3", "in_progress", "]", "review", &client.Error{Code: contract.OutcomeUnknown, Message: "outcome unknown"}, "may or may not have been made."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := oneInEach()
			api.tickets = append(api.tickets, listed("GJ-8", tc.from))
			h := newHarness(t, api)
			h.api.fail["claim"], h.api.fail["move"] = tc.err, tc.err
			h.choose(tc.id)
			sending := h.m.handle(press(tc.key))
			h.wantColumn(tc.id, tc.shownIn)
			h.wantAt(tc.id)
			h.want("Saving…")
			h.run(sending)
			h.wantColumn(tc.id, tc.from)
			h.wantAt(tc.id)
			h.want(tc.want)
			if at, _ := h.m.find(tc.id); at.row != 0 {
				t.Errorf("%s is put back at row %d, want 0", tc.id, at.row)
			}
			h.fire()
			if got := h.requests(); !strings.Contains(got, "tickets ") || !strings.Contains(got, tc.from) || !strings.Contains(got, tc.shownIn) {
				t.Errorf("after the refusal the board reads %q, want both columns", got)
			}
			h.want(tc.want)
			h.keys("down")
			h.wantNot(tc.want)
		})
	}
}

func TestTheActualHolderIsShownAfterALostClaim(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["claim"] = refusal(contract.AlreadyClaimed, client.Details{Holder: "claude@x", Since: testNow})
	h.choose("GJ-2")
	h.api.tickets[1].Column, h.api.tickets[1].Holder = "in_progress", &client.Person{Name: "claude@x", Kind: "agent"}
	h.keys("]")
	h.want("Claimed by claude@x just now.")
	h.fire()
	h.wantColumn("GJ-2", "in_progress")
	h.want("held by claude@x (agent)")
}

func TestAMovedTicketIsPlacedByItsPriority(t *testing.T) {
	api := oneInEach()
	low, high := listed("GJ-6", "review"), listed("GJ-7", "review")
	low.Priority, high.Priority = "low", "high"
	api.tickets = []client.ListedTicket{listed("GJ-3", "in_progress"), high, listed("GJ-4", "review"), low}
	h := newHarness(t, api)
	h.choose("GJ-3")
	h.m.handle(press("]"))
	var order []string
	for _, r := range h.m.groups[3].rows {
		order = append(order, r.id)
	}
	if want := []string{"GJ-7", "GJ-4", "GJ-3", "GJ-6"}; !slices.Equal(order, want) {
		t.Errorf("Review holds %v, want %v", order, want)
	}
}

func TestAMoveIntoFoldedDoneLeavesTheBoard(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["move"] = refusal(contract.Forbidden, client.Details{})
	h.choose("GJ-4")
	sending := h.m.handle(press("]"))
	if _, found := h.m.find("GJ-4"); found {
		t.Error("the ticket is still shown while Done is folded")
	}
	h.run(sending)
	h.wantColumn("GJ-4", "review")
}

func TestMovesThatGoNowhere(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.keys("right", "right", "right", "right", "enter")
	h.choose("GJ-1")
	h.keys("[")
	h.want("GJ-1 cannot go further: it is in Backlog.")
	h.choose("GJ-5")
	h.keys("]")
	h.want("GJ-5 cannot go further: it is in Done.")
	h.keys("m")
	h.want("Move GJ-5 to", "[1] Backlog", "[4] Review", "[esc] cancel")
	h.wantNot("[5]")
	h.keys("5", "esc")
	h.wantRequests("")
	h.wantNot("Move GJ-5 to")
	h.m.cursor = position{row: onHeading}
	h.keys("]")
	h.want("Choose a ticket first.")
}

func TestShortcutsActOnTheOpenTicket(t *testing.T) {
	h := newHarness(t, withTicket("GJ-1"))
	h.open("GJ-1")
	h.requests()
	h.keys("/")
	if h.m.prompt != nil {
		t.Error("/ asks for a filter in the detail pane")
	}
	h.keys("]")
	h.wantRequests("move GJ-1 ready")
	h.want("Column: Ready", "Moved GJ-1 to Ready.")
	h.keys("c")
	h.enter("Done")
	h.wantRequests(`comment GJ-1 "Done" false`)
	h.fire()
	if got := h.requests(); !strings.Contains(got, "ticket GJ-1; history GJ-1") {
		t.Errorf("requests = %q, want the open ticket read again", got)
	}
	h.m.detail = nil
	h.m.openDetail("GJ-77")
	h.keys("]")
	h.want("GJ-77 is not loaded yet.")
}

func TestActionsAreBlockedWhileReadOnlyOrBusy(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.choose("GJ-2")
	sending := h.m.handle(press("p"))
	h.run(sending)
	sending = h.m.handle(press("2"))
	h.keys("]")
	h.want("Wait until the last action is finished.")
	h.wantRequests("")
	h.run(sending)
	h.keys("c")
	h.typed("Half a comment")
	h.drop(lost)
	h.wantWritable(false)
	h.requests()
	h.keys("enter")
	h.want("Not saved", "Changes are disabled until JobBoard is reachable again.")
	h.keys("e")
	h.want("Comment on GJ-2", "Half a comment")
	h.keys("esc")
	for _, name := range []string{"n", "e", "m", "[", "]", "c", "a", "p", "x", "/"} {
		h.keys("down")
		h.keys(name)
		h.want("Changes are disabled until JobBoard is reachable again.")
	}
	h.wantRequests("")
}

func TestAPossibleSecretAsksFirst(t *testing.T) {
	for _, tc := range []struct{ key, request string }{
		{"c", `comment GJ-2 "ghp_x" `},
		{"n", `create GJ "ghp_x" `},
	} {
		h := newHarness(t, oneInEach())
		h.api.fail["comment"], h.api.fail["create"] = secret(), secret()
		h.choose("GJ-2")
		h.keys(tc.key)
		h.enter("ghp_x")
		h.want("Possible secret", "Not saved: it looks like a GitHub token.", "[y] save it anyway", "[e] change your text", "[esc] drop your text")
		h.keys("enter")
		h.wantRequests(tc.request + "false")
		h.keys("e")
		h.want("> ghp_x")
		h.keys("enter")
		h.wantRequests(tc.request + "false")
		delete(h.api.fail, "comment")
		delete(h.api.fail, "create")
		h.keys("y")
		h.wantRequests(tc.request + "true")
		h.wantNot("Possible secret")
	}
}

func TestAConfirmedSecretDoesNotCoverOtherText(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["comment"] = secret()
	h.choose("GJ-2")
	h.keys("c")
	h.enter("ghp_x")
	h.api.fail["comment"] = refusal(contract.Forbidden, client.Details{})
	h.keys("y")
	h.want("Not saved", "Forbidden.")
	h.requests()
	h.keys("e")
	h.enter("ghp_y")
	h.wantRequests(`comment GJ-2 "ghp_y" false`)
	h.api.fail["comment"] = secret()
	h.keys("y")
	h.api.fail["comment"] = refusal(contract.Forbidden, client.Details{})
	h.keys("y")
	h.requests()
	h.m.editor = func(text string, done func(string, error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done(text, nil) }
	}
	h.keys("e", "ctrl+u")
	h.typed("ghp_z")
	h.keys("ctrl+o")
	h.wantRequests(`comment GJ-2 "ghp_z" false`)
}

func TestARevisionConflictAsksWhatToDo(t *testing.T) {
	conflict := refusal(contract.Conflict, client.Details{Field: "revision", Revision: 4})
	started := func(t *testing.T, savedTitle string) *harness {
		h := newHarness(t, oneInEach())
		h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Title: "Old", Revision: 3}
		h.choose("GJ-2")
		h.keys("e", "t")
		h.api.fail["edit"] = conflict
		h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Title: savedTitle, Revision: 4, UpdatedBy: "alice", UpdatedAt: testNow.Add(-3 * time.Hour)}
		h.enter("Mine")
		h.wantRequests(`ticket GJ-2; edit GJ-2 @3 title="Mine"; ticket GJ-2`)
		delete(h.api.fail, "edit")
		return h
	}
	t.Run("overwrite", func(t *testing.T) {
		h := started(t, "Theirs")
		h.want("GJ-2 changed while you were editing", "Last change 3 h ago by alice. Nothing was saved. The title is now:", "Theirs", "[y] replace it with yours")
		h.keys("y")
		h.wantRequests(`edit GJ-2 @4 title="Mine"`)
		h.want("Changed the title of GJ-2.")
	})
	t.Run("change the text first", func(t *testing.T) {
		h := started(t, "Theirs")
		h.keys("e")
		h.enter("Both")
		h.wantRequests(`edit GJ-2 @4 title="Both"`)
	})
	t.Run("drop", func(t *testing.T) {
		h := started(t, "Theirs")
		h.keys("esc")
		h.wantRequests("")
		if h.m.prompt != nil {
			t.Error("the dialog is still open")
		}
	})
	t.Run("another field changed", func(t *testing.T) {
		started(t, "Old").want("Nobody changed the title. Nothing was saved.", "[y] save yours")
	})
	t.Run("the same text is already saved", func(t *testing.T) {
		h := started(t, "Mine")
		h.want("Somebody else already saved the same title.")
		if h.m.prompt != nil {
			t.Error("a dialog is open")
		}
	})
}

func TestTheConflictOfALongDescriptionFitsTheScreen(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Description: "Old\r\ntext", Revision: 3}
	h.m.editor = func(text string, done func(string, error) tea.Msg) tea.Cmd {
		if text != "Old\ntext" {
			t.Errorf("the editor gets %q", text)
		}
		return func() tea.Msg { return done("\ufeffMine\r\ntoo\r\n", nil) }
	}
	h.choose("GJ-2")
	h.keys("e")
	h.api.fail["edit"] = refusal(contract.Conflict, client.Details{Field: "revision"})
	h.keys("d")
	h.wantRequests(`ticket GJ-2; edit GJ-2 @3 description="Mine\ntoo"; ticket GJ-2`)
	h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Description: strings.Repeat("\x1b[31mline\n", 60), Revision: 5}
	h.keys("y")
	h.want("  line", "more lines", "[y] replace it with yours", "[esc] drop your text")
	if lines := strings.Count(shown(h.m), "\n"); lines != h.m.height {
		t.Errorf("the screen has %d lines, want %d", lines, h.m.height)
	}
}

func TestUnchangedAndCancelledTextsSaveNothing(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.details["GJ-2"] = client.Ticket{ID: "GJ-2", Title: "Old", Assignee: "alice"}
	h.m.editor = func(text string, done func(string, error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done(text+"\n", nil) }
	}
	h.choose("GJ-2")
	for _, keys := range [][]string{{"e", "t", "enter"}, {"e", "d"}, {"a", "enter"}, {"n", "enter"}, {"c", "enter"}, {"c", "ctrl+o"}} {
		h.keys(keys...)
		h.want("Nothing changed.")
	}
	h.keys("x", "esc", "n", "q", "esc", "e", "esc")
	if got := h.requests(); strings.Trim(strings.ReplaceAll(got, "ticket GJ-2", ""), "; ") != "" {
		t.Errorf("requests = %q, want no writes", got)
	}
}

func TestAFailedEditorKeepsTheText(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.m.editor = func(_ string, done func(string, error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done("", errors.New("exit status 1")) }
	}
	h.choose("GJ-2")
	h.keys("e", "d")
	h.want("The editor (EDITOR) did not finish: exit status 1.")
	h.requests()
	h.keys("c")
	h.typed("Typed")
	h.keys("ctrl+o")
	h.want("Not saved", "did not finish")
	h.keys("y")
	h.wantRequests(`comment GJ-2 "Typed" false`)
	h.m.editor = func(_ string, done func(string, error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done("\xff", nil) }
	}
	h.keys("c", "ctrl+o")
	h.want("The text is not valid UTF-8.")
	h.wantRequests("")
}

func TestATicketThatCannotBeReadIsNotEdited(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["ticket"] = refusal(contract.NotFound, client.Details{})
	h.choose("GJ-2")
	h.keys("a")
	h.want("Not_found.")
	h.wantWritable(true)
	h.api.fail["ticket"] = answered(http.StatusUnauthorized, contract.IdentityNotResolved)
	h.keys("a")
	h.want("You are no longer signed in")
	h.wantWritable(false)
}

func TestAnEndedSessionStopsWriting(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.api.fail["move"] = answered(http.StatusForbidden, contract.AccountDisabled)
	h.choose("GJ-1")
	h.keys("]")
	h.wantColumn("GJ-1", "backlog")
	h.want("Your account is disabled.")
	h.wantWritable(false)
}

func TestTheFilter(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.requests()
	h.keys("/")
	h.want("Filter by words", "[enter] apply")
	h.enter(" login ")
	h.want("GJ Giraffe  Home  live  filter: login")
	h.wantRequests(`tickets backlog,ready,in_progress,review "login"`)
	h.event("ticket", `{"id":"GJ-2","title":"New"}`)
	h.fire()
	h.wantRequests(`tickets ready "login"`)
	h.event("comment", `{"id":7,"ticket":"GJ-2"}`)
	h.fire()
	h.wantRequests(`tickets backlog,ready,in_progress,review "login"`)
	h.keys("/")
	h.want("> login")
	h.api.fail["filter"] = refusal(contract.InvalidInput, client.Details{Field: "q", Reason: "must hold at least one letter or digit"})
	h.enter("--")
	h.want("The filter is not used: it must hold at least one letter or digit.")
	h.wantNot("filter: --")
	h.wantWritable(true)
	h.wantRequests(`tickets backlog,ready,in_progress,review "--"; board; tickets backlog,ready,in_progress,review`)
}

func TestAFilterRefusedOnReconnectKeepsTheBoardReadOnlyUntilItIsRead(t *testing.T) {
	h := newHarness(t, oneInEach())
	h.keys("/")
	h.drop(lost)
	h.enter("--")
	h.api.fail["filter"] = refusal(contract.InvalidInput, client.Details{Field: "q", Reason: "must hold at least one letter or digit"})
	h.m.connect()
	h.m.live.stream = &fakeStream{}
	h.m.markAll()
	again := h.m.handle(h.m.load()())
	h.wantWritable(false)
	h.run(again)
	h.wantWritable(true)
	h.want("The filter is not used")
}

func TestAnActionThatNeedsAStepUpShowsTheLink(t *testing.T) {
	asked := refusal(contract.StepUpRequired, client.Details{StepUpID: "su1", URL: "http://localhost:1/step-up/su1"})
	for _, tc := range []struct{ status, want string }{
		{client.StepUpRejected, "It was rejected in the browser."},
		{client.StepUpExpired, "The confirmation expired or was already used."},
	} {
		h := newHarness(t, oneInEach())
		h.api.fail["move"], h.api.stepUps = asked, []string{client.StepUpPending, tc.status}
		h.choose("GJ-3")
		h.keys("]")
		h.wantRequests("move GJ-3 review; stepup su1; stepup su1")
		h.wantColumn("GJ-3", "in_progress")
		h.want(tc.want)
	}
	h := newHarness(t, oneInEach())
	h.api.fail["move"], h.api.stepUps = asked, []string{client.StepUpApproved}
	h.choose("GJ-3")
	_, wait := h.m.Update(h.m.handle(press("]"))())
	h.want("Confirm in your browser", "http://localhost:1/step-up/su1", "[esc] cancel")
	delete(h.api.fail, "move")
	h.run(wait)
	h.wantRequests("move GJ-3 review; stepup su1; move GJ-3 review")
	h.wantColumn("GJ-3", "review")
	h = newHarness(t, oneInEach())
	h.api.fail["move"], h.api.stepUps = asked, []string{client.StepUpApproved}
	h.choose("GJ-3")
	_, wait = h.m.Update(h.m.handle(press("]"))())
	h.keys("esc")
	h.want("Cancelled before it was confirmed.")
	h.wantColumn("GJ-3", "in_progress")
	h.run(wait)
	h.wantRequests("move GJ-3 review; stepup su1")
}

func TestQuittingWaitsForTheLastChange(t *testing.T) {
	quits := func(cmd tea.Cmd) bool {
		if cmd == nil {
			return false
		}
		_, ok := cmd().(tea.QuitMsg)
		return ok
	}
	h := newHarness(t, oneInEach())
	h.choose("GJ-3")
	sending := h.m.handle(press("]"))
	if quits(h.m.handle(press("q"))) {
		t.Error("q quits while a change is being saved")
	}
	h.want("Quitting when the last change is saved")
	if !quits(h.m.handle(sending())) {
		t.Error("the program does not quit after the change is saved")
	}
	h = newHarness(t, oneInEach())
	h.api.fail["move"] = refusal(contract.Forbidden, client.Details{})
	h.choose("GJ-3")
	sending = h.m.handle(press("]"))
	h.keys("q")
	h.run(sending)
	h.want("Forbidden.")
	if h.m.quitting {
		t.Error("a refused change still quits")
	}
	h.keys("c", "q")
	h.want("> q")
	if !quits(h.m.handle(press("ctrl+c"))) {
		t.Error("ctrl+c does not quit from a prompt")
	}
}

func TestSinceText(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second: "just now", 59 * time.Second: "just now", 2 * time.Minute: "2 min ago", 90 * time.Minute: "1 h ago", 50 * time.Hour: "2 days ago",
	} {
		if got := sinceText(d); got != want {
			t.Errorf("sinceText(%v) = %q, want %q", d, got, want)
		}
	}
}

func TestRetriesAndStepUpsReachTheInstance(t *testing.T) {
	var keys, stepUps []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(`{"data":{"id":"su1","status":"approved"}}`))
			return
		}
		keys = append(keys, r.Header.Get(client.HeaderIdempotencyKey))
		stepUps = append(stepUps, r.Header.Get(client.HeaderStepUp))
		switch len(keys) {
		case 1:
			w.WriteHeader(http.StatusBadGateway)
		case 2:
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"step_up_required","message":"confirm","details":{"step_up_id":"su1","url":"http://localhost/step-up/su1"}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{"id":1}}`))
		}
	}))
	defer server.Close()
	c, err := client.New(client.Options{Address: server.URL, SingleAttempt: true})
	if err != nil {
		t.Fatal(err)
	}
	h := newHarness(t, oneInEach())
	h.choose("GJ-2")
	h.m.api = Connected(c)
	h.keys("c")
	h.enter("Once")
	h.want("Perhaps not saved", "[y] try again, which does not do it twice")
	h.keys("y")
	h.want("Commented on GJ-2.")
	if len(keys) != 3 || keys[0] == "" || keys[0] != keys[1] {
		t.Errorf("request keys = %q, want the retry to repeat the first", keys)
	}
	if !slices.Equal(stepUps, []string{"", "", "su1"}) {
		t.Errorf("step-up headers = %q", stepUps)
	}
}

func TestTheRequestKeyLastsUntilTheRequestChanges(t *testing.T) {
	var keys []string
	status, answer := http.StatusBadGateway, ""
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys = append(keys, r.Header.Get(client.HeaderIdempotencyKey))
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	}))
	defer server.Close()
	connected := func(address string) API {
		c, err := client.New(client.Options{Address: address, SingleAttempt: true})
		if err != nil {
			t.Fatal(err)
		}
		return Connected(c)
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	reachable, unreachable := connected(server.URL), connected(closed.URL)

	h := newHarness(t, oneInEach())
	h.choose("GJ-2")
	h.m.api = reachable
	h.keys("c")
	h.enter("One")
	h.want("Perhaps not saved")
	h.m.live.conn = offline
	h.keys("y")
	h.want("Perhaps not saved", "Changes are disabled until JobBoard is reachable again.")
	h.m.live.conn, h.m.api = online, unreachable
	h.keys("y")
	h.want("Perhaps not saved", "Cannot reach the instance")
	h.m.api = reachable
	h.keys("y", "e", "enter")
	if len(keys) != 3 || keys[0] == "" || keys[1] != keys[0] || keys[2] != keys[0] {
		t.Fatalf("request keys = %q, want the same one each time", keys)
	}

	h.m.editor = func(text string, done func(string, error) tea.Msg) tea.Cmd {
		return func() tea.Msg { return done(text, nil) }
	}
	h.keys("e", "ctrl+u")
	h.typed("Two")
	h.keys("ctrl+o")
	if len(keys) != 4 || keys[3] == keys[0] {
		t.Errorf("request keys = %q, want a new one for a new text", keys)
	}
	status, answer = http.StatusUnprocessableEntity, `{"error":{"code":"possible_secret","message":"secret","details":{"reason":"it looks like a token"}}}`
	h.keys("y")
	h.want("Possible secret")
	h.keys("y")
	if len(keys) != 6 || keys[4] != keys[3] || keys[5] == keys[4] {
		t.Errorf("request keys = %q, want a new one for the confirmed text", keys)
	}
}

func TestAReplacementAfterARevisionConflictIsANewRequest(t *testing.T) {
	var keys, bodies []string
	saved := `{"data":{"id":"GJ-2","title":"Old","revision":3}}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte(saved))
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
		}
		keys, bodies = append(keys, r.Header.Get(client.HeaderIdempotencyKey)), append(bodies, string(body))
		saved = `{"data":{"id":"GJ-2","title":"Theirs","revision":4}}`
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"conflict","message":"changed","details":{"field":"revision","revision":4}}}`))
	}))
	defer server.Close()
	c, err := client.New(client.Options{Address: server.URL, SingleAttempt: true})
	if err != nil {
		t.Fatal(err)
	}

	h := newHarness(t, oneInEach())
	h.choose("GJ-2")
	h.m.api = Connected(c)
	h.keys("e", "t")
	h.enter("Mine")
	h.want("GJ-2 changed while you were editing", "Theirs", "[y] replace it with yours")
	h.keys("y")
	want := []string{`{"revision":3,"title":"Mine"}`, `{"revision":4,"title":"Mine"}`}
	if !slices.Equal(bodies, want) {
		t.Fatalf("requests = %q, want %q", bodies, want)
	}
	if keys[0] == "" || keys[1] == "" || keys[1] == keys[0] {
		t.Errorf("request keys = %q, want a new one for the new revision", keys)
	}
}
