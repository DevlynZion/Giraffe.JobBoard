package pullrequest

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/storetest"
)

var (
	alice = auth.Principal{AccountID: 1, Kind: auth.KindHuman, Name: "alice", Scope: auth.ScopeFull}
	robot = auth.Principal{AccountID: 2, Kind: auth.KindAgent, Name: "robot", Scope: auth.ScopeFull}
	bob   = auth.Principal{AccountID: 3, Kind: auth.KindHuman, Name: "bob", Scope: auth.ScopeFull}
)

type fixture struct {
	t        *testing.T
	st       *store.Store
	pipeline *write.Pipeline
	svc      *Service

	mu      sync.Mutex
	now     time.Time
	calls   [][]int64
	names   []string
	answers map[int64]github.PullRequestAnswer
	err     error
	during  func()
	reserve bool
	limit   error

	interval time.Duration
	syncs    int
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	st, err := store.Open(context.Background(), storetest.DataDir(t), store.Options{AppVersion: "test"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, st: st, now: time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), answers: map[int64]github.PullRequestAnswer{}}
	f.exec(`INSERT INTO instance (id, instance_uid, name, profile, clock_saved_at, created_at) VALUES (1, 'uid', 'test', 'solo', 1, 1)`)
	f.exec(`INSERT INTO account (id, name, name_skeleton, kind, created_at) VALUES (1, 'alice', 'alice', 'human', 1), (2, 'robot', 'robot', 'agent', 1), (3, 'bob', 'bob', 'human', 1)`)
	f.addBoard(1, "GJ", 77)
	f.pipeline = write.New(st, f.clock)
	f.svc = New(st, f.pipeline)
	f.svc.Now, f.svc.GitHub, f.svc.Budget, f.svc.Limiter = f.clock, f, f, f
	return f
}

func (f *fixture) clock() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
}

func (f *fixture) AllowScheduled(context.Context) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return !f.reserve, nil
}

func (f *fixture) belowReserve(on bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reserve = on
}

func (f *fixture) PollInterval(context.Context) (time.Duration, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return max(f.interval, time.Minute), !f.reserve, nil
}

func (f *fixture) AllowPullRequestSync(int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncs++
	return f.limit
}

func (f *fixture) PullRequests(_ context.Context, id int64, owner, name string, numbers []int64) ([]github.PullRequestAnswer, error) {
	f.mu.Lock()
	f.calls = append(f.calls, numbers)
	f.names = append(f.names, fmt.Sprintf("%s/%s %d", owner, name, id))
	during, failed := f.during, f.err
	f.mu.Unlock()
	if during != nil {
		during()
	}
	if failed != nil {
		return nil, failed
	}
	out := make([]github.PullRequestAnswer, len(numbers))
	for i, number := range numbers {
		answer, ok := f.answers[number]
		if !ok {
			answer.PullRequest = github.PullRequest{State: "open", Checks: "none"}
		}
		answer.Number = number
		out[i] = answer
	}
	return out, nil
}

func (f *fixture) exec(query string, args ...any) {
	f.t.Helper()
	if _, err := f.st.Task.Writer.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) text(query string, args ...any) string {
	f.t.Helper()
	var out string
	if err := f.st.Task.Reader.QueryRow(`SELECT COALESCE((`+query+`), 'none')`, args...).Scan(&out); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return out
}

func (f *fixture) addBoard(id int64, key string, repository int64) {
	f.t.Helper()
	f.exec(`INSERT INTO board (id, key, name, repo_host, repo_owner, repo_name, repo_github_id, created_at, updated_at) VALUES (?, ?, ?, 'github.com', 'Zoo', 'Giraffe', ?, 1, 1)`, id, key, key, repository)
	f.exec(`INSERT INTO board_member (board_id, account_id, added_at) VALUES (?1, 1, 1), (?1, 2, 1)`, id)
}

func (f *fixture) addTicket(board, number int64, pulls ...string) {
	f.t.Helper()
	id := board*100 + number
	f.exec(`INSERT INTO ticket (id, board_id, number, title, stage, priority, rank, created_at, updated_at) VALUES (?, ?, ?, 'T', 'ready', 2, 'm', 1, 1)`, id, board, number)
	for _, pull := range pulls {
		if !strings.Contains(pull, "/") {
			pull = "Zoo/Giraffe/pull/" + pull
		}
		f.exec(`INSERT INTO ticket_link (ticket_id, kind, value, created_at) VALUES (?, 'pr', ?, 1)`, id, "https://github.com/"+pull)
	}
}

