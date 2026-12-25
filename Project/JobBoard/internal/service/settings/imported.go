package settings

import (
	"context"
	"encoding/json"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

func CheckValue(board bool, key, value string) error {
	_, _, err := checkValue(board, key, json.RawMessage(value))
	return err
}

func CheckRules(ctx context.Context, q *store.Queries) error {
	v, err := loadView(ctx, q)
	if err != nil {
		return err
	}
	return v.check(StaleTimeout)
}
