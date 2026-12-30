package web

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

func (f *fixture) filterable() {
	f.t.Helper()
	f.robot()
	f.addTicket(1, "Login form", ticket.Ready, "a0")
	f.addTicket(2, "Second", ticket.Ready, "a1")
	f.addTicket(3, "Third", ticket.Done, "a0")
	f.claimFor(1, 3, 0)
	f.exec(`INSERT INTO label (id, board_id, name, created_at) VALUES (1, 1, 'ui & more', 1)`)
	f.exec(`INSERT INTO ticket_label (ticket_id, label_id, added_at) VALUES (101, 1, 1), (103, 1, 1)`)
	f.exec(`INSERT INTO ai_product (id, product_key, display_name, source, updated_at) VALUES (1, 'claude', 'Claude', 'builtin', 1)`)
	f.exec(`UPDATE ticket SET priority = 0, unfinished_blockers = 1 WHERE number = 1`)
	f.exec(`UPDATE ticket SET assignee_id = 1, ai_product_id = 1, attention = 1 WHERE number = 2`)
}

func TestEachFilterNarrowsTheBoard(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	for query, want := range map[string][]string{
		"":                             {"GJ-42 backlog", "GJ-1 ready", "GJ-2 ready"},
		"q=login+FORM":                 {"GJ-1 ready"},
		"label=ui+%26+more":            {"GJ-1 ready"},
		"priority=urgent":              {"GJ-1 ready"},
		"assignee=+alice+":             {"GJ-2 ready"},
		"holder=robot":                 {"GJ-1 ready"},
		"ai_agent=claude":              {"GJ-2 ready"},
		"blocked=true":                 {"GJ-1 ready"},
		"blocked=false":                {"GJ-42 backlog", "GJ-2 ready"},
		"flagged=true":                 {"GJ-2 ready"},
		"flagged=false":                {"GJ-42 backlog", "GJ-1 ready"},
		"blocked=true&q=&holder=robot": {"GJ-1 ready"},
		"blocked=true&flagged=true":    nil,
	} {
		page := f.get("/boards/GJ?" + query)
		if got := shownCards(page.body); page.status != http.StatusOK || !slices.Equal(got, want) {
			t.Errorf("board %q: status %d, cards %v, want %v", query, page.status, got, want)
		}
		cards := f.get("/boards/GJ/cards?id=GJ-1&id=GJ-2&id=GJ-42&" + query)
		if got := shownCards(cards.body); cards.status != http.StatusOK || !sameItems(got, want) {
			t.Errorf("cards %q: status %d, cards %v, want %v", query, cards.status, got, want)
		}
	}
	if got := shownCards(f.get("/boards/GJ/columns/done?show=50&label=ui+%26+more").body); !slices.Equal(got, []string{"GJ-3 done"}) {
		t.Errorf("done with the label: %v", got)
	}
	if got := shownCards(f.get("/boards/GJ/columns/done?show=50&priority=low").body); len(got) != 0 {
		t.Errorf("done with another priority: %v", got)
	}
}

func sameItems(a, b []string) bool {
	return slices.Equal(slices.Sorted(slices.Values(a)), slices.Sorted(slices.Values(b)))
}

