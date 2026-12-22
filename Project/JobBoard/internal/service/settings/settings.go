package settings

import (
	"bytes"
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	profileSolo = "solo"
	profileTeam = "team"

	ActivitySettingSet = "setting.set"
	EventPolicyChange  = "policy.change"

	policyPrefix     = "policy_"
	eventFieldPrefix = "setting."
)

type Scope struct {
	BoardID int64
}

func InstanceScope() Scope {
	return Scope{}
}

func BoardScope(boardID int64) Scope {
	return Scope{BoardID: boardID}
}

func (s Scope) IsBoard() bool {
	return s.BoardID != 0
}

type Service struct {
	store    *store.Store
	pipeline *write.Pipeline
	stepUps  *stepup.Service
}

func New(st *store.Store, p *write.Pipeline) *Service {
	return &Service{store: st, pipeline: p}
}

func (s *Service) ConfirmWith(stepUps *stepup.Service) {
	s.stepUps = stepUps
}

type boardValues struct {
	key    string
	values map[string]any
}

type view struct {
	profile  string
	instance map[string]any
	boards   map[int64]*boardValues
}

func (v *view) resolve(boardID int64, def Def) any {
	value, _ := v.resolveSource(boardID, def)
	return value
}

func (v *view) resolveSource(boardID int64, def Def) (any, Source) {
	if boardID != 0 && def.Levels&LevelBoard != 0 {
		if b, ok := v.boards[boardID]; ok {
			if value, ok := b.values[def.Key]; ok {
				return value, SourceBoard
			}
		}
	}
	if def.Levels&LevelInstance != 0 {
		if value, ok := v.instance[def.Key]; ok {
			return value, SourceInstance
		}
	}
	return v.defaultOf(def), SourceDefault
}

func (v *view) defaultOf(def Def) any {
	if def.DefaultFrom != "" {
		from, _ := Lookup(def.DefaultFrom)
		return v.resolve(0, from)
	}
	if def.TeamDefault != nil && v.profile == profileTeam {
		return def.TeamDefault
	}
	return def.Default
}

func (v *view) lookup(boardID int64) func(key string) any {
	return func(key string) any {
		def, _ := Lookup(key)
		return v.resolve(boardID, def)
	}
}

func loadView(ctx context.Context, q *store.Queries) (*view, error) {
	v := &view{profile: profileSolo, instance: map[string]any{}, boards: map[int64]*boardValues{}}
	profile, err := q.GetSettingProfile(ctx)
	switch {
	case err == nil:
		v.profile = profile
	case !errors.Is(err, sql.ErrNoRows):
		return nil, fmt.Errorf("settings: read profile: %w", err)
	}
	rows, err := q.ListInstanceSettings(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: read instance settings: %w", err)
	}
	for _, row := range rows {
		def, ok := Lookup(row.Key)
		if !ok {
			continue
		}
		value, err := decodeStored("instance", def, row.Value)
		if err != nil {
			return nil, err
		}
		v.instance[def.Key] = value
	}
	overrides, err := q.ListBoardSettingOverrides(ctx)
	if err != nil {
		return nil, fmt.Errorf("settings: read board settings: %w", err)
	}
	for _, row := range overrides {
		def, ok := Lookup(row.Key)
		if !ok {
			continue
		}
		value, err := decodeStored("board "+row.BoardKey, def, row.Value)
		if err != nil {
			return nil, err
		}
		v.board(row.BoardID, row.BoardKey).values[def.Key] = value
	}
	return v, nil
}

func (v *view) board(id int64, key string) *boardValues {
	b, ok := v.boards[id]
	if !ok {
		b = &boardValues{key: key, values: map[string]any{}}
		v.boards[id] = b
	}
	return b
}

func decodeStored(scope string, def Def, raw string) (any, error) {
	value, err := decode(def, []byte(raw))
	if err != nil {
		return nil, fmt.Errorf("settings: stored %s value of %s is invalid: %w", scope, def.Key, err)
	}
	return value, nil
}

func boardKey(ctx context.Context, q *store.Queries, boardID int64) (string, error) {
	key, err := q.GetSettingBoardKey(ctx, boardID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", errs.With(errs.ErrNotFound, errs.Details{Field: "board", Reason: "board " + strconv.FormatInt(boardID, 10) + " does not exist"})
	}
	if err != nil {
		return "", fmt.Errorf("settings: read board: %w", err)
	}
	return key, nil
}

func (s *Service) Get(ctx context.Context, boardID int64, key string) (any, error) {
	if _, ok := Lookup(key); !ok {
		return nil, unknownKey(key)
	}
	var value any
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		value, err = Resolve(ctx, q, boardID, key)
		return err
	})
	if err != nil {
		return nil, err
	}
	return value, nil
}

func Resolve(ctx context.Context, q *store.Queries, boardID int64, key string) (any, error) {
	def, ok := Lookup(key)
	if !ok {
		return nil, unknownKey(key)
	}
	if boardID != 0 {
		if _, err := boardKey(ctx, q, boardID); err != nil {
			return nil, err
		}
	}
	v, err := loadView(ctx, q)
	if err != nil {
		return nil, err
	}
	return v.resolve(boardID, def), nil
}

