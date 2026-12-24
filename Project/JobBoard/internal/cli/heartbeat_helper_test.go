package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

func heartbeatArgs(address string, pid int, start time.Time) []string {
	return []string{
		"__heartbeat", "--session=s1", "--pid=" + strconv.Itoa(pid), "--pid-start=" + strconv.FormatInt(start.UnixMilli(), 10),
		"--interval=20", "--stale=60000", "--address=" + address, "--worktree=w1",
	}
}

func TestHeartbeatHelperUsesTheStoredTokenUntilTheClaimEnds(t *testing.T) {
	c := newTestCLI(t)
	var seen []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.Path+" "+r.Header.Get("Authorization"))
		w.WriteHeader(http.StatusConflict)
		_, _ = w.Write([]byte(`{"error":{"code":"taken_over","message":"no","details":{"end_reason":"taken_over"}}}`))
	}))
	t.Cleanup(s.Close)
	c.connect(s.URL, "u1", "Home")
	c.store(credstore.WorktreeKey("w1"), "jbt_agent")
	start, err := proc.StartTime(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	c.want(heartbeatArgs(s.URL, os.Getpid(), start), 0, "heartbeat helper ended: taken_over\n", "")
	if len(seen) != 1 || seen[0] != "POST /api/v1/sessions/s1/heartbeat Bearer jbt_agent" {
		t.Errorf("requests = %q", seen)
	}

	seen = nil
	c.want(heartbeatArgs(s.URL, os.Getpid(), start.Add(-time.Hour)), 0, "heartbeat helper ended: session_ended\n", "")
	if len(seen) != 1 || seen[0] != "POST /api/v1/sessions/s1/end Bearer jbt_agent" {
		t.Errorf("requests for a reused process ID = %q", seen)
	}
}

func TestHeartbeatHelperRefusals(t *testing.T) {
	c := newTestCLI(t)
	s := serve(t, "", healthy)
	c.want(heartbeatArgs(s.URL, 1, c.now), 8, "", "error: identity not resolved: no token is stored for this worktree's agent\n")
	c.store(credstore.WorktreeKey("w1"), "jbt_agent")
	if code, _, stderr := c.run(heartbeatArgs(s.URL, 1, c.now)...); code != 8 || !strings.Contains(stderr, "has not confirmed this instance") {
		t.Errorf("unconfirmed address: %d, %q", code, stderr)
	}
	if code, _, stderr := c.run("__heartbeat", "--session=s1"); code != 1 || !strings.Contains(stderr, "required flag") {
		t.Errorf("missing flags: %d, %q", code, stderr)
	}
	c.want([]string{"__heartbeat", "--selftest"}, 0, "heartbeat helper can run\n", "")
	c.want([]string{"__heartbeat", "--selftest", "--json"}, 0, `{"contract":"1","ok":true,"data":{"can_run":true}}`+"\n", "")
	if err := os.WriteFile(filepath.Join(c.home, "blocked"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(paths.HomeEnv, filepath.Join(c.home, "blocked"))
	if code, _, stderr := c.run("__heartbeat", "--selftest"); code != 1 || !strings.Contains(stderr, "sessions folder") {
		t.Errorf("selftest without a folder: %d, %q", code, stderr)
	}
	if _, stdout, _ := c.run("--help"); strings.Contains(stdout, "__heartbeat") {
		t.Error("the help lists the hidden command")
	}
}

func (c *testCLI) markAtRisk(session, worktree string, last time.Time) {
	c.t.Helper()
	body, err := json.Marshal(helper.Mark{WorktreeUID: worktree, LastHeartbeat: last, StaleAt: last.Add(30 * time.Minute)})
	if err != nil {
		c.t.Fatal(err)
	}
	dir := filepath.Join(c.home, "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		c.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, session+".at-risk"), body, 0o600); err != nil {
		c.t.Fatal(err)
	}
}

const atRiskText = "at risk: no heartbeat for this worktree's claim has reached the instance since 2026-12-23T09:44:00Z, so the claim may go stale; stop work or save it now"

func TestEveryCommandWarnsWhenTheClaimIsAtRisk(t *testing.T) {
	c := newTestCLI(t)
	c.record = identity.Record{WorktreeID: "w1"}
	const version = "jobboard 1.0.0\ncommit: abc\nbuilt: today\n"
	c.markAtRisk("other", "w2", c.now.Add(-20*time.Minute))
	c.want([]string{"version"}, 0, version, "")
	c.markAtRisk("s1", "w1", c.now.Add(-15*time.Minute))
	c.markAtRisk("s2", "w1", c.now.Add(-16*time.Minute))
	c.want([]string{"version"}, 0, version, "warning: "+atRiskText+"\n")
	c.want([]string{"version", "--quiet"}, 0, version, "warning: "+atRiskText+"\n")
	c.now = c.now.Add(time.Hour)
	c.want([]string{"version"}, 0, version, "")
}

func TestAWorkCommandStopsWhenTheClaimIsAtRisk(t *testing.T) {
	c := newTestCLI(t)
	c.record = identity.Record{WorktreeID: "w1"}
	ran := 0
	work := func(args ...string) (int, string, string) {
		var stdout, stderr strings.Builder
		a, _ := c.app()
		a.out = output.New(&stdout, &stderr)
		root := a.rootCommand(&stdout, &stderr)
		root.AddCommand(stopAtRisk(&cobra.Command{Use: "work", RunE: func(*cobra.Command, []string) error {
			ran++
			return nil
		}}))
		return a.run(root, args), stdout.String(), stderr.String()
	}
	if code, _, _ := work("work"); code != 0 || ran != 1 {
		t.Fatalf("without a mark: exit %d, ran %d", code, ran)
	}
	c.markAtRisk("s1", "w1", c.now.Add(-16*time.Minute))
	if code, stdout, stderr := work("work"); code != 18 || stdout != "" || stderr != "error: "+atRiskText+"\n" {
		t.Errorf("work = %d, %q, %q", code, stdout, stderr)
	}
	want := `{"contract":"1","ok":false,"error":{"code":"at_risk","message":"` + atRiskText + `","details":{"since":"2026-12-23T09:44:00Z"}}}` + "\n"
	if code, stdout, stderr := work("work", "--json"); code != 18 || stdout != want || stderr != "" {
		t.Errorf("work --json = %d, %q, %q", code, stdout, stderr)
	}
	if ran != 1 {
		t.Errorf("the command ran %d times, want once", ran)
	}
}
