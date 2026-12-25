package board

import (
	"context"
	"errors"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func CheckImported(key, name, defaultBranch string) error {
	if err := checkKey(key); err != nil {
		return err
	}
	if err := checkName(name); err != nil {
		return err
	}
	return validate.BranchName("default_branch", defaultBranch)
}

func CheckKeyNeverUsed(ctx context.Context, st *store.Store, q *store.Queries, key string) error {
	err := New(st, nil, nil).checkKeyFree(ctx, q, key, 0)
	if errors.Is(err, errKeyTaken) {
		return errs.With(errs.ErrConflict, errs.Details{Field: "key", Reason: "the board key " + key + " is or was used on this instance; keys are never reused"})
	}
	return err
}