func (s *Service) Int(ctx context.Context, boardID int64, key string) (int64, error) {
	return typed[int64](ctx, s, boardID, key)
}

func (s *Service) Bool(ctx context.Context, boardID int64, key string) (bool, error) {
	return typed[bool](ctx, s, boardID, key)
}

func (s *Service) String(ctx context.Context, boardID int64, key string) (string, error) {
	return typed[string](ctx, s, boardID, key)
}

func (s *Service) Duration(ctx context.Context, boardID int64, key string) (time.Duration, error) {
	def, ok := Lookup(key)
	if !ok {
		return 0, unknownKey(key)
	}
	if def.Kind != KindDuration {
		return 0, fmt.Errorf("settings: %s is a %s, not a duration", key, def.Kind)
	}
	ms, err := s.Int(ctx, boardID, key)
	if err != nil {
		return 0, err
	}
	return time.Duration(ms) * time.Millisecond, nil
}

func typed[T any](ctx context.Context, s *Service, boardID int64, key string) (T, error) {
	var zero T
	value, err := s.Get(ctx, boardID, key)
	if err != nil {
		return zero, err
	}
	out, ok := value.(T)
	if !ok {
		return zero, fmt.Errorf("settings: %s holds %T, not %T", key, value, zero)
	}
	return out, nil
}

func (s *Service) Set(ctx context.Context, scope Scope, key string, raw json.RawMessage, meta write.Meta) error {
	def, value, err := checkValue(scope.IsBoard(), key, raw)
	if err != nil {
		return err
	}
	_, err = s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		c, err := planChange(w.Context(), w.Queries(), scope, def, value)
		if err != nil {
			return write.Result{}, err
		}
		_, err = s.apply(w, c, "")
		return write.Result{}, err
	})
	return err
}

func checkLevel(board bool, key string) (Def, error) {
	def, ok := Lookup(key)
	switch {
	case !ok:
		return Def{}, unknownKey(key)
	case board && def.Levels&LevelBoard == 0:
		return Def{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: "can only be set for the whole instance"})
	case !board && def.Levels&LevelInstance == 0:
		return Def{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: "can only be set per board"})
	}
	return def, nil
}

func checkValue(board bool, key string, raw json.RawMessage) (Def, any, error) {
	def, err := checkLevel(board, key)
	if err != nil {
		return Def{}, nil, err
	}
	value, err := decode(def, raw)
	if err != nil {
		return Def{}, nil, errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: err.Error()})
	}
	return def, value, nil
}

type change struct {
	scope        Scope
	board        string
	def          Def
	stored       any
	value        any
	before       any
	beforeSource Source
	after        any
	afterSource  Source
}

func planChange(ctx context.Context, q *store.Queries, scope Scope, def Def, value any) (change, error) {
	v, err := loadView(ctx, q)
	if err != nil {
		return change{}, err
	}
	c := change{scope: scope, def: def, value: value}
	values := v.instance
	if scope.IsBoard() {
		if c.board, err = boardKey(ctx, q, scope.BoardID); err != nil {
			return change{}, err
		}
		values = v.board(scope.BoardID, c.board).values
	}
	c.stored = values[def.Key]
	c.before, c.beforeSource = v.resolveSource(scope.BoardID, def)
	if value == nil {
		delete(values, def.Key)
	} else {
		values[def.Key] = value
	}
	if err := v.check(def.Key); err != nil {
		return change{}, err
	}
	c.after, c.afterSource = v.resolveSource(scope.BoardID, def)
	return c, nil
}

func (s *Service) apply(w *write.W, c change, sourceIP string) (Value, error) {
	if err := c.save(w); err != nil {
		return Value{}, err
	}
	result, err := newValue(c.def.Key, c.after, c.afterSource)
	if err != nil {
		return Value{}, err
	}
	err = w.Activity(write.ActivityEntry{
		BoardID:  c.scope.BoardID,
		Action:   ActivitySettingSet,
		Field:    c.def.Key,
		OldValue: c.stored,
		NewValue: c.value,
	})
	if err != nil {
		return Value{}, err
	}
	if c.scope.IsBoard() {
		err := w.Event(c.scope.BoardID, write.EntityBoard, c.scope.BoardID, map[string]Value{eventFieldPrefix + c.def.Key: result})
		if err != nil {
			return Value{}, err
		}
	}
	if !strings.HasPrefix(c.def.Key, policyPrefix) || c.before == c.after {
		return result, nil
	}
	return result, s.recordPolicyChange(w, c.board, policyChange{Key: c.def.Key, Old: c.before, New: c.after}, sourceIP)
}

