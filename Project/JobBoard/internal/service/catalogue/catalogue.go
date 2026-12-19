package catalogue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	SourceBuiltin = "builtin"
	SourceCustom  = "custom"
	StateCurrent  = "current"
	StateRetired  = "retired"
	MaxNameRunes  = 100

	ActionMerge         = "catalogue.merge"
	ActionProductAdd    = "catalogue.product.add"
	ActionProductEdit   = "catalogue.product.edit"
	ActionProductRetire = "catalogue.product.retire"
	ActionModelAdd      = "catalogue.model.add"
	ActionModelEdit     = "catalogue.model.edit"
	ActionModelRetire   = "catalogue.model.retire"
)

var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type Product struct {
	ID          int64   `json:"id"`
	Key         string  `json:"key"`
	DisplayName string  `json:"display_name"`
	Detect      Signs   `json:"detect"`
	Source      string  `json:"source"`
	State       string  `json:"state"`
	UpdatedAt   int64   `json:"updated_at"`
	UpdatedBy   int64   `json:"updated_by,omitempty"`
	Models      []Model `json:"models,omitempty"`
}

type Model struct {
	ID          int64  `json:"id"`
	ProductID   int64  `json:"product_id"`
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Source      string `json:"source"`
	State       string `json:"state"`
	UpdatedAt   int64  `json:"updated_at"`
	UpdatedBy   int64  `json:"updated_by,omitempty"`
}

type NewProduct struct {
	Key         string
	DisplayName string
	Detect      Signs
}

type NewModel struct {
	ProductID   int64
	Key         string
	DisplayName string
}

type ProductEdit struct {
	DisplayName *string
	Detect      *Signs
}

type MergeResult struct {
	ProductsAdded   int `json:"products_added"`
	ProductsUpdated int `json:"products_updated"`
	ModelsAdded     int `json:"models_added"`
	ModelsUpdated   int `json:"models_updated"`
}

type Service struct {
	store    *store.Store
	pipeline *write.Pipeline
	builtin  func() ([]BuiltinProduct, error)
}

func New(st *store.Store, pipeline *write.Pipeline) *Service {
	return &Service{store: st, pipeline: pipeline, builtin: Builtin}
}

type modelKey struct {
	product int64
	key     string
}

func (s *Service) MergeBuiltin(ctx context.Context) (MergeResult, error) {
	builtin, err := s.builtin()
	if err != nil {
		return MergeResult{}, err
	}
	var merged MergeResult
	_, err = s.pipeline.Do(ctx, write.Meta{Interface: write.InterfaceSystem}, func(w *write.W) (write.Result, error) {
		result, err := mergeBuiltin(w, builtin)
		if err != nil {
			return write.Result{}, err
		}
		if result != (MergeResult{}) {
			if err := w.Activity(write.ActivityEntry{Action: ActionMerge, NewValue: result, Message: mergeMessage(result)}); err != nil {
				return write.Result{}, err
			}
		}
		merged = result
		return write.Result{}, nil
	})
	if err != nil {
		return MergeResult{}, err
	}
	return merged, nil
}

