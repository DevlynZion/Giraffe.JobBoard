package catalogue

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store/db"
)

const (
	SourceBuiltin = "builtin"
	SourceCustom  = "custom"
	StateCurrent  = "current"
	StateRetired  = "retired"
	MaxNameRunes  = 100
)

var keyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)

type Product struct {
	ID          int64
	Key         string
	DisplayName string
	Detect      Signs
	Source      string
	State       string
	UpdatedAt   int64
	UpdatedBy   int64
	Models      []Model
}

type Model struct {
	ID          int64
	ProductID   int64
	Key         string
	DisplayName string
	Source      string
	State       string
	UpdatedAt   int64
	UpdatedBy   int64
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
	ProductsAdded   int
	ProductsUpdated int
	ModelsAdded     int
	ModelsUpdated   int
}

type Service struct {
	Now func() time.Time

	store   *store.Store
	builtin func() ([]BuiltinProduct, error)
}

func New(st *store.Store) *Service {
	return &Service{Now: time.Now, store: st, builtin: Builtin}
}

func (s *Service) MergeBuiltin(ctx context.Context) (MergeResult, error) {
	builtin, err := s.builtin()
	if err != nil {
		return MergeResult{}, err
	}
	now := s.Now().UnixMilli()
	var result MergeResult
	err = s.store.WriteTx(ctx, func(q *store.Queries) error {
		products, err := q.ListAiProducts(ctx)
		if err != nil {
			return fmt.Errorf("catalogue: list products: %w", err)
		}
		models, err := q.ListAiModels(ctx)
		if err != nil {
			return fmt.Errorf("catalogue: list models: %w", err)
		}
		productByKey := make(map[string]db.AiProduct, len(products))
		for _, p := range products {
			productByKey[p.ProductKey] = p
		}
		type modelKey struct {
			product int64
			key     string
		}
		modelByKey := make(map[modelKey]db.AiModel, len(models))
		for _, m := range models {
			modelByKey[modelKey{m.ProductID, m.ModelKey}] = m
		}
		for _, bp := range builtin {
			detect, err := encodeSigns(bp.Detect)
			if err != nil {
				return err
			}
			row, ok := productByKey[bp.Key]
			var productID int64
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
					return fmt.Errorf("catalogue: add product %s: %w", bp.Key, err)
				}
				result.ProductsAdded++
			case row.Source == SourceBuiltin:
				productID = row.ID
				state := builtinState(bp.Retired, row.State)
				if row.DisplayName != bp.Name || row.Detect != detect || row.State != state {
					if _, err := q.UpdateBuiltinAiProduct(ctx, db.UpdateBuiltinAiProductParams{
						DisplayName: bp.Name,
						Detect:      detect,
						State:       state,
						UpdatedAt:   now,
						ID:          row.ID,
					}); err != nil {
						return fmt.Errorf("catalogue: update product %s: %w", bp.Key, err)
					}
					result.ProductsUpdated++
				}
			default:
				productID = row.ID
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
						return fmt.Errorf("catalogue: add model %s/%s: %w", bp.Key, bm.Key, err)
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
							return fmt.Errorf("catalogue: update model %s/%s: %w", bp.Key, bm.Key, err)
						}
						result.ModelsUpdated++
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		return MergeResult{}, err
	}
	return result, nil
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

func (s *Service) AddCustomProduct(ctx context.Context, by int64, in NewProduct) (Product, error) {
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
	now := s.Now().UnixMilli()
	var row db.AiProduct
	err = s.store.WriteTx(ctx, func(q *store.Queries) error {
		products, err := q.ListAiProducts(ctx)
		if err != nil {
			return fmt.Errorf("catalogue: list products: %w", err)
		}
		for _, p := range products {
			if p.ProductKey == in.Key {
				return errs.With(errs.ErrConflict, errs.Details{Field: "key", Reason: "a product with this key already exists"})
			}
		}
		id, err := q.InsertAiProduct(ctx, db.InsertAiProductParams{
			ProductKey:  in.Key,
			DisplayName: name,
			Detect:      detect,
			Source:      SourceCustom,
			State:       StateCurrent,
			UpdatedAt:   now,
			UpdatedBy:   accountRef(by),
		})
		if err != nil {
			return fmt.Errorf("catalogue: add product: %w", err)
		}
		row, err = q.GetAiProduct(ctx, id)
		return err
	})
	if err != nil {
		return Product{}, err
	}
	return productFromRow(row), nil
}

func (s *Service) AddCustomModel(ctx context.Context, by int64, in NewModel) (Model, error) {
	if err := validKey(in.Key); err != nil {
		return Model{}, err
	}
	name := strings.TrimSpace(in.DisplayName)
	if err := validName(name); err != nil {
		return Model{}, err
	}
	now := s.Now().UnixMilli()
	var row db.AiModel
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		product, err := q.GetAiProduct(ctx, in.ProductID)
		if err != nil {
			return notFound(err, "product")
		}
		if product.State != StateCurrent {
			return errs.With(errs.ErrInvalidInput, errs.Details{Field: "product", Reason: "product is retired"})
		}
		models, err := q.ListAiModels(ctx)
		if err != nil {
			return fmt.Errorf("catalogue: list models: %w", err)
		}
		for _, m := range models {
			if m.ProductID == in.ProductID && m.ModelKey == in.Key {
				return errs.With(errs.ErrConflict, errs.Details{Field: "key", Reason: "this product already has a model with this key"})
			}
		}
		id, err := q.InsertAiModel(ctx, db.InsertAiModelParams{
			ProductID:   in.ProductID,
			ModelKey:    in.Key,
			DisplayName: name,
			Source:      SourceCustom,
			State:       StateCurrent,
			UpdatedAt:   now,
			UpdatedBy:   accountRef(by),
		})
		if err != nil {
			return fmt.Errorf("catalogue: add model: %w", err)
		}
		row, err = q.GetAiModel(ctx, id)
		return err
	})
	if err != nil {
		return Model{}, err
	}
	return modelFromRow(row), nil
}

