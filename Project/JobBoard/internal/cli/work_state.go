package cli

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

const (
	workStateFile     = "jobboard-work.json"
	workStateLockWait = 5 * time.Second
)

type checkout interface {
	Branch(ctx context.Context) (string, error)
	OwnGitDir(ctx context.Context) (string, error)
	RemoteURLs(ctx context.Context) ([]string, error)
	DefaultBranch(ctx context.Context) (string, error)
	Changed(ctx context.Context, paths []string) ([]string, error)
	Ignored(ctx context.Context, paths []string) ([]string, error)
	Commit(ctx context.Context, message string, paths []string) error
}

type workClaim struct {
	InstanceUID string `json:"instance_uid"`
	Ticket      string `json:"ticket"`
	Account     string `json:"account"`
	Review      bool   `json:"review,omitempty"`
	SessionID   string `json:"session_id,omitempty"`
}

type workState struct {
	Claims       []workClaim          `json:"claims,omitempty"`
	RestoreShown map[string]time.Time `json:"restore_shown,omitempty"`
}

func gitCheckout(root string) checkout {
	return identity.NewGitWorktree(root)
}

func (a *app) currentCheckout() (checkout, error) {
	dir, err := a.workDir()
	if err != nil {
		return nil, err
	}
	root, ok := repositoryRoot(dir)
	if !ok {
		return nil, nil
	}
	return a.checkout(root), nil
}

func workStatePath(ctx context.Context, tree checkout) (path string, err error) {
	var dir string
	if tree != nil {
		dir, err = tree.OwnGitDir(ctx)
	} else {
		dir, err = paths.ConfigDir()
	}
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, workStateFile), nil
}

func lockWorkState(ctx context.Context, path string, wait time.Duration) (func() error, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wait)
	defer cancel()
	return identity.WaitForLock(ctx, path+".lock")
}

func readWorkState(ctx context.Context, path string, wait time.Duration) workState {
	if release, err := lockWorkState(ctx, path, wait); err == nil {
		defer func() { _ = release() }()
	}
	state, _ := loadWorkState(path)
	return state
}

func updateWorkState(ctx context.Context, path string, wait time.Duration, change func(*workState) bool) error {
	release, err := lockWorkState(ctx, path, wait)
	if err != nil {
		return err
	}
	defer func() { _ = release() }()
	state, err := loadWorkState(path)
	if err != nil || !change(&state) {
		return err
	}
	return state.save(path)
}

func loadWorkState(path string) (workState, error) {
	body, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return workState{}, nil
	}
	if err != nil {
		return workState{}, err
	}
	var state workState
	if json.Unmarshal(body, &state) != nil {
		return workState{}, nil
	}
	return state, nil
}

func (s workState) save(path string) error {
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	err = os.WriteFile(tmp, append(body, '\n'), 0o600)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (c workClaim) isFor(instanceUID, ticket string) bool {
	return c.InstanceUID == instanceUID && strings.EqualFold(c.Ticket, ticket)
}

func (c workClaim) heldIn(t client.Ticket) bool {
	hold := t.Claim
	if c.Review {
		hold = t.ReviewClaim
	}
	return hold != nil && hold.Holder == c.Account && (c.Review || hold.Kind == client.HoldClaim)
}

func (s *workState) remember(claim workClaim) {
	s.Claims = slices.DeleteFunc(s.Claims, func(c workClaim) bool { return c.isFor(claim.InstanceUID, claim.Ticket) })
	s.Claims = append(s.Claims, claim)
}

func (s *workState) forget(claim workClaim) bool {
	before := len(s.Claims)
	s.Claims = slices.DeleteFunc(s.Claims, func(c workClaim) bool { return c == claim })
	return len(s.Claims) != before
}

func (s *workState) find(instanceUID, ticket string) (workClaim, bool) {
	for _, c := range slices.Backward(s.Claims) {
		if c.InstanceUID == instanceUID && (ticket == "" || c.isFor(instanceUID, ticket)) {
			return c, true
		}
	}
	return workClaim{}, false
}
