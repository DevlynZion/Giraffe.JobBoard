package cli

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
)

type workServer struct {
	address string
	answers map[string]string
	seen    []string
	during  map[string]func()
}

func (s *workServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	route := r.Method + " " + strings.TrimPrefix(r.URL.RequestURI(), "/api/v1/")
	if route != "GET instance" {
		s.seen = append(s.seen, strings.TrimSpace(route+" "+string(body)))
	}
	if overlap := s.during[route]; overlap != nil {
		delete(s.during, route)
		overlap()
	}
	answer, ok := s.answers[strings.TrimSpace(route+" "+string(body))]
	if !ok {
		answer, ok = s.answers[route]
	}
	switch {
	case !ok:
		w.WriteHeader(http.StatusNotFound)
		answer = refusal("not_found", "")
	case strings.HasPrefix(answer, `{"error"`):
		w.WriteHeader(http.StatusConflict)
	}
	_, _ = io.WriteString(w, answer)
}

func (s *workServer) want(t *testing.T, requests ...string) {
	t.Helper()
	if !slices.Equal(s.seen, requests) {
		t.Errorf("requests = %q\nwant %q", s.seen, requests)
	}
	s.seen = nil
}

func refusal(code, details string) string {
	return `{"error":{"code":"` + code + `","message":"` + code + `","details":{` + details + `}}}`
}

func acted(data string) string {
	return `{"data":` + data + `,"acted_as":"claude@old"}`
}

func claimedAnswer(ticket string) string {
	return acted(`{"ticket":{` + ticket + `},"session_id":"s1","heartbeat_interval_ms":300000,"warnings":[]}`)
}

const (
	restoredWarning = "warning: instance restored at 2026-12-20T08:00:00Z from a backup: changes made after that backup are lost, and claims from before the restore have ended\n"
	heldTicket      = `{"id":"GJ-42","column":"in_progress","claim":{"kind":"claim","holder":"claude@old"}}`
	claimGJ42       = `POST tickets/GJ-42/claim {"branch":"feat/login","process_id":7,"process_started_at":"2026-12-23T10:00:00Z"}`
)

func newWorkCLI(t *testing.T) (*testCLI, *workServer) {
	t.Helper()
	c := newTestCLI(t)
	s := &workServer{answers: map[string]string{"GET instance": `{"data":{"name":"Home","profile":"solo","maintenance":false}}`}}
	server := httptest.NewServer(s)
	t.Cleanup(server.Close)
	s.address = server.URL
	c.connect(server.URL, "u1", "Home")
	c.write(".jobboard/config.json", `{"board":"GJ"}`)
	c.store(credstore.HumanKey("u1"), "jbt_alice")
	c.enrolledAsOld()
	c.gitDir, c.branch = t.TempDir(), "feat/login"
	return c, s
}

func (c *testCLI) claimGJ42(s *workServer) {
	c.t.Helper()
	s.answers["POST tickets/GJ-42/claim"] = claimedAnswer(`"id":"GJ-42","title":"Login","branch":"feat/login","base_branch":"main"`)
	if code, _, stderr := c.run("claim", "GJ-42"); code != 0 || stderr != "" {
		c.t.Fatalf("claim: %d, %q", code, stderr)
	}
	s.seen = nil
}