func (f *fixture) sync(p auth.Principal, id string) Result {
	f.t.Helper()
	got, err := f.svc.Sync(context.Background(), p, write.InterfaceAPI, id)
	if err != nil {
		f.t.Fatalf("Sync(%s) as %s: %v", id, p.Name, err)
	}
	return got
}

func (f *fixture) runScheduled() bool {
	f.t.Helper()
	more, err := f.svc.RunScheduled(context.Background(), 0)
	if err != nil {
		f.t.Fatal(err)
	}
	return more
}

func (f *fixture) wantCalls(want ...string) {
	f.t.Helper()
	got := make([]string, len(f.calls))
	for i, call := range f.calls {
		got[i] = strings.Trim(fmt.Sprint(call), "[]")
	}
	if !slices.Equal(got, want) {
		f.t.Errorf("GitHub was asked for %q, want %q", got, want)
	}
}

func TestSyncFetchesThenAnswersFromTheCache(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12", "zoo/giraffe/pull/13", "other/repo/pull/12")
	updated := time.Date(2026, 12, 24, 9, 0, 0, 0, time.UTC)
	f.answers[12] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "open", Draft: true, ReviewDecision: "approved", Checks: "success", HeadRef: "feat/x", BaseRef: "main", FromFork: true, UpdatedAt: updated}}
	got := f.sync(robot, "gj-1")
	f.wantCalls("12 13")
	if got.Ticket != "GJ-1" || got.Outcome != Synced || len(got.PullRequests) != 3 || !got.NextSyncAt.Equal(f.now.Add(time.Minute)) || f.names[0] != "Zoo/Giraffe 77" {
		t.Fatalf("synced = %+v, asked %q", got, f.names)
	}
	p := got.PullRequests[0]
	if p.Number != 12 || p.State != "open" || !p.Draft || p.ReviewDecision != "approved" || p.Checks != "success" || p.HeadRef != "feat/x" || p.BaseRef != "main" ||
		!p.FromFork || !p.GitHubUpdatedAt.Equal(updated) || !p.SyncedAt.Equal(f.now) || !p.InRepository {
		t.Errorf("status = %+v", p)
	}
	if other := got.PullRequests[2]; other.InRepository || !other.SyncedAt.IsZero() || other.State != "" {
		t.Errorf("a pull request of another repository = %+v", other)
	}
	if fork := f.text(`SELECT group_concat(number || ':' || head_from_fork) FROM pull_request WHERE repo_github_id = 77`); fork != "12:1,13:0" {
		t.Errorf("fork flags = %s", fork)
	}

	f.advance(59 * time.Second)
	cached := f.sync(alice, "GJ-1")
	if cached.Outcome != Cached || cached.PullRequests[0].Age != 59*time.Second || !cached.PullRequests[0].SyncedAt.Equal(p.SyncedAt) || !cached.NextSyncAt.Equal(got.NextSyncAt) {
		t.Errorf("cached = %+v", cached)
	}
	f.wantCalls("12 13")
	f.advance(time.Second)
	if again := f.sync(alice, "GJ-1"); again.Outcome != Synced || again.PullRequests[0].Age != 0 {
		t.Errorf("after the interval = %+v", again)
	}
	f.wantCalls("12 13", "12 13")
	if f.syncs != 2 {
		t.Errorf("%d syncs counted, want only those that asked GitHub", f.syncs)
	}
}

func TestOneSyncCoversTheOpenPullRequestsOfTheBoard(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2, "13", "14")
	f.answers[14] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "merged", Checks: "none"}}
	f.sync(alice, "GJ-1")
	if got := f.sync(alice, "GJ-2"); got.Outcome != Cached || got.PullRequests[1].State != "merged" {
		t.Errorf("the other ticket = %+v", got)
	}
	f.advance(30 * time.Second)
	f.addTicket(1, 3, "15")
	if got := f.sync(alice, "GJ-3"); got.Outcome != Cached || !got.PullRequests[0].SyncedAt.IsZero() || !got.NextSyncAt.Equal(f.now.Add(30*time.Second)) {
		t.Errorf("within the interval of the board = %+v", got)
	}
	f.advance(30 * time.Second)
	f.sync(alice, "GJ-3")
	f.advance(time.Minute)
	f.sync(alice, "GJ-2")
	f.wantCalls("12 13 14", "15 12 13", "14 13 12 15")
}

