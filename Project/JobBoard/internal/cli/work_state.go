package cli

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/identity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

const workStateFile = "jobboard-work.json"

type checkout interface {
	Branch(ctx context.Context) (string, error)
	OwnGitDir(ctx context.Context) (string, error)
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

func readWorkState(path string) workState {
	var state workState
	body, err := os.ReadFile(filepath.Clean(path))
	if err != nil || json.Unmarshal(body, &state) != nil {
		return workState{}
	}
	return state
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
	s.forget(claim.InstanceUID, claim.Ticket)
	s.Claims = append(s.Claims, claim)
}

func (s *workState) forget(instanceUID, ticket string) bool {
	before := len(s.Claims)
	s.Claims = slices.DeleteFunc(s.Claims, func(c workClaim) bool { return c.isFor(instanceUID, ticket) })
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
