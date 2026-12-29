package pullrequest

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const testWait = 20 * time.Second

func newGatewayFixture(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	f.exec(`INSERT INTO instance_setting (key, value, updated_at) VALUES ('github_gateway_mode', '"polling"', 1)`)
	f.svc.waiters.Attach(f.pipeline)
	return f
}

func (f *fixture) gatewayOff() {
	f.t.Helper()
	f.exec(`UPDATE instance_setting SET value = '"off"' WHERE key = 'github_gateway_mode'`)
}

func (f *fixture) poll() {
	f.t.Helper()
	if more, err := f.svc.RunGateway(context.Background(), 0); more || err != nil {
		f.t.Fatalf("RunGateway = %v, %v", more, err)
	}
}

func (f *fixture) answer(number int64, state, checks, review string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.answers[number] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: state, Checks: checks, ReviewDecision: review}}
}

func (f *fixture) wait(id, since string, wait time.Duration) (WaitResult, error) {
	return f.svc.Wait(context.Background(), robot, id, since, wait)
}

func (f *fixture) look(id string) WaitResult {
	f.t.Helper()
	got, err := f.wait(id, "", 0)
	if err != nil || got.Changed || got.Since == "" {
		f.t.Fatalf("look at %s = %+v, %v", id, got, err)
	}
	return got
}

type waited struct {
	result WaitResult
	err    error
}

func (f *fixture) park(id string) <-chan waited {
	f.t.Helper()
	since := f.look(id).Since
	done := make(chan waited, 1)
	go func() {
		got, err := f.wait(id, since, testWait)
		done <- waited{got, err}
	}()
	time.Sleep(150 * time.Millisecond)
	if len(done) != 0 {
		f.t.Fatalf("the wait for %s ended at once: %+v", id, <-done)
	}
	return done
}

func (f *fixture) ended(done <-chan waited) waited {
	f.t.Helper()
	select {
	case got := <-done:
		return got
	case <-time.After(testWait / 2):
		f.t.Fatal("the wait goes on")
		return waited{}
	}
}

func (f *fixture) wantFallback(when string, err error, reason string) {
	f.t.Helper()
	d, _ := errs.DetailsOf(err)
	if contract.CodeOf(err) != contract.GitHubUnavailable || d.FallbackInterval != time.Minute || !strings.Contains(d.Reason, reason) {
		f.t.Errorf("%s: %v (%+v), want the advice to ask GitHub because %q", when, err, d, reason)
	}
}

func TestTheGatewayPollsOpenPullRequestsOfEveryBoard(t *testing.T) {
	f := newGatewayFixture(t)
	f.addBoard(2, "OK", 78)
	f.addBoard(3, "ZZ", 79)
	f.exec(`UPDATE board SET archived_at = 1 WHERE id = 3`)
	f.addTicket(1, 1, "12", "13", "14", "other/repo/pull/9")
	f.addTicket(2, 1, "20")
	f.addTicket(3, 1, "30")
	f.answer(13, "merged", "none", "")
	f.answers[14] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "open", Checks: "none", FromFork: true}}
	f.poll()
	f.wantCalls("12 13 14", "20")
	f.advance(59 * time.Second)
	f.poll()
	f.wantCalls("12 13 14", "20")
	f.advance(time.Second)
	f.poll()
	f.wantCalls("12 13 14", "20", "12", "20")
	if got := f.text(`SELECT group_concat(COALESCE(last_pr_sync_at, 'never')) FROM board`); got != "never,never,never" {
		t.Errorf("last_pr_sync_at = %s, want polls not to hold up syncs on demand", got)
	}
	f.sync(alice, "GJ-1")
	f.wantCalls("12 13 14", "20", "12", "20", "13 14")
	f.gatewayOff()
	f.advance(time.Hour)
	f.poll()
	f.svc.GitHub = nil
	f.poll()
	f.wantCalls("12 13 14", "20", "12", "20", "13 14")
}

func TestTheGatewayKeepsToTheBudget(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	f.interval = 4 * time.Minute
	f.poll()
	f.advance(4*time.Minute - time.Millisecond)
	f.poll()
	f.wantCalls("12")
	f.belowReserve(true)
	f.advance(time.Hour)
	f.poll()
	f.wantCalls("12")
	f.belowReserve(false)
	f.poll()
	f.wantCalls("12", "12")
}

func TestAFailedPollWaitsForTheNextOne(t *testing.T) {
	f := newGatewayFixture(t)
	f.addBoard(2, "OK", 78)
	f.addTicket(1, 1, "12")
	f.addTicket(2, 1, "20")
	f.err = &github.StatusError{Status: 503}
	f.poll()
	f.poll()
	f.wantCalls("12", "20")
	f.err = errors.New("disk full")
	f.advance(time.Minute)
	if _, err := f.svc.RunGateway(context.Background(), 0); contract.CodeOf(err) != contract.Internal {
		t.Errorf("a local failure = %v", err)
	}
}

