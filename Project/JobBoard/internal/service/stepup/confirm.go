package stepup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

var ErrNotConfigured = errors.New("stepup: step-up confirmation is not configured")

type Actor struct {
	Principal auth.Principal
	Meta      write.Meta
	StepUpID  string
	SourceIP  string
}

type Plan[T any] struct {
	Params      any
	Description string
	Apply       func(w *write.W) (T, error)
}

type Prepare[T any] func(ctx context.Context, q *store.Queries) (Plan[T], error)

func Confirm[T any](ctx context.Context, s *Service, p *write.Pipeline, a Actor, action string, prepare Prepare[T]) (T, error) {
	var none, out T
	if s == nil {
		return none, ErrNotConfigured
	}
	stepUpID := strings.TrimSpace(a.StepUpID)
	if stepUpID == "" {
		var plan Plan[T]
		err := s.store.ReadTx(ctx, func(q *store.Queries) error {
			var err error
			plan, err = prepare(ctx, q)
			return err
		})
		if err != nil {
			return none, err
		}
		return none, s.Demand(ctx, a.Principal, action, plan.Params, plan.Description)
	}
	meta := a.Meta
	meta.ActorID = a.Principal.AccountID
	meta.TokenID = a.Principal.TokenID
	meta.SessionID = a.Principal.SessionID
	result, err := p.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		plan, err := prepare(w.Context(), w.Queries())
		if err != nil {
			return write.Result{}, err
		}
		if err := s.Consume(w, stepUpID, action, plan.Params); err != nil {
			return write.Result{}, err
		}
		applied, err := plan.Apply(w)
		if err != nil {
			return write.Result{}, err
		}
		response, err := json.Marshal(applied)
		if err != nil {
			return write.Result{}, fmt.Errorf("stepup: encode result of %s: %w", action, err)
		}
		return write.Result{Response: response}, nil
	})
	if err != nil {
		return none, err
	}
	if err := json.Unmarshal(result.Response, &out); err != nil {
		return none, fmt.Errorf("stepup: decode result of %s: %w", action, err)
	}
	return out, nil
}