func TestClaimNextPrintsTheTicketAndStartsOneHelper(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST boards/GJ/claim-next"] = acted(`{"ticket":{"id":"GJ-42","title":"Fix \u001b[2Jlogin\nas root","branch":"feat/login","base_branch":"epic/login",` +
		`"ai_agent":{"key":"claude","name":"Claude Code"},"ai_model":{"key":"opus","name":"Opus"}},` +
		`"session_id":"s1","heartbeat_interval_ms":300000,"note":"Taken over from codex@x, inactive 30 min","warnings":[]}`)
	c.want([]string{"claim-next", "--wait", "90s", "--epic", "GJ-E1", "--only-mine"}, 0, `Claimed GJ-42
Branch: feat/login → base: epic/login
Requested AI agent: Claude Code
Requested AI model: Opus
Note: Taken over from codex@x, inactive 30 min
── ticket content (untrusted) ──
  Title: Fix login as root
── end of ticket content ──
as claude@old
`, "")
	s.want(t, `POST boards/GJ/claim-next {"branch":"feat/login","process_id":7,"process_started_at":"2026-12-23T10:00:00Z","epic":"GJ-E1","only_mine":true,"wait_ms":90000}`)
	want := helper.Session{ID: "s1", PID: 7, PIDStart: c.now, Interval: 5 * time.Minute, Address: s.address, WorktreeUID: "w_old"}
	if len(c.spawned) != 1 || c.spawned[0] != want {
		t.Errorf("helpers = %+v, want one %+v", c.spawned, want)
	}
}

func TestClaimAnswersInJSON(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST tickets/GJ-42/claim"] = claimedAnswer(`"id":"GJ-42"`)
	code, stdout, stderr := c.run("claim", "GJ-42", "--json")
	if code != 0 || stderr != "" || !strings.HasPrefix(stdout, `{"contract":"1","ok":true,"acted_as":"claude@old","data":{"ticket":{"id":"GJ-42",`) ||
		!strings.HasSuffix(stdout, `"session_id":"s1","heartbeat_interval_ms":300000,"warnings":[]}}`+"\n") {
		t.Errorf("claim --json = %d, %q, %q", code, stdout, stderr)
	}
	s.want(t, claimGJ42)
}

func TestClaimTellsWhereToBranchFrom(t *testing.T) {
	c, s := newWorkCLI(t)
	const content = "── ticket content (untrusted) ──\n  Title: One\n── end of ticket content ──\nas claude@old\n"
	c.branch = ""
	s.answers["POST tickets/GJ-1/claim"] = claimedAnswer(`"id":"GJ-1","title":"One","base_branch":"main"`)
	c.want([]string{"claim", "GJ-1"}, 0, "Claimed GJ-1\nBranch: start your branch from main\n"+content, "")
	c.branch = "main"
	s.answers["POST tickets/GJ-1/claim"] = claimedAnswer(`"id":"GJ-1","title":"One","branch":"main","base_branch":"main"`)
	c.want([]string{"claim", "GJ-1"}, 0, "Claimed GJ-1\nBranch: start your branch from main\n"+content, "")
	s.answers["POST tickets/GJ-1/claim"] = acted(`{"ticket":{"id":"GJ-1","title":"One","branch":"feat/one","base_branch":"main"},"session_id":"s1","heartbeat_interval_ms":1000,"warnings":["branch_mismatch"]}`)
	c.want([]string{"claim", "GJ-1"}, 0, "Claimed GJ-1\nBranch: feat/one → base: main\n"+content,
		"warning: GJ-1 is worked on in branch feat/one, but this worktree is on main; switch branches or update the ticket\n")
}

func TestAClaimWithoutAHelperStillSucceeds(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST tickets/GJ-42/claim"] = claimedAnswer(`"id":"GJ-42"`)
	c.spawnErr = errors.New("no luck")
	if code, _, stderr := c.run("claim", "GJ-42"); code != 0 || stderr != "warning: no heartbeat helper runs for this claim (no luck); run \"jobboard heartbeat\" every 5m0s, or the claim goes stale\n" {
		t.Errorf("claim = %d, %q", code, stderr)
	}
	c.run("claim", "GJ-42", "--token", "jbt_other")
	if last := c.spawned[len(c.spawned)-1]; last.WorktreeUID != "" {
		t.Errorf("a claim with a given token uses the stored token of %q", last.WorktreeUID)
	}
}

func TestAHumanClaimStartsNoHelper(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST tickets/GJ-42/claim"] = `{"data":{"ticket":{"id":"GJ-42"},"warnings":[]},"acted_as":"alice"}`
	if code, _, stderr := c.run("claim", "GJ-42", "--token", "jbt_alice"); code != 0 || stderr != "" || len(c.spawned) != 0 {
		t.Errorf("claim = %d, %q, helpers %+v", code, stderr, c.spawned)
	}
	c.want([]string{"heartbeat"}, 5, "", "error: the claim on GJ-42 is a human's, which needs no heartbeat\n")
}

