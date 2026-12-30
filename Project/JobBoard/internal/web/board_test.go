package web

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

var (
	cardTag   = regexp.MustCompile(`data-card="([^"]+)" data-column="([^"]+)"`)
	blankRuns = regexp.MustCompile(`\s+`)
	tags      = regexp.MustCompile(`<[^>]*>`)
)

func (f *fixture) text(query string, args ...any) string {
	f.t.Helper()
	var out string
	if err := f.store.Task.Writer.QueryRowContext(context.Background(), query, args...).Scan(&out); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return out
}

func (f *fixture) addTicket(number int, title string, column ticket.Column, rank string) {
	f.t.Helper()
	f.exec(`INSERT INTO ticket (id, board_id, number, title, stage, "rank", created_at, updated_at) VALUES (?, 1, ?, ?, ?, ?, 1, 1)`, number+100, number, title, string(column), rank)
}

func (f *fixture) claimFor(number, account int, since time.Duration) {
	f.t.Helper()
	f.exec(`INSERT INTO claim (ticket_id, board_id, account_id, kind, epoch, claimed_at) SELECT id, 1, ?, 'claim', 1, ? FROM ticket WHERE number = ?`, account, time.Now().Add(-since).UnixMilli(), number)
}

func (f *fixture) post(path string, form url.Values, key string) answer {
	f.t.Helper()
	return f.call(http.MethodPost, path, f.cookie, form, "HX-Request", "true", "X-CSRF-Token", session.CSRFToken(f.cookie), "Idempotency-Key", key)
}

func (f *fixture) wantPlace(number int, column ticket.Column, holder string) {
	f.t.Helper()
	got := f.text(`SELECT t.stage || ' ' || COALESCE(a.name, '') FROM ticket t LEFT JOIN claim c ON c.ticket_id = t.id LEFT JOIN account a ON a.id = c.account_id WHERE t.number = ?`, number)
	if want := string(column) + " " + holder; got != want {
		f.t.Errorf("GJ-%d is %q, want %q", number, got, want)
	}
}

func shownCards(html string) []string {
	var out []string
	for _, m := range cardTag.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1]+" "+m[2])
	}
	return out
}

func plainText(html string) string {
	return strings.TrimSpace(blankRuns.ReplaceAllString(tags.ReplaceAllString(html, " "), " "))
}

func TestBoardShowsFiveColumns(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "One", ticket.Ready, "a1")
	f.addTicket(2, "Two", ticket.Ready, "a0")
	f.addTicket(3, "Three", ticket.InProgress, "a0")
	f.addTicket(4, "Four", ticket.Review, "a0")
	f.addTicket(5, "Finished", ticket.Done, "a0")
	f.addTicket(6, "Closed", ticket.Ready, "a0")
	f.exec(`UPDATE ticket SET closed = 1, closed_at = 1 WHERE number = 6`)
	got := f.get("/boards/gj")
	if got.status != http.StatusOK {
		t.Fatalf("status %d body %s", got.status, got.body)
	}
	if want := []string{"GJ-42 backlog", "GJ-2 ready", "GJ-1 ready", "GJ-3 in_progress", "GJ-4 review"}; !slices.Equal(shownCards(got.body), want) {
		t.Errorf("cards = %v, want %v", shownCards(got.body), want)
	}
	at := -1
	for _, want := range []string{
		`data-live-stream="/api/v1/boards/GJ/events" data-live-seq="0"`,
		"<h1>Giraffe &lt;script&gt;alert(1)&lt;/script&gt;",
		`<a href="/boards/GJ" aria-current="page">Board</a>`,
		`<a href="/boards/GJ?group=epic">By epic</a>`,
		`<a href="/boards/GJ/epics">Epics</a>`,
		`<h2 id="heading-backlog"><span class="key key-backlog"></span>Backlog</h2>`,
		`data-live-src="/boards/GJ/columns/backlog?show=50" data-live-on="board"`,
		`<details id="quick-create" class="quick-create">`,
		`hx-post="/boards/GJ/tickets"`,
		`<h2 id="heading-ready"><span class="key key-ready"></span>Ready</h2>`,
		`<h2 id="heading-in_progress"><span class="key key-in_progress"></span>In Progress</h2>`,
		`<h2 id="heading-review"><span class="key key-review"></span>Review</h2>`,
		`<h2 id="heading-done"><span class="key key-done"></span>Done</h2>`,
		`data-live-src="/boards/GJ/columns/done" data-live-on="board"`,
		`aria-expanded="false" hx-get="/boards/GJ/columns/done?show=50"`,
	} {
		next := strings.Index(got.body, want)
		if next <= at {
			t.Errorf("%q is missing or out of order in\n%s", want, got.body)
			continue
		}
		at = next
	}
	if n := strings.Count(got.body, `class="column-count"`); n != 4 {
		t.Errorf("%d counts, want one for each column but the collapsed Done", n)
	}
	if !strings.Contains(got.body, "/assets/sortable.min.") || strings.Contains(f.get("/").body, "/assets/sortable.min.") {
		t.Error("SortableJS belongs on the board page only")
	}
	if strings.Index(got.body, "/assets/sortable.min.") > strings.LastIndex(got.body, "/assets/app.") {
		t.Error("app.js uses SortableJS, so SortableJS must be loaded first")
	}
	if home := f.get("/"); !strings.Contains(home.body, `<a href="/boards/GJ">GJ</a>`) {
		t.Errorf("home does not link the board:\n%s", home.body)
	}
}