func (s *Service) EditProduct(ctx context.Context, by, id int64, edit ProductEdit) (Product, error) {
	var name string
	if edit.DisplayName != nil {
		name = strings.TrimSpace(*edit.DisplayName)
		if err := validName(name); err != nil {
			return Product{}, err
		}
	}
	now := s.Now().UnixMilli()
	var row db.AiProduct
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		current, err := q.GetAiProduct(ctx, id)
		if err != nil {
			return notFound(err, "product")
		}
		params := db.EditAiProductParams{
			DisplayName: current.DisplayName,
			Detect:      current.Detect,
			UpdatedAt:   now,
			UpdatedBy:   accountRef(by),
			ID:          id,
		}
		if edit.DisplayName != nil {
			params.DisplayName = name
		}
		if edit.Detect != nil {
			if params.Detect, err = encodeSigns(*edit.Detect); err != nil {
				return err
			}
		}
		if _, err := q.EditAiProduct(ctx, params); err != nil {
			return fmt.Errorf("catalogue: edit product: %w", err)
		}
		row, err = q.GetAiProduct(ctx, id)
		return err
	})
	if err != nil {
		return Product{}, err
	}
	return productFromRow(row), nil
}

func (s *Service) EditModel(ctx context.Context, by, id int64, displayName string) (Model, error) {
	name := strings.TrimSpace(displayName)
	if err := validName(name); err != nil {
		return Model{}, err
	}
	now := s.Now().UnixMilli()
	var row db.AiModel
	err := s.store.WriteTx(ctx, func(q *store.Queries) error {
		n, err := q.EditAiModel(ctx, db.EditAiModelParams{DisplayName: name, UpdatedAt: now, UpdatedBy: accountRef(by), ID: id})
		if err != nil {
			return fmt.Errorf("catalogue: edit model: %w", err)
		}
		if n == 0 {
			return errs.With(errs.ErrNotFound, errs.Details{Field: "model"})
		}
		row, err = q.GetAiModel(ctx, id)
		return err
	})
	if err != nil {
		return Model{}, err
	}
	return modelFromRow(row), nil
}

func (s *Service) RetireProduct(ctx context.Context, by, id int64) error {
	now := s.Now().UnixMilli()
	return s.store.WriteTx(ctx, func(q *store.Queries) error {
		if _, err := q.GetAiProduct(ctx, id); err != nil {
			return notFound(err, "product")
		}
		if _, err := q.RetireAiProduct(ctx, db.RetireAiProductParams{UpdatedAt: now, UpdatedBy: accountRef(by), ID: id}); err != nil {
			return fmt.Errorf("catalogue: retire product: %w", err)
		}
		return nil
	})
}

func (s *Service) RetireModel(ctx context.Context, by, id int64) error {
	now := s.Now().UnixMilli()
	return s.store.WriteTx(ctx, func(q *store.Queries) error {
		if _, err := q.GetAiModel(ctx, id); err != nil {
			return notFound(err, "model")
		}
		if _, err := q.RetireAiModel(ctx, db.RetireAiModelParams{UpdatedAt: now, UpdatedBy: accountRef(by), ID: id}); err != nil {
			return fmt.Errorf("catalogue: retire model: %w", err)
		}
		return nil
	})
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
