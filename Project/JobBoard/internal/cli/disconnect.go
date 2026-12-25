package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const namedByArgument = "the argument names the instance to disconnect"

type disconnectData struct {
	Instance    string `json:"instance"`
	InstanceUID string `json:"instance_uid"`
	Address     string `json:"address"`
}

func newDisconnectCommand(a *app) *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "disconnect <name-or-address>",
		Short: "Forget an instance saved on this machine",
		Long: "Remove the instance with this name or address from the ones saved for this user. The instance is not\n" +
			"called and nothing changes on it, so this also works when it is gone. While you are signed in at its last\n" +
			"saved address the command is refused: run jobboard logout first. With --force it deletes the stored\n" +
			"sign-in without revoking it.",
		Example: "  jobboard disconnect Home\n  jobboard disconnect http://localhost:7744",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("instance") {
				return invalidInput("instance", "leave out --instance: "+namedByArgument)
			}
			if err := refuseBoard(cmd, namedByArgument); err != nil {
				return err
			}
			store, err := client.OpenInstanceStore()
			if err != nil {
				return err
			}
			known, err := store.List()
			if err != nil {
				return err
			}
			instance, err := savedInstance(known, args[0])
			if err != nil {
				return err
			}
			elsewhere := slices.IndexFunc(known, func(i client.Instance) bool {
				return i.UID == instance.UID && i.Address != instance.Address
			})
			after := "Agents on this machine cannot use the instance until it is connected again"
			if elsewhere >= 0 {
				after = "The instance is still connected at " + known[elsewhere].Address
			} else if err := a.forgetHumanToken(known, instance, force); err != nil {
				return err
			}
			if err := store.Remove(instance.Address); err != nil {
				return err
			}
			return a.out.Message(
				fmt.Sprintf("Disconnected from %s at %s (ID %s)\n%s", sanitize.Line(instance.Name), instance.Address, sanitize.Line(instance.UID), after),
				disconnectData{Instance: instance.Name, InstanceUID: instance.UID, Address: instance.Address},
			)
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "delete the stored sign-in without revoking it on the instance")
	return cmd
}

func savedInstance(known []client.Instance, target string) (client.Instance, error) {
	if strings.Contains(target, "://") {
		address, err := client.NormalizeAddress(target)
		if err != nil {
			return client.Instance{}, err
		}
		i := slices.IndexFunc(known, func(i client.Instance) bool { return i.Address == address })
		if i < 0 {
			return client.Instance{}, &client.Error{Code: contract.NotFound, Message: "no instance is saved at " + address}
		}
		return known[i], nil
	}
	matching := named(slices.Clone(known), target)
	switch len(matching) {
	case 0:
		return client.Instance{}, &client.Error{Code: contract.NotFound, Message: fmt.Sprintf("no saved instance is named %q", target)}
	case 1:
		return matching[0], nil
	}
	addresses := make([]string, len(matching))
	for i, m := range matching {
		addresses[i] = m.Address
	}
	return client.Instance{}, invalidInput("instance", fmt.Sprintf(
		"several saved instances are named %q; pass the address of one: %s", target, strings.Join(addresses, ", ")))
}

func stepsToSignOut(known []client.Instance, instance client.Instance) string {
	sharesName := slices.ContainsFunc(known, func(i client.Instance) bool {
		return i.Name == instance.Name && i.UID != instance.UID
	})
	if !sharesName {
		return fmt.Sprintf("run jobboard logout --instance %q", instance.Name)
	}
	return "another saved instance has the same name, so run jobboard connect " + instance.Address + " --name <new-name> and then jobboard logout --instance <new-name>"
}

func (a *app) forgetHumanToken(known []client.Instance, instance client.Instance, force bool) error {
	creds, err := a.credentials()
	if err != nil {
		return err
	}
	key := credstore.HumanKey(instance.UID)
	_, err = creds.Get(credstore.Service, key)
	if errors.Is(err, credstore.ErrNotFound) {
		return nil
	}
	if err != nil {
		return identity.NotResolved("the credential store cannot be read", err)
	}
	if !force {
		return &client.Error{Code: contract.Conflict, Message: fmt.Sprintf(
			"you are still signed in to %q: %s first, or pass --force to delete the sign-in here without revoking it",
			instance.Name, stepsToSignOut(known, instance))}
	}
	if err := creds.Delete(credstore.Service, key); err != nil && !errors.Is(err, credstore.ErrNotFound) {
		return identity.NotResolved("the token cannot be deleted from the credential store", err)
	}
	a.out.Warning("the stored sign-in was deleted here but not revoked; it stays valid on the instance until it is revoked or expires")
	return nil
}
