package identity

import (
	"context"
	"errors"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
)

const (
	TokenEnv = "JOBBOARD_TOKEN"
	AgentEnv = "JOBBOARD_AGENT"
)

var ErrNoTerminal = NotResolved("no token is given, no agent is recognised, and this is not an interactive terminal", nil)

type Identity struct {
	Token      string
	Source     client.TokenSource
	WorktreeID string
}

func (i Identity) IsWorktreeAgent() bool {
	return i.WorktreeID != ""
}

type Record struct {
	WorktreeID  string
	InstanceUID string
}

type Worktree interface {
	Folder() string
	Read(ctx context.Context) (Record, error)
	Reserve(ctx context.Context) (release func() error, err error)
	Save(ctx context.Context, record Record) error
}

type Resolver struct {
	Instance    client.Instance
	TokenGiven  bool
	TokenOption string
	Env         map[string]string
	Worktree    Worktree
	Interactive func() bool
	OpenCreds   func() (credstore.Store, error)
	Board       func() (string, error)
	Enroll      func(ctx context.Context, enrollment client.Enrollment) (client.Enrolled, error)
}

func (r *Resolver) Resolve(ctx context.Context) (Identity, error) {
	return r.resolve(ctx, r.agent)
}

func (r *Resolver) Current(ctx context.Context) (Identity, error) {
	return r.resolve(ctx, r.existingAgent)
}

func (r *Resolver) resolve(ctx context.Context, agent func(context.Context, Record) (Identity, error)) (Identity, error) {
	if r.TokenGiven {
		if r.TokenOption == "" {
			return Identity{}, NotResolved("--token is empty", nil)
		}
		return Identity{Token: r.TokenOption, Source: client.TokenFromFlag}, nil
	}
	if token := r.Env[TokenEnv]; token != "" {
		return Identity{Token: token, Source: client.TokenFromEnv}, nil
	}
	record, err := r.record(ctx)
	if err != nil {
		return Identity{}, err
	}
	if record.WorktreeID != "" || r.agentSigns() {
		return agent(ctx, record)
	}
	if !r.Interactive() {
		return Identity{}, ErrNoTerminal
	}
	return r.human()
}

func (r *Resolver) InteractiveHuman(ctx context.Context) (bool, error) {
	if r.TokenGiven || r.Env[TokenEnv] != "" || r.agentSigns() || !r.Interactive() {
		return false, nil
	}
	record, err := r.record(ctx)
	return err == nil && record.WorktreeID == "", err
}

func (r *Resolver) ResolveAgent(ctx context.Context) (Identity, error) {
	record, err := r.record(ctx)
	if err != nil {
		return Identity{}, err
	}
	return r.agent(ctx, record)
}

func (r *Resolver) Renew(ctx context.Context, worktreeID string) (Identity, error) {
	store, err := r.store()
	if err != nil {
		return Identity{}, err
	}
	credential, err := r.credential(store)
	if contract.CodeOf(err) == contract.NotEnrolled {
		return Identity{}, nil
	}
	if err != nil {
		return Identity{}, err
	}
	return r.enroll(ctx, store, credential, worktreeID)
}

func (r *Resolver) agentSigns() bool {
	return r.Env[AgentEnv] != "" || catalogue.Detect(r.Env) != ""
}

func (r *Resolver) record(ctx context.Context) (Record, error) {
	if r.Worktree == nil {
		return Record{}, nil
	}
	record, err := r.Worktree.Read(ctx)
	if err != nil {
		return Record{}, NotResolved("the worktree's git settings cannot be read", err)
	}
	return record, nil
}

func (r *Resolver) human() (Identity, error) {
	store, err := r.store()
	if err != nil {
		return Identity{}, err
	}
	token, err := secret(store, credstore.HumanKey(r.Instance.UID))
	if err != nil {
		return Identity{}, err
	}
	if token == "" {
		return Identity{}, NotResolved("no token is given and nobody is signed in to this instance", nil)
	}
	return Identity{Token: token, Source: client.TokenFromStore}, nil
}

func (r *Resolver) agent(ctx context.Context, record Record) (Identity, error) {
	store, err := r.store()
	if err != nil {
		return Identity{}, err
	}
	who, err := r.enrolled(store, record)
	if err != nil || who.Token != "" {
		return who, err
	}
	credential, err := r.credential(store)
	if err != nil {
		return Identity{}, err
	}
	return r.enroll(ctx, store, credential, record.WorktreeID)
}