func TestBoardIsForMembers(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/boards/SEC", "/boards/NOPE", "/boards/SEC/columns/ready", "/boards/SEC/cards?id=SEC-1", "/boards/GJ/columns/closed"} {
		if got := f.get(path, "HX-Request", "true"); got.status != http.StatusNotFound || strings.Contains(got.body, "Secret") {
			t.Errorf("%s: status %d body %s", path, got.status, got.body)
		}
	}
	if got := f.post("/boards/SEC/tickets", url.Values{"title": {"x"}}, "k"); got.status != http.StatusNotFound {
		t.Errorf("create: status %d body %s", got.status, got.body)
	}
	if got := f.post("/tickets/SEC-1/move", url.Values{"to": {"ready"}}, "k"); got.status != http.StatusNotFound {
		t.Errorf("move: status %d body %s", got.status, got.body)
	}
	if got := f.call(http.MethodGet, "/boards/GJ", "", nil); got.header.Get("Location") != "/signin?next=%2Fboards%2FGJ" {
		t.Errorf("signed out: status %d Location %q", got.status, got.header.Get("Location"))
	}
}

func TestCardShowsItsFacts(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "<b>Bold</b> title", ticket.InProgress, "a0")
	f.addTicket(2, "Bare", ticket.InProgress, "a1")
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (3, 'robot', 'robot', 'agent', 1)`)
	f.claimFor(1, 3, time.Hour)
	f.exec(`INSERT INTO epic (id, board_id, number, title, colour, created_at, updated_at) VALUES (8, 1, 3, 'Login', 'teal', 1, 1)`)
	f.exec(`INSERT INTO label (id, board_id, name, created_at) VALUES (1, 1, 'ui', 1), (2, 1, 'API', 1)`)
	f.exec(`INSERT INTO ticket_label (ticket_id, label_id, added_at) VALUES (101, 1, 1), (101, 2, 1)`)
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (1, 'claude', 'Claude', 'builtin', 1)`)
	f.exec(`INSERT INTO ai_model (id, product_id, model_key, display_name, source, updated_at) VALUES (1, 1, 'claude-opus-5-5', 'Opus', 'builtin', 1)`)
	f.exec(`UPDATE ticket SET priority = 0, epic_id = 8, ai_product_id = 1, ai_model_id = 1, unfinished_blockers = 1, attention = 1 WHERE id = 101`)
	f.exec(`INSERT INTO pull_request (id, repo_github_id, number, url, state, draft, review_decision, checks_status, synced_at) VALUES (1, 1, 12, 'x', 'open', 1, 'CHANGES_REQUESTED', 'failure', 1700000000000)`)
	f.exec(`INSERT INTO ticket_link (ticket_id, kind, value, pull_request_id, created_at) VALUES (101, 'pr', 'https://github.com/o/r/pull/12', 1, 1), (102, 'pr', 'https://github.com/o/r/pull/13', NULL, 1)`)
	got := f.get("/boards/GJ/cards?id=GJ-1", "HX-Request", "true")
	want := "GJ-1 &lt;b&gt;Bold&lt;/b&gt; title GJ-E3 Login Priority Urgent API ui Blocked Needs attention Held by robot (agent) Asks for claude, claude-opus-5-5 PR #12 draft, checks failure, changes requested Last synced 2023-11-14 22:13 UTC"
	if text := plainText(got.body); got.status != http.StatusOK || text != want {
		t.Errorf("status %d card\n%s\nwant\n%s", got.status, text, want)
	}
	for _, want := range []string{
		`data-priority="0" data-rank="a0" data-created="1" data-ticket="101" data-epic="GJ-E3"`, `class="mark epic-teal"`,
		`href="https://github.com/o/r/pull/12"`, `aria-label="Move GJ-1"`,
	} {
		if !strings.Contains(got.body, want) {
			t.Errorf("card lacks %q:\n%s", want, got.body)
		}
	}
	if text := plainText(f.get("/boards/GJ/cards?id=GJ-2").body); text != "GJ-2 Bare Priority Medium" {
		t.Errorf("a card with a pull request that was never synced = %q", text)
	}
}

