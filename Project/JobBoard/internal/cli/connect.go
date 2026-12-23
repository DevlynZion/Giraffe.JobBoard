package cli

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type connectData struct {
	Instance    string `json:"instance"`
	InstanceUID string `json:"instance_uid"`
	Address     string `json:"address"`
}

func newConnectCommand(a *app) *cobra.Command {
	var name string
	var yes bool
	cmd := &cobra.Command{
		Use:   "connect <address>",
		Short: "Connect this machine to an instance, after you confirm its address",
		Long: "Ask the instance at the address for its name and ID, show them and, once you confirm, remember the\n" +
			"instance for this user. Without a terminal the command needs --yes. Sign in afterwards with jobboard login.",
		Example: "  jobboard connect http://localhost:7744",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if name = sanitize.Line(strings.TrimSpace(name)); name == "" && cmd.Flags().Changed("name") {
				return invalidOption("name", "--name must not be empty")
			}
			if !yes && !a.interactive() {
				return invalidOption("yes", "not connected: confirm the address in a terminal, or pass --yes")
			}
			instance, err := a.fetchInstance(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if name != "" {
				instance.Name = name
			}
			store, err := client.OpenInstanceStore()
			if err != nil {
				return err
			}
			if err := a.warnWhenReplaced(store, instance); err != nil {
				return err
			}
			if !yes {
				if err := a.confirmInstance(instance); err != nil {
					return err
				}
			}
			if err := store.SaveConfirmed(instance); err != nil {
				return err
			}
			return a.out.Message(
				fmt.Sprintf("Connected to %s at %s", instance.Name, instance.Address),
				connectData{Instance: instance.Name, InstanceUID: instance.UID, Address: instance.Address},
			)
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "name to use for the instance on this machine (default: the instance's own)")
	cmd.Flags().BoolVar(&yes, "yes", false, "connect without asking")
	return cmd
}

func (a *app) fetchInstance(ctx context.Context, address string) (client.Instance, error) {
	api, err := client.New(a.clientOptions(address))
	if err != nil {
		return client.Instance{}, err
	}
	a.connected = api
	found, err := api.InstanceIdentity(ctx)
	if err != nil {
		return client.Instance{}, err
	}
	return client.Instance{Address: api.Address(), UID: found.UID, Name: sanitize.Line(found.Name)}, nil
}

func (a *app) warnWhenReplaced(store *client.InstanceStore, instance client.Instance) error {
	known, err := store.Find(instance.Address)
	if errors.Is(err, client.ErrInstanceNotConfirmed) {
		return nil
	}
	if err != nil {
		return err
	}
	if known.UID != instance.UID {
		a.out.Warning(fmt.Sprintf("another instance answers at %s now: it was %s (ID %s)", known.Address, known.Name, known.UID))
	}
	return nil
}

func (a *app) confirmInstance(instance client.Instance) error {
	a.out.Prompt(fmt.Sprintf("Address: %s\nName:    %s\nID:      %s\nConnect to this instance? [y/N] ",
		instance.Address, sanitize.Line(instance.Name), sanitize.Line(instance.UID)))
	answer, err := bufio.NewReader(a.stdin).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	}
	return errors.New("not connected: the address was not confirmed")
}

func invalidOption(field, message string) error {
	return &client.Error{Code: contract.InvalidInput, Message: message, Details: client.Details{Field: field}}
}
