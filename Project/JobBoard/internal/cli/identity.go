package cli

import (
	"context"
	"os"
	"runtime"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func (a *app) resolver(store *client.InstanceStore, instance client.Instance) (*identity.Resolver, error) {
	if _, err := a.givenBoard(); err != nil {
		return nil, err
	}
	return a.identityResolver(store, instance)
}

func (a *app) identityResolver(store *client.InstanceStore, instance client.Instance) (*identity.Resolver, error) {
	r := &identity.Resolver{
		Instance:    instance,
		TokenGiven:  a.tokenGiven(),
		TokenOption: a.flags.token,
		Env:         a.environ(),
		Interactive: a.interactive,
		OpenCreds:   a.openCreds,
		Board:       a.chosenBoard,
		Enroll: func(ctx context.Context, enrollment client.Enrollment) (client.Enrolled, error) {
			api, err := a.open(store, instance, identity.Identity{}, nil)
			if err != nil {
				return client.Enrolled{}, err
			}
			return api.Enroll(ctx, enrollment)
		},
	}
	dir, err := a.workDir()
	if err != nil {
		return nil, err
	}
	if root, ok := repositoryRoot(dir); ok {
		r.Worktree = a.worktree(root)
	}
	return r, nil
}

func (a *app) signIn(store *client.InstanceStore, instance client.Instance, r *identity.Resolver, who identity.Identity) (*client.Client, error) {
	if !who.IsWorktreeAgent() {
		return a.open(store, instance, who, nil)
	}
	a.agentTree = who.WorktreeID
	return a.open(store, instance, who, func(ctx context.Context) (string, error) {
		renewed, err := r.Renew(ctx, a.agentTree)
		if renewed.IsWorktreeAgent() {
			a.agentTree = renewed.WorktreeID
		}
		return renewed.Token, err
	})
}

func gitWorktree(root string) identity.Worktree {
	return identity.NewGitWorktree(root)
}

func environment() map[string]string {
	return environmentOf(runtime.GOOS, os.Environ())
}

func environmentOf(goos string, entries []string) map[string]string {
	env := map[string]string{}
	for _, entry := range entries {
		name, value, ok := strings.Cut(entry, "=")
		if !ok || name == "" {
			continue
		}
		if goos == "windows" {
			name = strings.ToUpper(name)
		}
		env[name] = value
	}
	return env
}