func TestCardsLeaveOutWhatIsNotOnTheBoard(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "One", ticket.Done, "a0")
	f.addTicket(2, "Closed", ticket.Ready, "a0")
	f.exec(`UPDATE ticket SET closed = 1, closed_at = 1 WHERE number = 2`)
	got := f.get("/boards/GJ/cards?id=GJ-1&id=GJ-2&id=GJ-99&id=SEC-42&id=gj-42")
	if want := []string{"GJ-42 backlog", "GJ-1 done"}; !slices.Equal(shownCards(got.body), want) {
		t.Errorf("cards = %v, want %v", shownCards(got.body), want)
	}
	if none := f.get("/boards/GJ/cards"); none.status != http.StatusOK || len(shownCards(none.body)) != 0 {
		t.Errorf("no IDs: status %d body %s", none.status, none.body)
	}
	if bad := f.get("/boards/GJ/cards?id=x", "HX-Request", "true"); bad.status != http.StatusBadRequest {
		t.Errorf("bad ID: status %d body %s", bad.status, bad.body)
	}
	if many := f.get("/boards/GJ/cards?" + strings.Repeat("id=GJ-1&", ticket.MaxPageLimit+1)); many.status != http.StatusBadRequest {
		t.Errorf("too many IDs: status %d", many.status)
	}
}

func TestColumnsAreBounded(t *testing.T) {
	f := newFixture(t)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 1149)
		INSERT INTO ticket (board_id, number, title, stage, "rank", created_at, updated_at) SELECT 1, i, 'T', 'ready', 'a0', i, i FROM n`)
	for _, c := range []struct {
		query      string
		cards      int
		live, more string
	}{
		{"", 50, "show=50", "show=100"},
		{"?show=100", 100, "show=100", "show=150"},
		{"?show=250", 250, "show=250", "show=300"},
		{"?show=-3", 50, "show=50", "show=100"},
		{"?show=99999", 1000, "show=1000", ""},
	} {
		got := f.get("/boards/GJ/columns/ready" + c.query)
		if n := len(shownCards(got.body)); n != c.cards || !strings.Contains(got.body, fmt.Sprintf(`<span aria-hidden="true">%[1]d&#43;</span><span class="visually-hidden">%[1]d&#43; tickets</span>`, c.cards)) || !strings.Contains(got.body, " data-more>") {
			t.Errorf("%q: %d cards, want %d", c.query, n, c.cards)
		}
		if !strings.Contains(got.body, `data-live-src="/boards/GJ/columns/ready?`+c.live+`"`) {
			t.Errorf("%q: not live at %s", c.query, c.live)
		}
		if c.more != "" && !strings.Contains(got.body, `hx-get="/boards/GJ/columns/ready?`+c.more+`"`) || c.more == "" && !strings.Contains(got.body, "Only the first 1000 tickets are shown.") {
			t.Errorf("%q: wrong end of the column", c.query)
		}
	}
	f.exec(`DELETE FROM ticket WHERE number > 149`)
	whole := f.get("/boards/GJ/columns/ready")
	if len(shownCards(whole.body)) != 50 || strings.Contains(whole.body, "Show more") || !strings.Contains(whole.body, "50 tickets") {
		t.Errorf("exactly one page: %d cards", len(shownCards(whole.body)))
	}
}

