package issueimport

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

const (
	question = "Import the open issues of the GitHub repository Zoo/Giraffe into the Backlog of board GJ"
	secret   = "ghp_" + "0123456789abcdefghijABCDEFGHIJ012345"
)

var (
	alice   = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	robot   = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	envUser = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeNoAdmin}
	start   = time.Date(2026, 12, 29, 9, 0, 0, 0, time.UTC)
)

type fakeGitHub struct {
	repository github.Repository
	pages      [][]github.Issue
	repoErr    error
	pageErr    error
	errPage    int
	calls      []string
	after      func()
}

func (g *fakeGitHub) Repository(_ context.Context, owner, name string) (github.Repository, error) {
	g.calls = append(g.calls, owner+"/"+name)
	return g.repository, g.repoErr
}

func (g *fakeGitHub) OpenIssues(_ context.Context, owner, name string, page int) (github.IssuePage, error) {
	g.calls = append(g.calls, fmt.Sprintf("%s/%s page %d", owner, name, page))
	if page == g.errPage {
		return github.IssuePage{}, g.pageErr
	}
	if g.after != nil {
		g.after()
	}
	return github.IssuePage{Issues: g.pages[page-1], More: page < len(g.pages)}, nil
}

type fakeBudget struct {
	allowed int
	asked   int
	err     error
}

func (b *fakeBudget) AllowScheduled(context.Context) (bool, error) {
	b.asked++
	return b.asked <= b.allowed, b.err
}

type fixture struct {
	t       *testing.T
	st      *store.Store
	svc     *Service
	tickets *ticket.Service
	stepUps *stepup.Service
	hub     *fakeGitHub
	budget  *fakeBudget
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	clock := func() time.Time { return start }
	f := &fixture{t: t, st: st, stepUps: stepup.New(st), budget: &fakeBudget{allowed: 100}}
	f.stepUps.Now = clock
	f.hub = &fakeGitHub{repository: github.Repository{ID: 77, Owner: "Zoo", Name: "Giraffe", DefaultBranch: "main"}, pages: [][]github.Issue{nil}}
	pipeline := write.New(st, clock)
	f.tickets = ticket.New(st, pipeline, func() int64 { return 1000 })
	f.svc = New(st, pipeline, f.stepUps, f.tickets)
	f.svc.GitHub, f.svc.Budget = f.hub, f.budget
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1)`)
	f.exec(`INSERT INTO board (id, key, name, repo_host, repo_owner, repo_name, repo_github_id, created_at, updated_at) VALUES (1, 'GJ', 'GJ', 'github.com', 'Zoo', 'Giraffe', 77, 1, 1), (2, 'OT', 'Other', 'github.com', 'Zoo', 'Giraffe', 77, 1, 1), (3, 'NO', 'Unlinked', NULL, NULL, NULL, NULL, 1, 1)`)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) SELECT b.id, a.id, 1 FROM board b, account a`)
	return f
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.st.Task.Reader.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) actor(p auth.Principal, stepUpID string) stepup.Actor {
	return stepup.Actor{Principal: p, Meta: write.Meta{Interface: write.InterfaceAPI}, StepUpID: stepUpID}
}

func (f *fixture) ask(key string, confirm bool) stepup.StepUp {
	f.t.Helper()
	_, err := f.svc.Run(context.Background(), f.actor(alice, ""), key, confirm)
	f.wantCode(err, contract.StepUpRequired)
	d, _ := errs.DetailsOf(err)
	asked, err := f.stepUps.Get(context.Background(), alice.AccountID, d.StepUpID)
	if err != nil {
		f.t.Fatal(err)
	}
	return asked
}

func (f *fixture) approved(key string, confirm bool) stepup.Actor {
	f.t.Helper()
	id := f.ask(key, confirm).ID
	res, err := f.st.Task.Writer.Exec(`INSERT INTO web_session (account_id, session_hash, epoch, created_at, expires_at, last_reauth_at) VALUES (1, randomblob(32), (SELECT epoch FROM instance), ?1, ?1 + 3600000, ?1)`, start.UnixMilli())
	if err != nil {
		f.t.Fatal(err)
	}
	session, _ := res.LastInsertId()
	if err := f.stepUps.Approve(context.Background(), id, session); err != nil {
		f.t.Fatal(err)
	}
	return f.actor(alice, id)
}

