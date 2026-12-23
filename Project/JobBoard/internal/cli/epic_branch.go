package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newEpicBranchCommand(a *app) *cobra.Command {
	var none bool
	var base string
	cmd := &cobra.Command{
		Use:   "branch <epic> (<branch> | --none)",
		Short: "Set, change or remove the integration branch of an epic (humans only)",
		Long: "Set the branch the epic's tickets merge into. The epic then gets a merge ticket, which merges that branch\n" +
			"into the base branch when all other tickets are finished. JobBoard only records the names; it creates no\n" +
			"branch. --none removes the branch and closes the merge ticket.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			change, err := epicBranch(args[1:], none, base, cmd.Flags().Changed("base"))
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.SetEpicBranch(cmd.Context(), args[0], change)
			if err != nil {
				return err
			}
			text := got.Data.ID + " has no branch"
			if got.Data.Branch != "" {
				text = got.Data.ID + " has " + branchText(got.Data)
			}
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
	cmd.Flags().BoolVar(&none, "none", false, "remove the epic's branch")
	cmd.Flags().StringVar(&base, "base", "", "branch the epic branch merges into in the end (default: unchanged, at first the board's default branch)")
	cmd.MarkFlagsMutuallyExclusive("none", "base")
	return cmd
}

func epicBranch(given []string, none bool, base string, withBase bool) (client.EpicBranch, error) {
	if none == (len(given) == 1) {
		return client.EpicBranch{}, invalidInput("branch", "give either a branch name or --none")
	}
	if none {
		return client.EpicBranch{}, nil
	}
	branch, err := branchName("branch", given[0])
	if err != nil {
		return client.EpicBranch{}, err
	}
	change := client.EpicBranch{Branch: &branch}
	if withBase {
		if base, err = branchName("base_branch", base); err != nil {
			return client.EpicBranch{}, err
		}
		change.BaseBranch = &base
	}
	return change, nil
}

func branchText(epic client.Epic) string {
	text := "branch " + epic.Branch + " → base: " + epic.BaseBranch
	if m := epic.MergeTicket; m != nil {
		text += "; merge ticket " + m.ID + ", " + output.MergeStateText(*m)
	}
	return text
}
