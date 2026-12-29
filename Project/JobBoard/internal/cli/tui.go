package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/tui"
)

func newTUICommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Show the board full-screen in the terminal, with live updates",
		Long: "Show the tickets of the board in the terminal, grouped by column, and keep them up to date. The arrow keys\n" +
			"move between tickets and groups, Enter opens a ticket or folds a group, Esc goes back and q quits. On a\n" +
			"ticket, e edits it, m or [ and ] move it, c comments, a assigns, p sets the priority and x closes it; n makes\n" +
			"a new ticket, / filters, g groups the tickets by epic or by column, r refreshes and ? shows all keys. Moving\n" +
			"a ticket into In Progress claims it. A description opens in the program that the EDITOR environment variable\n" +
			"names.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if a.out.JSON {
				return invalidInput("json", "the terminal UI has no JSON output; use the list and show commands instead")
			}
			if !a.interactive() {
				return invalidInput("terminal", "the terminal UI needs a terminal for its input and output")
			}
			key, err := a.chosenBoard()
			if err != nil {
				return err
			}
			a.singleAttempt = true
			api, instance, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			board, err := api.Board(cmd.Context(), key)
			if err != nil {
				return err
			}
			return a.runTUI(cmd.Context(), tui.Options{API: tui.Connected(api), Board: board, Instance: instance.Name, ASCII: a.out.ASCII})
		},
	}
}
