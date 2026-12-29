package tui

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const openColumns = "tickets backlog,ready,in_progress,review"

func (f *fakeAPI) Epics(_ context.Context, _ string, page client.PageOptions) (client.Page[client.EpicSummary], error) {
	if err := f.request("epics " + page.Cursor); err != nil {
		return client.Page[client.EpicSummary]{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	at := slices.IndexFunc(f.epics, func(e client.EpicSummary) bool { return e.ID == page.Cursor })
	rest := f.epics[at+1:]
	if len(rest) > 2 {
		return client.Page[client.EpicSummary]{Items: slices.Clone(rest[:2]), NextCursor: rest[1].ID}, nil
	}
	return client.Page[client.EpicSummary]{Items: slices.Clone(rest)}, nil
}

func epic(id string, number, finished, total int64) client.EpicSummary {
	return client.EpicSummary{ID: id, Number: number, Title: "Title of " + id, State: "open", Progress: client.EpicProgress{Finished: finished, Total: total}}
}

func inEpics() *fakeAPI {
	api := oneInEach()
	for i, id := range []string{"GJ-E3", "", "GJ-E3", "GJ-E1", "GJ-E3"} {
		api.tickets[i].Epic = id
	}
	login := epic("GJ-E3", 3, 7, 12)
	login.Title = "Login revamp"
	api.epics = []client.EpicSummary{login, epic("GJ-E10", 10, 0, 0), epic("GJ-E2", 2, 0, 3)}
	return api
}

func grouped(t *testing.T, api *fakeAPI) *harness {
	t.Helper()
	h := newHarness(t, api)
	h.requests()
	h.keys("g")
	return h
}

func (h *harness) wantLines(want ...string) {
	h.t.Helper()
	got := strings.Split(shown(h.m), "\n")[1:]
	if got = got[:min(len(want), len(got))]; !slices.Equal(got, want) {
		h.t.Errorf("the board shows\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func TestTheBoardIsGroupedByEpicAndBack(t *testing.T) {
	h := grouped(t, inEpics())
	h.wantRequests("epics ; epics GJ-E10")
	h.wantLines(
		"▾ GJ-E2 Title of GJ-E2  [░░░░░░░░░░] 0/3 0%",
		"▾ GJ-E3 Login revamp  [██████░░░░] 7/12 58%",
		"  GJ-1 -  Title of GJ-1  Backlog  [GJ-E3]",
		"  GJ-3 -  Title of GJ-3  In Progress  [GJ-E3]",
		"▾ GJ-E10 Title of GJ-E10  no tickets",
		"▾ No epic (2)",
		"  GJ-2 -  Title of GJ-2  Ready",
		"  GJ-4 -  Title of GJ-4  Review  [GJ-E1]",
		"",
	)
	h.keys("g")
	h.wantRequests("")
	h.want("▾ Backlog (1)", "▸ Done")
	h.wantNot("Login revamp", "No epic")
}

func TestClosedEpicsAreNotGroupsAndEndTheReading(t *testing.T) {
	api := inEpics()
	closed := epic("GJ-E1", 1, 1, 1)
	closed.State = client.EpicClosed
	api.epics = []client.EpicSummary{api.epics[0], closed, epic("GJ-E4", 4, 1, 1), epic("GJ-E5", 5, 1, 1)}
	h := grouped(t, api)
	h.wantRequests("epics ")
	h.want("GJ-E3 Login revamp", "No epic (2)")
	h.wantNot("Title of GJ-E1")
}

func TestDoneTicketsAreInTheirEpicOnceDoneIsUnfolded(t *testing.T) {
	h := grouped(t, inEpics())
	h.wantNot("GJ-5")
	h.keys("g", "end", "enter", "g")
	h.want("GJ-5 -  Title of GJ-5  Done  [GJ-E3]")
	h.keys("g")
	h.open("GJ-5")
	h.keys("esc", "left", "enter", "home", "enter", "g")
	h.wantNot("GJ-5")
	h.want("GJ-1 ")
}

func TestEpicGroupsFold(t *testing.T) {
	h := grouped(t, inEpics())
	h.requests()
	for _, step := range []struct{ key, at string }{
		{"up", "GJ-E2"}, {"right", "GJ-E3"}, {"down", "GJ-1"}, {"left", "GJ-E3"}, {"enter", "GJ-E3"}, {"down", "GJ-E10"},
		{"right", noEpic}, {"right", noEpic}, {"down", "GJ-2"}, {"end", "GJ-4"}, {"left", noEpic}, {"enter", noEpic}, {"down", noEpic}, {"home", "GJ-E2"},
	} {
		h.keys(step.key)
		if got := h.at(); got != step.at {
			t.Fatalf("after %s the cursor is at %s, want %s", step.key, got, step.at)
		}
	}
	h.want("▸ GJ-E3 Login revamp  [██████░░░░] 7/12 58%", "▸ No epic (2)")
	h.wantNot("GJ-1 ", "GJ-2 ")
	h.keys("g", "g")
	h.want("▸ GJ-E3")
	h.wantRequests("epics ; epics GJ-E10")
}

func TestTheCursorKeepsItsTicketOrGroupWhenTheGroupsChange(t *testing.T) {
	h := newHarness(t, inEpics())
	h.keys("right", "right", "right")
	h.keys("g")
	h.wantAt("GJ-E2")
	h.keys("g")
	h.wantAt("backlog")
	h.choose("GJ-3")
	h.keys("g")
	h.wantAt("GJ-3")
	h.keys("g")
	h.wantAt("GJ-3")
	h.keys("g", "left", "enter", "g")
	h.choose("GJ-1")
	h.keys("g")
	h.wantAt("GJ-E3")
	h.api.epics = append(h.api.epics, epic("GJ-E1", 1, 0, 1))
	h.event("epic", `{"id":"GJ-E1"}`)
	h.fire()
	h.wantAt("GJ-E3")
	h.api.epics = nil
	h.event("epic", `{"id":"GJ-E3"}`)
	h.fire()
	h.wantAt(noEpic)
	h.choose("GJ-1")
	h.api.epics = []client.EpicSummary{epic("GJ-E3", 3, 0, 1)}
	h.event("epic", `{"id":"GJ-E3"}`)
	h.fire()
	h.wantAt("GJ-2")
}

func TestAnOpenTicketIsReachedFromItsEpic(t *testing.T) {
	h := grouped(t, inEpics())
	h.api.details["GJ-3"] = client.Ticket{ID: "GJ-3", Title: "Three", Column: "in_progress"}
	h.open("GJ-3")
	h.want("Three", "Column: In Progress")
	h.keys("g", "esc")
	h.wantAt("GJ-3")
	h.want("GJ-E3 Login revamp")
}

func TestChangesReadTheProgressAgain(t *testing.T) {
	const epics = "epics ; epics GJ-E10"
	for _, tc := range []struct{ name, entity, change, want string }{
		{"epic", "epic", `{"id":"GJ-E3","title":"New"}`, epics},
		{"move", "ticket", `{"id":"GJ-2","column":"in_progress"}`, epics + "; tickets ready,in_progress"},
		{"done", "ticket", `{"id":"GJ-4","column":"done"}`, epics + "; " + openColumns},
		{"closed", "ticket", `{"id":"GJ-4","closed":true}`, epics + "; " + openColumns},
		{"joins an epic", "ticket", `{"id":"GJ-2","epic":"GJ-E3"}`, epics + "; " + openColumns},
		{"new ticket", "ticket", `{"id":"GJ-9","column":"ready","epic":"GJ-E3"}`, epics + "; " + openColumns},
		{"pull request", "pull_request", `{"state":"merged"}`, openColumns},
		{"title", "ticket", `{"id":"GJ-2","title":"New"}`, "tickets ready"},
		{"board", "board", `{"name":"New"}`, "board; " + epics + "; " + openColumns},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := grouped(t, inEpics())
			h.requests()
			h.event(tc.entity, tc.change)
			h.fire()
			h.wantRequests(tc.want)
			h.wantWritable(true)
		})
	}
}

func TestALiveChangeMovesATicketToItsNewEpic(t *testing.T) {
	h := grouped(t, inEpics())
	h.choose("GJ-2")
	h.api.tickets[1].Epic = "GJ-E3"
	h.api.epics[0].Progress.Total = 13
	h.event("ticket", `{"id":"GJ-2","epic":"GJ-E3"}`)
	h.fire()
	h.want("[█████░░░░░] 7/13 53%", "No epic (1)", "Title of GJ-2  Ready  [GJ-E3]")
	h.wantAt("GJ-2")
}

func TestEpicsAreShownOnceTheyAreRead(t *testing.T) {
	h := newHarness(t, inEpics())
	h.keys("down")
	reading := h.m.handle(press("g"))
	h.wantLines("▾ Epics (loading…)", "› GJ-1 -  Title of GJ-1  Backlog  [GJ-E3]")
	h.wantAt("GJ-1")
	h.run(reading)
	h.want("▾ GJ-E3")
	h.wantNot("loading")
	h.wantAt("GJ-1")

	h = newHarness(t, inEpics())
	h.drop(lost)
	h.requests()
	h.keys("g")
	h.wantRequests("")
	h.want("Epics (loading…)", "Connection lost")
	h.fire()
	h.want("▾ GJ-E3")
	h.wantWritable(true)
}

func TestARefusalOfTheEpicsStopsLikeOneOfTheBoard(t *testing.T) {
	h := newHarness(t, inEpics())
	h.api.fail["epics"] = answered(404, contract.NotFound)
	h.keys("g")
	h.want("Board GJ is no longer available to you.")
	h.wantWritable(false)
}

func TestALongEpicTitleLeavesRoomForItsProgress(t *testing.T) {
	api := inEpics()
	api.epics[0].Title = strings.Repeat("Login ", 30) + hostile
	h := grouped(t, api)
	h.m.width = 50
	h.want("▾ GJ-E3 Login Login Login …  [██████░░░░] 7/12 58%")
	h.m.width = 400
	h.want("AB C\ufffd31m  [██████░░░░] 7/12 58%")
	h.wantNot("owned")
	h.m.width = 10
	h.want("  [██████░")
}

func TestAMoveWhileGroupedByEpicStaysInItsEpic(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		read string
		then string
	}{
		{"accepted", nil, "review", "Title of GJ-3  Review  [GJ-E3]"},
		{"refused", refusal(contract.Forbidden, client.Details{}), "in_progress,review", "Title of GJ-3  In Progress  [GJ-E3]"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := grouped(t, inEpics())
			if tc.err != nil {
				h.api.fail["move"] = tc.err
			}
			h.choose("GJ-3")
			sending := h.m.handle(press("]"))
			h.want("Title of GJ-3  Review  [GJ-E3]")
			h.wantAt("GJ-3")
			h.run(sending)
			h.want(tc.then)
			h.wantAt("GJ-3")
			h.fire()
			h.wantRequests("move GJ-3 review; epics ; epics GJ-E10; tickets " + tc.read)
			h.want(tc.then)
			h.wantAt("GJ-3")
		})
	}
}