func (f *fixture) run(key string, confirm bool) (Result, error) {
	f.t.Helper()
	return f.svc.Run(context.Background(), f.approved(key, confirm), key, confirm)
}

func (f *fixture) mustRun(want Result) {
	f.t.Helper()
	if want.NeedsConfirmation == nil {
		want.NeedsConfirmation = []int64{}
	}
	want.Board, want.Repository = "GJ", f.hub.repository.Owner+"/"+f.hub.repository.Name
	got, err := f.run("GJ", false)
	if err != nil || !reflect.DeepEqual(got, want) {
		f.t.Fatalf("Run = %+v, %v, want %+v", got, err, want)
	}
}

func (f *fixture) show(ref string) ticket.Ticket {
	f.t.Helper()
	got, err := f.tickets.Show(context.Background(), alice.AccountID, ref)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

func (f *fixture) wantCode(err error, code contract.Code) {
	f.t.Helper()
	if contract.CodeOf(err) != code {
		f.t.Fatalf("err = %v, want %s", err, code)
	}
}

func issues(numbers ...int64) []github.Issue {
	out := make([]github.Issue, len(numbers))
	for i, n := range numbers {
		out[i] = github.Issue{Number: n, Title: fmt.Sprintf("Issue %d", n)}
	}
	return out
}

func TestImportMakesBacklogTicketsAndARerunNothing(t *testing.T) {
	f := newFixture(t)
	f.hub.pages = [][]github.Issue{
		{{Number: 3, Title: "Crash on start", Body: "It **breaks**", Labels: []string{"bug", "area: ui"}}},
		append(issues(9), issues(3)...),
	}
	if asked := f.ask("gj", false); asked.Description != question || asked.Action != "board.import_issues" {
		t.Errorf("the step-up shows %s %q", asked.Action, asked.Description)
	}
	if len(f.hub.calls) != 0 {
		t.Errorf("GitHub was asked before the confirmation: %q", f.hub.calls)
	}
	f.mustRun(Result{Imported: 2, Complete: true})
	if want := []string{"Zoo/Giraffe", "Zoo/Giraffe page 1", "Zoo/Giraffe page 2"}; !slices.Equal(f.hub.calls, want) {
		t.Errorf("calls = %q, want %q", f.hub.calls, want)
	}
	got := f.show("GJ-1")
	if got.Title != "Crash on start" || got.Description != "It **breaks**" || got.Column != ticket.Backlog || got.Priority != ticket.Medium || got.CreatedBy != "alice" ||
		!slices.Equal(got.Labels, []string{"area: ui", "bug"}) || len(got.Links) != 1 || got.Links[0].Kind != ticket.LinkIssue || got.Links[0].Value != "https://github.com/Zoo/Giraffe/issues/3" {
		t.Errorf("GJ-1 = %+v", got)
	}
	if got := f.show("GJ-2"); got.Title != "Issue 9" || got.Description != "" || got.Links[0].Value != "https://github.com/Zoo/Giraffe/issues/9" {
		t.Errorf("GJ-2 = %+v", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'ticket.create'`); n != 2 {
		t.Errorf("%d creations in the history, want 2", n)
	}
	if n := f.count(`SELECT COUNT(*) FROM activity WHERE action = 'board.import_issues' AND board_id = 1 AND message = 'Imported 2 open issues of the GitHub repository Zoo/Giraffe into board GJ'`); n != 1 {
		t.Errorf("%d import entries, want 1", n)
	}

	f.mustRun(Result{AlreadyImported: 2, Complete: true})
	f.hub.pages = [][]github.Issue{issues(3, 9, 10)}
	f.mustRun(Result{Imported: 1, AlreadyImported: 2, Complete: true})
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 3 {
		t.Errorf("%d tickets, want 3", n)
	}
	if got, err := f.run("OT", false); err != nil || got.Imported != 3 {
		t.Errorf("another board of the repository = %+v, %v, want its own 3 tickets", got, err)
	}
}

func TestAnyIssueLinkOfTheBoardCountsAsImported(t *testing.T) {
	f := newFixture(t)
	f.hub.repository.Name = "Okapi"
	f.hub.pages = [][]github.Issue{issues(1, 2, 3, 4, 5, 6, 7)}
	for i, value := range []string{
		"http://www.GitHub.com/zoo/giraffe/issues/1#issuecomment-5",
		"https://github.com/Zoo/Okapi/issues/2",
		"https://github.com/Zoo/Giraffe/issues/3/",
		"https://github.com/Zoo/Zebra/issues/4",
		"https://example.com/Zoo/Giraffe/issues/5",
	} {
		tk, err := f.tickets.Create(context.Background(), ticket.Actor{Principal: alice}, "GJ", ticket.Fields{Title: "By hand"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.tickets.AddLink(context.Background(), ticket.Actor{Principal: alice}, tk.Ref, ticket.NewLink{Kind: ticket.LinkIssue, Value: value}); err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			f.exec(`UPDATE ticket SET closed = 1, closed_at = 1 WHERE id = ?`, tk.ID)
		}
	}
	f.exec(`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (1, 'url', 'https://github.com/Zoo/Giraffe/issues/6', 1)`)
	f.mustRun(Result{Imported: 4, AlreadyImported: 3, Complete: true})
	if got := f.show("GJ-6").Links[0].Value; got != "https://github.com/Zoo/Okapi/issues/4" {
		t.Errorf("link = %s, want the repository's present name", got)
	}
}

func TestTheReserveStopsTheImportBetweenPages(t *testing.T) {
	f := newFixture(t)
	f.hub.pages = [][]github.Issue{issues(1), issues(2), issues(3)}
	f.budget.allowed = 1
	f.mustRun(Result{Imported: 2})
	if len(f.hub.calls) != 3 {
		t.Errorf("calls = %q, want two pages", f.hub.calls)
	}
	f.budget.asked, f.budget.allowed = 0, 2
	f.mustRun(Result{Imported: 1, AlreadyImported: 2, Complete: true})
	if f.budget.asked != 2 {
		t.Errorf("the reserve was checked %d times, want 2: not before the first page or after the last", f.budget.asked)
	}
	f.budget.err = errors.New("disk full")
	_, err := f.run("GJ", false)
	f.wantCode(err, contract.Internal)
}

func TestIssuesThatLookLikeSecretsNeedConfirmation(t *testing.T) {
	f := newFixture(t)
	f.hub.pages = [][]github.Issue{{
		{Number: 1, Title: "Fine"},
		{Number: 2, Title: "Leak", Body: "token " + secret},
		{Number: 3, Title: "Leak " + secret},
		{Number: 4, Title: "Leak", Labels: []string{"ok", secret}},
		{Number: 5, Title: "Fine too"},
	}}
	f.mustRun(Result{Imported: 2, NeedsConfirmation: []int64{2, 3, 4}, Complete: true})
	if n := f.count(`SELECT (SELECT COUNT(*) FROM ticket) + (SELECT COUNT(*) FROM label)`); n != 2 || f.show("GJ-2").Title != "Fine too" {
		t.Errorf("%d tickets and labels, want 2 numbered without a gap", n)
	}
	if asked := f.ask("GJ", true); asked.Description != question+", also those that look like they contain a credential" {
		t.Errorf("the step-up shows %q", asked.Description)
	}
	_, err := f.svc.Run(context.Background(), f.approved("GJ", false), "GJ", true)
	f.wantCode(err, contract.StepUpRequired)
	if got, err := f.run("GJ", true); err != nil || got.Imported != 3 || got.AlreadyImported != 2 || len(got.NeedsConfirmation) != 0 {
		t.Errorf("confirmed = %+v, %v", got, err)
	}
}

func TestAFailureOfGitHubImportsNothingAndKeepsTheStepUp(t *testing.T) {
	f := newFixture(t)
	f.hub.pages = [][]github.Issue{issues(1), issues(2)}
	a := f.approved("GJ", false)
	for name, tc := range map[string]struct {
		repo, page error
		code       contract.Code
		reason     string
	}{
		"no App":          {repo: github.ErrNotConfigured, code: contract.Conflict, reason: "no GitHub App"},
		"no repository":   {repo: &github.StatusError{Status: http.StatusNotFound}, code: contract.NotFound, reason: "no such repository"},
		"down":            {page: &github.StatusError{Status: http.StatusBadGateway}, code: contract.GitHubUnavailable, reason: "status 502"},
		"limited":         {page: &github.RateLimitError{RetryAt: time.Now().Add(time.Hour)}, code: contract.GitHubUnavailable, reason: "limits the calls"},
		"no permission":   {page: &github.StatusError{Status: http.StatusForbidden}, code: contract.GitHubUnavailable, reason: "read access to issues"},
		"issues are off":  {page: &github.StatusError{Status: http.StatusGone}, code: contract.GitHubUnavailable, reason: "turned on"},
		"App was refused": {page: fmt.Errorf("%w: %w", github.ErrAppRefused, &github.StatusError{Status: http.StatusNotFound}), code: contract.GitHubUnavailable, reason: "refuses the instance's GitHub App"},
	} {
		f.hub.repoErr, f.hub.pageErr, f.hub.errPage = tc.repo, tc.page, 2
		_, err := f.svc.Run(context.Background(), a, "GJ", false)
		d, _ := errs.DetailsOf(err)
		if contract.CodeOf(err) != tc.code || !strings.Contains(d.Reason, tc.reason) {
			t.Errorf("%s: %v, want %s with %q", name, err, tc.code, tc.reason)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 0 {
		t.Errorf("%d tickets, want none", n)
	}
	f.hub.repoErr, f.hub.errPage = nil, 0
	if got, err := f.svc.Run(context.Background(), a, "GJ", false); err != nil || got.Imported != 2 {
		t.Errorf("the same step-up afterwards = %+v, %v", got, err)
	}
}

func TestARetryIsReplayedWithoutGitHub(t *testing.T) {
	f := newFixture(t)
	f.hub.pages = [][]github.Issue{issues(1)}
	a := f.approved("GJ", false)
	a.Meta.RequestKey, a.Meta.RequestHash = "key", write.TextHash("body")
	first, err := f.svc.Run(context.Background(), a, "GJ", false)
	if err != nil {
		t.Fatal(err)
	}
	calls := len(f.hub.calls)
	f.exec(`UPDATE board SET repo_host = NULL, repo_owner = NULL, repo_name = NULL, repo_github_id = NULL`)
	again, err := f.svc.Run(context.Background(), a, "GJ", false)
	if err != nil || !reflect.DeepEqual(again, first) || len(f.hub.calls) != calls {
		t.Errorf("replay = %+v, %v with %d more calls, want %+v", again, err, len(f.hub.calls)-calls, first)
	}
}

func TestImportRefusalsAskGitHubNothing(t *testing.T) {
	f := newFixture(t)
	f.exec(`INSERT INTO board (id, key, name, repo_host, repo_owner, repo_name, repo_github_id, created_at, updated_at) VALUES (4, 'NM', 'Not a member', 'github.com', 'Zoo', 'Giraffe', 77, 1, 1)`)
	for name, tc := range map[string]struct {
		who  auth.Principal
		key  string
		code contract.Code
	}{
		"agent":          {robot, "GJ", contract.Forbidden},
		"no admin scope": {envUser, "GJ", contract.Forbidden},
		"nobody":         {auth.Principal{}, "GJ", contract.IdentityNotResolved},
		"unknown board":  {alice, "XX", contract.NotFound},
		"not a member":   {alice, "NM", contract.NotFound},
		"not linked":     {alice, "NO", contract.Conflict},
	} {
		if _, err := f.svc.Run(context.Background(), f.actor(tc.who, ""), tc.key, false); contract.CodeOf(err) != tc.code {
			t.Errorf("%s: %v, want %s", name, err, tc.code)
		}
	}
	pending := f.ask("GJ", false).ID
	for _, id := range []string{pending, "NOSUCHSTEPUP"} {
		_, err := f.svc.Run(context.Background(), f.actor(alice, id), "GJ", false)
		f.wantCode(err, contract.StepUpRequired)
	}
	if len(f.hub.calls) != 0 {
		t.Errorf("calls = %q", f.hub.calls)
	}
}

func TestAnotherRepositoryIsNeverImported(t *testing.T) {
	f := newFixture(t)
	f.hub.pages = [][]github.Issue{issues(1)}
	a := f.approved("GJ", false)
	f.hub.repository.ID = 78
	_, err := f.svc.Run(context.Background(), a, "GJ", false)
	f.wantCode(err, contract.Conflict)
	f.hub.repository.ID = 77
	f.hub.after = func() { f.exec(`UPDATE board SET repo_name = 'Zebra', repo_github_id = 5 WHERE id = 1`) }
	_, err = f.svc.Run(context.Background(), a, "GJ", false)
	f.wantCode(err, contract.Conflict)
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != 0 {
		t.Errorf("%d tickets, want none", n)
	}
}

func TestALongImportReservesItsNumbers(t *testing.T) {
	f := newFixture(t)
	numbers := make([]int64, 250)
	for i := range numbers {
		numbers[i] = int64(i + 1)
	}
	f.hub.pages = [][]github.Issue{issues(numbers...)}
	f.mustRun(Result{Imported: 250, Complete: true})
	var mark int64
	err := f.st.SecurityRead(context.Background(), func(sec *store.Security) error {
		var err error
		mark, err = sec.HighWater(context.Background(), "GJ", store.CounterTicket)
		return err
	})
	if err != nil || mark != 300 {
		t.Errorf("high-water mark = %d, %v, want 300", mark, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM (SELECT number, ROW_NUMBER() OVER (ORDER BY "rank") AS place FROM ticket) WHERE number = place`); n != 250 {
		t.Errorf("%d tickets are in the order of their issues, want 250", n)
	}
}

func TestAnImportThatBrokeOffIsContinuedWithTheSameStepUp(t *testing.T) {
	f := newFixture(t)
	numbers := make([]int64, batchSize+10)
	for i := range numbers {
		numbers[i] = int64(i + 1)
	}
	f.hub.pages = [][]github.Issue{issues(numbers...)}
	a := f.approved("GJ", false)
	a.Meta.RequestKey, a.Meta.RequestHash = "key", write.TextHash("body")
	f.exec(`CREATE TRIGGER broken BEFORE INSERT ON ticket WHEN NEW.number = 30 BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if _, err := f.svc.Run(context.Background(), a, "GJ", false); err == nil {
		t.Fatal("want an error")
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != batchSize {
		t.Errorf("%d tickets, want the first %d", n, batchSize)
	}
	f.exec(`DROP TRIGGER broken`)
	got, err := f.svc.Run(context.Background(), a, "GJ", false)
	if err != nil || got.Imported != 10 || got.AlreadyImported != batchSize {
		t.Errorf("continued = %+v, %v", got, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM ticket`); n != len(numbers) || f.show("GJ-35").Title != "Issue 35" {
		t.Errorf("%d tickets, want %d", n, len(numbers))
	}
}

func TestATextWithoutRoomIsShortened(t *testing.T) {
	f := newFixture(t)
	long := strings.Repeat("ü", 40_000)
	f.hub.pages = [][]github.Issue{{
		{Number: 1, Title: strings.Repeat("é", 201), Body: long, Labels: []string{" a\tb ", "", "."}},
		{Number: 2, Title: "\u0007 "},
		{Number: 3, Title: "Two\r\nlines"},
	}}
	f.mustRun(Result{Imported: 3, Complete: true})
	got := f.show("GJ-1")
	if got.Title != strings.Repeat("é", 199)+"…" || !slices.Equal(got.Labels, []string{"a b"}) {
		t.Errorf("title %q, labels %q", got.Title, got.Labels)
	}
	rest, ok := strings.CutSuffix(got.Description, "…\n\nThe rest is in the original issue: https://github.com/Zoo/Giraffe/issues/1")
	if !ok || len(got.Description) > 65536 || len(got.Description) < 65535 || !strings.HasPrefix(long, rest) {
		t.Errorf("description of %d bytes ends in %q", len(got.Description), got.Description[len(got.Description)-90:])
	}
	if a, b := f.show("GJ-2").Title, f.show("GJ-3").Title; a != "Issue #2" || b != "Two  lines" {
		t.Errorf("titles %q and %q", a, b)
	}
}