func TestAStoppedPollIsNoFailure(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.during = cancel
	f.err = &url.Error{Op: "Post", URL: "https://api.github.com/graphql", Err: context.Canceled}
	if _, err := f.svc.RunGateway(ctx, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("RunGateway = %v, want the cancellation", err)
	}
	if got := f.text(`SELECT last_error FROM pull_request`); got != "none" {
		t.Errorf("a stopped poll recorded %q", got)
	}
	f.during, f.err = nil, nil
	f.poll()
	f.wantCalls("12", "12")
}

func TestAChangeWakesTheWaitersOfTheTicket(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2, "13")
	f.answer(12, "open", "pending", "")
	first, second, other := f.park("GJ-1"), f.park("GJ-1"), f.park("GJ-2")
	f.poll()
	seen := f.ended(first)
	if p := seen.result.PullRequests; seen.err != nil || !seen.result.Changed || seen.result.Ticket != "GJ-1" || len(p) != 1 || p[0].Checks != "pending" {
		t.Errorf("the first status = %+v", seen)
	}
	if got := f.ended(second); got.err != nil || got.result.Since != seen.result.Since {
		t.Errorf("the second waiter = %+v", got)
	}
	f.ended(other)

	for _, change := range []struct{ state, checks, review string }{
		{"open", "success", ""},
		{"open", "success", "approved"},
		{"merged", "success", "approved"},
	} {
		parked, other := f.park("GJ-1"), f.park("GJ-2")
		f.answer(12, change.state, change.checks, change.review)
		f.advance(time.Minute)
		f.poll()
		got := f.ended(parked)
		if got.err != nil || !got.result.Changed || got.result.PullRequests[0].State != change.state || got.result.PullRequests[0].Checks != change.checks || got.result.PullRequests[0].ReviewDecision != change.review {
			t.Errorf("after %+v = %+v", change, got)
		}
		if len(other) != 0 {
			t.Errorf("the waiter of another ticket ended: %+v", <-other)
		}
		f.gatewayOff()
		f.poll()
		f.ended(other)
		f.exec(`UPDATE instance_setting SET value = '"polling"' WHERE key = 'github_gateway_mode'`)
	}

	missed, err := f.wait("GJ-1", seen.result.Since, testWait)
	if err != nil || !missed.Changed || missed.PullRequests[0].State != "merged" {
		t.Errorf("a change between two waits = %+v, %v", missed, err)
	}
	if _, err := f.wait("GJ-1", missed.Since, testWait); contract.CodeOf(err) != contract.Conflict {
		t.Errorf("nothing open any more = %v", err)
	}
}

func TestASyncOnDemandWakesWaitersToo(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	parked := f.park("GJ-1")
	f.sync(alice, "GJ-1")
	if got := f.ended(parked); got.err != nil || !got.result.Changed {
		t.Errorf("= %+v", got)
	}
}

