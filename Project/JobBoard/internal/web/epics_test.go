package web

import (
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

var (
	laneTag     = regexp.MustCompile(`<details class="lane" data-lane="([^"]+)" open>`)
	epicLink    = regexp.MustCompile(`href="/epics/([^"]+)"`)
	cellOrCard  = regexp.MustCompile(`id="column-([^"]+)"|data-card="([^"]+)"`)
	statusShown = regexp.MustCompile(`<p role="status">([^<]*)</p>`)
)

func allMatches(pattern *regexp.Regexp, html string) []string {
	var out []string
	for _, m := range pattern.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

func cardsByCell(html string) map[string][]string {
	out := map[string][]string{}
	cell := ""
	for _, m := range cellOrCard.FindAllStringSubmatch(html, -1) {
		if m[1] != "" {
			cell = m[1]
			continue
		}
		out[cell] = append(out[cell], m[2])
	}
	return out
}

func (f *fixture) addEpic(number int, title string) string {
	f.t.Helper()
	f.exec(`INSERT INTO epic (id, board_id, number, title, colour, created_at, updated_at) VALUES (?, 1, ?, ?, 'teal', 1, ?)`, number+10, number, title, number)
	f.exec(`UPDATE board SET next_epic_number = max(next_epic_number, ?) WHERE id = 1`, number+1)
	return ticket.EpicRef("GJ", int64(number))
}

func (f *fixture) joinEpic(epicNumber int, tickets ...int) {
	f.t.Helper()
	for _, number := range tickets {
		f.exec(`UPDATE ticket SET epic_id = ? WHERE number = ?`, epicNumber+10, number)
	}
}

func (f *fixture) epicOf(number int) string {
	f.t.Helper()
	return f.text(`SELECT COALESCE((SELECT 'E' || e.number FROM epic e WHERE e.id = t.epic_id), '') FROM ticket t WHERE t.number = ?`, number)
}

func (f *fixture) lanesBoard() {
	f.t.Helper()
	f.addEpic(1, "Login")
	f.addEpic(2, "Empty")
	f.addEpic(3, "Shipped")
	f.addTicket(1, "One", ticket.Ready, "a0")
	f.addTicket(2, "Two", ticket.Done, "a0")
	f.addTicket(3, "Closed", ticket.Ready, "a1")
	f.addTicket(4, "Free", ticket.Ready, "a2")
	f.addTicket(5, "Reopened", ticket.Review, "a0")
	f.joinEpic(1, 1, 2, 3)
	f.joinEpic(3, 5)
	f.exec(`UPDATE ticket SET closed = 1, closed_at = 1 WHERE number = 3`)
	f.exec(`UPDATE epic SET state = 'closed', closed_at = 1 WHERE number = 3`)
}

func TestBoardGroupedByEpic(t *testing.T) {
	f := newFixture(t)
	f.lanesBoard()
	got := f.get("/boards/gj?group=epic")
	if got.status != http.StatusOK {
		t.Fatalf("status %d body %s", got.status, got.body)
	}
	if lanes := allMatches(laneTag, got.body); !slices.Equal(lanes, []string{"GJ-E1", "GJ-E2", "none"}) {
		t.Errorf("lanes = %v", lanes)
	}
	want := map[string][]string{"GJ-E1-ready": {"GJ-1"}, "none-backlog": {"GJ-42"}, "none-ready": {"GJ-4"}, "none-review": {"GJ-5"}}
	if cells := cardsByCell(got.body); fmt.Sprint(cells) != fmt.Sprint(want) {
		t.Errorf("cards = %v, want %v", cells, want)
	}
	for _, want := range []string{
		`data-live-src="/boards/GJ/lanes" data-live-on="epic board"`,
		`data-live-src="/boards/GJ/lanes/progress" data-live-on="ticket claim"`,
		`<h2 id="heading-in_progress"><span class="key key-in_progress"></span>In Progress</h2>`,
		`<div id="lane-head-GJ-E1" class="lane-head epic epic-teal">`,
		`<h3 id="lane-title-none">No epic</h3>`,
		`data-live-src="/boards/GJ/columns/ready?lane=GJ-E1&amp;show=50"`,
		`data-live-src="/boards/GJ/columns/done?lane=none"`,
		`aria-labelledby="lane-title-GJ-E1 heading-ready"`,
		`2 / 3 done · 66 %`, `aria-label="Done or closed: 2, Ready: 1"`,
		`hx-get="/boards/GJ/lanes?done=1"`, `data-move-lane`, `hx-post="/boards/GJ/tickets"`,
	} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
	flat := f.get("/boards/GJ")
	if !strings.Contains(flat.body, `href="/boards/GJ?group=epic"`) || !strings.Contains(flat.body, `href="/boards/GJ/epics"`) || strings.Contains(flat.body, "data-move-lane") || strings.Contains(flat.body, `id="lanes"`) {
		t.Errorf("flat board:\n%s", flat.body)
	}
}

func TestLaneFragments(t *testing.T) {
	f := newFixture(t)
	f.lanesBoard()
	open := f.get("/boards/GJ/lanes?done=1")
	if cells := cardsByCell(open.body); fmt.Sprint(cells["GJ-E1-done"]) != "[GJ-2]" || !strings.Contains(open.body, `data-live-src="/boards/GJ/lanes?done=1"`) || !strings.Contains(open.body, `aria-expanded="true" hx-get="/boards/GJ/lanes"`) {
		t.Errorf("Done opened:\n%s", open.body)
	}
	for query, want := range map[string]string{
		"ready?lane=GJ-E1&show=50": "map[GJ-E1-ready:[GJ-1]]",
		"ready?lane=none&show=50":  "map[none-ready:[GJ-4]]",
		"done?lane=GJ-E1":          "map[]",
		"ready?show=50":            "map[ready:[GJ-1 GJ-4]]",
	} {
		if got := fmt.Sprint(cardsByCell(f.get("/boards/GJ/columns/" + query).body)); got != want {
			t.Errorf("%s: %s, want %s", query, got, want)
		}
	}
	progress := f.get("/boards/GJ/lanes/progress").body
	if strings.Count(progress, `hx-swap-oob="true"`) != 2 || !strings.Contains(progress, `id="lane-progress"`) || !strings.Contains(progress, "2 / 3 done") || !strings.Contains(progress, "No tickets") {
		t.Errorf("progress:\n%s", progress)
	}
	for _, path := range []string{"/boards/SEC?group=epic", "/boards/SEC/lanes", "/boards/SEC/lanes/progress", "/boards/SEC/epics", "/boards/SEC/epics/list", "/epics/SEC-E1", "/epics/SEC-E1/overview", "/epics/SEC-E1/tickets", "/epics/GJ-E99"} {
		if got := f.get(path); got.status != http.StatusNotFound {
			t.Errorf("%s: status %d", path, got.status)
		}
	}
}

func TestDragIntoAnotherLaneSetsTheEpic(t *testing.T) {
	f := newFixture(t)
	f.lanesBoard()
	for i, c := range []struct {
		form         url.Values
		epic, column string
	}{
		{url.Values{"epic": {"GJ-E1"}}, "E1", "backlog"},
		{url.Values{"epic": {"GJ-E2"}, "to": {"ready"}, "before": {"GJ-1"}}, "E2", "ready"},
		{url.Values{"to": {"review"}}, "E2", "review"},
		{url.Values{"epic": {"none"}, "to": {"in_progress"}}, "", "in_progress"},
	} {
		for _, attempt := range []string{"first", "retry"} {
			got := f.post("/tickets/GJ-42/move", c.form, fmt.Sprint("lane", i))
			if got.status != http.StatusOK || !slices.Equal(shownCards(got.body), []string{"GJ-42 " + c.column}) {
				t.Fatalf("%v %s: status %d body %s", c.form, attempt, got.status, got.body)
			}
		}
		if got := f.epicOf(42); got != c.epic {
			t.Errorf("%v: epic %q, want %q", c.form, got, c.epic)
		}
	}
	f.wantPlace(42, ticket.InProgress, "alice")
	if n := f.text(`SELECT count(*) FROM activity WHERE field = 'epic'`); n != "3" {
		t.Errorf("%s epic changes in history, want 3", n)
	}
}

func TestDragIntoAnotherLaneRefusals(t *testing.T) {
	f := newFixture(t)
	f.lanesBoard()
	f.claimFor(4, 2, 0)
	closed := f.post("/tickets/GJ-4/move", url.Values{"epic": {"GJ-E3"}, "to": {"backlog"}}, "k1")
	if closed.status != http.StatusConflict || !strings.Contains(closed.body, "GJ-E3 is closed") {
		t.Errorf("closed epic: status %d body %s", closed.status, closed.body)
	}
	f.wantPlace(4, ticket.Ready, "bob")
	half := f.post("/tickets/GJ-4/move", url.Values{"epic": {"GJ-E1"}, "to": {"in_progress"}}, "k2")
	if want := "GJ-4 is now in GJ-E1, but its place on the board did not change: Claimed by bob just now."; half.status != http.StatusConflict || strings.TrimSpace(half.body) != want {
		t.Errorf("refused move: status %d body %s", half.status, half.body)
	}
	if got := f.epicOf(4); got != "E1" {
		t.Errorf("epic %q", got)
	}
	f.wantPlace(4, ticket.Ready, "bob")
	if got := f.post("/tickets/GJ-4/move", url.Values{"epic": {"SEC-E1"}}, "k3"); got.status != http.StatusBadRequest {
		t.Errorf("epic of another board: status %d", got.status)
	}
}

func TestEpicProgress(t *testing.T) {
	v := epicView{Summary: epic.Summary{State: epic.Open, Progress: epic.Progress{Backlog: 1, Ready: 2, InProgress: 1, Review: 1, Done: 4, Closed: 3, Total: 12}}}
	if got := v.ProgressText(); got != "7 / 12 done · 58 %" {
		t.Errorf("text = %q", got)
	}
	want := []barSegment{{"done", "Done or closed", 0, 7}, {"review", "Review", 7, 1}, {"in_progress", "In Progress", 8, 1}, {"ready", "Ready", 9, 2}, {"backlog", "Backlog", 11, 1}}
	if got := v.Bar(); !slices.Equal(got, want) {
		t.Errorf("bar = %v, want %v", got, want)
	}
	if v.Complete() {
		t.Error("complete at 58 %")
	}
	v.Progress = epic.Progress{Done: 1, Closed: 1, Total: 2}
	if !v.Complete() || v.ProgressText() != "2 / 2 done · 100 %" {
		t.Errorf("at 100 %%: complete %t, %q", v.Complete(), v.ProgressText())
	}
	v.Branch = "epic/x"
	if v.Complete() {
		t.Error("an epic with a branch is finished by its merge, not Complete")
	}
	if empty := (epicView{}); empty.ProgressText() != "No tickets" || empty.Complete() || len(empty.Bar()) != 0 {
		t.Errorf("empty: %q, %v", empty.ProgressText(), empty.Bar())
	}
}

func TestMergeText(t *testing.T) {
	for want, m := range map[string]*epic.MergeTicket{
		"":                      nil,
		"waiting for 1 ticket":  {State: epic.MergeWaiting, WaitingFor: 1},
		"waiting for 4 tickets": {State: epic.MergeWaiting, WaitingFor: 4},
		"ready to merge":        {State: epic.MergeReady},
		"merging":               {State: epic.MergeRunning},
		"merged":                {State: epic.MergeDone},
	} {
		if got := (epicView{Summary: epic.Summary{MergeTicket: m}}).MergeText(); got != want {
			t.Errorf("%+v = %q, want %q", m, got, want)
		}
	}
}

func TestEpicsPage(t *testing.T) {
	f := newFixture(t)
	if got := f.get("/boards/GJ/epics"); !strings.Contains(got.body, "This board has no epics yet.") {
		t.Errorf("no epics: status %d", got.status)
	}
	f.lanesBoard()
	f.exec(`UPDATE ticket SET unfinished_blockers = 1, attention = 1 WHERE number = 1`)
	got := f.get("/boards/gj/epics")
	if order := allMatches(epicLink, got.body); got.status != http.StatusOK || !slices.Equal(order, []string{"GJ-E2", "GJ-E1", "GJ-E3"}) {
		t.Fatalf("status %d order %v", got.status, order)
	}
	text := plainText(got.body)
	for _, want := range []string{
		"GJ-E1 Login Ready: 1 2 / 3 done · 66 % 0 1 0 0 1 1 1 1 Close GJ-E1",
		"GJ-E2 Empty No tickets 0 0 0 0 0 0 0 0 Close GJ-E2",
		"GJ-E3 Shipped Closed Review: 1 0 / 1 done · 0 % 0 0 0 1 0 0 0 0 Reopen GJ-E3",
	} {
		if !strings.Contains(strings.ReplaceAll(text, "Done or closed: 2 ", ""), want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if !strings.Contains(got.body, `data-live-src="/boards/GJ/epics/list?show=50" data-live-on="epic ticket claim board"`) {
		t.Error("the list is not live")
	}
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 1149)
		INSERT INTO epic (board_id, number, title, colour, created_at, updated_at) SELECT 1, i, 'E', 'blue', i, i FROM n`)
	for query, want := range map[string]int{"": 50, "?show=100": 100, "?show=9999": 1000} {
		part := f.get("/boards/GJ/epics/list" + query)
		if n := len(allMatches(epicLink, part.body)); n != want || strings.Contains(part.body, "Show more") != (want < 1000) {
			t.Errorf("%q: %d epics, want %d", query, n, want)
		}
	}
}

func TestEpicPageShowsItsTickets(t *testing.T) {
	f := newFixture(t)
	f.lanesBoard()
	got := f.get("/epics/gj-e1")
	text := plainText(got.body)
	for _, want := range []string{"GJ-E1 Login", "GJ-1 One Ready Medium", "GJ-2 Two Done Medium", "GJ-3 Closed Closed Medium"} {
		if got.status != http.StatusOK || !strings.Contains(text, want) {
			t.Errorf("status %d, no %q in\n%s", got.status, want, text)
		}
	}
	if !strings.Contains(got.body, `<a href="/tickets/GJ-3">GJ-3</a>`) {
		t.Error("the tickets are not linked")
	}
	if strings.Contains(text, "into main") || strings.Contains(got.body, `class="marks"`) {
		t.Error("shows a branch or a mark the epic does not have")
	}
	if strings.Contains(text, "Free") {
		t.Error("shows a ticket of no epic")
	}
	if part := f.get("/epics/GJ-E2/tickets"); !strings.Contains(part.body, "This epic has no tickets yet.") {
		t.Errorf("empty epic: %s", part.body)
	}
	if bad := f.get("/epics/x"); bad.status != http.StatusBadRequest {
		t.Errorf("bad ID: status %d", bad.status)
	}
}

func TestCreateEpic(t *testing.T) {
	f := newFixture(t)
	got := f.post("/boards/GJ/epics", url.Values{"title": {" Login "}, "description": {"**Goal**\r\n<b>x</b>"}, "colour": {"lime"}}, "k1")
	if got.status != http.StatusOK || !slices.Equal(allMatches(statusShown, got.body), []string{"Created GJ-E1."}) || !strings.Contains(got.body, `name="title" value=""`) {
		t.Fatalf("status %d body %s", got.status, got.body)
	}
	page := f.get("/epics/GJ-E1").body
	if !strings.Contains(page, `class="epic epic-lime">GJ-E1 Login</h1>`) || !strings.Contains(page, "<strong>Goal</strong>") || strings.Contains(page, "<b>x</b>") {
		t.Errorf("page:\n%s", page)
	}
	if bad := f.post("/boards/GJ/epics", url.Values{"title": {""}}, "k2"); bad.status != http.StatusBadRequest {
		t.Errorf("no title: status %d", bad.status)
	}
	secret := url.Values{"title": {"Use ghp_" + strings.Repeat("a1B2", 9)}}
	if asked := f.post("/boards/GJ/epics", secret, "k3"); asked.status != http.StatusOK || !strings.Contains(asked.body, `name="confirm"`) || !strings.Contains(asked.body, `value="`+secret.Get("title")+`"`) {
		t.Errorf("possible secret: status %d body %s", asked.status, asked.body)
	}
	secret.Set("confirm", "1")
	if saved := f.post("/boards/GJ/epics", secret, "k4"); !strings.Contains(saved.body, "Created GJ-E2.") {
		t.Errorf("confirmed: status %d body %s", saved.status, saved.body)
	}
	if other := f.post("/boards/SEC/epics", url.Values{"title": {"x"}}, "k5"); other.status != http.StatusNotFound {
		t.Errorf("another board: status %d", other.status)
	}
}

func TestEditEpic(t *testing.T) {
	f := newFixture(t)
	f.addEpic(1, "Login")
	form := url.Values{"title": {"Sign-in"}, "description": {"One\r\nTwo"}, "colour": {"red"}, "revision": {"1"}}
	saved := f.post("/epics/GJ-E1/edit", form, "k1")
	if saved.status != http.StatusOK || !strings.Contains(saved.body, "Saved.") || !strings.Contains(saved.body, `name="revision" value="2"`) {
		t.Fatalf("status %d body %s", saved.status, saved.body)
	}
	form.Set("title", "Mine")
	stale := f.post("/epics/GJ-E1/edit", form, "k2")
	for _, want := range []string{"Not saved: alice changed this epic", "<strong>Sign-in</strong>", `value="Mine"`, `name="revision" value="2"`} {
		if stale.status != http.StatusOK || !strings.Contains(stale.body, want) {
			t.Errorf("stale: status %d, no %q in\n%s", stale.status, want, stale.body)
		}
	}
	if title := f.text(`SELECT title || ' ' || colour FROM epic WHERE number = 1`); title != "Sign-in red" {
		t.Errorf("after the conflict: %q", title)
	}
	form.Set("revision", "2")
	f.post("/epics/GJ-E1/edit", form, "k3")
	if title := f.text(`SELECT title FROM epic WHERE number = 1`); title != "Mine" {
		t.Errorf("overwritten: %q", title)
	}
	if bad := f.post("/epics/GJ-E1/edit", url.Values{"title": {"x"}, "colour": {"plaid"}, "revision": {"3"}}, "k4"); bad.status != http.StatusBadRequest {
		t.Errorf("bad colour: status %d", bad.status)
	}
}

func TestEpicBranchForm(t *testing.T) {
	f := newFixture(t)
	f.addEpic(1, "Login")
	f.addTicket(1, "One", ticket.Ready, "a0")
	f.joinEpic(1, 1)
	set := f.post("/epics/GJ-E1/branch", url.Values{"branch": {"epic/login"}, "base_branch": {""}}, "k1")
	if set.status != http.StatusOK || !strings.Contains(set.body, `value="epic/login"`) || !strings.Contains(set.body, `value="main"`) {
		t.Fatalf("status %d body %s", set.status, set.body)
	}
	if text := plainText(f.get("/boards/GJ/epics").body); !strings.Contains(text, "epic/login into main GJ-43: waiting for 1 ticket Close GJ-E1") {
		t.Errorf("epics page:\n%s", text)
	}
	if page := f.get("/epics/GJ-E1").body; !strings.Contains(page, "<p>epic/login into main<br>GJ-43: waiting for 1 ticket</p>") || !strings.Contains(page, `name="branch" value="epic/login"`) {
		t.Errorf("epic page:\n%s", page)
	}
	if same := f.post("/epics/GJ-E1/branch", url.Values{"branch": {"main"}, "base_branch": {"main"}}, "k2"); same.status != http.StatusBadRequest {
		t.Errorf("same branches: status %d", same.status)
	}
	if removed := f.post("/epics/GJ-E1/branch", url.Values{"branch": {" "}, "base_branch": {"main"}}, "k3"); removed.status != http.StatusOK || f.text(`SELECT COALESCE(branch, 'none') FROM epic WHERE number = 1`) != "none" {
		t.Errorf("removed: status %d body %s", removed.status, removed.body)
	}
}

func TestCloseAndReopenEpic(t *testing.T) {
	f := newFixture(t)
	f.lanesBoard()
	state := func() string {
		return f.text(`SELECT state || ' ' || (SELECT count(*) FROM ticket t WHERE t.epic_id = e.id AND t.closed = 0) FROM epic e WHERE number = 1`)
	}
	asked := f.post("/epics/GJ-E1/close", url.Values{}, "k1")
	for _, want := range []string{"1 of 3 tickets is not done. Close anyway?", `<dialog open`, `hx-post="/epics/GJ-E1/close"`, `name="confirm" value="1"`} {
		if asked.status != http.StatusOK || !strings.Contains(asked.body, want) {
			t.Errorf("status %d, no %q in\n%s", asked.status, want, asked.body)
		}
	}
	if got := state(); got != "open 2" {
		t.Errorf("before the confirmation: %s", got)
	}
	f.claimFor(1, 2, 0)
	if held := f.post("/epics/GJ-E1/close", url.Values{"confirm": {"1"}}, "k2"); held.status != http.StatusConflict || !strings.Contains(held.body, "GJ-1") {
		t.Errorf("held: status %d body %s", held.status, held.body)
	}
	f.exec(`DELETE FROM claim`)
	if done := f.post("/epics/GJ-E1/close", url.Values{"confirm": {"1"}}, "k3"); done.status != http.StatusOK || !strings.Contains(done.body, "Closed GJ-E1.") || state() != "closed 0" {
		t.Errorf("confirmed: status %d body %s state %s", done.status, done.body, state())
	}
	if again := f.post("/epics/GJ-E1/reopen", url.Values{}, "k4"); again.status != http.StatusOK || !strings.Contains(again.body, "Reopened GJ-E1.") || state() != "open 0" {
		t.Errorf("reopened: status %d body %s state %s", again.status, again.body, state())
	}
	if twice := f.post("/epics/GJ-E1/reopen", url.Values{}, "k5"); twice.status != http.StatusConflict {
		t.Errorf("reopened twice: status %d", twice.status)
	}
	if other := f.post("/epics/SEC-E1/close", url.Values{}, "k6"); other.status != http.StatusNotFound {
		t.Errorf("another board: status %d", other.status)
	}
}