func TestABatchIsNoLargerThanGitHubIsAsked(t *testing.T) {
	f := newFixture(t)
	var others []string
	for i := range github.MaxPullRequests {
		others = append(others, fmt.Sprint(1000+i))
	}
	f.addTicket(1, 1, others...)
	f.addTicket(1, 2, "12")
	f.sync(alice, "GJ-2")
	if len(f.calls) != 1 || len(f.calls[0]) != github.MaxPullRequests || f.calls[0][0] != 12 {
		t.Fatalf("calls = %v", f.calls)
	}
	f.calls = nil
	f.advance(time.Hour)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('pr_sync_interval_ms', '900000', 1)`)
	f.runScheduled()
	if len(f.calls) != 2 || len(f.calls[0])+len(f.calls[1]) != github.MaxPullRequests+1 {
		t.Errorf("scheduled calls = %v", f.calls)
	}
}

func TestConcurrentSyncsShareOneCall(t *testing.T) {
	f := newFixture(t)
	f.addBoard(2, "OK", 77)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2, "13")
	f.addTicket(2, 1, "12")
	started, finish := make(chan struct{}), make(chan struct{})
	var once sync.Once
	f.during = func() {
		once.Do(func() { close(started) })
		<-finish
	}
	var wg sync.WaitGroup
	ask := func(id string) {
		wg.Go(func() {
			got, err := f.svc.Sync(context.Background(), robot, write.InterfaceAPI, id)
			if err != nil || got.PullRequests[0].State != "open" || got.PullRequests[0].SyncedAt.IsZero() {
				t.Errorf("%s = %+v, %v", id, got, err)
			}
		})
	}
	ask("GJ-1")
	select {
	case <-started:
	case <-time.After(10 * time.Second):
		close(finish)
		t.Fatal("GitHub was not asked")
	}
	for range 8 {
		ask("GJ-1")
		ask("GJ-2")
		ask("OK-1")
	}
	time.Sleep(50 * time.Millisecond)
	close(finish)
	wg.Wait()
	f.wantCalls("12 13")
}

func TestACallerWhoLeavesDoesNotStopTheSync(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	ctx, cancel := context.WithCancel(context.Background())
	f.during = cancel
	if _, err := f.svc.Sync(ctx, alice, write.InterfaceAPI, "GJ-1"); err != nil {
		t.Fatal(err)
	}
	if state := f.text(`SELECT state || synced_at FROM pull_request WHERE synced_at IS NOT NULL`); state == "none" {
		t.Error("the status was not saved")
	}
}

func TestAFailureKeepsTheLastStatus(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.answers[12] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "open", Checks: "success"}}
	first := f.sync(alice, "GJ-1").PullRequests[0]
	f.advance(2 * time.Minute)
	f.err = &github.StatusError{Status: 502}
	got := f.sync(alice, "GJ-1")
	p := got.PullRequests[0]
	if got.Outcome != Failed || p.State != "open" || p.Checks != "success" || !p.SyncedAt.Equal(first.SyncedAt) || p.Age != 2*time.Minute || p.LastError != "GitHub answered with status 502; try again later" {
		t.Errorf("failed = %+v", got)
	}
	if again := f.sync(robot, "GJ-1"); again.Outcome != Failed || !again.NextSyncAt.Equal(f.now.Add(time.Minute)) || len(f.calls) != 2 {
		t.Errorf("right after a failure = %+v, %d calls", again, len(f.calls))
	}

	f.advance(time.Minute)
	retry := f.now.Add(10 * time.Minute)
	f.err = &github.RateLimitError{RetryAt: retry}
	got = f.sync(alice, "GJ-1")
	if got.Outcome != Failed || !got.PullRequests[0].RetryAfterAt.Equal(retry) || !got.NextSyncAt.Equal(retry) || got.PullRequests[0].State != "open" {
		t.Errorf("rate limited = %+v", got)
	}
	f.advance(5 * time.Minute)
	f.sync(alice, "GJ-1")
	if len(f.calls) != 3 {
		t.Errorf("%d calls, want none before GitHub allows one", len(f.calls))
	}
	f.advance(5 * time.Minute)
	f.err = nil
	got = f.sync(alice, "GJ-1")
	if got.Outcome != Synced || got.PullRequests[0].LastError != "" || !got.PullRequests[0].RetryAfterAt.IsZero() {
		t.Errorf("recovered = %+v", got)
	}
	if n := f.text(`SELECT COUNT(*) FROM board_event`); n != "1" {
		t.Errorf("%s events, want none for failures and unchanged statuses", n)
	}
}

func TestFailuresOfTheWholeQuestionAreExplained(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want string
	}{
		"no repository":      {github.ErrNoRepository, "no repository Zoo/Giraffe"},
		"another repository": {github.ErrOtherRepository, "link the board again"},
		"unusable answer":    {fmt.Errorf("%w: cut off", github.ErrBadAnswer), "unusable answer"},
		"refused query":      {github.GraphQLErrors{{Message: "Something went wrong"}}, "Something went wrong"},
		"no answer":          {context.DeadlineExceeded, "did not answer in time"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			f.addTicket(1, 1, "12")
			f.err = tc.err
			got := f.sync(alice, "GJ-1")
			if p := got.PullRequests[0]; got.Outcome != Failed || !strings.Contains(p.LastError, tc.want) || !p.SyncedAt.IsZero() || p.State != "" {
				t.Errorf("= %+v", got)
			}
		})
	}
}

func TestOnePullRequestFailsAlone(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12", "13")
	f.answers[13] = github.PullRequestAnswer{Err: github.ErrNoPullRequest}
	got := f.sync(alice, "GJ-1")
	if got.Outcome != Failed || got.PullRequests[0].State != "open" || got.PullRequests[0].LastError != "" ||
		got.PullRequests[1].LastError != "GitHub shows this instance no pull request 13 in Zoo/Giraffe" || !got.PullRequests[1].SyncedAt.IsZero() {
		t.Errorf("= %+v", got)
	}
}

func TestBelowTheReserveOnlyHumansReachGitHub(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (1, 'pr_sync_interval_ms', '900000', 1)`)
	f.reserve = true
	if got := f.sync(robot, "GJ-1"); got.Outcome != Paused || !got.PullRequests[0].SyncedAt.IsZero() {
		t.Errorf("agent = %+v", got)
	}
	f.runScheduled()
	f.wantCalls()
	if got := f.sync(alice, "GJ-1"); got.Outcome != Synced {
		t.Errorf("human = %+v", got)
	}
	f.advance(time.Hour)
	f.reserve = false
	f.runScheduled()
	f.wantCalls("12", "12")
}