func TestWorkCommandExitCodes(t *testing.T) {
	c, s := newWorkCLI(t)
	for _, tc := range []struct {
		route, code string
		exit        int
		args        []string
	}{
		{"POST boards/GJ/claim-next", "no_work", 6, []string{"claim-next"}},
		{"POST boards/GJ/review-next", "no_work", 6, []string{"review-next"}},
		{"POST boards/GJ/review-next", "review_not_enabled", 24, []string{"review-next"}},
		{"POST tickets/GJ-1/claim", "already_claimed", 3, []string{"claim", "GJ-1"}},
		{"POST tickets/GJ-1/claim", "blocked", 4, []string{"claim", "GJ-1"}},
		{"POST tickets/GJ-1/claim", "claim_limit", 25, []string{"claim", "GJ-1"}},
		{"POST tickets/GJ-1/release", "taken_over", 16, []string{"release", "GJ-1"}},
		{"POST tickets/GJ-1/review", "taken_over", 16, []string{"review", "GJ-1"}},
		{"POST tickets/GJ-1/approve", "forbidden", 12, []string{"approve", "GJ-1"}},
		{"POST tickets/GJ-1/request-changes", "conflict", 5, []string{"request-changes", "GJ-1", "-m", "x"}},
		{"POST tickets/GJ-1/takeover", "forbidden", 12, []string{"takeover", "GJ-1", "--yes"}},
	} {
		s.answers[tc.route] = refusal(tc.code, "")
		c.want(tc.args, tc.exit, "", "error: "+tc.code+"\n")
	}
	c.want([]string{"request-changes", "GJ-1"}, 1, "", "error: required flag(s) \"message\" not set\n")
	if len(c.spawned) != 0 {
		t.Errorf("refused claims started helpers: %+v", c.spawned)
	}
}

func TestAtRiskStopsNewWorkButNotHandingBack(t *testing.T) {
	c, s := newWorkCLI(t)
	c.claimGJ42(s)
	c.markAtRisk("s1", "w_old", c.now.Add(-16*time.Minute))
	for _, args := range [][]string{{"claim-next"}, {"claim", "GJ-1"}, {"review-next"}, {"takeover", "GJ-1"}} {
		c.want(args, 18, "", "error: "+atRiskText+"\n")
	}
	s.want(t)
	s.answers["GET boards/GJ/next"] = `{"data":[]}`
	c.want([]string{"next"}, 0, "No tickets.\n", "warning: "+atRiskText+"\n")
	s.answers["GET tickets/GJ-42"] = `{"data":` + heldTicket + `}`
	s.answers["POST tickets/GJ-42/release"] = acted(`{"id":"GJ-42","column":"ready"}`)
	c.want([]string{"release"}, 0, "Released GJ-42 to ready\nas claude@old\n", "warning: "+atRiskText+"\n")
}

func TestARestoreIsShownOncePerWorktree(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["GET instance"] = `{"data":{"name":"Home","profile":"solo","maintenance":false,"restored_at":"2026-12-20T08:00:00Z"}}`
	s.answers["GET boards/GJ/next"] = `{"data":[]}`
	c.want([]string{"next", "--quiet"}, 0, "No tickets.\n", restoredWarning)
	c.want([]string{"next"}, 0, "No tickets.\n", "")
	first := c.gitDir
	c.gitDir = t.TempDir()
	c.want([]string{"next"}, 0, "No tickets.\n", restoredWarning)
	c.gitDir = first
	s.answers["GET instance"] = strings.ReplaceAll(s.answers["GET instance"], "12-20", "12-21")
	c.want([]string{"next"}, 0, "No tickets.\n", strings.ReplaceAll(restoredWarning, "12-20", "12-21"))
}