func mergeBuiltin(w *write.W, builtin []BuiltinProduct) (MergeResult, error) {
	ctx, q, now := w.Context(), w.Queries(), w.Now().UnixMilli()
	var result MergeResult
	products, err := q.ListAiProducts(ctx)
	if err != nil {
		return result, fmt.Errorf("catalogue: list products: %w", err)
	}
	models, err := q.ListAiModels(ctx)
	if err != nil {
		return result, fmt.Errorf("catalogue: list models: %w", err)
	}
	productByKey := make(map[string]db.AiProduct, len(products))
	for _, p := range products {
		productByKey[p.ProductKey] = p
	}
	modelByKey := make(map[modelKey]db.AiModel, len(models))
	for _, m := range models {
		modelByKey[modelKey{m.ProductID, m.ModelKey}] = m
	}
	for _, bp := range builtin {
		detect, err := encodeSigns(bp.Detect)
		if err != nil {
			return result, err
		}
		row, ok := productByKey[bp.Key]
		productID := row.ID
		switch {
		case !ok:
			productID, err = q.InsertAiProduct(ctx, db.InsertAiProductParams{
				ProductKey:  bp.Key,
				DisplayName: bp.Name,
				Detect:      detect,
				Source:      SourceBuiltin,
				State:       builtinState(bp.Retired, StateCurrent),
				UpdatedAt:   now,
			})
			if err != nil {
				return result, fmt.Errorf("catalogue: add product %s: %w", bp.Key, err)
			}
			result.ProductsAdded++
		case row.Source == SourceBuiltin:
			state := builtinState(bp.Retired, row.State)
			if row.DisplayName != bp.Name || row.Detect != detect || row.State != state {
				if _, err := q.UpdateBuiltinAiProduct(ctx, db.UpdateBuiltinAiProductParams{
					DisplayName: bp.Name,
					Detect:      detect,
					State:       state,
					UpdatedAt:   now,
					ID:          row.ID,
				}); err != nil {
					return result, fmt.Errorf("catalogue: update product %s: %w", bp.Key, err)
				}
				result.ProductsUpdated++
			}
		}
		for _, bm := range bp.Models {
			existing, ok := modelByKey[modelKey{productID, bm.Key}]
			switch {
			case !ok:
				if _, err := q.InsertAiModel(ctx, db.InsertAiModelParams{
					ProductID:   productID,
					ModelKey:    bm.Key,
					DisplayName: bm.Name,
					Source:      SourceBuiltin,
					State:       builtinState(bm.Retired, StateCurrent),
					UpdatedAt:   now,
				}); err != nil {
					return result, fmt.Errorf("catalogue: add model %s/%s: %w", bp.Key, bm.Key, err)
				}
				result.ModelsAdded++
			case existing.Source == SourceBuiltin:
				state := builtinState(bm.Retired, existing.State)
				if existing.DisplayName != bm.Name || existing.State != state {
					if _, err := q.UpdateBuiltinAiModel(ctx, db.UpdateBuiltinAiModelParams{
						DisplayName: bm.Name,
						State:       state,
						UpdatedAt:   now,
						ID:          existing.ID,
					}); err != nil {
						return result, fmt.Errorf("catalogue: update model %s/%s: %w", bp.Key, bm.Key, err)
					}
					result.ModelsUpdated++
				}
			}
		}
	}
	return result, nil
}

func mergeMessage(r MergeResult) string {
	return fmt.Sprintf("Built-in AI catalogue merged: %d products added, %d updated; %d models added, %d updated",
		r.ProductsAdded, r.ProductsUpdated, r.ModelsAdded, r.ModelsUpdated)
}

func (s *Service) List(ctx context.Context, includeRetired bool) ([]Product, error) {
	var products []db.AiProduct
	var models []db.AiModel
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		if products, err = q.ListAiProducts(ctx); err != nil {
			return fmt.Errorf("catalogue: list products: %w", err)
		}
		if models, err = q.ListAiModels(ctx); err != nil {
			return fmt.Errorf("catalogue: list models: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	byProduct := make(map[int64][]Model, len(products))
	for _, m := range models {
		if includeRetired || m.State == StateCurrent {
			byProduct[m.ProductID] = append(byProduct[m.ProductID], modelFromRow(m))
		}
	}
	out := make([]Product, 0, len(products))
	for _, row := range products {
		if !includeRetired && row.State != StateCurrent {
			continue
		}
		p := productFromRow(row)
		p.Models = byProduct[row.ID]
		if p.Models == nil {
			p.Models = []Model{}
		}
		out = append(out, p)
	}
	return out, nil
}

func (s *Service) Product(ctx context.Context, id int64) (Product, error) {
	var row db.AiProduct
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetAiProduct(ctx, id)
		return err
	})
	if err != nil {
		return Product{}, notFound(err, "product")
	}
	return productFromRow(row), nil
}

func (s *Service) Model(ctx context.Context, id int64) (Model, error) {
	var row db.AiModel
	err := s.store.ReadTx(ctx, func(q *store.Queries) error {
		var err error
		row, err = q.GetAiModel(ctx, id)
		return err
	})
	if err != nil {
		return Model{}, notFound(err, "model")
	}
	return modelFromRow(row), nil
}

