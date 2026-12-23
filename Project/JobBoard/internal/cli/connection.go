package cli

import (
	"fmt"
	"slices"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
)

func (a *app) publicClient() (*client.Client, client.Instance, error) {
	store, instance, err := a.chooseInstance()
	if err != nil {
		return nil, client.Instance{}, err
	}
	api, err := a.open(store, instance, identity{})
	return api, instance, err
}

func (a *app) signedInClient() (*client.Client, client.Instance, error) {
	store, instance, err := a.chooseInstance()
	if err != nil {
		return nil, client.Instance{}, err
	}
	who, err := a.resolveIdentity(instance)
	if err != nil {
		return nil, client.Instance{}, err
	}
	api, err := a.open(store, instance, who)
	return api, instance, err
}

func (a *app) open(store *client.InstanceStore, instance client.Instance, who identity) (*client.Client, error) {
	api, err := store.Connect(client.Options{
		Address:     instance.Address,
		Token:       who.token,
		TokenSource: who.source,
		Version:     a.info.Version,
		OnRateLimit: func(wait time.Duration) {
			a.out.Notice("rate limited; trying again in " + wait.Round(100*time.Millisecond).String())
		},
	})
	if err != nil {
		return nil, err
	}
	a.connected = api
	return api, nil
}

func (a *app) chooseInstance() (*client.InstanceStore, client.Instance, error) {
	store, err := client.OpenInstanceStore()
	if err != nil {
		return nil, client.Instance{}, err
	}
	known, err := store.List()
	if err != nil {
		return nil, client.Instance{}, err
	}
	if a.flags.instance != "" {
		instance, err := onlyInstance(named(known, a.flags.instance), fmt.Sprintf("%q", a.flags.instance))
		return store, instance, err
	}
	repo, err := a.repository()
	if err != nil {
		return nil, client.Instance{}, err
	}
	wanted := repo.Instance
	if wanted == "" {
		wanted = repo.InstanceUID
	}
	wanted = fmt.Sprintf("%q, which this repository uses,", wanted)
	var instance client.Instance
	switch {
	case repo.InstanceUID != "":
		matching := slices.DeleteFunc(known, func(i client.Instance) bool { return i.UID != repo.InstanceUID })
		instance, err = onlyInstance(matching, wanted)
	case repo.Instance != "":
		instance, err = onlyInstance(named(known, repo.Instance), wanted)
	default:
		instance, err = onlyInstance(known, "")
	}
	return store, instance, err
}

func named(known []client.Instance, name string) []client.Instance {
	return slices.DeleteFunc(known, func(i client.Instance) bool { return i.Name != name })
}

func onlyInstance(matching []client.Instance, wanted string) (client.Instance, error) {
	if len(matching) == 0 {
		if wanted == "" {
			return client.Instance{}, notResolved("this machine is not connected to an instance yet", nil)
		}
		return client.Instance{}, notResolved("instance "+wanted+" is not connected on this machine", nil)
	}
	for _, other := range matching[1:] {
		if other.UID != matching[0].UID {
			if wanted == "" {
				return client.Instance{}, notResolved("several instances are connected; choose one with --instance", nil)
			}
			return client.Instance{}, notResolved("several connected instances are named "+wanted+" so the name does not tell which one to use", nil)
		}
	}
	return matching[0], nil
}

func notResolved(reason string, err error) error {
	return &client.Error{Code: contract.IdentityNotResolved, Message: "identity not resolved: " + reason, Err: err}
}
