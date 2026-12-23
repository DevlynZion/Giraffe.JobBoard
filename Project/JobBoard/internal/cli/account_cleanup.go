package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newAccountCleanUpCommand(a *app) *cobra.Command {
	var previewOnly bool
	cmd := &cobra.Command{
		Use:   "cleanup",
		Short: "Disable the agent accounts that have not been used for a while",
		Long: "Show the agent accounts that made no call for the configured time and hold no work, and disable them after\n" +
			"you confirm it in the browser. An account that is used again in the meantime is skipped.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			preview, err := api.PreviewCleanUp(cmd.Context())
			if err != nil {
				return err
			}
			if previewOnly {
				return a.out.CleanUpPreview(preview)
			}
			if len(preview.Accounts) == 0 {
				return a.out.Message("No agent account is "+preview.Reason+"; nothing to clean up",
					client.CleanUp{Disabled: []client.CleanedAccount{}, Skipped: []int64{}, Reason: preview.Reason})
			}
			a.out.Prompt(output.CleanUpText(preview))
			ids := make([]int64, 0, len(preview.Accounts))
			for _, account := range preview.Accounts {
				ids = append(ids, account.ID)
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.CleanUp], error) {
				return api.CleanUpAccounts(cmd.Context(), ids, opts...)
			})
			if err != nil {
				return err
			}
			if preview.More {
				a.out.Notice("more agent accounts are unused; run the command again")
			}
			return a.out.As(got.ActedAs).Message(cleanedText(got.Data, preview.Accounts), got.Data)
		},
	}
	cmd.Flags().BoolVar(&previewOnly, "preview", false, "only show the accounts, disable none")
	return cmd
}

func cleanedText(done client.CleanUp, previewed []client.UnusedAccount) string {
	var disabled, skipped []string
	for _, account := range done.Disabled {
		disabled = append(disabled, account.Name)
	}
	for _, id := range done.Skipped {
		for _, account := range previewed {
			if account.ID == id {
				skipped = append(skipped, account.Name)
			}
		}
	}
	text := fmt.Sprintf("Disabled %d, %s: %s", len(disabled), done.Reason, strings.Join(disabled, ", "))
	if len(skipped) > 0 {
		text += "\nSkipped, no longer unused: " + strings.Join(skipped, ", ")
	}
	return text
}
