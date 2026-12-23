package helper

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/settings"
)

func program() (string, error) {
	return "/bin/jobboard", nil
}

func TestSpawnPassesTheSessionButNoToken(t *testing.T) {
	t.Setenv(identity.TokenEnv, "jbt_secret")
	t.Chdir(t.TempDir())
	t.Setenv(paths.HomeEnv, "portable")
	var gotExe string
	var gotArgs, gotEnv []string
	err := spawn(testSession(), program, func(exe string, args, env []string) (int, error) {
		gotExe, gotArgs, gotEnv = exe, args, env
		return 1, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"__heartbeat", "--session=s1", "--pid=4242", "--pid-start=1798020000000", "--interval=300000", "--stale=1800000", "--address=http://localhost:7744", "--worktree=w1"}
	if gotExe != "/bin/jobboard" || !slices.Equal(gotArgs, want) {
		t.Errorf("started %s %q\nwant %q", gotExe, gotArgs, want)
	}
	if strings.Contains(strings.Join(gotEnv, "\n"), "jbt_secret") {
		t.Error("the token is in the helper's environment")
	}
	home, err := filepath.Abs("portable")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(gotEnv, paths.HomeEnv+"="+home) || len(gotEnv) < len(os.Environ())-1 {
		t.Errorf("environment = %q, want the inherited one with an absolute %s", gotEnv, paths.HomeEnv)
	}
}

func TestTheShortestStaleTimeoutMatchesTheInstance(t *testing.T) {
	if MinStaleIntervals != settings.StaleHeartbeatFactor {
		t.Errorf("the helper assumes %d intervals, the instance allows %d", MinStaleIntervals, settings.StaleHeartbeatFactor)
	}
}

func TestSpawnWithoutAStaleTimeoutTakesTheShortestAllowed(t *testing.T) {
	s := testSession()
	s.StaleTimeout = 0
	err := spawn(s, program, func(_ string, args, _ []string) (int, error) {
		if !slices.Contains(args, "--stale=1200000") {
			t.Errorf("args = %q, want four intervals as the stale timeout", args)
		}
		return 1, nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestSpawnRefusesAnIncompleteSession(t *testing.T) {
	never := func(string, []string, []string) (int, error) {
		t.Error("a helper was started")
		return 0, nil
	}
	for name, change := range map[string]func(*Session){
		"no session":          func(s *Session) { s.ID = "" },
		"path as session":     func(s *Session) { s.ID = "../../x" },
		"no process":          func(s *Session) { s.PID = 0 },
		"no start time":       func(s *Session) { s.PIDStart = time.Time{} },
		"no interval":         func(s *Session) { s.Interval = 0 },
		"negative stale":      func(s *Session) { s.StaleTimeout = -time.Second },
		"no address":          func(s *Session) { s.Address = "" },
		"no worktree's token": func(s *Session) { s.WorktreeUID = "" },
	} {
		s := testSession()
		change(&s)
		err := spawn(s, program, never)
		if err == nil || (s.WorktreeUID == "") != errors.Is(err, ErrNoStoredToken) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestSpawnReportsAFailedStart(t *testing.T) {
	broken := errors.New("broken")
	if err := spawn(testSession(), func() (string, error) { return "", broken }, nil); !errors.Is(err, broken) {
		t.Errorf("no program: %v", err)
	}
	if err := spawn(testSession(), program, func(string, []string, []string) (int, error) { return 0, broken }); !errors.Is(err, broken) {
		t.Errorf("failed start: %v", err)
	}
}
