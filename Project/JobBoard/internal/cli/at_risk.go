package cli

import (
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/helper"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

const stopsAtRisk = "jobboard/stops-at-risk"

func stopAtRisk(cmd *cobra.Command) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[stopsAtRisk] = "true"
	return cmd
}

func (a *app) checkAtRisk(cmd *cobra.Command) error {
	if cmd.Hidden {
		return nil
	}
	mark, found := a.worktreeMark(cmd)
	if !found {
		return nil
	}
	text := "at risk: no heartbeat for this worktree's claim has reached the instance since " +
		mark.LastHeartbeat.UTC().Format(time.RFC3339) + ", so the claim may go stale; stop work or save it now"
	if cmd.Annotations[stopsAtRisk] != "" {
		return &client.Error{Code: contract.AtRisk, Message: text, Details: client.Details{Since: mark.LastHeartbeat}}
	}
	a.out.Warning(text)
	return nil
}

func (a *app) worktreeMark(cmd *cobra.Command) (helper.Mark, bool) {
	config, err := paths.ConfigDir()
	if err != nil {
		return helper.Mark{}, false
	}
	marks, err := helper.AtRisk(config, a.now())
	if err != nil || len(marks) == 0 {
		return helper.Mark{}, false
	}
	dir, err := a.workDir()
	if err != nil {
		return helper.Mark{}, false
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		return helper.Mark{}, false
	}
	record, err := a.worktree(root).Read(cmd.Context())
	if err != nil || record.WorktreeID == "" {
		return helper.Mark{}, false
	}
	marks = slices.DeleteFunc(marks, func(m helper.Mark) bool { return m.WorktreeUID != record.WorktreeID })
	if len(marks) == 0 {
		return helper.Mark{}, false
	}
	return slices.MinFunc(marks, func(x, y helper.Mark) int { return x.LastHeartbeat.Compare(y.LastHeartbeat) }), true
}
