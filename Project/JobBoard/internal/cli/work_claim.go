package cli

import (
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const waitUsage = "how long to wait when there is no work yet, e.g. 90s; the instance limits it (default: do not wait)"

func addFilterFlags(cmd *cobra.Command, filter *client.NextFilter) {
	cmd.Flags().StringVar(&filter.Epic, "epic", "", "only tickets of this epic, e.g. GJ-E3")
	cmd.Flags().BoolVar(&filter.OnlyMine, "only-mine", false, "leave out tickets that request another AI agent")
}

func newClaimNextCommand(a *app) *cobra.Command {
	var filter client.NextFilter
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "claim-next",
		Short: "Claim the best available ticket, first of all work sent back to you",
		Long: "Pick the best available ticket and claim it in one step. Work that was sent back to you for changes\n" +
			"comes first. For an agent this also starts the heartbeat helper that keeps the claim alive.\n" +
			"Without work the exit code is that of no_work.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			opts := w.claimOptions(cmd.Context())
			got, err := w.api.ClaimNext(cmd.Context(), board, filter, opts, wait)
			if err != nil {
				return err
			}
			return w.claimed(cmd.Context(), got, opts, false)
		},
	}
	cmd.Flags().DurationVar(&wait, "wait", 0, waitUsage)
	addFilterFlags(cmd, &filter)
	return stopAtRisk(cmd)
}

func newNextCommand(a *app) *cobra.Command {
	var filter client.NextFilter
	var limit int
	cmd := &cobra.Command{
		Use:   "next",
		Short: "Preview the tickets claim-next would offer, without claiming any",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			tickets, err := w.api.NextTickets(cmd.Context(), board, filter, limit)
			if err != nil {
				return err
			}
			return a.out.List(client.Page[client.ListedTicket]{Items: tickets})
		},
	}
	cmd.Flags().IntVarP(&limit, "limit", "n", 0, "number of tickets to show (default: the instance's setting, normally 5)")
	addFilterFlags(cmd, &filter)
	return cmd
}

func newClaimCommand(a *app) *cobra.Command {
	return stopAtRisk(&cobra.Command{
		Use:   "claim <ticket>",
		Short: "Claim a named ticket",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			opts := w.claimOptions(cmd.Context())
			got, err := w.api.ClaimTicket(cmd.Context(), args[0], opts)
			if err != nil {
				return err
			}
			return w.claimed(cmd.Context(), got, opts, false)
		},
	})
}

func newReviewNextCommand(a *app) *cobra.Command {
	var wait time.Duration
	cmd := &cobra.Command{
		Use:   "review-next",
		Short: "Get a ticket of another author to review",
		Long: "Pick the next ticket in Review that you may review and hold it with a review claim, in one step.\n" +
			"Finish it with approve or request-changes. Without work the exit code is that of no_work.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			w, err := a.startWork(cmd.Context())
			if err != nil {
				return err
			}
			opts := w.processOptions()
			got, err := w.api.ReviewNext(cmd.Context(), board, opts, wait)
			if err != nil {
				return err
			}
			return w.claimed(cmd.Context(), got, opts, true)
		},
	}
	cmd.Flags().DurationVar(&wait, "wait", 0, waitUsage)
	return stopAtRisk(cmd)
}
