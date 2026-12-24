package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

func (a *app) joinedInstance(ctx context.Context) (*client.InstanceStore, client.Instance, error) {
	store, instance, joining, err := a.connectedInstance(ctx)
	if err != nil {
		return nil, client.Instance{}, err
	}
	if joining {
		if _, err := a.signInHuman(ctx, store, instance); err != nil {
			return nil, client.Instance{}, err
		}
	}
	return store, instance, nil
}

func (a *app) connectedInstance(ctx context.Context) (store *client.InstanceStore, instance client.Instance, joining bool, err error) {
	store, instance, err = a.chooseInstance()
	repo, unconnected := a.unconnectedRepository(err)
	if !unconnected {
		return store, instance, false, err
	}
	human, err := a.interactiveHuman(ctx)
	if err != nil {
		return nil, client.Instance{}, false, err
	}
	if !human {
		return nil, client.Instance{}, false, notConnected(repo, `a human must run "jobboard connect <address>" or "jobboard init" in a terminal`, nil)
	}
	if repo.Address, err = client.NormalizeAddress(repo.Address); err != nil {
		return nil, client.Instance{}, false, notConnected(repo, `run "jobboard connect <address>", because the address this repository suggests cannot be used`, err)
	}
	a.out.Prompt(fmt.Sprintf("This repository uses a JobBoard instance that is not connected on this machine.\nName:    %s\nID:      %s\nAddress: %s (suggested by the repository)\n",
		sanitize.Line(repo.Instance), sanitize.Line(repo.InstanceUID), repo.Address))
	a.out.Ask("Connect to this address and sign in?")
	answer, err := readLine(a.in)
	if err != nil {
		return nil, client.Instance{}, false, err
	}
	if !strings.EqualFold(answer, "y") && !strings.EqualFold(answer, "yes") {
		return nil, client.Instance{}, false, notConnected(repo, "the address was not confirmed", nil)
	}
	store, instance, err = a.connectSuggested(ctx, repo)
	if err != nil {
		return nil, client.Instance{}, false, err
	}
	a.out.Prompt(connectedText(instance, instance.Name) + "\nNo account there yet? First open the link of your invitation in your browser.\n")
	return store, instance, true, nil
}

func (a *app) unconnectedRepository(err error) (repository, bool) {
	if a.flags.instance != "" || contract.CodeOf(err) != contract.IdentityNotResolved {
		return repository{}, false
	}
	repo, err := a.repository()
	return repo, err == nil && repo.InstanceUID != ""
}

func (a *app) interactiveHuman(ctx context.Context) (bool, error) {
	resolver, err := a.identityResolver(nil, client.Instance{})
	if err != nil {
		return false, err
	}
	return resolver.InteractiveHuman(ctx)
}

func (a *app) connectSuggested(ctx context.Context, repo repository) (*client.InstanceStore, client.Instance, error) {
	found, err := a.fetchInstance(ctx, repo.Address)
	if err != nil {
		return nil, client.Instance{}, err
	}
	if found.UID != repo.InstanceUID {
		return nil, client.Instance{}, &client.Error{
			Code:    contract.IdentityNotResolved,
			Message: fmt.Sprintf("another instance answers at %s: its ID is %s", found.Address, found.UID),
		}
	}
	store, err := client.OpenInstanceStore()
	if err != nil {
		return nil, client.Instance{}, err
	}
	if err := a.warnWhenKnownOtherwise(store, found); err != nil {
		return nil, client.Instance{}, err
	}
	return store, found, store.SaveConfirmed(found)
}

func notConnected(repo repository, reason string, err error) error {
	return identity.NotResolved(fmt.Sprintf("instance %q, which this repository uses, is not connected on this machine; %s", repo.name(), reason), err)
}

func readLine(in io.Reader) (string, error) {
	var line []byte
	next := make([]byte, 1)
	for {
		n, err := in.Read(next)
		if n > 0 && next[0] != '\n' {
			line = append(line, next[0])
		}
		switch {
		case n > 0 && next[0] == '\n', errors.Is(err, io.EOF):
			return strings.TrimSpace(string(line)), nil
		case err != nil:
			return "", err
		}
	}
}
