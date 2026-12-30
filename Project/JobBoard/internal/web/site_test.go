package web

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/events"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/activity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/review"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

type fixture struct {
	t        *testing.T
	site     *Site
	store    *store.Store
	pipeline *write.Pipeline
	tokens   *token.Service
	passkeys *passkey.Service
	signIns  *clisignin.Service
	stepUps  *stepup.Service
	models   *catalogue.Service
	tickets  *ticket.Service
	claims   *claim.Service
	keys     int
	origin   string
	cookie   string
	client   http.Client
}

func newFixture(t *testing.T, extra ...func(*Site, *api.Router)) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	for _, q := range []string{
		`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`,
		`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'bob', 'bob', 'human', 1)`,
		`INSERT INTO board (id, key, name, created_at, updated_at, archived_at) VALUES (1, 'GJ', 'Giraffe <script>alert(1)</script>', 1, 1, NULL), (2, 'SEC', 'Secret plans', 1, 1, NULL), (3, 'OLD', 'Archived board', 1, 1, 2)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (3, 1, 1)`,
		`INSERT INTO ticket (id, board_id, number, title, rank, created_at, updated_at) VALUES (10, 1, 42, 'Answer', 'a0', 1, 1)`,
		`UPDATE board SET next_ticket_number = 43 WHERE id = 1`,
	} {
		if _, err := st.Task.Writer.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	logger := api.NewLogger(io.Discard, false)
	pipeline := write.New(st, time.Now)
	hub := events.NewHub(events.HubOptions{Logger: logger})
	hub.Attach(pipeline)
	sessions := session.NewService(st, nil)
	sessions.Logger = logger
	tokens := token.NewService(st, nil)
	tokens.Logger = logger
	passkeys := passkey.New(st, sessions)
	passkeys.Logger = logger
	signIns := clisignin.New(st, tokens)
	stepUps := stepup.New(st)
	itime := func() int64 { return 1 }
	tickets := ticket.New(st, pipeline, itime)
	claims := claim.New(st, pipeline, tickets, itime)
	models := catalogue.New(st, pipeline)
	site, err := New()
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	routes := []func(*api.Router){site.Routes}
	for _, reg := range extra {
		routes = append(routes, func(r *api.Router) { reg(site, r) })
	}
	srv, err := api.New(api.Options{
		Host:          "127.0.0.1",
		Logger:        logger,
		Authenticator: api.NewAuthenticator(tokens, sessions),
		Deps: api.Deps{
			Boards: board.New(st, pipeline, stepUps), Events: events.NewFeed(st, hub),
			Passkeys: passkeys, WebSessions: sessions, Tokens: tokens, CLISignIns: signIns, StepUps: stepUps,
			Tickets: tickets, Claims: claims, Epics: epic.New(st, pipeline, tickets, stepUps), Reviews: review.New(claims), Catalogue: models, Activity: activity.New(st),
		},
		Routes: routes,
	})
	if err != nil {
		t.Fatalf("api.New: %v", err)
	}
	passkeys.Origins = []string{passkey.LocalOrigin(srv.Port())}
	served := make(chan error, 1)
	go func() { served <- srv.Serve() }()
	t.Cleanup(func() {
		_ = srv.Close()
		if err := <-served; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	created, err := sessions.Create(ctx, 1, session.Client{SourceIP: "127.0.0.1"})
	if err != nil {
		t.Fatalf("sessions.Create: %v", err)
	}
	return &fixture{
		t: t, models: models, tickets: tickets, claims: claims, site: site, store: st, pipeline: pipeline, tokens: tokens, passkeys: passkeys, signIns: signIns, stepUps: stepUps, cookie: created.Value,
		origin: "http://" + srv.Addrs()[0].String(),
		client: http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}
}

type answer struct {
	status int
	header http.Header
	body   string
}

func (f *fixture) call(method, path, cookie string, body url.Values, headers ...string) answer {
	f.t.Helper()
	var rd io.Reader
	if body != nil {
		rd = strings.NewReader(body.Encode())
	}
	req, err := http.NewRequestWithContext(context.Background(), method, f.origin+path, rd)
	if err != nil {
		f.t.Fatal(err)
	}
	req.Host = strings.TrimPrefix(f.passkeys.Origins[0], "http://")
	if body != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if cookie != "" {
		req.Header.Set("Cookie", session.CookieName+"="+cookie)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := f.client.Do(req)
	if err != nil {
		f.t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		f.t.Fatal(err)
	}
	return answer{status: resp.StatusCode, header: resp.Header, body: string(raw)}
}

func (f *fixture) get(path string, headers ...string) answer {
	f.t.Helper()
	return f.call(http.MethodGet, path, f.cookie, nil, headers...)
}

func wantPageHeaders(t *testing.T, name string, h http.Header) {
	t.Helper()
	for key, want := range map[string]string{
		"Content-Security-Policy": "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "no-referrer",
		"Cache-Control":           "no-store",
	} {
		if got := h.Get(key); got != want {
			t.Errorf("%s: %s = %q, want %q", name, key, got, want)
		}
	}
}

func failingRoute(s *Site, r *api.Router) {
	s.handle(r, http.MethodGet, "/test/fail/{kind}", func(_ http.ResponseWriter, req *http.Request, _ auth.Principal) error {
		switch req.PathValue("kind") {
		case "missing":
			return errs.With(errs.ErrNotFound, errs.Details{Reason: "no such <b>board</b>"})
		case "limited":
			return errs.With(errs.ErrRateLimited, errs.Details{RetryAfter: 1500 * time.Millisecond})
		}
		return io.ErrUnexpectedEOF
	})
	s.handle(r, http.MethodGet, "/test/panic", func(http.ResponseWriter, *http.Request, auth.Principal) error {
		panic("boom")
	})
}

func TestSecurityHeadersOnEveryAnswer(t *testing.T) {
	f := newFixture(t, failingRoute)
	for name, got := range map[string]answer{
		"home":         f.get("/"),
		"fragment":     f.get("/fragments/boards"),
		"error":        f.get("/test/fail/missing"),
		"htmx error":   f.get("/test/fail/missing", "HX-Request", "true"),
		"panic":        f.get("/test/panic"),
		"sign-in":      f.call(http.MethodGet, "/signin", "", nil),
		"join":         f.call(http.MethodGet, "/join", "", nil),
		"passkeys":     f.get("/account/passkeys"),
		"security log": f.get("/security-log"),
		"status":       f.get("/status"),
		"board":        f.get("/boards/GJ"),
		"archive":      f.get("/boards/GJ/archive"),
		"activity":     f.get("/boards/GJ/activity"),
		"ticket":       f.get("/tickets/GJ-42"),
		"redirect":     f.call(http.MethodGet, "/", "", nil),
		"htmx sign-in": f.call(http.MethodGet, "/", "", nil, "HX-Request", "true"),
	} {
		wantPageHeaders(t, name, got.header)
	}
}

func TestSecurityHeadersWhenTheErrorPageFails(t *testing.T) {
	f := newFixture(t, func(s *Site, r *api.Router) {
		failingRoute(s, r)
		delete(s.pages, "error")
	})
	got := f.get("/test/fail/missing")
	if got.status != http.StatusInternalServerError || strings.Contains(got.body, "no page") {
		t.Errorf("status %d body %s", got.status, got.body)
	}
	wantPageHeaders(t, "failed error page", got.header)
}

func TestHomeListsTheMembersActiveBoards(t *testing.T) {
	f := newFixture(t)
	got := f.get("/")
	if got.status != http.StatusOK || got.header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("status %d, type %q, body %s", got.status, got.header.Get("Content-Type"), got.body)
	}
	for _, want := range []string{"<!DOCTYPE html>", "GJ", "Giraffe &lt;script&gt;alert(1)&lt;/script&gt;", "Signed in as <strong>alice</strong>", `<meta name="csrf-token" content="` + session.CSRFToken(f.cookie) + `">`} {
		if !strings.Contains(got.body, want) {
			t.Errorf("home lacks %q:\n%s", want, got.body)
		}
	}
	for _, unwanted := range []string{"Secret plans", "Archived board", "data-live-stream"} {
		if strings.Contains(got.body, unwanted) {
			t.Errorf("home shows %q", unwanted)
		}
	}
}

func TestHomeWithoutBoards(t *testing.T) {
	f := newFixture(t)
	if _, err := f.store.Task.Writer.ExecContext(context.Background(), `DELETE FROM board_member`); err != nil {
		t.Fatal(err)
	}
	got := f.get("/")
	if got.status != http.StatusOK || !strings.Contains(got.body, "not a member of any board") || strings.Contains(got.body, "<table>") {
		t.Fatalf("status %d body %s", got.status, got.body)
	}
}

func TestHTMXGetsFragments(t *testing.T) {
	f := newFixture(t)
	content := f.get("/", "HX-Request", "true")
	if content.status != http.StatusOK || !strings.Contains(content.body, "<h1>Boards</h1>") || strings.Contains(content.body, "<html") {
		t.Errorf("content fragment: status %d body %s", content.status, content.body)
	}
	if !strings.Contains(strings.Join(content.header.Values("Vary"), ","), "HX-Request") {
		t.Errorf("Vary = %q", content.header.Values("Vary"))
	}
	for _, header := range []string{"HX-Boosted", "HX-History-Restore-Request"} {
		if got := f.get("/", "HX-Request", "true", header, "true"); !strings.Contains(got.body, "<html") {
			t.Errorf("%s: want the whole page, got %s", header, got.body)
		}
	}
	list := f.get("/fragments/boards", "HX-Request", "true")
	if list.status != http.StatusOK || !strings.HasPrefix(list.body, `<div id="board-list">`) || !strings.Contains(list.body, "GJ") {
		t.Errorf("board list: status %d body %s", list.status, list.body)
	}
}

func TestSignedOutIsSentToSignIn(t *testing.T) {
	writeRoute := func(s *Site, r *api.Router) {
		s.handle(r, http.MethodPost, "/test/write", func(http.ResponseWriter, *http.Request, auth.Principal) error { return nil })
	}
	f := newFixture(t, writeRoute, failingRoute)
	unknown, _ := session.NewValue()
	for _, c := range []struct {
		name, method, path, cookie, want string
	}{
		{"home", http.MethodGet, "/", "", "/signin"},
		{"unknown session", http.MethodGet, "/", unknown, "/signin"},
		{"deep link", http.MethodGet, "/test/fail/x?a=1&b=2", "", "/signin?next=%2Ftest%2Ffail%2Fx%3Fa%3D1%26b%3D2"},
		{"write", http.MethodPost, "/test/write", "", "/signin"},
	} {
		got := f.call(c.method, c.path, c.cookie, nil)
		if got.status != http.StatusSeeOther || got.header.Get("Location") != c.want {
			t.Errorf("%s: status %d Location %q, want 303 %q", c.name, got.status, got.header.Get("Location"), c.want)
		}
	}
	for current, want := range map[string]string{
		f.origin + "/test/page?x=1": "/signin?next=%2Ftest%2Fpage%3Fx%3D1",
		f.origin + "/":              "/signin",
		"":                          "/signin",
		"::not a url":               "/signin",
	} {
		got := f.call(http.MethodGet, "/fragments/boards", "", nil, "HX-Request", "true", "HX-Current-URL", current)
		if got.status != http.StatusUnauthorized || got.header.Get("HX-Redirect") != want || got.body != "" {
			t.Errorf("htmx from %q: status %d HX-Redirect %q body %q", current, got.status, got.header.Get("HX-Redirect"), got.body)
		}
	}
}

func TestPagesNeedAWebSession(t *testing.T) {
	f := newFixture(t)
	issued, err := f.tokens.Issue(context.Background(), 1, "", time.Time{}, 0)
	if err != nil {
		t.Fatal(err)
	}
	got := f.call(http.MethodGet, "/", "", nil, "Authorization", "Bearer "+issued.Token)
	if got.status != http.StatusSeeOther || got.header.Get("Location") != "/signin" {
		t.Fatalf("bearer token: status %d Location %q", got.status, got.header.Get("Location"))
	}
}

func TestWritesNeedTheCSRFToken(t *testing.T) {
	writes := 0
	f := newFixture(t, func(s *Site, r *api.Router) {
		s.handle(r, http.MethodPost, "/test/write", func(w http.ResponseWriter, _ *http.Request, _ auth.Principal) error {
			writes++
			w.WriteHeader(http.StatusNoContent)
			return nil
		})
	})
	other, _ := session.NewValue()
	for name, headers := range map[string][]string{
		"no token":                {"Idempotency-Key", "k"},
		"wrong token":             {"Idempotency-Key", "k", "X-CSRF-Token", "x"},
		"another session's token": {"Idempotency-Key", "k", "X-CSRF-Token", session.CSRFToken(other)},
	} {
		for _, htmx := range []bool{false, true} {
			if htmx {
				headers = append(headers, "HX-Request", "true")
			}
			got := f.call(http.MethodPost, "/test/write", f.cookie, url.Values{"a": {"1"}}, headers...)
			if got.status != http.StatusForbidden || !strings.Contains(got.body, "CSRF") {
				t.Errorf("%s (htmx %v): status %d body %s", name, htmx, got.status, got.body)
			}
			wantPageHeaders(t, name, got.header)
		}
	}
	if writes != 0 {
		t.Fatalf("%d refused writes reached the handler", writes)
	}
	csrf := session.CSRFToken(f.cookie)
	if got := f.call(http.MethodPost, "/test/write", f.cookie, nil, "X-CSRF-Token", csrf); got.status != http.StatusBadRequest {
		t.Errorf("no request key: status %d", got.status)
	}
	if got := f.call(http.MethodPost, "/test/write", f.cookie, nil, "X-CSRF-Token", csrf, "Idempotency-Key", "k1"); got.status != http.StatusNoContent {
		t.Errorf("header token: status %d body %s", got.status, got.body)
	}
	if got := f.call(http.MethodPost, "/test/write", f.cookie, url.Values{"csrf_token": {csrf}}, "Idempotency-Key", "k2"); got.status != http.StatusNoContent {
		t.Errorf("form token: status %d body %s", got.status, got.body)
	}
	if writes != 2 {
		t.Errorf("writes = %d, want 2", writes)
	}
}

func TestErrorPages(t *testing.T) {
	f := newFixture(t, failingRoute)
	missing := f.get("/test/fail/missing")
	if missing.status != http.StatusNotFound || !strings.Contains(missing.body, "no such &lt;b&gt;board&lt;/b&gt;") || !strings.Contains(missing.body, "<strong>alice</strong>") {
		t.Errorf("page: status %d body %s", missing.status, missing.body)
	}
	notice := f.get("/test/fail/missing", "HX-Request", "true")
	if notice.status != http.StatusNotFound || !strings.Contains(notice.body, "no such <b>board</b>") || notice.header.Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Errorf("htmx: status %d type %q body %s", notice.status, notice.header.Get("Content-Type"), notice.body)
	}
	limited := f.get("/test/fail/limited")
	if limited.status != http.StatusTooManyRequests || limited.header.Get("Retry-After") != "2" {
		t.Errorf("limited: status %d Retry-After %q", limited.status, limited.header.Get("Retry-After"))
	}
	internal := f.get("/test/fail/internal")
	if internal.status != http.StatusInternalServerError || strings.Contains(internal.body, io.ErrUnexpectedEOF.Error()) {
		t.Errorf("internal: status %d body %s", internal.status, internal.body)
	}
}