func (s *Service) AddCustomProduct(ctx context.Context, meta write.Meta, in NewProduct) (Product, error) {
	if err := validKey(in.Key); err != nil {
		return Product{}, err
	}
	name := strings.TrimSpace(in.DisplayName)
	if err := validName(name); err != nil {
		return Product{}, err
	}
	detect, err := encodeSigns(in.Detect)
	if err != nil {
		return Product{}, err
	}
	return doJSON[Product](ctx, s.pipeline, meta, func(w *write.W) (Product, error) {
		ctx, q := w.Context(), w.Queries()
		products, err := q.ListAiProducts(ctx)
		if err != nil {
			return Product{}, fmt.Errorf("catalogue: list products: %w", err)
		}
		for _, p := range products {
			if p.ProductKey == in.Key {
				return Product{}, errs.With(errs.ErrConflict, errs.Details{Field: "key", Reason: "a product with this key already exists"})
			}
		}
		id, err := q.InsertAiProduct(ctx, db.InsertAiProductParams{
			ProductKey:  in.Key,
			DisplayName: name,
			Detect:      detect,
			Source:      SourceCustom,
			State:       StateCurrent,
			UpdatedAt:   w.Now().UnixMilli(),
			UpdatedBy:   accountRef(meta.ActorID),
		})
		if err != nil {
			return Product{}, fmt.Errorf("catalogue: add product: %w", err)
		}
		row, err := q.GetAiProduct(ctx, id)
		if err != nil {
			return Product{}, fmt.Errorf("catalogue: read product: %w", err)
		}
		p := productFromRow(row)
		return p, w.Activity(write.ActivityEntry{Action: ActionProductAdd, NewValue: p, Message: "Added AI product " + p.Key})
	})
}

func (s *Service) AddCustomModel(ctx context.Context, meta write.Meta, in NewModel) (Model, error) {
	if err := validKey(in.Key); err != nil {
		return Model{}, err
	}
	name := strings.TrimSpace(in.DisplayName)
	if err := validName(name); err != nil {
		return Model{}, err
	}
	return doJSON[Model](ctx, s.pipeline, meta, func(w *write.W) (Model, error) {
		ctx, q := w.Context(), w.Queries()
		product, err := q.GetAiProduct(ctx, in.ProductID)
		if err != nil {
			return Model{}, notFound(err, "product")
		}
		if product.State != StateCurrent {
			return Model{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "product", Reason: "product is retired"})
		}
		models, err := q.ListAiModels(ctx)
		if err != nil {
			return Model{}, fmt.Errorf("catalogue: list models: %w", err)
		}
		for _, m := range models {
			if m.ProductID == in.ProductID && m.ModelKey == in.Key {
				return Model{}, errs.With(errs.ErrConflict, errs.Details{Field: "key", Reason: "this product already has a model with this key"})
			}
		}
		id, err := q.InsertAiModel(ctx, db.InsertAiModelParams{
			ProductID:   in.ProductID,
			ModelKey:    in.Key,
			DisplayName: name,
			Source:      SourceCustom,
			State:       StateCurrent,
			UpdatedAt:   w.Now().UnixMilli(),
			UpdatedBy:   accountRef(meta.ActorID),
		})
		if err != nil {
			return Model{}, fmt.Errorf("catalogue: add model: %w", err)
		}
		row, err := q.GetAiModel(ctx, id)
		if err != nil {
			return Model{}, fmt.Errorf("catalogue: read model: %w", err)
		}
		m := modelFromRow(row)
		return m, w.Activity(write.ActivityEntry{Action: ActionModelAdd, NewValue: m, Message: "Added AI model " + product.ProductKey + "/" + m.Key})
	})
}

