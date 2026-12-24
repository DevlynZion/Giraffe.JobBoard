package helper

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

const (
	FlagSelfTest = "selftest"

	selfTestTimeout = 15 * time.Second
	selfTestSession = "selftest-"
)

func SelfTest(ctx context.Context) error {
	return selfTest(ctx, os.Executable, proc.RunDetached)
}

func selfTest(ctx context.Context, program func() (string, error), run func(ctx context.Context, exe string, args, env []string) error) error {
	exe, err := program()
	if err != nil {
		return fmt.Errorf("helper: find the jobboard program: %w", err)
	}
	env, err := helperEnv(os.Environ())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, selfTestTimeout)
	defer cancel()
	err = run(ctx, exe, []string{Command, "--" + FlagSelfTest}, env)
	var exit *exec.ExitError
	switch {
	case errors.As(err, &exit):
		return fmt.Errorf("helper: the heartbeat helper starts but its own check fails (%w)", err)
	case errors.Is(err, context.DeadlineExceeded):
		return fmt.Errorf("helper: the heartbeat helper did not answer within %s", selfTestTimeout)
	case err != nil:
		return fmt.Errorf("helper: start the heartbeat helper: %w", err)
	}
	return nil
}

func CheckEnvironment(configDir string) error {
	release, err := filesOf(configDir, selfTestSession+rand.Text()).reserve()
	if err != nil {
		return err
	}
	release()
	if _, err := proc.StartTime(os.Getpid()); err != nil {
		return fmt.Errorf("helper: read the start time of a process: %w", err)
	}
	return nil
}