func TestScheduledSyncFollowsTheIntervalOfTheBoard(t *testing.T) {
	f := newFixture(t)
	f.addBoard(2, "OK", 78)
	f.addBoard(3, "ZZ", 79)
	f.addTicket(1, 1, "12", "13")
	f.addTicket(2, 1, "20")
	f.addTicket(3, 1, "30")
	f.answers[13] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "closed", Checks: "none"}}
	f.runScheduled()
	f.wantCalls()

	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('pr_sync_interval_ms', '1800000', 1)`)
	f.exec(`INSERT INTO board_setting (board_id, key, value, updated_at) VALUES (1, 'pr_sync_interval_ms', '900000', 1), (3, 'pr_sync_interval_ms', '0', 1)`)
	if !f.runScheduled() {
		t.Error("a second board is due: want another run")
	}
	f.runScheduled()
	f.runScheduled()
	f.wantCalls("12 13", "20")
	f.advance(15*time.Minute - time.Millisecond)
	f.runScheduled()
	f.wantCalls("12 13", "20")
	f.advance(time.Millisecond)
	f.runScheduled()
	f.wantCalls("12 13", "20", "12")
	if at := f.text(`SELECT last_scheduled_sync_at FROM github_state`); at != fmt.Sprint(f.now.UnixMilli()) {
		t.Errorf("last_scheduled_sync_at = %s", at)
	}
	f.advance(15 * time.Minute)
	f.exec(`UPDATE board SET archived_at = 1 WHERE id = 1`)
	f.err = &github.StatusError{Status: 503}
	f.runScheduled()
	f.wantCalls("12 13", "20", "12", "20")
	if got := f.text(`SELECT state || ' ' || last_error FROM pull_request WHERE number = 20`); got != "open GitHub answered with status 503; try again later" {
		t.Errorf("after a failed scheduled sync = %s", got)
	}
	f.runScheduled()
	f.wantCalls("12 13", "20", "12", "20")
}

func TestScheduledSyncWithoutAnApp(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('pr_sync_interval_ms', '900000', 1)`)
	f.err = github.ErrNotConfigured
	f.runScheduled()
	if got := f.text(`SELECT last_error FROM pull_request`); got != "none" {
		t.Errorf("last_error = %s", got)
	}
	f.err = errors.New("disk full")
	if _, err := f.svc.RunScheduled(context.Background(), 0); contract.CodeOf(err) != contract.Internal {
		t.Errorf("a local failure = %v", err)
	}
	f.svc.GitHub = nil
	f.runScheduled()
}

