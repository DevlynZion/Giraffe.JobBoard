package cli

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func (a *app) publicClient(ctx context.Context) (*client.Client, client.Instance, error) {
	store, instance, err := a.joinedInstance(ctx)
	if err != nil {
		return nil, client.Instance{}, err
	}
	api, err := a.open(store, instance, identity.Identity{}, nil)
	return api, instance, err
}

func (a *app) signedInClient(ctx context.Context) (*client.Client, client.Instance, error) {
	if _, err := a.givenBoard(); err != nil {
		return nil, client.Instance{}, err
	}
	store, instance, err := a.joinedInstance(ctx)
	if err != nil {
		return nil, client.Instance{}, err
	}
	resolver, err := a.resolver(store, instance)
	if err != nil {
		return nil, client.Instance{}, err
	}
	who, err := resolver.Resolve(ctx)
	if err != nil {
		return nil, client.Instance{}, err
	}
	api, err := a.signIn(store, instance, resolver, who)
	return api, instance, err
}

func (a *app) open(store *client.InstanceStore, instance client.Instance, who identity.Identity, renew func(context.Context) (string, error)) (*client.Client, error) {
	opts := a.clientOptions(instance.Address)
	opts.Token, opts.TokenSource, opts.RenewToken = who.Token, who.Source, renew
	api, err := store.Connect(opts)
	if err != nil {
		return nil, err
	}
	a.connected = api
	return api, nil
}

func (a *app) clientOptions(address string) client.Options {
	return client.Options{
		Address: address,
		Version: a.info.Version,

		SingleAttempt: a.singleAttempt,
		OnRateLimit: func(wait time.Duration) {
			a.out.Notice("rate limited; trying again in " + wait.Round(100*time.Millisecond).String())
		},
	}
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
	wanted := fmt.Sprintf("%q, which this repository uses,", repo.name())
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
			return client.Instance{}, identity.NotResolved("this machine is not connected to an instance yet", nil)
		}
		return client.Instance{}, identity.NotResolved("instance "+wanted+" is not connected on this machine", nil)
	}
	for _, other := range matching[1:] {
		if other.UID != matching[0].UID {
			if wanted == "" {
				return client.Instance{}, identity.NotResolved("several instances are connected; choose one with --instance", nil)
			}
			return client.Instance{}, identity.NotResolved("several connected instances are named "+wanted+" so the name does not tell which one to use", nil)
		}
	}
	return matching[0], nil
}