func TestAMoveOutOfDoneReadsTheProgressAgain(t *testing.T) {
	h := newHarness(t, inEpics())
	h.keys("end", "enter", "g")
	h.choose("GJ-5")
	h.keys("[")
	h.api.epics[0].Progress.Finished = 6
	h.fire()
	h.want("Title of GJ-5  Review  [GJ-E3]", "[█████░░░░░] 6/12 50%")
	h.wantAt("GJ-5")
}

func TestAMoveIntoFoldedDoneKeepsTheCursorInTheEpic(t *testing.T) {
	h := grouped(t, inEpics())
	h.choose("GJ-3")
	h.keys("m", "5")
	h.wantNot("Title of GJ-3")
	h.wantAt("GJ-1")
}

func TestActionsAndTheFilterWorkWhileGroupedByEpic(t *testing.T) {
	h := grouped(t, inEpics())
	h.keys("]")
	h.want("Choose a ticket first.")
	h.requests()
	h.keys("/", "g")
	h.want("> g", "GJ-E3 Login revamp")
	h.keys("enter")
	h.wantRequests(`tickets backlog,ready,in_progress,review "g"`)
	h.want("filter: g", "GJ-E3 Login revamp")
	h.event("comment", `{"id":7,"ticket":"GJ-2"}`)
	h.fire()
	h.wantRequests(`tickets backlog,ready,in_progress,review "g"`)
}

func TestAFilterRefusedOnReconnectWhileGroupedByEpic(t *testing.T) {
	h := grouped(t, inEpics())
	h.keys("/")
	h.enter("login")
	h.api.fail["filter"] = refusal(contract.InvalidInput, client.Details{Field: "q", Reason: "must hold at least one letter or digit"})
	h.drop(lost)
	h.api.epics[0].Progress.Finished = 6
	h.requests()
	h.m.connect()
	h.m.live.stream = &fakeStream{}
	h.m.markAll()
	again := h.m.handle(h.m.load()())
	h.wantWritable(false)
	h.want("7/12 58%")
	h.run(again)
	const epics = "board; epics ; epics GJ-E10; "
	h.wantRequests(epics + openColumns + ` "login"; ` + epics + openColumns)
	h.wantWritable(true)
	h.want("The filter is not used", "[█████░░░░░] 6/12 50%", "GJ-1 ")
}
