package cli

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

type epicMembers struct {
	Epic    string   `json:"epic,omitempty"`
	Tickets []string `json:"tickets"`
}

func newEpicAddCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "add <epic> <ticket>...",
		Short: "Put tickets in an epic, also when they are in another one",
		Long: "Put tickets in an epic, one after another. It stops at the first ticket that cannot be added and names the\n" +
			"ones already added; the command can be repeated.",
		Args: cobra.MinimumNArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			return a.changeMembers(args[1:], "added", func(ticket string) (client.Acted[client.Ticket], error) {
				return api.AddToEpic(cmd.Context(), ticket, args[0])
			}, func(changed epicMembers) string {
				return "Added " + strings.Join(changed.Tickets, ", ") + " to " + changed.Epic
			})
		},
	}
}

func newEpicRemoveCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <ticket>...",
		Short: "Take tickets out of their epic",
		Long: "Take tickets out of their epic, one after another. It stops at the first ticket that cannot be removed and\n" +
			"names the ones already removed; the command can be repeated.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			return a.changeMembers(args, "removed", func(ticket string) (client.Acted[client.Ticket], error) {
				return api.RemoveFromEpic(cmd.Context(), ticket)
			}, func(changed epicMembers) string {
				verb := " is"
				if len(changed.Tickets) > 1 {
					verb = " are"
				}
				return strings.Join(changed.Tickets, ", ") + verb + " in no epic now"
			})
		},
	}
}

func (a *app) changeMembers(tickets []string, done string, change func(ticket string) (client.Acted[client.Ticket], error), text func(epicMembers) string) error {
	var changed epicMembers
	var actedAs string
	for _, ticket := range tickets {
		got, err := change(ticket)
		if err != nil {
			return memberError(err, ticket, done, changed.Tickets)
		}
		actedAs = got.ActedAs
		changed.Tickets = append(changed.Tickets, got.Data.ID)
		if got.Data.Epic != nil {
			changed.Epic = got.Data.Epic.ID
		}
	}
	return a.out.As(actedAs).Message(text(changed), changed)
}

func memberError(err error, ticket, done string, changed []string) error {
	var refused *client.Error
	if !errors.As(err, &refused) {
		return err
	}
	explained := *refused
	explained.Message = ticket + ": " + refused.Message
	if len(changed) > 0 {
		explained.Message += " (already " + done + ": " + strings.Join(changed, ", ") + ")"
	}
	return &explained
}