func TestChangedPullRequestsAreAnnouncedToEveryBoard(t *testing.T) {
	f := newFixture(t)
	f.addBoard(2, "OK", 77)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2, "12")
	f.addTicket(2, 1, "12")
	f.sync(alice, "OK-1")
	f.sync(alice, "GJ-1")
	f.advance(time.Minute)
	f.sync(alice, "GJ-1")
	f.advance(time.Minute)
	f.answers[12] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "merged", Checks: "none"}}
	f.sync(alice, "GJ-1")
	want := `{"number":12,"state":"merged","synced_at":"2026-12-24T10:02:00Z","ticket_ids":[101,102]}`
	if got := f.text(`SELECT change FROM board_event WHERE board_id = 1 AND entity = 'pull_request' ORDER BY seq DESC LIMIT 1`); got != want {
		t.Errorf("event = %s, want %s", got, want)
	}
	if got := f.text(`SELECT group_concat(n) FROM (SELECT board_id || ':' || COUNT(*) AS n FROM board_event GROUP BY board_id)`); got != "1:1,2:2" {
		t.Errorf("events = %s", got)
	}
	if n := f.text(`SELECT COUNT(*) FROM activity`); n != "0" {
		t.Errorf("%s history entries", n)
	}
}

func TestLinksFollowTheLinkedRepository(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.sync(alice, "GJ-1")
	f.exec(`UPDATE board SET repo_github_id = 78`)
	f.advance(time.Hour)
	f.err = &github.StatusError{Status: 500}
	if got := f.sync(alice, "GJ-1"); !got.PullRequests[0].SyncedAt.IsZero() || !got.PullRequests[0].InRepository {
		t.Errorf("the status of the former repository is shown: %+v", got)
	}
	f.exec(`UPDATE board SET repo_name = 'Okapi'`)
	f.advance(time.Hour)
	f.err = nil
	if got := f.sync(alice, "GJ-1"); got.Outcome != Synced || got.PullRequests[0].SyncedAt.IsZero() || f.names[len(f.names)-1] != "Zoo/Okapi 78" {
		t.Errorf("after the repository was renamed = %+v, %q", got, f.names)
	}
}

func TestSyncRefusals(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2)
	ctx := context.Background()
	refused := func(name string, p auth.Principal, id string, want contract.Code) {
		t.Helper()
		if _, err := f.svc.Sync(ctx, p, write.InterfaceAPI, id); contract.CodeOf(err) != want {
			t.Errorf("%s: %v, want %s", name, err, want)
		}
	}
	refused("nobody", auth.Principal{}, "GJ-1", contract.IdentityNotResolved)
	refused("not a member", bob, "GJ-1", contract.NotFound)
	refused("no such ticket", alice, "GJ-9", contract.NotFound)
	refused("bad ID", alice, "GJ", contract.InvalidInput)
	if got := f.sync(alice, "GJ-2"); got.Outcome != Cached || len(got.PullRequests) != 0 {
		t.Errorf("without pull requests = %+v", got)
	}
	f.limit = errs.ErrRateLimited
	refused("too many syncs", alice, "GJ-1", contract.RateLimited)
	f.limit = nil
	f.wantCalls()
	f.err = github.ErrNotConfigured
	refused("no App", alice, "GJ-1", contract.Conflict)
	f.err = errors.New("disk full")
	refused("a local failure", alice, "GJ-1", contract.Internal)
	f.svc.GitHub = nil
	refused("no client", alice, "GJ-1", contract.Conflict)
	f.exec(`UPDATE board SET repo_host = NULL, repo_owner = NULL, repo_name = NULL, repo_github_id = NULL`)
	refused("not linked", alice, "GJ-1", contract.Conflict)
	if got := f.text(`SELECT last_error FROM pull_request`); got != "none" {
		t.Errorf("last_error = %s, want none for failures that are not GitHub's", got)
	}
}

func TestAStoppedScheduledSyncIsNoFailure(t *testing.T) {
	f := newFixture(t)
	f.addTicket(1, 1, "12")
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('pr_sync_interval_ms', '900000', 1)`)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.during = cancel
	f.err = &url.Error{Op: "Post", URL: "https://api.github.com/graphql", Err: context.Canceled}
	if more, err := f.svc.RunScheduled(ctx, 0); more || !errors.Is(err, context.Canceled) {
		t.Errorf("RunScheduled = %v, %v, want the cancellation", more, err)
	}
	if got := f.text(`SELECT COALESCE(p.last_error, '') || '|' || COALESCE(b.last_pr_sync_at, '') FROM pull_request p, board b`); got != "|" {
		t.Errorf("a stopped sync recorded %q", got)
	}
	f.during, f.err = nil, nil
	f.runScheduled()
	f.wantCalls("12", "12")
}