func (s *Service) EditProduct(ctx context.Context, meta write.Meta, id int64, edit ProductEdit) (Product, error) {
	var name string
	if edit.DisplayName != nil {
		name = strings.TrimSpace(*edit.DisplayName)
		if err := validName(name); err != nil {
			return Product{}, err
		}
	}
	var detect sql.NullString
	if edit.Detect != nil {
		var err error
		if detect, err = encodeSigns(*edit.Detect); err != nil {
			return Product{}, err
		}
	}
	return doJSON[Product](ctx, s.pipeline, meta, func(w *write.W) (Product, error) {
		ctx, q := w.Context(), w.Queries()
		current, err := q.GetAiProduct(ctx, id)
		if err != nil {
			return Product{}, notFound(err, "product")
		}
		params := db.EditAiProductParams{
			DisplayName: current.DisplayName,
			Detect:      current.Detect,
			UpdatedAt:   w.Now().UnixMilli(),
			UpdatedBy:   accountRef(meta.ActorID),
			ID:          id,
		}
		var changes []write.ActivityEntry
		if edit.DisplayName != nil && name != current.DisplayName {
			params.DisplayName = name
			changes = append(changes, write.ActivityEntry{Action: ActionProductEdit, Field: "display_name", OldValue: current.DisplayName, NewValue: name})
		}
		if edit.Detect != nil && detect != current.Detect {
			params.Detect = detect
			changes = append(changes, write.ActivityEntry{Action: ActionProductEdit, Field: "detect", OldValue: decodeSigns(current.Detect), NewValue: decodeSigns(detect)})
		}
		if len(changes) == 0 {
			return productFromRow(current), nil
		}
		if _, err := q.EditAiProduct(ctx, params); err != nil {
			return Product{}, fmt.Errorf("catalogue: edit product: %w", err)
		}
		for _, change := range changes {
			change.Message = "Edited AI product " + current.ProductKey
			if err := w.Activity(change); err != nil {
				return Product{}, err
			}
		}
		row, err := q.GetAiProduct(ctx, id)
		if err != nil {
			return Product{}, fmt.Errorf("catalogue: read product: %w", err)
		}
		return productFromRow(row), nil
	})
}

func (s *Service) EditModel(ctx context.Context, meta write.Meta, id int64, displayName string) (Model, error) {
	name := strings.TrimSpace(displayName)
	if err := validName(name); err != nil {
		return Model{}, err
	}
	return doJSON[Model](ctx, s.pipeline, meta, func(w *write.W) (Model, error) {
		ctx, q := w.Context(), w.Queries()
		current, err := q.GetAiModel(ctx, id)
		if err != nil {
			return Model{}, notFound(err, "model")
		}
		if current.DisplayName == name {
			return modelFromRow(current), nil
		}
		if _, err := q.EditAiModel(ctx, db.EditAiModelParams{DisplayName: name, UpdatedAt: w.Now().UnixMilli(), UpdatedBy: accountRef(meta.ActorID), ID: id}); err != nil {
			return Model{}, fmt.Errorf("catalogue: edit model: %w", err)
		}
		if err := w.Activity(write.ActivityEntry{Action: ActionModelEdit, Field: "display_name", OldValue: current.DisplayName, NewValue: name, Message: "Edited AI model " + current.ModelKey}); err != nil {
			return Model{}, err
		}
		row, err := q.GetAiModel(ctx, id)
		if err != nil {
			return Model{}, fmt.Errorf("catalogue: read model: %w", err)
		}
		return modelFromRow(row), nil
	})
}

func (s *Service) RetireProduct(ctx context.Context, meta write.Meta, id int64) error {
	_, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		current, err := q.GetAiProduct(ctx, id)
		if err != nil {
			return write.Result{}, notFound(err, "product")
		}
		n, err := q.RetireAiProduct(ctx, db.RetireAiProductParams{UpdatedAt: w.Now().UnixMilli(), UpdatedBy: accountRef(meta.ActorID), ID: id})
		if err != nil {
			return write.Result{}, fmt.Errorf("catalogue: retire product: %w", err)
		}
		if n == 0 {
			return write.Result{}, nil
		}
		return write.Result{}, w.Activity(write.ActivityEntry{Action: ActionProductRetire, Field: "state", OldValue: StateCurrent, NewValue: StateRetired, Message: "Retired AI product " + current.ProductKey})
	})
	return err
}

func (s *Service) RetireModel(ctx context.Context, meta write.Meta, id int64) error {
	_, err := s.pipeline.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		ctx, q := w.Context(), w.Queries()
		current, err := q.GetAiModel(ctx, id)
		if err != nil {
			return write.Result{}, notFound(err, "model")
		}
		n, err := q.RetireAiModel(ctx, db.RetireAiModelParams{UpdatedAt: w.Now().UnixMilli(), UpdatedBy: accountRef(meta.ActorID), ID: id})
		if err != nil {
			return write.Result{}, fmt.Errorf("catalogue: retire model: %w", err)
		}
		if n == 0 {
			return write.Result{}, nil
		}
		return write.Result{}, w.Activity(write.ActivityEntry{Action: ActionModelRetire, Field: "state", OldValue: StateCurrent, NewValue: StateRetired, Message: "Retired AI model " + current.ModelKey})
	})
	return err
}

