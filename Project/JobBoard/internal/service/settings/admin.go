package settings

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const ActionSet = "settings.set"

type Source string

const (
	SourceBoard    Source = "board"
	SourceInstance Source = "instance"
	SourceDefault  Source = "default"
)

type Value struct {
	Key    string          `json:"key"`
	Value  json.RawMessage `json:"value"`
	Source Source          `json:"source"`
}

type setParams struct {
	Board string          `json:"board,omitempty"`
	Key   string          `json:"key"`
	Value json.RawMessage `json:"value"`
}

var errNoBoard = errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "no such board"})

func newValue(key string, value any, source Source) (Value, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return Value{}, fmt.Errorf("settings: encode %s: %w", key, err)
	}
	return Value{Key: key, Value: encoded, Source: source}, nil
}

func (s *Service) ListInstance(ctx context.Context) ([]Value, error) {
	return s.list(ctx, LevelInstance, func(*store.Queries) (int64, error) { return 0, nil })
}

func (s *Service) ListBoard(ctx context.Context, accountID int64, board string) ([]Value, error) {
	return s.list(ctx, LevelInstance|LevelBoard, func(q *store.Queries) (int64, error) {
		return memberBoardID(ctx, q, accountID, board)
	})
}

func (s *Service) list(ctx context.Context, levels Level, board func(q *store.Queries) (int64, error)) ([]Value, error) {
	var v *view
	var boardID int64
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if boardID, err = board(q); err != nil {
			return err
		}
		v, err = loadView(ctx, q)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]Value, 0, len(registry))
	for _, def := range registry {
		if def.Levels&levels == 0 {
			continue
		}
		resolved, source := v.resolveSource(boardID, def)
		value, err := newValue(def.Key, resolved, source)
		if err != nil {
			return nil, err
		}
		out = append(out, value)
	}
	return out, nil
}

func (s *Service) SetInstance(ctx context.Context, a stepup.Actor, key string, raw json.RawMessage) (Value, error) {
	if err := authz.Can(ctx, a.Principal, authz.ChangeInstanceSettings, authz.Target{StepUpConfirmed: true}); err != nil {
		return Value{}, err
	}
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionSet, func(ctx context.Context, q *store.Queries) (stepup.Plan[Value], error) {
		def, value, err := checkValue(false, key, raw)
		if err != nil {
			return stepup.Plan[Value]{}, err
		}
		c, err := planChange(ctx, q, InstanceScope(), def, value)
		if err != nil {
			return stepup.Plan[Value]{}, err
		}
		return s.plan(c, a.SourceIP)
	})
}

func (s *Service) SetBoard(ctx context.Context, a stepup.Actor, board, key string, raw json.RawMessage) (Value, error) {
	return s.changeBoard(ctx, a, board, func(ctx context.Context, q *store.Queries, scope Scope) (change, error) {
		def, value, err := checkValue(true, key, raw)
		if err != nil {
			return change{}, err
		}
		return planChange(ctx, q, scope, def, value)
	})
}

func (s *Service) RemoveBoard(ctx context.Context, a stepup.Actor, board, key string) (Value, error) {
	return s.changeBoard(ctx, a, board, func(ctx context.Context, q *store.Queries, scope Scope) (change, error) {
		def, err := checkLevel(true, key)
		if err != nil {
			return change{}, err
		}
		c, err := planChange(ctx, q, scope, def, nil)
		if err != nil {
			return change{}, err
		}
		if c.stored == nil {
			return change{}, errs.With(errs.ErrConflict, errs.Details{Field: key, Reason: "the board has no value of its own for this setting"})
		}
		return c, nil
	})
}

func (s *Service) changeBoard(ctx context.Context, a stepup.Actor, board string, prepare func(ctx context.Context, q *store.Queries, scope Scope) (change, error)) (Value, error) {
	if err := authz.Can(ctx, a.Principal, authz.ChangeBoardSettings, authz.Target{Member: true, StepUpConfirmed: true}); err != nil {
		return Value{}, err
	}
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, ActionSet, func(ctx context.Context, q *store.Queries) (stepup.Plan[Value], error) {
		boardID, err := memberBoardID(ctx, q, a.Principal.AccountID, board)
		if err != nil {
			return stepup.Plan[Value]{}, err
		}
		c, err := prepare(ctx, q, BoardScope(boardID))
		if err != nil {
			return stepup.Plan[Value]{}, err
		}
		return s.plan(c, a.SourceIP)
	})
}

func (s *Service) plan(c change, sourceIP string) (stepup.Plan[Value], error) {
	value, err := json.Marshal(c.value)
	if err != nil {
		return stepup.Plan[Value]{}, fmt.Errorf("settings: encode %s: %w", c.def.Key, err)
	}
	return stepup.Plan[Value]{
		Params:      setParams{Board: c.board, Key: c.def.Key, Value: value},
		Description: c.describe(),
		Apply:       func(w *write.W) (Value, error) { return s.apply(w, c, sourceIP) },
	}, nil
}

func (c change) describe() string {
	place := "for the whole instance"
	if c.scope.IsBoard() {
		place = "on board " + c.board
	}
	setting := fmt.Sprintf("%s (%s)", c.def.Name, c.def.Key)
	before := fmt.Sprintf("%s (%s)", c.def.display(c.before), c.beforeSource.describe())
	if c.value == nil {
		return fmt.Sprintf("Remove the value of %s %s: it changes from %s to %s (%s)",
			setting, place, before, c.def.display(c.after), c.afterSource.describe())
	}
	return fmt.Sprintf("Set %s %s to %s; it is now %s", setting, place, c.def.display(c.value), before)
}

func (s Source) describe() string {
	switch s {
	case SourceBoard:
		return "set on the board"
	case SourceInstance:
		return "set for the instance"
	case SourceDefault:
		return "the built-in default"
	}
	return string(s)
}

func (d Def) display(value any) string {
	if ms, ok := value.(int64); ok && d.Kind == KindDuration {
		if ms == 0 {
			return "0 ms = 0s"
		}
		return DurationText(ms)
	}
	return fmt.Sprint(value)
}

func memberBoardID(ctx context.Context, q *store.Queries, accountID int64, key string) (int64, error) {
	row, err := q.GetMemberBoard(ctx, db.GetMemberBoardParams{Key: strings.TrimSpace(key), AccountID: accountID})
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errNoBoard
	}
	if err != nil {
		return 0, fmt.Errorf("settings: read board: %w", err)
	}
	return row.ID, nil
}
