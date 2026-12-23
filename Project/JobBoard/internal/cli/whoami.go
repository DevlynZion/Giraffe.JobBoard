package cli

import (
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type whoAmIData struct {
	client.Identity
	Instance string `json:"instance"`
	Address  string `json:"address"`
}

func newWhoAmICommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show the account this command line acts as",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, instance, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			me, err := api.WhoAmI(cmd.Context())
			if err != nil {
				return err
			}
			return a.out.Message(describeIdentity(me, instance), whoAmIData{Identity: me, Instance: instance.Name, Address: instance.Address})
		},
	}
}

func describeIdentity(me client.Identity, instance client.Instance) string {
	boards := "none"
	if len(me.Boards) > 0 {
		boards = strings.Join(me.Boards, ", ")
	}
	text := fmt.Sprintf("%s (%s)\ninstance: %s at %s\nboards: %s",
		sanitize.Line(me.Account), sanitize.Line(me.Kind), sanitize.Line(instance.Name), instance.Address, sanitize.Line(boards))
	if me.WorktreeUID != "" {
		text += "\nworktree: " + sanitize.Line(me.WorktreeUID)
	}
	return text
}