func doJSON[T any](ctx context.Context, p *write.Pipeline, meta write.Meta, fn func(w *write.W) (T, error)) (T, error) {
	var zero T
	result, err := p.Do(ctx, meta, func(w *write.W) (write.Result, error) {
		value, err := fn(w)
		if err != nil {
			return write.Result{}, err
		}
		data, err := json.Marshal(value)
		if err != nil {
			return write.Result{}, fmt.Errorf("catalogue: encode result: %w", err)
		}
		return write.Result{Response: data}, nil
	})
	if err != nil {
		return zero, err
	}
	var value T
	if err := json.Unmarshal(result.Response, &value); err != nil {
		return zero, fmt.Errorf("catalogue: decode result: %w", err)
	}
	return value, nil
}

func builtinState(retired bool, current string) string {
	if retired {
		return StateRetired
	}
	return current
}

func encodeSigns(signs Signs) (sql.NullString, error) {
	for _, list := range [][]string{signs.Env, signs.EnvPrefixes, signs.Processes} {
		for _, sign := range list {
			if sign == "" || len(sign) > MaxNameRunes || strings.ContainsFunc(sign, unicode.IsControl) {
				return sql.NullString{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: "detect", Reason: fmt.Sprintf("each sign must be 1 to %d bytes with no control characters", MaxNameRunes)})
			}
		}
	}
	if signs.Empty() {
		return sql.NullString{}, nil
	}
	data, err := json.Marshal(signs)
	if err != nil {
		return sql.NullString{}, fmt.Errorf("catalogue: encode detect signs: %w", err)
	}
	return sql.NullString{String: string(data), Valid: true}, nil
}

func decodeSigns(detect sql.NullString) Signs {
	var signs Signs
	if detect.Valid {
		_ = json.Unmarshal([]byte(detect.String), &signs)
	}
	return signs
}

func productFromRow(row db.AiProduct) Product {
	return Product{
		ID:          row.ID,
		Key:         row.ProductKey,
		DisplayName: row.DisplayName,
		Detect:      decodeSigns(row.Detect),
		Source:      row.Source,
		State:       row.State,
		UpdatedAt:   row.UpdatedAt,
		UpdatedBy:   row.UpdatedBy.Int64,
	}
}

func modelFromRow(row db.AiModel) Model {
	return Model{
		ID:          row.ID,
		ProductID:   row.ProductID,
		Key:         row.ModelKey,
		DisplayName: row.DisplayName,
		Source:      row.Source,
		State:       row.State,
		UpdatedAt:   row.UpdatedAt,
		UpdatedBy:   row.UpdatedBy.Int64,
	}
}

func accountRef(id int64) sql.NullInt64 {
	return sql.NullInt64{Int64: id, Valid: id != 0}
}

func notFound(err error, field string) error {
	if errors.Is(err, sql.ErrNoRows) {
		return errs.With(errs.ErrNotFound, errs.Details{Field: field})
	}
	return fmt.Errorf("catalogue: read %s: %w", field, err)
}

func validKey(key string) error {
	if !keyPattern.MatchString(key) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "key", Reason: "must be 1 to 64 lowercase letters, digits, '.', '_' or '-', starting with a letter or digit"})
	}
	return nil
}

func validName(name string) error {
	if !utf8.ValidString(name) {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "display_name", Reason: "must be valid UTF-8"})
	}
	if strings.TrimSpace(name) == "" {
		return errs.With(errs.ErrInvalidInput, errs.Details{Field: "display_name", Reason: "must not be empty"})
	}
	if utf8.RuneCountInString(name) > MaxNameRunes {
		return errs.With(errs.ErrTooLarge, errs.Details{Field: "display_name", Reason: fmt.Sprintf("must be at most %d characters", MaxNameRunes)})
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return errs.With(errs.ErrInvalidInput, errs.Details{Field: "display_name", Reason: "must not contain control characters"})
		}
	}
	return nil
}