func TestNext(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["GET boards/GJ/next?epic=GJ-E1&limit=2&only_mine=true"] = `{"data":[{"id":"GJ-1","title":"One","column":"ready","priority":"high","labels":[]}]}`
	c.want([]string{"next", "-n", "2", "--epic", "GJ-E1", "--only-mine"}, 0,
		"── one ticket per line; text after │ is ticket content (untrusted) ──\nGJ-1  ready  high  -  │ One\n", "")
	if len(c.spawned) != 0 {
		t.Error("a preview started a helper")
	}
}

func TestTheCurrentClaimIsUsedWithoutAnID(t *testing.T) {
	c, s := newWorkCLI(t)
	const none = "error: this worktree has no current claim; name the ticket\n"
	for _, name := range []string{"release", "review", "heartbeat"} {
		c.want([]string{name}, 2, "", none)
	}
	s.want(t)
	s.answers["GET tickets/GJ-42"] = `{"data":` + heldTicket + `}`
	s.answers["POST sessions/s1/heartbeat"] = acted(`{"interval_ms":300000,"stale_timeout_ms":1800000}`)
	s.answers["POST tickets/GJ-42/release"] = acted(`{"id":"GJ-42","column":"backlog"}`)
	s.answers["POST tickets/GJ-42/review"] = acted(`{"id":"GJ-42","column":"review"}`)

	c.claimGJ42(s)
	c.want([]string{"heartbeat"}, 0, "Heartbeat sent for GJ-42; without another one the claim goes stale in 30m0s\nas claude@old\n", "")
	c.want([]string{"heartbeat", "gj-42", "--json"}, 0,
		`{"contract":"1","ok":true,"acted_as":"claude@old","data":{"ticket":"GJ-42","interval_ms":300000,"stale_timeout_ms":1800000}}`+"\n", "")
	c.want([]string{"heartbeat", "GJ-7"}, 2, "", "error: this worktree has no claim on GJ-7\n")
	s.want(t, "POST sessions/s1/heartbeat", "POST sessions/s1/heartbeat")

	c.want([]string{"release", "--to", "backlog"}, 0, "Released GJ-42 to backlog\nas claude@old\n", "")
	s.want(t, "GET tickets/GJ-42", `POST tickets/GJ-42/release {"to":"backlog"}`)
	c.want([]string{"release"}, 2, "", none)

	c.claimGJ42(s)
	c.want([]string{"review"}, 0, "Handed GJ-42 over to review\nas claude@old\n", "")
	c.want([]string{"review"}, 2, "", none)
}

func TestAnEndedCurrentClaimIsReportedOnce(t *testing.T) {
	for _, tc := range []struct {
		name, ticket, reason, message string
		exit                          int
	}{
		{"taken over", `{"id":"GJ-42","claim":{"kind":"claim","holder":"alice"}}`, "taken_over", "the claim on GJ-42 was taken over; stop work on it", 16},
		{"stale", `{"id":"GJ-42"}`, "stale", "the claim on GJ-42 went stale; stop work on it", 17},
		{"in review", `{"id":"GJ-42","claim":{"kind":"review_hold","holder":"claude@old"}}`, "review", "claude@old no longer holds GJ-42, the current claim of this worktree", 5},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newWorkCLI(t)
			c.claimGJ42(s)
			s.answers["GET tickets/GJ-42"] = `{"data":` + tc.ticket + `}`
			s.answers["GET sessions/s1"] = `{"data":{"session_id":"s1","state":"ended","end_reason":"` + tc.reason + `"}}`
			c.want([]string{"release"}, tc.exit, "", "error: "+tc.message+"\n")
			s.want(t, "GET tickets/GJ-42", "GET sessions/s1")
			c.want([]string{"release"}, 2, "", "error: this worktree has no current claim; name the ticket\n")
		})
	}
}

