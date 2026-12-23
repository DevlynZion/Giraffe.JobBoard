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
	Instance     string `json:"instance"`
	InstanceName string `json:"instance_name"`
	InstanceUID  string `json:"instance_uid"`
	Address      string `json:"address"`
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
				return invalidInput("name", "--name must not be empty")
			}
			if !yes && !a.interactive() {
				return invalidInput("yes", "not connected: confirm the address in a terminal, or pass --yes")
			}
			instance, err := a.fetchInstance(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			ownName := instance.Name
			if name == "" {
				name = ownName
			}
			store, err := client.OpenInstanceStore()
			if err != nil {
				return err
			}
			if err := a.warnWhenKnownOtherwise(store, instance); err != nil {
				return err
			}
			if !yes {
				if err := a.confirmInstance(cmd.InOrStdin(), instance, name); err != nil {
					return err
				}
			}
			instance.Name = name
			if err := store.SaveConfirmed(instance); err != nil {
				return err
			}
			return a.out.Message(
				connectedText(instance, ownName),
				connectData{Instance: instance.Name, InstanceName: ownName, InstanceUID: instance.UID, Address: instance.Address},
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

func connectedText(instance client.Instance, ownName string) string {
	about := "ID " + sanitize.Line(instance.UID)
	if instance.Name != ownName {
		about = "its own name is " + ownName + ", " + about
	}
	return fmt.Sprintf("Connected to %s at %s (%s)", instance.Name, instance.Address, about)
}

func (a *app) warnWhenKnownOtherwise(store *client.InstanceStore, instance client.Instance) error {
	known, err := store.List()
	if err != nil {
		return err
	}
	for _, k := range known {
		switch {
		case k.Address == instance.Address && k.UID != instance.UID:
			a.out.Warning(fmt.Sprintf("another instance answers at %s now: it was %s (ID %s)", k.Address, k.Name, k.UID))
		case k.Address != instance.Address && k.UID == instance.UID:
			a.out.Warning(fmt.Sprintf("this ID is already known at %s; its stored sign-in will also be used here", k.Address))
		}
	}
	return nil
}

func (a *app) confirmInstance(in io.Reader, instance client.Instance, savedAs string) error {
	about := fmt.Sprintf("Address: %s\nName:    %s\nID:      %s\n",
		instance.Address, sanitize.Line(instance.Name), sanitize.Line(instance.UID))
	if savedAs != instance.Name {
		about += "Save as: " + savedAs + "\n"
	}
	a.out.Prompt(about)
	a.out.Ask("Connect to this instance?")
	answer, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "y", "yes":
		return nil
	}
	return errors.New("not connected: the address was not confirmed")
}

func invalidInput(field, message string) *client.Error {
	return &client.Error{Code: contract.InvalidInput, Message: message, Details: client.Details{Field: field}}
}
