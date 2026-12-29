package web

import (
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

var (
	archivedRow = regexp.MustCompile(`id="archive-(GJ-\d+)"`)
	olderLink   = regexp.MustCompile(`id="(?:archive|activity)-older" href="([^"]+)"`)
)

func archivedIn(html string) []string {
	var out []string
	for _, m := range archivedRow.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

func older(html string) string {
	m := olderLink.FindStringSubmatch(html)
	if m == nil {
		return ""
	}
	return strings.ReplaceAll(m[1], "&amp;", "&")
}

func (f *fixture) closed(number int, title string, at int64) {
	f.t.Helper()
	f.addTicket(number, title, ticket.Review, fmt.Sprintf("a%d", number))
	f.exec(`UPDATE ticket SET closed = 1, closed_at = ?, closed_by = 1, close_reason = 'duplicate' WHERE number = ?`, at, number)
}

func TestArchiveListsClosedTickets(t *testing.T) {
	f := newFixture(t)
	if got := f.get("/boards/GJ/archive"); got.status != http.StatusOK || !strings.Contains(got.body, "No tickets are closed.") {
		t.Fatalf("empty: status %d body %s", got.status, got.body)
	}
	f.closed(1, "Old <b>login</b>", 1000)
	f.closed(2, "Newer", 1700000000000)
	f.exec(`UPDATE ticket SET closed_by = NULL, close_reason = NULL WHERE number = 1`)
	got := f.get("/boards/gj/archive")
	if rows := archivedIn(got.body); got.status != http.StatusOK || !slices.Equal(rows, []string{"GJ-2", "GJ-1"}) {
		t.Fatalf("status %d, rows %v", got.status, rows)
	}
	text := plainText(got.body)
	for _, want := range []string{"GJ-2 Newer Medium Review 2023-11-14 22:13 UTC alice duplicate Reopen GJ-2", "GJ-1 Old &lt;b&gt;login&lt;/b&gt; Medium Review 1970-01-01 00:00 UTC JobBoard Reopen GJ-1"} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	for _, want := range []string{`data-live-stream="/api/v1/boards/GJ/events"`, `data-live-src="/boards/GJ/archive/tickets" data-live-on="ticket board">`, `href="/tickets/GJ-1"`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
	if board := f.get("/boards/GJ"); !strings.Contains(board.body, `href="/boards/GJ/archive"`) || !strings.Contains(board.body, `href="/boards/GJ/activity"`) {
		t.Error("the board does not link its archive and activity")
	}
}

func TestArchiveSearch(t *testing.T) {
	f := newFixture(t)
	f.closed(1, "Old login", 1)
	f.closed(2, "Newer", 2)
	got := f.get("/boards/GJ/archive?q=+login+")
	if rows := archivedIn(got.body); !slices.Equal(rows, []string{"GJ-1"}) {
		t.Errorf("rows %v, want GJ-1", rows)
	}
	for _, want := range []string{`name="q" value="login"`, `data-live-src="/boards/GJ/archive/tickets?q=login" data-live-on="ticket board comment"`, `hx-post="/boards/GJ/archive/GJ-1/reopen?q=login"`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("no %q in\n%s", want, got.body)
		}
	}
	if none := f.get("/boards/GJ/archive?q=nothing"); !strings.Contains(none.body, "No closed ticket matches.") {
		t.Errorf("no match: %s", none.body)
	}
	if bad := f.get("/boards/GJ/archive?q=%21"); bad.status != http.StatusOK || !strings.Contains(bad.body, "Text: must hold at least one letter or digit.") || strings.Contains(bad.body, "data-live-src") {
		t.Errorf("a search without words: status %d body %s", bad.status, bad.body)
	}
}

func TestArchivePaging(t *testing.T) {
	f := newFixture(t)
	f.exec(`WITH RECURSIVE n(i) AS (SELECT 100 UNION ALL SELECT i + 1 FROM n WHERE i < 219)
		INSERT INTO ticket (board_id, number, title, stage, "rank", closed, closed_at, created_at, updated_at) SELECT 1, i, 'Shut', 'done', 'a0', 1, i / 7, 1, 1 FROM n`)
	var seen []string
	next := "/boards/GJ/archive?q=shut"
	for range 4 {
		got := f.get(next)
		rows := archivedIn(got.body)
		seen = append(seen, rows...)
		if strings.Contains(got.body, `id="archive-newest" href="/boards/GJ/archive?q=shut"`) != strings.Contains(next, "cursor=") {
			t.Errorf("%s: wrong link to the newest", next)
		}
		if next = older(got.body); next == "" {
			break
		}
	}
	if len(seen) != 120 || len(slices.Compact(slices.Sorted(slices.Values(seen)))) != 120 || seen[0] != "GJ-219" || seen[119] != "GJ-100" {
		t.Errorf("paged %d rows, from %s to %s, want GJ-219 to GJ-100 once each", len(seen), seen[0], seen[len(seen)-1])
	}
	if bad := f.get("/boards/GJ/archive?cursor=x"); bad.status != http.StatusBadRequest {
		t.Errorf("bad cursor: status %d", bad.status)
	}
}

func TestReopenFromTheArchive(t *testing.T) {
	f := newFixture(t)
	f.closed(1, "One", 1)
	f.closed(2, "Two", 2)
	got := f.submit("/boards/gj/archive/gj-1/reopen", nil)
	if rows := archivedIn(got.body); got.status != http.StatusOK || !slices.Equal(rows, []string{"GJ-2"}) {
		t.Fatalf("status %d rows %v body %s", got.status, rows, got.body)
	}
	if !strings.Contains(got.body, `<p id="archive-status" hx-swap-oob="innerHTML"><a href="/tickets/GJ-1">GJ-1</a> is open again, in Backlog.</p>`) {
		t.Errorf("no word of the reopened ticket:\n%s", got.body)
	}
	f.wantPlace(1, ticket.Backlog, "")
	if made := f.text(`SELECT action || ' ' || interface FROM activity ORDER BY id DESC LIMIT 1`); made != "ticket.reopen web" {
		t.Errorf("activity = %q", made)
	}
	for path, want := range map[string]int{
		"/boards/GJ/archive/GJ-1/reopen":   http.StatusConflict,
		"/boards/GJ/archive/GJ-99/reopen":  http.StatusNotFound,
		"/boards/GJ/archive/SEC-1/reopen":  http.StatusNotFound,
		"/boards/SEC/archive/SEC-1/reopen": http.StatusNotFound,
		"/boards/GJ/archive/x/reopen":      http.StatusBadRequest,
	} {
		if got := f.submit(path, nil); got.status != want {
			t.Errorf("%s: status %d, want %d", path, got.status, want)
		}
	}
}

func TestArchiveAndActivityAreForMembers(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"archive", "archive/tickets", "activity", "activity/entries"} {
		for _, board := range []string{"SEC", "NOPE"} {
			if got := f.get("/boards/" + board + "/" + path); got.status != http.StatusNotFound || strings.Contains(got.body, "Secret") {
				t.Errorf("%s of %s: status %d", path, board, got.status)
			}
		}
		if got := f.call(http.MethodGet, "/boards/GJ/"+path, "", nil); got.status != http.StatusSeeOther {
			t.Errorf("%s signed out: status %d", path, got.status)
		}
	}
}
