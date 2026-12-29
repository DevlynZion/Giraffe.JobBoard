package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const fieldLink = "link"

func newLinkCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "link",
		Short: "Add and remove the links of a ticket",
	}
	cmd.AddCommand(newLinkAddCommand(a))
	cmd.AddCommand(newLinkRemoveCommand(a))
	return cmd
}

func newLinkAddCommand(a *app) *cobra.Command {
	var kind string
	cmd := &cobra.Command{
		Use:   "add <ticket> <url-or-branch>",
		Short: "Link a pull request, branch, issue or URL to a ticket",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if kind == "" {
				kind = inferLinkKind(args[1])
			}
			return a.addLink(cmd, args[0], kind, args[1])
		},
	}
	cmd.Flags().StringVar(&kind, "kind", "", "pr, branch, issue or url (default: pr for the URL of a GitHub pull request, url for another http or https URL, else branch)")
	return cmd
}

func (a *app) addLink(cmd *cobra.Command, ticket, kind, value string) error {
	api, _, err := a.signedInClient(cmd.Context())
	if err != nil {
		return err
	}
	a.warnOfSecret(fieldLink, value)
	got, err := api.AddLink(cmd.Context(), ticket, client.NewLink{Kind: kind, Value: value, ConfirmPossibleSecret: true})
	if err != nil {
		return err
	}
	return a.out.As(got.ActedAs).Message(fmt.Sprintf("Added %s link %d to %s", got.Data.Kind, got.Data.ID, ticket), got.Data)
}

func inferLinkKind(value string) string {
	value = strings.TrimSpace(value)
	if _, _, _, err := validate.PullRequestURL(value); err == nil {
		return client.LinkPR
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return client.LinkURL
	}
	return client.LinkBranch
}

func newLinkRemoveCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <link-id>",
		Short: "Remove a link from its ticket",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := itemID(fieldLink, args[0])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.RemoveLink(cmd.Context(), id)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Removed %s link %d", got.Data.Kind, got.Data.ID), got.Data)
		},
	}
}