func TestDoneOpensAndCollapses(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "One", ticket.Done, "a0")
	open := f.get("/boards/GJ/columns/done?show=50")
	if !slices.Equal(shownCards(open.body), []string{"GJ-1 done"}) || !strings.Contains(open.body, `aria-expanded="true" hx-get="/boards/GJ/columns/done"`) || !strings.Contains(open.body, "1 ticket<") {
		t.Errorf("open: %s", open.body)
	}
	closed := f.get("/boards/GJ/columns/done")
	if len(shownCards(closed.body)) != 0 || !strings.Contains(closed.body, `aria-expanded="false"`) || !strings.Contains(closed.body, " data-collapsed>") || strings.Contains(closed.body, "column-count") {
		t.Errorf("collapsed: %s", closed.body)
	}
}

func TestMoveBetweenAndWithinColumns(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "One", ticket.Ready, "a0")
	f.addTicket(2, "Two", ticket.Ready, "a1")
	f.addTicket(3, "Three", ticket.Ready, "a2")
	for i, c := range []struct {
		id   string
		form url.Values
		want string
	}{
		{"GJ-42", url.Values{"to": {"ready"}}, "1 2 3 42"},
		{"GJ-42", url.Values{"to": {"ready"}, "after": {"GJ-1"}}, "1 42 2 3"},
		{"GJ-3", url.Values{"to": {"ready"}, "before": {"GJ-1"}}, "3 1 42 2"},
		{"GJ-2", url.Values{"to": {"ready"}, "place": {"top"}}, "2 3 1 42"},
		{"GJ-2", url.Values{"to": {"ready"}, "place": {"bottom"}}, "3 1 42 2"},
		{"GJ-1", url.Values{"to": {"review"}}, "3 42 2"},
	} {
		got := f.post("/tickets/"+c.id+"/move", c.form, fmt.Sprint("move", i))
		if got.status != http.StatusOK || !slices.Equal(shownCards(got.body), []string{c.id + " " + c.form.Get("to")}) {
			t.Fatalf("%s %v: status %d body %s", c.id, c.form, got.status, got.body)
		}
		if order := f.text(`SELECT group_concat(number, ' ') FROM (SELECT number FROM ticket WHERE stage = 'ready' ORDER BY "rank")`); order != c.want {
			t.Errorf("%s %v: order %s, want %s", c.id, c.form, order, c.want)
		}
	}
	if got := f.text(`SELECT interface || ' ' || (session_id IS NOT NULL) FROM activity ORDER BY id DESC LIMIT 1`); got != "web 1" {
		t.Errorf("activity = %q", got)
	}
}

func TestMoveIntoInProgressClaims(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "One", ticket.InProgress, "a0")
	f.addTicket(2, "Two", ticket.InProgress, "a1")
	f.addTicket(3, "Three", ticket.Ready, "a0")
	got := f.post("/tickets/GJ-42/move", url.Values{"to": {"in_progress"}}, "k1")
	if got.status != http.StatusOK || !strings.Contains(plainText(got.body), "Held by alice (human)") {
		t.Fatalf("status %d body %s", got.status, got.body)
	}
	f.wantPlace(42, ticket.InProgress, "alice")
	form := url.Values{"to": {"in_progress"}, "after": {"GJ-1"}}
	for _, attempt := range []string{"first", "retry"} {
		if got := f.post("/tickets/GJ-3/move", form, "k2"); got.status != http.StatusOK {
			t.Fatalf("%s: status %d body %s", attempt, got.status, got.body)
		}
	}
	f.wantPlace(3, ticket.InProgress, "alice")
	f.exec(`DELETE FROM idempotency_key WHERE request_key = 'k2/place'`)
	f.exec(`UPDATE ticket SET "rank" = 'a9' WHERE number = 3`)
	if got := f.post("/tickets/GJ-3/move", form, "k2"); got.status != http.StatusOK {
		t.Fatalf("retry of a claim that was not placed: status %d body %s", got.status, got.body)
	}
	order := f.text(`SELECT group_concat(number, ' ') FROM (SELECT number FROM ticket WHERE stage = 'in_progress' ORDER BY "rank")`)
	if order != "1 3 2 42" {
		t.Errorf("order = %s, want 1 3 2 42", order)
	}
	if got := f.post("/tickets/GJ-3/move", url.Values{"to": {"in_progress"}, "place": {"bottom"}}, "k3"); got.status != http.StatusOK {
		t.Errorf("reorder: status %d body %s", got.status, got.body)
	}
	if got := f.post("/tickets/GJ-3/move", url.Values{"to": {"ready"}}, "k4"); got.status != http.StatusOK || strings.Contains(got.body, "Held by") {
		t.Errorf("leaving: status %d body %s", got.status, got.body)
	}
	f.wantPlace(3, ticket.Ready, "")
}