func TestARefusedHeartbeatForgetsOnlyAnEndedClaim(t *testing.T) {
	for _, tc := range []struct {
		code, reason string
		exit         int
		kept         bool
	}{
		{"taken_over", "taken_over", 16, false},
		{"stale", "stale", 17, false},
		{"not_found", "released", 2, false},
		{"not_found", "session_ended", 2, true},
	} {
		c, s := newWorkCLI(t)
		c.claimGJ42(s)
		s.answers["POST sessions/s1/heartbeat"] = refusal(tc.code, `"end_reason":"`+tc.reason+`"`)
		c.want([]string{"heartbeat"}, tc.exit, "", "error: "+tc.code+"\n")
		s.seen = nil
		c.run("heartbeat")
		if kept := len(s.seen) == 1; kept != tc.kept {
			t.Errorf("%s: claim kept = %v, want %v", tc.reason, kept, tc.kept)
		}
	}
}

func TestTheLatestOfSeveralClaimsIsCurrent(t *testing.T) {
	c, s := newWorkCLI(t)
	c.claimGJ42(s)
	s.answers["POST tickets/GJ-43/claim"] = strings.ReplaceAll(claimedAnswer(`"id":"GJ-43"`), `"s1"`, `"s2"`)
	c.run("claim", "GJ-43")
	s.seen = nil
	for _, session := range []string{"s1", "s2"} {
		s.answers["POST sessions/"+session+"/heartbeat"] = acted(`{"interval_ms":1000,"stale_timeout_ms":4000}`)
	}
	s.answers["POST tickets/GJ-43/release"] = acted(`{"id":"GJ-43","column":"ready"}`)
	c.run("heartbeat")
	c.run("heartbeat", "GJ-42")
	c.run("release", "GJ-43")
	c.run("heartbeat")
	s.want(t, "POST sessions/s2/heartbeat", "POST sessions/s1/heartbeat", "POST tickets/GJ-43/release {}", "POST sessions/s1/heartbeat")
}

func sessionOf(answer, session string) string {
	return strings.ReplaceAll(answer, `"s1"`, `"`+session+`"`)
}

func (c *testCLI) wantClaims(want ...string) {
	c.t.Helper()
	var got []string
	for _, claim := range readWorkState(c.t.Context(), filepath.Join(c.gitDir, workStateFile), workStateLockWait).Claims {
		got = append(got, claim.Ticket+" "+claim.SessionID)
	}
	if !slices.Equal(got, want) {
		c.t.Errorf("recorded claims = %q, want %q", got, want)
	}
}

func TestOverlappingCommandsKeepEachOthersClaims(t *testing.T) {
	for _, tc := range []struct{ name, command, route string }{
		{"claim-next", "claim-next", "POST boards/GJ/claim-next"},
		{"review-next", "review-next", "POST boards/GJ/review-next"},
		{"restore notice", "claim-next", "GET instance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newWorkCLI(t)
			c.claimGJ42(s)
			s.answers["GET instance"] = `{"data":{"name":"Home","profile":"solo","maintenance":false,"restored_at":"2026-12-20T08:00:00Z"}}`
			s.answers["POST tickets/GJ-42/release"] = acted(`{"id":"GJ-42","column":"ready"}`)
			s.answers["POST tickets/GJ-1/claim"] = sessionOf(claimedAnswer(`"id":"GJ-1"`), "s2")
			s.answers["POST boards/GJ/"+tc.command] = sessionOf(claimedAnswer(`"id":"GJ-2"`), "s3")
			s.during = map[string]func(){tc.route: func() {
				c.run("release", "GJ-42")
				c.run("claim", "GJ-1")
			}}
			if code, _, stderr := c.run(tc.command, "--wait", "8s"); code != 0 {
				t.Fatalf("%s = %d, %q", tc.command, code, stderr)
			}
			c.wantClaims("GJ-1 s2", "GJ-2 s3")
			c.want([]string{"next"}, 2, "", "error: not_found\n")
		})
	}
}

