package helper

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
)

func TestSelfTestStartsTheHiddenCommand(t *testing.T) {
	t.Setenv(identity.TokenEnv, "jbt_secret")
	err := selfTest(t.Context(), program, func(ctx context.Context, exe string, args, env []string) error {
		if _, limited := ctx.Deadline(); !limited {
			t.Error("the test may take forever")
		}
		if exe != "/bin/jobboard" || !slices.Equal(args, []string{"__heartbeat", "--selftest"}) || strings.Contains(strings.Join(env, "\n"), "jbt_secret") {
			t.Errorf("started %s %q", exe, args)
		}
		return nil
	})
	if err != nil {
		t.Error(err)
	}
}

func TestSelfTestSaysWhatIsWrong(t *testing.T) {
	broken := errors.New("broken")
	for want, failure := range map[string]error{
		"start the heartbeat helper: broken": broken,
		"its own check fails":                &exec.ExitError{ProcessState: &os.ProcessState{}},
		"did not answer within 15s":          context.DeadlineExceeded,
	} {
		err := selfTest(t.Context(), program, func(context.Context, string, []string, []string) error { return failure })
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%v: %v, want %q", failure, err, want)
		}
	}
	if err := selfTest(t.Context(), func() (string, error) { return "", broken }, nil); !errors.Is(err, broken) {
		t.Errorf("no program: %v", err)
	}
}

func TestCheckEnvironmentLeavesNothingBehind(t *testing.T) {
	dir := t.TempDir()
	if err := CheckEnvironment(dir); err != nil {
		t.Fatal(err)
	}
	if left, err := os.ReadDir(filepath.Join(dir, SessionsFolder)); err != nil || len(left) != 0 {
		t.Errorf("left %v, %v", left, err)
	}
	blocked := filepath.Join(dir, "file")
	if err := os.WriteFile(blocked, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CheckEnvironment(blocked); err == nil {
		t.Error("a configuration folder that cannot hold files passes")
	}
}