func TestAClaimStandsWhenItsPlaceIsRefused(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "Left In Progress", ticket.Review, "a0")
	f.addTicket(2, "Two", ticket.InProgress, "a0")
	for i, form := range []url.Values{
		{"to": {"in_progress"}, "after": {"GJ-1"}},
		{"to": {"in_progress"}, "before": {"GJ-99"}},
	} {
		number := 10 + i
		f.addTicket(number, "Dropped", ticket.Ready, "a0")
		id := fmt.Sprint("GJ-", number)
		got := f.post("/tickets/"+id+"/move", form, id)
		if got.status != http.StatusOK || !slices.Equal(shownCards(got.body), []string{id + " in_progress"}) || !strings.Contains(plainText(got.body), "Held by alice (human)") {
			t.Errorf("%v: status %d body %s", form, got.status, got.body)
		}
		f.wantPlace(number, ticket.InProgress, "alice")
	}
	if order := f.text(`SELECT group_concat(number, ' ') FROM (SELECT number FROM ticket WHERE stage = 'in_progress' ORDER BY "rank")`); order != "2 10 11" {
		t.Errorf("order = %s, want 2 10 11", order)
	}
	if got := f.post("/tickets/GJ-2/move", url.Values{"to": {"in_progress"}, "after": {"GJ-1"}}, "reorder"); got.status != http.StatusBadRequest {
		t.Errorf("reorder without a claim: status %d body %s", got.status, got.body)
	}
}

func TestMoveIntoInProgressRefusals(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "Held elsewhere", ticket.Ready, "a0")
	f.addTicket(2, "Blocked", ticket.Ready, "a1")
	f.addTicket(3, "Blocker", ticket.Ready, "a2")
	f.addTicket(4, "Blocker", ticket.Backlog, "a3")
	f.addTicket(5, "Finished blocker", ticket.Done, "a4")
	f.claimFor(1, 2, 2*time.Minute+5*time.Second)
	f.exec(`INSERT INTO dependency (ticket_id, blocker_id, board_id, created_at) VALUES (102, 103, 1, 1), (102, 104, 1, 1), (102, 105, 1, 1)`)
	f.exec(`UPDATE ticket SET unfinished_blockers = 2 WHERE number = 2`)
	for id, want := range map[string]string{
		"GJ-1": "Claimed by bob 2 min ago.",
		"GJ-2": "Blocked: GJ-2 waits for GJ-3, GJ-4.",
	} {
		got := f.post("/tickets/"+id+"/move", url.Values{"to": {"in_progress"}}, id)
		if got.status != http.StatusConflict || strings.TrimSpace(got.body) != want || got.header.Get("Content-Type") != "text/plain; charset=utf-8" {
			t.Errorf("%s: status %d body %q, want %q", id, got.status, got.body, want)
		}
	}
	f.wantPlace(1, ticket.Ready, "bob")
	f.wantPlace(2, ticket.Ready, "")
}

func TestMoveIntoInProgressAfterSomeoneElseClaimed(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, "Claimed meanwhile", ticket.InProgress, "a0")
	f.addTicket(2, "Mine", ticket.InProgress, "a1")
	f.claimFor(1, 2, 2*time.Minute+5*time.Second)
	f.claimFor(2, 1, time.Minute)
	got := f.post("/tickets/GJ-1/move", url.Values{"to": {"in_progress"}, "from": {"ready"}}, "k1")
	if got.status != http.StatusConflict || strings.TrimSpace(got.body) != "Claimed by bob 2 min ago." {
		t.Errorf("from Ready: status %d body %q", got.status, got.body)
	}
	f.wantPlace(1, ticket.InProgress, "bob")
	for id, from := range map[string]string{"GJ-1": "in_progress", "GJ-2": "ready"} {
		if got := f.post("/tickets/"+id+"/move", url.Values{"to": {"in_progress"}, "from": {from}}, id); got.status != http.StatusOK {
			t.Errorf("%s from %s: status %d body %s", id, from, got.status, got.body)
		}
	}
}