func (c change) save(w *write.W) error {
	ctx, q := w.Context(), w.Queries()
	key, boardID := c.def.Key, c.scope.BoardID
	if c.value == nil {
		if err := q.DeleteBoardSetting(ctx, db.DeleteBoardSettingParams{BoardID: boardID, Key: key}); err != nil {
			return fmt.Errorf("settings: remove %s: %w", key, err)
		}
		return nil
	}
	encoded, err := json.Marshal(c.value)
	if err != nil {
		return fmt.Errorf("settings: encode %s: %w", key, err)
	}
	now := w.Now().UnixMilli()
	actor := w.Meta().ActorID
	updatedBy := sql.NullInt64{Int64: actor, Valid: actor != 0}
	if c.scope.IsBoard() {
		err = q.UpsertBoardSetting(ctx, db.UpsertBoardSettingParams{
			BoardID: boardID, Key: key, Value: string(encoded), UpdatedAt: now, UpdatedBy: updatedBy,
		})
	} else {
		err = q.UpsertInstanceSetting(ctx, db.UpsertInstanceSettingParams{
			Key: key, Value: string(encoded), UpdatedAt: now, UpdatedBy: updatedBy,
		})
	}
	if err != nil {
		return fmt.Errorf("settings: save %s: %w", key, err)
	}
	return nil
}

type policyChange struct {
	Key string `json:"key"`
	Old any    `json:"old"`
	New any    `json:"new"`
}

func (s *Service) recordPolicyChange(w *write.W, board string, change policyChange, sourceIP string) error {
	details, err := json.Marshal(change)
	if err != nil {
		return fmt.Errorf("settings: policy event details: %w", err)
	}
	ctx, meta := w.Context(), w.Meta()
	actor := ""
	if meta.ActorID != 0 {
		account, err := w.Queries().GetBoardAccount(ctx, meta.ActorID)
		if err != nil {
			return fmt.Errorf("settings: read account: %w", err)
		}
		actor = account.Name
	}
	return s.store.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At:          w.Now(),
			Event:       EventPolicyChange,
			AccountID:   meta.ActorID,
			AccountName: actor,
			TokenID:     meta.TokenID,
			SessionID:   meta.SessionID,
			Interface:   string(meta.Interface),
			SourceIP:    sourceIP,
			BoardKey:    board,
			Details:     details,
		})
	})
}

type rule func(get func(key string) any) string

var rules = []rule{staleAtLeastFourHeartbeats}

func staleAtLeastFourHeartbeats(get func(key string) any) string {
	stale, _ := get(StaleTimeout).(int64)
	heartbeat, _ := get(HeartbeatInterval).(int64)
	if heartbeat <= stale/StaleHeartbeatFactor {
		return ""
	}
	return fmt.Sprintf("%s (%d) must be at least %d × %s (%d)", StaleTimeout, stale, StaleHeartbeatFactor, HeartbeatInterval, heartbeat)
}

func (v *view) check(key string) error {
	for _, r := range rules {
		if problem := r(v.lookup(0)); problem != "" {
			return errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: problem + " at instance level"})
		}
	}
	ids := make([]int64, 0, len(v.boards))
	for id := range v.boards {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b int64) int { return cmp.Compare(v.boards[a].key, v.boards[b].key) })
	for _, id := range ids {
		for _, r := range rules {
			if problem := r(v.lookup(id)); problem != "" {
				return errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: problem + " on board " + v.boards[id].key})
			}
		}
	}
	return nil
}

func unknownKey(key string) error {
	return errs.With(errs.ErrInvalidInput, errs.Details{Field: key, Reason: "unknown setting"})
}

func decode(def Def, raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("not valid JSON: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("not a single JSON value")
	}
	switch def.Kind {
	case KindInt, KindDuration:
		number, ok := parsed.(json.Number)
		if !ok {
			return nil, fmt.Errorf("must be an %s", wantName(def.Kind))
		}
		n, err := strconv.ParseInt(number.String(), 10, 64)
		if err != nil {
			return nil, fmt.Errorf("must be an %s", wantName(def.Kind))
		}
		return n, checkRange(def, n)
	case KindBool:
		b, ok := parsed.(bool)
		if !ok {
			return nil, errors.New("must be true or false")
		}
		return b, nil
	case KindEnum:
		str, ok := parsed.(string)
		if !ok || !slices.Contains(def.Values, str) {
			return nil, fmt.Errorf("must be one of %q", def.Values)
		}
		return str, nil
	}
	return nil, fmt.Errorf("unsupported kind %d", def.Kind)
}

func wantName(k Kind) string {
	if k == KindDuration {
		return "integer number of milliseconds"
	}
	return "integer"
}

func checkRange(def Def, n int64) error {
	if n == 0 && def.ZeroAllowed {
		return nil
	}
	if n < def.Min {
		if def.ZeroAllowed {
			return fmt.Errorf("must be 0 (off) or at least %d", def.Min)
		}
		return fmt.Errorf("must be at least %d", def.Min)
	}
	if def.Max != 0 && n > def.Max {
		return fmt.Errorf("must be at most %d", def.Max)
	}
	return nil
}