func TestTheFilterStaysInEveryAddress(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 200 UNION ALL SELECT i + 1 FROM n WHERE i < 259)
		INSERT INTO ticket (board_id, number, title, stage, "rank", unfinished_blockers, created_at, updated_at) SELECT 1, i, 'login', 'ready', 'a0', 1, i, i FROM n`)
	const query = "blocked=true&amp;q=login"
	got := f.get("/boards/GJ?q=login&blocked=true&label=")
	for _, want := range []string{
		`data-cards="/boards/GJ/cards?` + query + `" data-filter-text data-filter-blocked>`,
		`data-live-src="/boards/GJ/columns/ready?` + query + `&amp;show=50"`,
		`hx-get="/boards/GJ/columns/ready?` + query + `&amp;show=100"`,
		`data-live-src="/boards/GJ/columns/done?` + query + `"`,
		`hx-get="/boards/GJ/columns/done?` + query + `&amp;show=50"`,
		`name="q" value="login"`,
		`<option value="true" selected>Blocked</option>`,
		`<a href="/boards/GJ">Clear the filter</a>`,
	} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
	open := f.get("/boards/GJ/columns/done?q=login&blocked=true&show=50")
	if want := `aria-expanded="true" hx-get="/boards/GJ/columns/done?` + query + `"`; !strings.Contains(open.body, want) {
		t.Errorf("no %q in\n%s", want, open.body)
	}
	plain := f.get("/boards/GJ")
	if strings.Contains(plain.body, "data-filter-") || strings.Contains(plain.body, "Clear the filter") || !strings.Contains(plain.body, `data-cards="/boards/GJ/cards">`) {
		t.Errorf("an unfiltered board looks filtered:\n%s", plain.body)
	}
}

func TestTheFilterBarOffersWhatTheBoardHas(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	got := f.get("/boards/GJ?label=Gone&ai_agent=CLAUDE&holder=robot")
	for _, want := range []string{
		`<option value="">Any</option><option value="ui &amp; more">ui &amp; more</option><option value="Gone" selected>Gone</option>`,
		`<option value="claude" selected>Claude</option>`,
		`<option value="" selected>Any</option><option value="urgent">Urgent</option>`,
		`name="holder" value="robot"`,
	} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
}

func TestTheDisclosureShowsHowManyFiltersAreInUse(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	for query, want := range map[string]string{
		"":                              `<details class="filter-more"> Filters`,
		"q=login":                       `<details class="filter-more"> Filters`,
		"q=login&label=x":               `<details class="filter-more" open> Filters 1 in use`,
		"blocked=false&flagged=true":    `<details class="filter-more" open> Filters 2 in use`,
		"holder=nobody":                 `<details class="filter-more" open> Filters 1 in use`,
		"blocked=x":                     `<details class="filter-more" open> Filters`,
		"q=%21%21":                      `<details class="filter-more" open> Filters`,
		"group=epic&priority=urgent&q=": `<details class="filter-more" open> Filters 1 in use`,
		"label=x&priority=low&assignee=alice&holder=robot&ai_agent=claude&blocked=true&flagged=false": `<details class="filter-more" open> Filters 7 in use`,
	} {
		page := f.get("/boards/GJ?" + query).body
		tag := page[max(0, strings.Index(page, `<details class="filter-more"`)):]
		opening, rest, _ := strings.Cut(tag, "\n")
		summary, _, _ := strings.Cut(rest, "</summary>")
		if got := opening + " " + plainText(summary); got != want {
			t.Errorf("%q: %s, want %s", query, got, want)
		}
	}
}

func TestAFilterThatCannotBeUsed(t *testing.T) {
	f := newFixture(t)
	for query, want := range map[string]string{
		"holder=nobody":                 "Held by: no account is named &#34;nobody&#34;.",
		"assignee=nobody":               "Assignee: no account is named &#34;nobody&#34;.",
		"ai_agent=x":                    "AI agent: &#34;x&#34; is not an AI agent in the catalogue.",
		"priority=x":                    "Priority: must be urgent, high, medium or low.",
		"blocked=x":                     "Blocked: must be true or false.",
		"flagged=x":                     "Attention: must be true or false.",
		"q=%21%21":                      "Text: must hold at least one letter or digit.",
		"q=" + strings.Repeat("a", 201): "Text: ",
	} {
		got := f.get("/boards/GJ?" + query)
		if got.status != http.StatusOK || !strings.Contains(got.body, want) || strings.Contains(got.body, `id="board"`) || !strings.Contains(got.body, "Clear the filter") {
			t.Errorf("%s: status %d, no %q in\n%s", query, got.status, want, got.body)
		}
		for _, path := range []string{"/boards/GJ/columns/ready?", "/boards/GJ/cards?id=GJ-42&"} {
			if part := f.get(path+query, "HX-Request", "true"); part.status < 400 || part.status >= 500 {
				t.Errorf("%s%s: status %d", path, query, part.status)
			}
		}
	}
	if got := f.get("/boards/SEC?" + url.Values{"q": {"!!"}}.Encode()); got.status != http.StatusNotFound {
		t.Errorf("a board of others: status %d", got.status)
	}
}

func TestTheFilterHoldsOnTheBoardGroupedByEpic(t *testing.T) {
	f := newFixture(t)
	f.filterable()
	f.exec(`INSERT INTO epic (id, board_id, number, title, colour, created_at, updated_at) VALUES (8, 1, 3, 'Login', 'teal', 1, 1)`)
	f.exec(`UPDATE ticket SET epic_id = 8 WHERE number IN (1, 2, 3)`)
	f.exec(`UPDATE ticket SET title = 'About the login' WHERE number = 42`)
	const query = "blocked=false&amp;"
	got := f.get("/boards/GJ?group=epic&q=login&blocked=false")
	if cards := shownCards(got.body); got.status != http.StatusOK || !slices.Equal(cards, []string{"GJ-42 backlog"}) {
		t.Errorf("status %d, cards %v, want GJ-42", got.status, cards)
	}
	for _, want := range []string{
		`class="board-lanes" data-cards="/boards/GJ/cards?` + query + `q=login" data-filter-text data-filter-blocked>`,
		`data-live-src="/boards/GJ/lanes?` + query + `q=login"`,
		`hx-get="/boards/GJ/lanes?` + query + `done=1&amp;q=login"`,
		`data-live-src="/boards/GJ/columns/ready?` + query + `lane=GJ-E3&amp;q=login&amp;show=50"`,
		`data-live-src="/boards/GJ/lanes/progress"`,
		`<input type="hidden" name="group" value="epic">`,
		`<a href="/boards/GJ?group=epic">Clear the filter</a>`,
		`<a href="/boards/GJ?` + query + `q=login">Board</a>`,
		`<a href="/boards/GJ?` + query + `group=epic&amp;q=login" aria-current="page">By epic</a>`,
	} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
	lanes := f.get("/boards/GJ/lanes?label=ui+%26+more&done=1&cell=GJ-E3-ready:100")
	if cards := shownCards(lanes.body); !slices.Equal(cards, []string{"GJ-1 ready", "GJ-3 done"}) || !strings.Contains(lanes.body, `lane=GJ-E3&amp;show=100"`) {
		t.Errorf("lanes: cards %v in\n%s", cards, lanes.body)
	}
	cell := f.get("/boards/GJ/columns/ready?lane=GJ-E3&holder=robot&show=50")
	if cards := shownCards(cell.body); !slices.Equal(cards, []string{"GJ-1 ready"}) {
		t.Errorf("cell: cards %v, want GJ-1", cards)
	}
	flat := f.get("/boards/GJ?q=login")
	if strings.Contains(flat.body, `name="group"`) || !strings.Contains(flat.body, `<a href="/boards/GJ?group=epic&amp;q=login">By epic</a>`) || !strings.Contains(flat.body, `<a href="/boards/GJ?q=login" aria-current="page">Board</a>`) {
		t.Errorf("the flat board does not keep its filter when it is grouped:\n%s", flat.body)
	}
	bad := f.get("/boards/GJ?group=epic&holder=nobody")
	if bad.status != http.StatusOK || strings.Contains(bad.body, `id="board"`) || !strings.Contains(bad.body, "Held by: no account is named") || !strings.Contains(bad.body, `aria-current="page">By epic</a>`) {
		t.Errorf("unusable filter: status %d body %s", bad.status, bad.body)
	}
	if part := f.get("/boards/GJ/lanes?holder=nobody", "HX-Request", "true"); part.status != http.StatusBadRequest {
		t.Errorf("lanes with an unusable filter: status %d", part.status)
	}
}
