package cli

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

const (
	standInEnv     = "JOBBOARD_CLI_TEST_STAND_IN"
	standInFileEnv = "JOBBOARD_CLI_TEST_FILE"
)

func testProgram(t *testing.T) string {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return self
}

func standIn(t *testing.T, role string, env ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(testProgram(t), "-test.run=^TestStandIn$")
	cmd.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
		name, _, _ := strings.Cut(entry, "=")
		return strings.EqualFold(name, agentPIDEnv) || strings.EqualFold(name, claudePIDEnv)
	})
	cmd.Env = append(append(cmd.Env, standInEnv+"="+role), env...)
	return cmd
}

func startAgent(t *testing.T) (pid int, end func()) {
	t.Helper()
	cmd := standIn(t, "agent")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	ended := false
	end = func() {
		if !ended {
			ended = true
			_ = stdin.Close()
			_ = cmd.Wait()
		}
	}
	t.Cleanup(end)
	return cmd.Process.Pid, end
}

func TestStandIn(t *testing.T) {
	switch os.Getenv(standInEnv) {
	case "agent":
		_, _ = io.Copy(io.Discard, os.Stdin)
	case "shell":
		cmd := standIn(t, "claim", agentPIDEnv+"="+os.Getenv(agentPIDEnv))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("claim: %v\n%s", err, out)
		}
	case "claim":
		c, s := newWorkCLI(t)
		c.realCaller = true
		c.env[agentPIDEnv] = os.Getenv(agentPIDEnv)
		c.claimGJ42(s)
		body, err := json.Marshal(c.spawned)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Clean(os.Getenv(standInFileEnv)), body, 0o600); err != nil {
			t.Fatal(err)
		}
	default:
		t.Skip("only runs as another process of a test")
	}
}

func TestAClaimOutlivesTheShellThatMadeIt(t *testing.T) {
	agent, endAgent := startAgent(t)
	file := filepath.Join(t.TempDir(), "helpers.json")
	shell := standIn(t, "shell", agentPIDEnv+"="+strconv.Itoa(agent), standInFileEnv+"="+file)
	if out, err := shell.CombinedOutput(); err != nil {
		t.Fatalf("shell: %v\n%s", err, out)
	}
	body, err := os.ReadFile(filepath.Clean(file))
	if err != nil {
		t.Fatal(err)
	}
	var helpers []helper.Session
	if err := json.Unmarshal(body, &helpers); err != nil || len(helpers) != 1 {
		t.Fatalf("helpers = %s, %v; want one", body, err)
	}
	watched := helpers[0]
	if watched.PID != agent || !proc.Alive(watched.PID, watched.PIDStart) {
		t.Fatalf("the helper watches %+v, want the running agent %d; the shell was %d", watched, agent, shell.Process.Pid)
	}

	c := newTestCLI(t)
	var seen []string
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, strings.TrimPrefix(r.URL.Path, "/api/v1/sessions/s1/"))
		if len(seen) == 2 {
			endAgent()
		}
		_, _ = io.WriteString(w, `{"data":{"interval_ms":20,"stale_timeout_ms":60000}}`)
	}))
	t.Cleanup(s.Close)
	c.connect(s.URL, "u1", "Home")
	c.store(credstore.WorktreeKey("w1"), "jbt_agent")
	c.want(heartbeatArgs(s.URL, watched.PID, watched.PIDStart), 0, "heartbeat helper ended: session_ended\n", "")
	if want := []string{"heartbeat", "heartbeat", "end"}; !slices.Equal(seen, want) {
		t.Errorf("requests = %q, want %q", seen, want)
	}
}

func TestTheAgentProcessComesFromTheEnvironment(t *testing.T) {
	agent, _ := startAgent(t)
	started, err := proc.StartTime(agent)
	if err != nil {
		t.Fatal(err)
	}
	id, self := strconv.Itoa(agent), strconv.Itoa(os.Getpid())
	for name, env := range map[string]map[string]string{
		"its own variable wins":        {agentPIDEnv: id, claudePIDEnv: self},
		"its own variable alone":       {agentPIDEnv: id},
		"CLAUDE_PID alone":             {claudePIDEnv: id},
		"an empty variable is not set": {agentPIDEnv: "", claudePIDEnv: id},
	} {
		got, err := agentProcess(env)
		if err != nil || got.ProcessID != int64(agent) || !got.ProcessStartedAt.Equal(started) {
			t.Errorf("%s: %+v, %v; want %d started at %v", name, got, err, agent, started)
		}
	}
}