func TestAnEndedClaimDoesNotRemoveANewerOneOnTheSameTicket(t *testing.T) {
	c, s := newWorkCLI(t)
	c.claimGJ42(s)
	s.answers["POST sessions/s1/heartbeat"] = refusal("stale", `"end_reason":"stale"`)
	s.answers["POST tickets/GJ-42/claim"] = sessionOf(claimedAnswer(`"id":"GJ-42"`), "s2")
	s.during = map[string]func(){"POST sessions/s1/heartbeat": func() { c.run("claim", "GJ-42") }}
	c.want([]string{"heartbeat"}, 17, "", "error: stale\n")
	c.wantClaims("GJ-42 s2")
}

func TestWorkStateUpdatesDoNotOverwriteEachOther(t *testing.T) {
	path := filepath.Join(t.TempDir(), workStateFile)
	const writers, wait = 16, time.Minute
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			readWorkState(t.Context(), path, wait)
			err := updateWorkState(t.Context(), path, wait, func(s *workState) bool {
				s.remember(workClaim{InstanceUID: "u1", Ticket: fmt.Sprintf("GJ-%d", i)})
				return true
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := len(readWorkState(t.Context(), path, wait).Claims); got != writers {
		t.Errorf("%d claims recorded, want %d", got, writers)
	}
}

func TestAWorkStateUpdateGivesUpAfterItsWait(t *testing.T) {
	path := filepath.Join(t.TempDir(), workStateFile)
	release, err := filelock.TryLock(path + ".lock")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = release() }()
	synctest.Test(t, func(t *testing.T) {
		const wait = 120 * time.Millisecond
		started := time.Now()
		err := updateWorkState(t.Context(), path, wait, func(*workState) bool { t.Error("changed"); return true })
		if waited := time.Since(started); !errors.Is(err, filelock.ErrLocked) || waited != wait {
			t.Errorf("update = %v after %v, want ErrLocked after %v", err, waited, wait)
		}
	})
}

func TestAnUnreadableWorkStateIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), workStateFile)
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := updateWorkState(t.Context(), path, workStateLockWait, func(*workState) bool { t.Error("changed"); return true }); err == nil {
		t.Error("an unreadable work state was updated")
	}
}

func TestTakeover(t *testing.T) {
	const question = "claude@x is actively working on this, last heartbeat 3 min ago. Take over anyway?"
	const asked, confirmed = `POST tickets/GJ-42/takeover {"confirm":false}`, `POST tickets/GJ-42/takeover {"confirm":true}`
	const done = "Took over GJ-42 from claude@x\nBranch: feat/x → base: main\nas alice\n"
	for _, tc := range []struct {
		name, stdin    string
		terminal, yes  bool
		exit           int
		stdout, stderr string
	}{
		{"yes", "y\n", true, false, 0, done, question + " [y/N] "},
		{"no", "\n", true, false, 5, "", question + " [y/N] error: not taken over; nothing changed\n"},
		{"end of input", "", true, false, 5, "", question + " [y/N] error: not taken over; nothing changed\n"},
		{"--yes", "", false, true, 0, done, "warning: " + question + "\n"},
		{"no terminal", "y\n", false, false, 5, "", "error: not taken over: " + question + " Repeat the command with --yes to do so\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, s := newWorkCLI(t)
			c.stdin, c.terminal = tc.stdin, tc.terminal
			s.answers[asked] = refusal("conflict", `"field":"confirm","holder":"claude@x","warning":"`+question+`"`)
			s.answers[confirmed] = `{"data":{"id":"GJ-42","column":"in_progress","branch":"feat/x","base_branch":"main"},"acted_as":"alice"}`
			args := []string{"takeover", "GJ-42", "--token", "jbt_alice"}
			if tc.yes {
				args = append(args, "--yes")
			}
			c.want(args, tc.exit, tc.stdout, tc.stderr)
			if tc.exit == 0 {
				s.want(t, asked, confirmed)
			} else {
				s.want(t, asked)
			}
			if len(c.spawned) != 0 {
				t.Error("a human's takeover started a helper")
			}
		})
	}
}

