package helper

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/proc"
)

const (
	Command = "__heartbeat"

	FlagSession  = "session"
	FlagPID      = "pid"
	FlagPIDStart = "pid-start"
	FlagInterval = "interval"
	FlagStale    = "stale"
	FlagAddress  = "address"
	FlagWorktree = "worktree"

	MinStaleIntervals = 4

	tokenEnv = "JOBBOARD_TOKEN"
)

var ErrNoStoredToken = errors.New("helper: only a worktree's own agent has a stored token that a heartbeat helper can use")

type Session struct {
	ID           string
	PID          int
	PIDStart     time.Time
	Interval     time.Duration
	StaleTimeout time.Duration
	Address      string
	WorktreeUID  string
}

func (s Session) validate() error {
	switch {
	case !sessionIDPattern.MatchString(s.ID):
		return errors.New("helper: the agent session ID is not valid")
	case s.WorktreeUID == "":
		return ErrNoStoredToken
	case s.PID <= 0 || s.PIDStart.UnixMilli() <= 0:
		return errors.New("helper: the agent process needs a process ID and a start time")
	case s.Interval < time.Millisecond || s.StaleTimeout < time.Millisecond:
		return errors.New("helper: the heartbeat interval and the stale timeout must be positive")
	case s.Address == "":
		return errors.New("helper: the instance address is missing")
	}
	return nil
}

func (s Session) args() []string {
	flag := func(name, value string) string { return "--" + name + "=" + value }
	number := func(name string, value int64) string { return flag(name, strconv.FormatInt(value, 10)) }
	return []string{
		Command,
		flag(FlagSession, s.ID),
		number(FlagPID, int64(s.PID)),
		number(FlagPIDStart, s.PIDStart.UnixMilli()),
		number(FlagInterval, s.Interval.Milliseconds()),
		number(FlagStale, s.StaleTimeout.Milliseconds()),
		flag(FlagAddress, s.Address),
		flag(FlagWorktree, s.WorktreeUID),
	}
}

func SpawnHelper(s Session) error {
	return spawn(s, os.Executable, proc.SpawnDetached)
}

func spawn(s Session, program func() (string, error), start func(exe string, args, env []string) (int, error)) error {
	if s.StaleTimeout == 0 {
		s.StaleTimeout = MinStaleIntervals * s.Interval
	}
	if err := s.validate(); err != nil {
		return err
	}
	exe, err := program()
	if err != nil {
		return fmt.Errorf("helper: find the jobboard program: %w", err)
	}
	env, err := helperEnv(os.Environ())
	if err != nil {
		return err
	}
	if _, err := start(exe, s.args(), env); err != nil {
		return fmt.Errorf("helper: start the heartbeat helper: %w", err)
	}
	return nil
}

func helperEnv(inherited []string) ([]string, error) {
	env := make([]string, 0, len(inherited))
	for _, entry := range inherited {
		name, value, _ := strings.Cut(entry, "=")
		switch {
		case strings.EqualFold(name, tokenEnv):
			continue
		case name == paths.HomeEnv && value != "":
			dir, err := paths.ConfigDir()
			if err != nil {
				return nil, err
			}
			entry = name + "=" + dir
		}
		env = append(env, entry)
	}
	return env, nil
}