func (r *Resolver) existingAgent(_ context.Context, record Record) (Identity, error) {
	store, err := r.store()
	if err != nil {
		return Identity{}, err
	}
	who, err := r.enrolled(store, record)
	if err == nil && who.Token == "" {
		err = notEnrolled("this worktree's agent has no account token yet", nil)
	}
	return who, err
}

func (r *Resolver) enrolled(store credstore.Store, record Record) (Identity, error) {
	if record.WorktreeID == "" {
		return Identity{}, nil
	}
	if record.InstanceUID != "" && record.InstanceUID != r.Instance.UID {
		return Identity{}, NotResolved("this worktree's agent is enrolled on another instance", nil)
	}
	token, err := secret(store, credstore.WorktreeKey(record.WorktreeID))
	if err != nil || token == "" {
		return Identity{}, err
	}
	return Identity{Token: token, Source: client.TokenFromStore, WorktreeID: record.WorktreeID}, nil
}

func (r *Resolver) credential(store credstore.Store) (string, error) {
	if r.Worktree == nil {
		return "", notEnrolled("an agent needs a git worktree to enroll for", nil)
	}
	board, err := r.Board()
	if err != nil {
		return "", notEnrolled("the board to enroll on is not known", err)
	}
	board = strings.ToUpper(strings.TrimSpace(board))
	credential, err := secret(store, credstore.EnrollKey(r.Instance.UID, board))
	if err != nil {
		return "", err
	}
	if credential == "" {
		return "", notEnrolled("this machine has no enrollment credential for board "+board+"; a human must create one", nil)
	}
	return credential, nil
}

func (r *Resolver) enroll(ctx context.Context, store credstore.Store, credential, replaces string) (who Identity, err error) {
	release, err := r.Worktree.Reserve(ctx)
	if err != nil {
		return Identity{}, NotResolved("the worktree's git settings cannot be prepared", err)
	}
	defer func() { _ = release() }()
	current, err := r.record(ctx)
	if err != nil {
		return Identity{}, err
	}
	if current.WorktreeID != replaces {
		if who, err := r.enrolled(store, current); err != nil || who.Token != "" {
			return who, err
		}
	}
	created, err := r.Enroll(ctx, client.Enrollment{
		Credential:     credential,
		AgentName:      r.Env[AgentEnv],
		ProductKey:     catalogue.Detect(r.Env),
		WorktreeFolder: r.Worktree.Folder(),
	})
	if err != nil {
		return Identity{}, err
	}
	if created.WorktreeUID == "" || created.Token == "" {
		return Identity{}, NotResolved("the instance answered the enrollment without an identity", nil)
	}
	key := credstore.WorktreeKey(created.WorktreeUID)
	if err := store.Set(credstore.Service, key, created.Token); err != nil {
		return Identity{}, NotResolved("the new agent token cannot be stored", err)
	}
	if err := r.Worktree.Save(ctx, Record{WorktreeID: created.WorktreeUID, InstanceUID: r.Instance.UID}); err != nil {
		_ = store.Delete(credstore.Service, key)
		return Identity{}, NotResolved("the worktree ID cannot be saved in the worktree's git settings", err)
	}
	if current.WorktreeID != "" {
		_ = store.Delete(credstore.Service, credstore.WorktreeKey(current.WorktreeID))
	}
	return Identity{Token: created.Token, Source: client.TokenFromStore, WorktreeID: created.WorktreeUID}, nil
}

func (r *Resolver) store() (credstore.Store, error) {
	store, err := r.OpenCreds()
	if err != nil {
		return nil, NotResolved("the credential store cannot be opened", err)
	}
	return store, nil
}

func secret(store credstore.Store, key string) (string, error) {
	value, err := store.Get(credstore.Service, key)
	if errors.Is(err, credstore.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", NotResolved("the credential store cannot be read", err)
	}
	return value, nil
}

func NotResolved(reason string, err error) error {
	return &client.Error{Code: contract.IdentityNotResolved, Message: "identity not resolved: " + reason, Err: err}
}

func notEnrolled(reason string, err error) error {
	return &client.Error{Code: contract.NotEnrolled, Message: "not enrolled: " + reason, Err: err}
}