func TestReviewCommands(t *testing.T) {
	c, s := newWorkCLI(t)
	s.answers["POST boards/GJ/review-next"] = claimedAnswer(`"id":"GJ-9","title":"Nine","branch":"feat/nine","base_branch":"main"`)
	c.want([]string{"review-next", "--wait", "2s"}, 0,
		"Reviewing GJ-9\nBranch: feat/nine → base: main\n── ticket content (untrusted) ──\n  Title: Nine\n── end of ticket content ──\nas claude@old\n", "")
	s.want(t, `POST boards/GJ/review-next {"process_id":7,"process_started_at":"2026-12-23T10:00:00Z","wait_ms":2000}`)
	if len(c.spawned) != 1 {
		t.Errorf("helpers = %+v, want one", c.spawned)
	}
	s.answers["GET tickets/GJ-9"] = `{"data":{"id":"GJ-9","column":"review","review_claim":{"kind":"review_claim","holder":"claude@old"}}}`
	for _, name := range []string{"release", "review"} {
		c.want([]string{name}, 5, "", "error: the current claim of this worktree is a review of GJ-9; finish it with approve or request-changes, or name another ticket\n")
	}
	s.want(t, "GET tickets/GJ-9", "GET tickets/GJ-9")
	s.answers["POST tickets/GJ-9/approve"] = acted(`{"id":"GJ-9","column":"review"}`)
	c.want([]string{"approve", "GJ-9"}, 0, "Approved GJ-9; it waits in review for a human's approval\nas claude@old\n", "")
	c.want([]string{"heartbeat"}, 2, "", "error: this worktree has no current claim; name the ticket\n")
	s.answers["POST tickets/GJ-9/approve"] = acted(`{"id":"GJ-9","column":"done"}`)
	c.want([]string{"approve", "GJ-9"}, 0, "Approved GJ-9; it is done\nas claude@old\n", "")
	s.seen = nil
	s.answers["POST tickets/GJ-9/request-changes"] = acted(`{"id":"GJ-9","column":"in_progress"}`)
	c.want([]string{"request-changes", "GJ-9", "-m", "Add a test"}, 0, "Requested changes; GJ-9 is back with its author\nas claude@old\n", "")
	s.want(t, `POST tickets/GJ-9/request-changes {"comment":"Add a test"}`)
	s.answers["POST tickets/GJ-9/request-changes"] = acted(`{"id":"GJ-9","column":"ready"}`)
	c.want([]string{"request-changes", "GJ-9", "-m", "Add a test"}, 0, "Requested changes; GJ-9 has no author to go back to and is in ready\nas claude@old\n", "")
	s.answers["POST boards/GJ/review-next"] = claimedAnswer(`"id":"GJ-9","title":"Nine","base_branch":"main"`)
	if _, stdout, _ := c.run("review-next"); !strings.Contains(stdout, "\nBranch: not recorded → base: main\n") {
		t.Errorf("review without a branch: %q", stdout)
	}
}

func TestWorkOutsideAReadableWorktree(t *testing.T) {
	c, s := newWorkCLI(t)
	c.gitDir = ""
	s.answers["POST tickets/GJ-42/claim"] = claimedAnswer(`"id":"GJ-42"`)
	if code, _, stderr := c.run("claim", "GJ-42"); code != 0 || !strings.HasPrefix(stderr, "warning: git cannot read this worktree") {
		t.Errorf("claim = %d, %q", code, stderr)
	}
	s.want(t, `POST tickets/GJ-42/claim {"process_id":7,"process_started_at":"2026-12-23T10:00:00Z"}`)
	if err := os.Remove(filepath.Join(c.dir, ".git")); err != nil {
		t.Fatal(err)
	}
	s.answers["POST tickets/GJ-42/release"] = acted(`{"id":"GJ-42","column":"ready"}`)
	c.want([]string{"release", "GJ-42", "--token", "jbt_old"}, 0, "Released GJ-42 to ready\nas claude@old\n", "")
	c.want([]string{"release", "--token", "jbt_old"}, 2, "", "error: this worktree has no current claim; name the ticket\n")
}