func TestAWaitWithoutAChangeTimesOut(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	f.poll()
	seen := f.look("GJ-1")
	started := time.Now()
	got, err := f.wait("GJ-1", seen.Since, 200*time.Millisecond)
	if took := time.Since(started); err != nil || got.Changed || got.Since != seen.Since || len(got.PullRequests) != 1 || took < 200*time.Millisecond {
		t.Errorf("after %v = %+v, %v", took, got, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.svc.Wait(ctx, robot, "GJ-1", "", testWait); !errors.Is(err, context.Canceled) {
		t.Errorf("a caller who left = %v", err)
	}
}

func TestForksNeverWakeAWaiter(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12", "14")
	f.addTicket(1, 2, "14")
	fork := func(checks string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.answers[14] = github.PullRequestAnswer{PullRequest: github.PullRequest{State: "open", Checks: checks, FromFork: true}}
	}
	fork("pending")
	undecided := f.park("GJ-2")
	f.poll()
	f.wantFallback("a pull request that turned out to be from a fork", f.ended(undecided).err, "except from forks")
	parked := f.park("GJ-1")
	fork("success")
	f.advance(time.Minute)
	f.poll()
	f.wantCalls("12 14", "12")
	f.sync(alice, "GJ-2")
	if got := f.text(`SELECT checks_status FROM pull_request WHERE number = 14`); got != "success" {
		t.Fatalf("the fork is %s", got)
	}
	time.Sleep(150 * time.Millisecond)
	if len(parked) != 0 {
		t.Errorf("a fork ended the wait: %+v", <-parked)
	}
	f.gatewayOff()
	f.poll()
	f.ended(parked)
}

func TestWaitersAreSentToGitHubWhenTheGatewayCannotHelp(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2, "other/repo/pull/9")
	f.poll()

	parked := f.park("GJ-1")
	f.err = &github.StatusError{Status: 502}
	f.advance(time.Minute)
	f.poll()
	f.wantFallback("a failed poll", f.ended(parked).err, "status 502")
	f.err = nil
	f.advance(time.Minute)
	f.poll()

	parked = f.park("GJ-1")
	f.belowReserve(true)
	f.poll()
	f.wantFallback("below the reserve", f.ended(parked).err, "reserve")
	f.belowReserve(false)

	parked = f.park("GJ-1")
	f.err = github.ErrNotConfigured
	f.advance(time.Minute)
	f.poll()
	f.wantFallback("no App", f.ended(parked).err, "no GitHub App")
	f.err = nil
	f.poll()

	parked = f.park("GJ-1")
	f.gatewayOff()
	f.poll()
	f.wantFallback("switched off", f.ended(parked).err, "is off")
	_, err := f.wait("GJ-1", "", 0)
	f.wantFallback("off", err, "is off")
	f.exec(`UPDATE instance_setting SET value = '"polling"' WHERE key = 'github_gateway_mode'`)

	_, err = f.wait("GJ-2", "", testWait)
	f.wantFallback("another repository", err, "watches none")
	f.exec(`UPDATE board SET archived_at = 1`)
	_, err = f.wait("GJ-1", "", testWait)
	f.wantFallback("an archived board", err, "watches none")
	f.exec(`UPDATE board SET archived_at = NULL`)
	f.svc.GitHub = nil
	_, err = f.wait("GJ-1", "", testWait)
	f.wantFallback("no client", err, "no GitHub App")
}

func TestAnAnswerAtOnceFollowsTheSameRules(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2, "other/repo/pull/9")
	f.addTicket(1, 3)
	f.addTicket(1, 4, "14")
	f.answer(14, "merged", "none", "")
	f.poll()
	seen := f.look("GJ-1")
	fallsBack := func(when, id, reason string) {
		t.Helper()
		_, err := f.wait(id, "", 0)
		f.wantFallback(when, err, reason)
	}
	fallsBack("another repository", "GJ-2", "watches none")
	for name, id := range map[string]string{"no pull request": "GJ-3", "none open": "GJ-4"} {
		if _, err := f.wait(id, "", 0); contract.CodeOf(err) != contract.Conflict {
			t.Errorf("%s = %v, want a conflict", name, err)
		}
	}
	f.belowReserve(true)
	fallsBack("below the reserve", "GJ-1", "reserve")
	f.belowReserve(false)
	f.err = &github.StatusError{Status: 502}
	f.advance(time.Minute)
	f.poll()
	fallsBack("a failed poll", "GJ-1", "status 502")
	if got, err := f.wait("GJ-1", "older", 0); err != nil || !got.Changed || got.Since != seen.Since {
		t.Errorf("a change the caller has not seen = %+v, %v", got, err)
	}
	f.err = nil
	f.advance(time.Minute)
	f.poll()
	f.look("GJ-1")
	f.err = github.ErrNotConfigured
	f.advance(time.Minute)
	f.poll()
	fallsBack("no App", "GJ-1", "no GitHub App")
}

func TestAMergedPullRequestThatFailsDoesNotHoldUpAWait(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12", "13")
	f.answer(13, "merged", "none", "")
	f.poll()
	f.exec(`UPDATE pull_request SET last_error = 'gone' WHERE number = 13`)
	parked := f.park("GJ-1")
	f.gatewayOff()
	f.poll()
	f.ended(parked)
}

func TestWaitRefusals(t *testing.T) {
	f := newGatewayFixture(t)
	f.addTicket(1, 1, "12")
	f.addTicket(1, 2)
	refused := func(name string, p auth.Principal, id string, wait time.Duration, want contract.Code) {
		t.Helper()
		if _, err := f.svc.Wait(context.Background(), p, id, "", wait); contract.CodeOf(err) != want {
			t.Errorf("%s: %v, want %s", name, err, want)
		}
	}
	refused("nobody", auth.Principal{}, "GJ-1", testWait, contract.IdentityNotResolved)
	refused("not a member", bob, "GJ-1", testWait, contract.NotFound)
	refused("no such ticket", robot, "GJ-9", testWait, contract.NotFound)
	refused("bad ID", robot, "GJ", testWait, contract.InvalidInput)
	refused("too long", robot, "GJ-1", MaxWait+time.Millisecond, contract.InvalidInput)
	refused("negative", robot, "GJ-1", -time.Millisecond, contract.InvalidInput)
	refused("no pull request", robot, "GJ-2", testWait, contract.Conflict)

	parked := f.park("GJ-1")
	f.exec(`UPDATE account SET state = 'disabled' WHERE id = 2`)
	f.poll()
	if got := f.ended(parked); contract.CodeOf(got.err) != contract.IdentityNotResolved {
		t.Errorf("disabled during the wait = %+v", got)
	}
}
