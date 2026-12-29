package web

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/securitylog"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

var (
	securityEntry = regexp.MustCompile(`<tr id="security-(\d+)">`)
	securityOlder = regexp.MustCompile(`id="security-older" href="([^"]+)"`)
	logged        = time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
)

func newSecurityLogFixture(t *testing.T, entries ...store.SecurityEvent) *fixture {
	t.Helper()
	f := newFixture(t)
	f.site.deps.SecurityLog = securitylog.New(f.store)
	f.logEvents(entries...)
	return f
}

func (f *fixture) logEvents(entries ...store.SecurityEvent) {
	f.t.Helper()
	ctx := context.Background()
	err := f.store.SecurityWrite(ctx, func(sec *store.Security) error {
		for _, e := range entries {
			if err := sec.AppendEvent(ctx, e); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

func entriesIn(html string) []string {
	out := []string{}
	for _, m := range securityEntry.FindAllStringSubmatch(html, -1) {
		out = append(out, m[1])
	}
	return out
}

func TestSecurityLogShowsWhatWasRecorded(t *testing.T) {
	f := newSecurityLogFixture(t,
		store.SecurityEvent{At: logged, Event: "signin.fail", SourceIP: "192.0.2.7"},
		store.SecurityEvent{At: logged.Add(5 * time.Second), Event: "takeover", AccountName: "alice", TokenID: 7, SessionID: 9, Interface: "cli", SourceIP: "::1", BoardKey: "GJ", Details: json.RawMessage(`{"reason":"</code><script>x</script>"}`)},
		store.SecurityEvent{At: logged.Add(time.Minute), Event: "signin.ok", AccountName: "bob", SessionID: 3, Interface: "carrier pigeon"},
	)
	got := f.get("/security-log")
	wantText(t, "page", got, http.StatusOK, []string{
		"<h1>Security log</h1>", `href="/security-log"`, `href="/status"`,
		"<code>{&#34;reason&#34;:&#34;&lt;/code&gt;&lt;script&gt;x&lt;/script&gt;&#34;}</code>",
	}, []string{"security-older", "security-newest", "Clear the filter"})
	if ids := entriesIn(got.body); !slices.Equal(ids, []string{"3", "2", "1"}) {
		t.Errorf("entries %v, want the newest first", ids)
	}
	text := plainText(got.body)
	for _, want := range []string{
		"2026-06-01 12:01:00 UTC signin.ok bob carrier pigeon session 3",
		"2026-06-01 12:00:05 UTC takeover alice GJ command line ::1 token 7, session 9 {",
		"2026-06-01 12:00:00 UTC signin.fail 192.0.2.7",
	} {
		if !strings.Contains(text, want) {
			t.Errorf("no %q in\n%s", want, text)
		}
	}
	if problems := inlineProblems(got.body); len(problems) != 0 {
		t.Errorf("inline code: %v", problems)
	}
	wantPageHeaders(t, "security log", got.header)
}

func TestSecurityLogFilters(t *testing.T) {
	f := newSecurityLogFixture(t,
		store.SecurityEvent{At: logged, Event: "signin.ok", AccountName: "alice"},
		store.SecurityEvent{At: logged.Add(time.Second), Event: "takeover", AccountName: "alice", BoardKey: "GJ"},
		store.SecurityEvent{At: logged.Add(time.Minute), Event: "takeover", AccountName: "bob", BoardKey: "GJ"},
		store.SecurityEvent{At: logged.Add(time.Hour), Event: "redact", AccountName: "bob", BoardKey: "OPS"},
	)
	for query, want := range map[string][]string{
		"event=takeover":                             {"3", "2"},
		"account=+alice+":                            {"2", "1"},
		"board=gj":                                   {"3", "2"},
		"since=2026-06-01T12%3A01":                   {"4", "3"},
		"since=2026-06-01T12%3A00%3A01":              {"4", "3", "2"},
		"since=2026-06-01T14%3A01%3A00%2B02%3A00":    {"4", "3"},
		"event=takeover&account=bob&board=GJ&since=": {"3"},
		"event=&account=&board=&since=":              {"4", "3", "2", "1"},
		"event=nothing":                              {},
	} {
		got := f.get("/security-log?" + query)
		if ids := entriesIn(got.body); got.status != http.StatusOK || !slices.Equal(ids, want) {
			t.Errorf("%s: status %d entries %v, want %v", query, got.status, ids, want)
		}
	}
	wantText(t, "form", f.get("/security-log?event=redact&account=bob&board=ops&since=2026-06-01T14:01:00%2B02:00"), http.StatusOK, []string{
		`name="event" value="redact"`, `name="account" value="bob"`, `name="board" value="ops"`, `name="since" value="2026-06-01T12:01:00"`, "Clear the filter",
	}, nil)
	wantText(t, "no match", f.get("/security-log?event=nothing"), http.StatusOK, []string{"No entry matches this filter."}, nil)
	wantText(t, "bad since", f.get("/security-log?since=yesterday"), http.StatusOK, []string{
		`role="alert"`, "Since: must be an RFC 3339 time", `name="since" value=""`, "Clear the filter",
	}, []string{"security-entries"})
}

func TestSecurityLogPaging(t *testing.T) {
	entries := make([]store.SecurityEvent, 120)
	for i := range entries {
		entries[i] = store.SecurityEvent{At: logged.Add(time.Duration(i/7) * time.Second), Event: "signin.ok"}
	}
	f := newSecurityLogFixture(t, entries...)
	const first = "/security-log?event=signin.ok&since=2026-06-01T12%3A00"
	var seen []string
	next := first
	for range 4 {
		got := f.get(next)
		seen = append(seen, entriesIn(got.body)...)
		if strings.Contains(got.body, `id="security-newest" href="`+strings.ReplaceAll(first, "&", "&amp;")+`"`) != strings.Contains(next, "cursor=") {
			t.Errorf("%s: wrong link to the newest", next)
		}
		f.logEvents(store.SecurityEvent{At: logged.Add(time.Hour), Event: "signin.ok"})
		m := securityOlder.FindStringSubmatch(got.body)
		if m == nil {
			break
		}
		next = strings.ReplaceAll(m[1], "&amp;", "&")
	}
	if len(seen) != 120 || len(slices.Compact(slices.Sorted(slices.Values(seen)))) != 120 || seen[0] != "120" || seen[119] != "1" {
		t.Errorf("paged %d entries: %v, want 120 to 1 once each", len(seen), seen)
	}
	if bad := f.get("/security-log?cursor=x"); bad.status != http.StatusBadRequest {
		t.Errorf("bad cursor: status %d", bad.status)
	}
}

func TestSecurityLogIsEmpty(t *testing.T) {
	wantText(t, "empty", newSecurityLogFixture(t).get("/security-log"), http.StatusOK, []string{"The security log is empty."}, []string{"<table"})
}

func TestSecurityLogAndStatusAreForHumans(t *testing.T) {
	f := newStatusFixture(t)
	f.site.deps.SecurityLog = securitylog.New(f.store)
	issued, err := f.tokens.Issue(context.Background(), 3, "robot", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	robot := f.robot()
	robot.SessionID = f.alice().SessionID
	for path, page := range map[string]pageHandler{"/security-log": f.site.securityLog, "/status": f.site.status} {
		if got := f.call(http.MethodGet, path, "", nil); got.status != http.StatusSeeOther || !strings.HasPrefix(got.header.Get("Location"), "/signin") {
			t.Errorf("%s signed out: status %d", path, got.status)
		}
		if got := f.call(http.MethodGet, path, "", nil, "Authorization", "Bearer "+issued.Token); got.status != http.StatusSeeOther {
			t.Errorf("%s with an agent token: status %d", path, got.status)
		}
		if err := page(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, path, nil), robot); contract.CodeOf(err) != contract.Forbidden {
			t.Errorf("%s for an agent: %v", path, err)
		}
	}
}

func TestSecurityLogAndStatusNeedTheirServices(t *testing.T) {
	f := newFixture(t)
	for _, path := range []string{"/security-log", "/status"} {
		if got := f.get(path); got.status != http.StatusInternalServerError {
			t.Errorf("%s: status %d", path, got.status)
		}
	}
}