func TestMoveInputRefusals(t *testing.T) {
	f := newFixture(t)
	for name, form := range map[string]url.Values{
		"no column":      {},
		"unknown column": {"to": {"archive"}},
		"unknown place":  {"to": {"ready"}, "place": {"middle"}},
		"two positions":  {"to": {"ready"}, "place": {"top"}, "after": {"GJ-1"}},
		"unknown anchor": {"to": {"ready"}, "after": {"GJ-1"}},
	} {
		if got := f.post("/tickets/GJ-42/move", form, name); got.status != http.StatusBadRequest {
			t.Errorf("%s: status %d body %s", name, got.status, got.body)
		}
	}
	if got := f.call(http.MethodPost, "/tickets/GJ-42/move", f.cookie, url.Values{"to": {"ready"}}, "Idempotency-Key", "k"); got.status != http.StatusForbidden {
		t.Errorf("no CSRF token: status %d", got.status)
	}
	f.wantPlace(42, ticket.Backlog, "")
}

func TestQuickCreate(t *testing.T) {
	f := newFixture(t)
	got := f.post("/boards/GJ/tickets", url.Values{"title": {" A new one "}, "priority": {"high"}}, "k1")
	if got.status != http.StatusOK || got.header.Get("HX-Trigger") != `{"jobboard:created":{"id":"GJ-43"}}` || !strings.Contains(got.body, `name="title" value=""`) || !strings.Contains(got.body, `class="quick-create" open>`) || !strings.Contains(got.body, " autofocus>") {
		t.Fatalf("status %d trigger %q body %s", got.status, got.header.Get("HX-Trigger"), got.body)
	}
	if made := f.text(`SELECT title || ' ' || stage || ' ' || priority FROM ticket WHERE number = 43`); made != "A new one backlog 1" {
		t.Errorf("made %q", made)
	}
	if got := f.post("/boards/GJ/tickets", url.Values{"title": {" "}}, "k2"); got.status != http.StatusBadRequest {
		t.Errorf("no title: status %d body %s", got.status, got.body)
	}
	secret := url.Values{"title": {"Use ghp_" + strings.Repeat("a1B2", 9)}, "priority": {"low"}}
	asked := f.post("/boards/GJ/tickets", secret, "k3")
	if asked.status != http.StatusOK || asked.header.Get("HX-Trigger") != "" {
		t.Fatalf("possible secret: status %d body %s", asked.status, asked.body)
	}
	for _, want := range []string{`class="quick-create" open>`, " autofocus>", `value="` + secret.Get("title") + `"`, `value="low" selected`, `name="confirm"`, "Not saved: the title looks like it contains a credential"} {
		if !strings.Contains(asked.body, want) {
			t.Errorf("possible secret: no %q in %s", want, asked.body)
		}
	}
	if n := f.text(`SELECT count(*) FROM ticket`); n != "2" {
		t.Errorf("%s tickets, want 2", n)
	}
	secret.Set("confirm", "1")
	if got := f.post("/boards/GJ/tickets", secret, "k4"); got.status != http.StatusOK || !strings.Contains(got.header.Get("HX-Trigger"), "GJ-44") {
		t.Errorf("confirmed: status %d trigger %q", got.status, got.header.Get("HX-Trigger"))
	}
}

func TestAgo(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Minute:                 "just now",
		59 * time.Second:             "just now",
		time.Minute:                  "1 min ago",
		59*time.Minute + time.Second: "59 min ago",
		time.Hour:                    "1 h ago",
		47 * time.Hour:               "47 h ago",
		48 * time.Hour:               "2 days ago",
	} {
		if got := ago(d); got != want {
			t.Errorf("ago(%v) = %q, want %q", d, got, want)
		}
	}
}
