package cli

import (
	"errors"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

type heartbeatHelperData struct {
	EndReason string `json:"end_reason"`
}

type helperCheckData struct {
	CanRun bool `json:"can_run"`
}

func newHeartbeatHelperCommand(a *app) *cobra.Command {
	var s helper.Session
	var start, interval, stale int64
	var selfTest bool
	cmd := &cobra.Command{
		Use:    helper.Command,
		Short:  "Keep the claim of an agent session alive until the agent or the claim ends",
		Hidden: true,
		Args:   cobra.NoArgs,
		PreRun: func(cmd *cobra.Command, _ []string) {
			if selfTest {
				return
			}
			for _, name := range []string{
				helper.FlagSession, helper.FlagPID, helper.FlagPIDStart, helper.FlagInterval,
				helper.FlagStale, helper.FlagAddress, helper.FlagWorktree,
			} {
				_ = cmd.MarkFlagRequired(name)
			}
		},
		RunE: func(cmd *cobra.Command, _ []string) error {
			if selfTest {
				return a.checkHelper()
			}
			s.PIDStart = time.UnixMilli(start)
			s.Interval = time.Duration(interval) * time.Millisecond
			s.StaleTimeout = time.Duration(stale) * time.Millisecond
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()
			config, err := paths.ConfigDir()
			if err != nil {
				return err
			}
			api, err := a.helperClient(s)
			if err != nil {
				return err
			}
			reason, err := helper.Run(ctx, config, s, api)
			if err != nil {
				return err
			}
			return a.out.Message("heartbeat helper ended: "+reason, heartbeatHelperData{EndReason: reason})
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&s.ID, helper.FlagSession, "", "agent session ID from the claim")
	flags.IntVar(&s.PID, helper.FlagPID, 0, "process ID of the agent")
	flags.Int64Var(&start, helper.FlagPIDStart, 0, "start time of the agent process in Unix milliseconds")
	flags.Int64Var(&interval, helper.FlagInterval, 0, "heartbeat interval in milliseconds")
	flags.Int64Var(&stale, helper.FlagStale, 0, "stale timeout in milliseconds")
	flags.StringVar(&s.Address, helper.FlagAddress, "", "address of the connected instance")
	flags.StringVar(&s.WorktreeUID, helper.FlagWorktree, "", "worktree ID whose stored token to use")
	flags.BoolVar(&selfTest, helper.FlagSelfTest, false, "only check that a heartbeat helper can run here")
	return cmd
}

func (a *app) checkHelper() error {
	config, err := paths.ConfigDir()
	if err != nil {
		return err
	}
	if err := helper.CheckEnvironment(config); err != nil {
		return err
	}
	if _, err := a.credentials(); err != nil {
		return err
	}
	return a.out.Message("heartbeat helper can run", helperCheckData{CanRun: true})
}

func (a *app) helperClient(s helper.Session) (*client.Client, error) {
	creds, err := a.openCreds()
	if err != nil {
		return nil, identity.NotResolved("the credential store cannot be opened", err)
	}
	token, err := creds.Get(credstore.Service, credstore.WorktreeKey(s.WorktreeUID))
	if errors.Is(err, credstore.ErrNotFound) {
		return nil, identity.NotResolved("no token is stored for this worktree's agent", nil)
	}
	if err != nil {
		return nil, identity.NotResolved("the credential store cannot be read", err)
	}
	known, err := client.OpenInstanceStore()
	if err != nil {
		return nil, err
	}
	return known.Connect(client.Options{
		Address:        s.Address,
		Token:          token,
		TokenSource:    client.TokenFromStore,
		Version:        a.info.Version,
		Timeout:        helper.RequestTimeout,
		SingleAttempt:  true,
		KeepConnection: true,
	})
}
