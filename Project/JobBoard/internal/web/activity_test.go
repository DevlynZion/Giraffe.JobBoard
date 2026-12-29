package web

import (
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

var entryLink = regexp.MustCompile(`id="activity-(\d+)"`)

func TestActivityShowsChangesAcrossTheBoard(t *testing.T) {
	f := newFixture(t)
	if got := f.get("/boards/GJ/activity"); got.status != http.StatusOK || !strings.Contains(got.body, "Nothing has happened on this board yet.") {
		t.Fatalf("empty: status %d body %s", got.status, got.body)
	}
	f.newTicket("First <script>x</script>", ticket.Backlog)
	f.claimBy(f.bob(), "GJ-42")
	f.exec(`INSERT INTO epic (id, board_id, number, title, created_at, updated_at) VALUES (8, 1, 3, 'Login', 1, 1)`)
	f.exec(`INSERT INTO activity (board_id, epic_id, at, interface, action, message) VALUES (1, 8, 1700000000000, 'system', 'epic.edit', 'Changed the epic')`)
	f.exec(`INSERT INTO activity (board_id, at, actor_id, interface, action, message, redacted_at) VALUES (1, 1700000000000, 1, 'cli', 'board.edit', 'redacted by alice', 1)`)
	got := f.get("/boards/gj/activity")
	text := plainText(got.body)
	at := -1
	for _, want := range []string{
		"2023-11-14 22:13 UTC alice (human) command line Board redacted by alice",
		"2023-11-14 22:13 UTC JobBoard (system) system GJ-E3 Changed the epic",
		"bob (human) command line GJ-42 ",
		"alice (human) command line GJ-43 ",
	} {
		next := strings.Index(text, want)
		if next <= at {
			t.Errorf("%q is missing or out of order in\n%s", want, text)
			continue
		}
		at = next
	}
	for _, want := range []string{`data-live-stream="/api/v1/boards/GJ/events"`, `data-live-src="/boards/GJ/activity/entries">`, `href="/tickets/GJ-42"`, `href="/epics/GJ-E3"`, `<tr class="tombstone">`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
	if part := f.get("/boards/GJ/activity/entries"); strings.Contains(part.body, "<h1") || !strings.Contains(part.body, "Changed the epic") {
		t.Errorf("entries: %s", part.body)
	}
}

func TestActivityPaging(t *testing.T) {
	f := newFixture(t)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 120)
		INSERT INTO activity (id, board_id, ticket_id, at, interface, action) SELECT i, 1, 10, i, 'system', 'x' FROM n`)
	var seen []string
	next := "/boards/GJ/activity"
	for range 4 {
		got := f.get(next)
		for _, m := range entryLink.FindAllStringSubmatch(got.body, -1) {
			seen = append(seen, m[1])
		}
		if strings.Contains(got.body, `id="activity-newest" href="/boards/GJ/activity"`) != strings.Contains(next, "cursor=") {
			t.Errorf("%s: wrong link to the newest", next)
		}
		if _, cursor, paged := strings.Cut(next, "?"); paged && !strings.Contains(got.body, `data-live-src="/boards/GJ/activity/entries?`+cursor+`"`) {
			t.Errorf("%s: not live at its own cursor", next)
		}
		f.exec(`INSERT INTO activity (board_id, ticket_id, at, interface, action) VALUES (1, 10, 1, 'system', 'new')`)
		if next = older(got.body); next == "" {
			break
		}
	}
	if len(seen) != 120 || len(slices.Compact(slices.Sorted(slices.Values(seen)))) != 120 || seen[0] != "120" || seen[119] != "1" {
		t.Errorf("paged %d entries, from %s to %s, want 120 to 1 once each", len(seen), seen[0], seen[len(seen)-1])
	}
	if bad := f.get("/boards/GJ/activity?cursor=x"); bad.status != http.StatusBadRequest {
		t.Errorf("bad cursor: status %d", bad.status)
	}
}
