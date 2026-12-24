package cli

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

var historyIDPattern = regexp.MustCompile(`^[A-Z]+-E?[0-9]+$`)

func newHistoryCommand(a *app) *cobra.Command {
	var page client.PageOptions
	cmd := &cobra.Command{
		Use:   "history <ticket-or-epic>",
		Short: "List the changes of a ticket or epic with their IDs, newest first",
		Long: "List the changes of a ticket or epic, newest first, one line per change. An epic's history leaves out the\n" +
			"changes of its tickets. A description is shown as its hash, never as text. \"jobboard redact\" takes the ID\n" +
			"of a change with --activity and the hash of an earlier description with --description --version.",
		Example: "  jobboard history GJ-42\n" +
			"  jobboard history GJ-E3 --limit 10",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := refuseBoard(cmd, "the ID already names the board"); err != nil {
				return err
			}
			board, filter, err := historyTarget(args[0])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			entries, err := api.Activity(cmd.Context(), board, filter, page)
			if err != nil {
				return err
			}
			return a.out.History(entries)
		},
	}
	addRowFlags(cmd, &page, "changes")
	return cmd
}

func historyTarget(given string) (string, client.ActivityFilter, error) {
	id := strings.ToUpper(strings.TrimSpace(given))
	if !historyIDPattern.MatchString(id) {
		return "", client.ActivityFilter{}, invalidInput("ticket", "history needs the ID of a ticket or epic, such as GJ-42 or GJ-E3, not "+strconv.Quote(given))
	}
	board, _, _ := strings.Cut(id, "-")
	if epicIDPattern.MatchString(id) {
		return board, client.ActivityFilter{Epic: id}, nil
	}
	return board, client.ActivityFilter{Ticket: id}, nil
}
