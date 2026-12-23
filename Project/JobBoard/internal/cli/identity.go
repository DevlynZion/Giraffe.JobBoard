package cli

import (
	"errors"
	"os"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

const tokenEnv = "JOBBOARD_TOKEN"

type identity struct {
	token  string
	source client.TokenSource
}

func (a *app) resolveIdentity(instance client.Instance) (identity, error) {
	if a.tokenGiven() {
		if a.flags.token == "" {
			return identity{}, notResolved("--token is empty", nil)
		}
		return identity{token: a.flags.token, source: client.TokenFromFlag}, nil
	}
	if token := os.Getenv(tokenEnv); token != "" {
		return identity{token: token, source: client.TokenFromEnv}, nil
	}
	store, err := a.openCreds()
	if err != nil {
		return identity{}, notResolved("the credential store cannot be opened", err)
	}
	token, err := store.Get(credstore.Service, credstore.HumanKey(instance.UID))
	if errors.Is(err, credstore.ErrNotFound) || err == nil && token == "" {
		return identity{}, notResolved("no token is given and nobody is signed in to this instance", nil)
	}
	if err != nil {
		return identity{}, notResolved("the credential store cannot be read", err)
	}
	return identity{token: token, source: client.TokenFromStore}, nil
}
