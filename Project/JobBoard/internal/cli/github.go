package cli

import (
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

const (
	flagTimeout = "timeout"

	fallbackIntervalS = 60
)

func newGitHubCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "github",
		Short: "Link the board to a GitHub repository and import its issues, as a human",
	}
	cmd.AddCommand(newGitHubLinkCommand(a))
	cmd.AddCommand(newGitHubUnlinkCommand(a))
	cmd.AddCommand(newGitHubImportIssuesCommand(a))
	return cmd
}

func newGitHubLinkCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "link <owner/name>",
		Short: "Link the board to a GitHub repository, after you confirm it in the browser",
		Long: "Link the board to a GitHub repository, after you confirm it in the browser. The instance asks GitHub for the\n" +
			"repository with its own GitHub App. A board that has had no ticket yet also gets the repository's default\n" +
			"branch. Link the board again after the repository was renamed.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			owner, name, err := repositoryName(args[0])
			if err != nil {
				return err
			}
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.LinkedBoard], error) {
				return api.LinkRepository(cmd.Context(), board, owner, name, opts...)
			})
			if err != nil {
				return err
			}
			text := "Linked board " + got.Data.Key + " to " + got.Data.Repository + "\ndefault branch: " + got.Data.DefaultBranch
			if got.Data.RepositoryDefaultBranch != got.Data.DefaultBranch {
				text += " (the repository's is " + got.Data.RepositoryDefaultBranch + ")"
			}
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
}

func repositoryName(given string) (owner, name string, err error) {
	owner, name, _ = strings.Cut(strings.TrimSpace(given), "/")
	if owner == "" || name == "" || strings.Contains(name, "/") {
		return "", "", invalidInput("repository", "a repository is given as <owner>/<name>, not "+strconv.Quote(given))
	}
	return owner, name, nil
}

func newGitHubUnlinkCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "unlink",
		Short: "Unlink the board from its GitHub repository, after you confirm it in the browser",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Board], error) {
				return api.UnlinkRepository(cmd.Context(), board, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Unlinked board "+got.Data.Key+" from its GitHub repository", got.Data)
		},
	}
}

func newGitHubImportIssuesCommand(a *app) *cobra.Command {
	var confirmSecrets bool
	cmd := &cobra.Command{
		Use:   "import-issues",
		Short: "Import the open GitHub Issues of the linked repository, after you confirm it in the browser",
		Long: "Create a ticket in Backlog for every open issue of the repository the board is linked to, after you confirm it\n" +
			"in the browser. Issues that a ticket of the board already links are skipped, so running it again adds only\n" +
			"the missing ones. An issue that looks like it contains a credential is left out and named.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.IssueImport], error) {
				got, err := api.ImportIssues(cmd.Context(), board, confirmSecrets, opts...)
				if err != nil && len(opts) > 0 {
					err = importBrokeOff(err)
				}
				return got, err
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).IssueImport(got.Data)
		},
	}
	cmd.Flags().BoolVar(&confirmSecrets, "confirm-possible-secret", false, "import issues that look like they contain a credential too")
	return cmd
}

func importBrokeOff(err error) error {
	var failed *client.Error
	if !errors.As(err, &failed) || failed.Code == contract.GitHubUnavailable && !failed.AnswerLost {
		return err
	}
	reason, next := failed.Error(), "once that is solved, run the command again"
	switch failed.Code {
	case contract.StepUpRequired:
		reason, next = "the confirmation expired or was no longer valid", "run the command again"
	case contract.OutcomeUnknown:
		reason, next = "outcome unknown, because no usable answer came back", "run the command again"
	}
	stopped := *failed
	stopped.Err = nil
	stopped.Message = "the import did not finish: " + reason +
		"; tickets may already have been created, and they are kept: " + next + " to finish, which skips the issues that have a ticket"
	return &stopped
}

func newPRCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "pr",
		Short: "Link the pull requests of a ticket, and get or wait for their status",
	}
	cmd.AddCommand(newPRAddCommand(a))
	cmd.AddCommand(newPRSyncCommand(a))
	cmd.AddCommand(newPRWaitCommand(a))
	return cmd
}

func newPRAddCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "add <ticket> <url>",
		Short: "Link a GitHub pull request to a ticket, like \"link add --kind pr\"",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.addLink(cmd, args[0], client.LinkPR, args[1])
		},
	}
}

func newPRSyncCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "sync <ticket>",
		Short: "Show the status of a ticket's pull requests, fetched from GitHub when the last one is not fresh",
		Long: "Show the status of a ticket's pull requests. The instance asks GitHub only when the last status is older than\n" +
			"60 seconds; otherwise, and when GitHub cannot be asked, it shows the last known status and its age. The first\n" +
			"line, and outcome with --json, says which. The command succeeds in all these cases.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.SyncPullRequests(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).PullRequestSync(got.Data)
		},
	}
}

func newPRWaitCommand(a *app) *cobra.Command {
	var timeout time.Duration
	var since string
	cmd := &cobra.Command{
		Use:   "wait <ticket>",
		Short: "Wait until the state, checks or review of a ticket's pull requests change",
		Long: "Wait until the state, the checks or the review decision of one of the ticket's pull requests changes, instead of\n" +
			"asking GitHub over and over. Without a change the command succeeds when the timeout ends, with changed false in\n" +
			"the JSON output. Each answer has a value for --since of the next wait, so that no change in between is missed.\n" +
			"When the instance cannot watch the pull requests, for example because its GitHub gateway is off, the command\n" +
			"fails and says how often to ask GitHub directly.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if timeout < 0 || timeout > client.MaxPullRequestWait {
				return invalidInput(flagTimeout, "--"+flagTimeout+" must be from 0s to 10m, not "+timeout.String())
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return withFallback(err)
			}
			got, err := api.WaitForPullRequests(cmd.Context(), args[0], since, timeout)
			if err != nil {
				return withFallback(err)
			}
			return a.out.As(got.ActedAs).PullRequestWait(got.Data)
		},
	}
	cmd.Flags().DurationVar(&timeout, flagTimeout, client.MaxPullRequestWait, "how long to wait for a change, at most 10m; with 0s the answer comes at once")
	cmd.Flags().StringVar(&since, "since", "", "value of an earlier answer; a change after that answer ends the wait at once")
	return cmd
}

func withFallback(err error) error {
	var failed *client.Error
	if !errors.As(err, &failed) || failed.Code != contract.ConnectionError && failed.Code != contract.OutcomeUnknown {
		return err
	}
	unreachable := *failed
	unreachable.Message, unreachable.Err = err.Error(), nil
	unreachable.Details.FallbackIntervalS = fallbackIntervalS
	return &unreachable
}