func TestAClaimWithoutAnAgentProcessWarns(t *testing.T) {
	gone, end := startAgent(t)
	end()
	if _, err := proc.StartTime(gone); !errors.Is(err, proc.ErrNotRunning) {
		t.Fatalf("the ended agent %d: %v", gone, err)
	}
	id, self := strconv.Itoa(gone), strconv.Itoa(os.Getpid())
	commands := []struct {
		args    []string
		request string
	}{
		{[]string{"claim-next"}, `POST boards/GJ/claim-next {"branch":"feat/login"}`},
		{[]string{"claim", "GJ-42"}, `POST tickets/GJ-42/claim {"branch":"feat/login"}`},
		{[]string{"review-next"}, `POST boards/GJ/review-next {}`},
	}
	for name, problem := range map[string]struct {
		env    map[string]string
		reason string
	}{
		"not set":              {nil, "neither JOBBOARD_AGENT_PID nor CLAUDE_PID is set"},
		"empty":                {map[string]string{agentPIDEnv: "", claudePIDEnv: ""}, "neither JOBBOARD_AGENT_PID nor CLAUDE_PID is set"},
		"not a number":         {map[string]string{agentPIDEnv: "abc", claudePIDEnv: self}, `JOBBOARD_AGENT_PID is "abc", which is not a process ID (a positive whole number)`},
		"zero":                 {map[string]string{agentPIDEnv: "0", claudePIDEnv: self}, `JOBBOARD_AGENT_PID is "0", which is not a process ID (a positive whole number)`},
		"negative":             {map[string]string{agentPIDEnv: "-5", claudePIDEnv: self}, `JOBBOARD_AGENT_PID is "-5", which is not a process ID (a positive whole number)`},
		"not running":          {map[string]string{agentPIDEnv: id, claudePIDEnv: self}, "JOBBOARD_AGENT_PID names process " + id + ", which is not running"},
		"a bad CLAUDE_PID":     {map[string]string{claudePIDEnv: "x"}, `CLAUDE_PID is "x", which is not a process ID (a positive whole number)`},
		"an ended Claude Code": {map[string]string{claudePIDEnv: id}, "CLAUDE_PID names process " + id + ", which is not running"},
	} {
		t.Run(name, func(t *testing.T) {
			for _, command := range commands {
				c, s := newWorkCLI(t)
				c.realCaller = true
				for variable, value := range problem.env {
					c.env[variable] = value
				}
				route, _, _ := strings.Cut(command.request, " {")
				s.answers[route] = claimedAnswer(`"id":"GJ-42"`)
				warning := "warning: no heartbeat helper runs for this claim (" + problem.reason + "); run \"jobboard heartbeat\" every 5m0s, or the claim goes stale; " +
					"for later claims, set JOBBOARD_AGENT_PID to the process ID of the agent itself, not of its shell\n"
				if code, _, stderr := c.run(command.args...); code != 0 || stderr != warning {
					t.Errorf("%v = %d, %q\nwant %q", command.args, code, stderr, warning)
				}
				if len(c.spawned) != 0 {
					t.Errorf("%v started helpers: %+v", command.args, c.spawned)
				}
				s.want(t, command.request)
			}
		})
	}
}

func TestAHumanClaimWithoutAnAgentProcessDoesNotWarn(t *testing.T) {
	c, s := newWorkCLI(t)
	c.realCaller = true
	s.answers["POST tickets/GJ-42/claim"] = `{"data":{"ticket":{"id":"GJ-42"},"warnings":[]},"acted_as":"alice"}`
	if code, _, stderr := c.run("claim", "GJ-42", "--token", "jbt_alice"); code != 0 || stderr != "" || len(c.spawned) != 0 {
		t.Errorf("claim = %d, %q, helpers %+v", code, stderr, c.spawned)
	}
}
