package catalogue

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

type addProductParams struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Detect      Signs  `json:"detect"`
}

type editProductParams struct {
	Product     string  `json:"product"`
	DisplayName *string `json:"display_name,omitempty"`
	Detect      *Signs  `json:"detect,omitempty"`
}

type productParams struct {
	Product string `json:"product"`
}

type modelNameParams struct {
	Product     string `json:"product"`
	Model       string `json:"model"`
	DisplayName string `json:"display_name"`
}

type modelParams struct {
	Product string `json:"product"`
	Model   string `json:"model"`
}

var (
	errNoProduct      = errs.With(errs.ErrNotFound, errs.Details{Field: "product", Reason: "no such AI product"})
	errNoModel        = errs.With(errs.ErrNotFound, errs.Details{Field: "model", Reason: "this AI product has no such model"})
	errNothing        = errs.With(errs.ErrInvalidInput, errs.Details{Reason: "nothing to change"})
	errProductRetired = errs.With(errs.ErrConflict, errs.Details{Field: "product", Reason: "the AI product is already retired"})
	errModelRetired   = errs.With(errs.ErrConflict, errs.Details{Field: "model", Reason: "the AI model is already retired"})
)

func (s *Service) AdminAddProduct(ctx context.Context, a stepup.Actor, in NewProduct) (Product, error) {
	return admin(ctx, s, a, ActionProductAdd, func(ctx context.Context, q *store.Queries) (stepup.Plan[Product], error) {
		in, err := checkNewProduct(ctx, q, in)
		if err != nil {
			return stepup.Plan[Product]{}, err
		}
		return stepup.Plan[Product]{
			Params:      addProductParams(in),
			Description: fmt.Sprintf("Add AI product %s %q to the catalogue, detected by %s", in.Key, in.DisplayName, in.Detect.describe()),
			Apply:       func(w *write.W) (Product, error) { return insertProduct(w, in) },
		}, nil
	})
}

func (s *Service) AdminEditProduct(ctx context.Context, a stepup.Actor, product string, edit ProductEdit) (Product, error) {
	return admin(ctx, s, a, ActionProductEdit, func(ctx context.Context, q *store.Queries) (stepup.Plan[Product], error) {
		current, err := productByKey(ctx, q, product)
		if err != nil {
			return stepup.Plan[Product]{}, err
		}
		edit, err := checkProductEdit(current, edit)
		if err != nil {
			return stepup.Plan[Product]{}, err
		}
		if edit.empty() {
			return stepup.Plan[Product]{}, errNothing
		}
		var parts []string
		if edit.DisplayName != nil {
			parts = append(parts, fmt.Sprintf("display name from %q to %q", current.DisplayName, *edit.DisplayName))
		}
		if edit.Detect != nil {
			parts = append(parts, "detection signs to "+edit.Detect.describe())
		}
		return stepup.Plan[Product]{
			Params:      editProductParams{Product: current.ProductKey, DisplayName: edit.DisplayName, Detect: edit.Detect},
			Description: "Change AI product " + current.ProductKey + ": " + strings.Join(parts, ", "),
			Apply:       func(w *write.W) (Product, error) { return editProduct(w, current, edit) },
		}, nil
	})
}

func (s *Service) AdminRetireProduct(ctx context.Context, a stepup.Actor, product string) (Product, error) {
	return admin(ctx, s, a, ActionProductRetire, func(ctx context.Context, q *store.Queries) (stepup.Plan[Product], error) {
		current, err := productByKey(ctx, q, product)
		if err != nil {
			return stepup.Plan[Product]{}, err
		}
		if current.State == StateRetired {
			return stepup.Plan[Product]{}, errProductRetired
		}
		return stepup.Plan[Product]{
			Params:      productParams{Product: current.ProductKey},
			Description: fmt.Sprintf("Retire AI product %s %q for good: it stays on existing tickets and can no longer be chosen", current.ProductKey, current.DisplayName),
			Apply: func(w *write.W) (Product, error) {
				if err := retireProduct(w, current); err != nil {
					return Product{}, err
				}
				return readProduct(w.Context(), w.Queries(), current.ID)
			},
		}, nil
	})
}

func (s *Service) AdminAddModel(ctx context.Context, a stepup.Actor, product, key, displayName string) (Model, error) {
	return admin(ctx, s, a, ActionModelAdd, func(ctx context.Context, q *store.Queries) (stepup.Plan[Model], error) {
		parent, err := productByKey(ctx, q, product)
		if err != nil {
			return stepup.Plan[Model]{}, err
		}
		in, err := checkNewModel(ctx, q, parent, NewModel{ProductID: parent.ID, Key: key, DisplayName: displayName})
		if err != nil {
			return stepup.Plan[Model]{}, err
		}
		return stepup.Plan[Model]{
			Params:      modelNameParams{Product: parent.ProductKey, Model: in.Key, DisplayName: in.DisplayName},
			Description: fmt.Sprintf("Add AI model %s %q to product %s", in.Key, in.DisplayName, parent.ProductKey),
			Apply:       func(w *write.W) (Model, error) { return insertModel(w, parent, in) },
		}, nil
	})
}

func (s *Service) AdminEditModel(ctx context.Context, a stepup.Actor, product, model, displayName string) (Model, error) {
	return admin(ctx, s, a, ActionModelEdit, func(ctx context.Context, q *store.Queries) (stepup.Plan[Model], error) {
		parent, current, err := modelByKey(ctx, q, product, model)
		if err != nil {
			return stepup.Plan[Model]{}, err
		}
		name := strings.TrimSpace(displayName)
		if err := validName(name); err != nil {
			return stepup.Plan[Model]{}, err
		}
		if name == current.DisplayName {
			return stepup.Plan[Model]{}, errNothing
		}
		return stepup.Plan[Model]{
			Params:      modelNameParams{Product: parent.ProductKey, Model: current.ModelKey, DisplayName: name},
			Description: fmt.Sprintf("Change AI model %s of product %s: display name from %q to %q", current.ModelKey, parent.ProductKey, current.DisplayName, name),
			Apply:       func(w *write.W) (Model, error) { return editModel(w, current, name) },
		}, nil
	})
}

func (s *Service) AdminRetireModel(ctx context.Context, a stepup.Actor, product, model string) (Model, error) {
	return admin(ctx, s, a, ActionModelRetire, func(ctx context.Context, q *store.Queries) (stepup.Plan[Model], error) {
		parent, current, err := modelByKey(ctx, q, product, model)
		if err != nil {
			return stepup.Plan[Model]{}, err
		}
		if current.State == StateRetired {
			return stepup.Plan[Model]{}, errModelRetired
		}
		return stepup.Plan[Model]{
			Params:      modelParams{Product: parent.ProductKey, Model: current.ModelKey},
			Description: fmt.Sprintf("Retire AI model %s %q of product %s for good: it stays on existing tickets and can no longer be chosen", current.ModelKey, current.DisplayName, parent.ProductKey),
			Apply: func(w *write.W) (Model, error) {
				if err := retireModel(w, current); err != nil {
					return Model{}, err
				}
				return readModel(w.Context(), w.Queries(), current.ID)
			},
		}, nil
	})
}

func admin[T any](ctx context.Context, s *Service, a stepup.Actor, action string, prepare stepup.Prepare[T]) (T, error) {
	if err := authz.Can(ctx, a.Principal, authz.ChangeInstanceSettings, authz.Target{StepUpConfirmed: true}); err != nil {
		var none T
		return none, err
	}
	return stepup.Confirm(ctx, s.stepUps, s.pipeline, a, action, prepare)
}

func (s Signs) describe() string {
	if s.Empty() {
		return "nothing"
	}
	data, err := json.Marshal(s)
	if err != nil {
		return "signs that cannot be shown"
	}
	return string(data)
}

func productByKey(ctx context.Context, q *store.Queries, key string) (db.AiProduct, error) {
	row, err := q.GetAiProductByKey(ctx, key)
	if errors.Is(err, sql.ErrNoRows) {
		return db.AiProduct{}, errNoProduct
	}
	if err != nil {
		return db.AiProduct{}, fmt.Errorf("catalogue: read product: %w", err)
	}
	return row, nil
}

func modelByKey(ctx context.Context, q *store.Queries, product, key string) (db.AiProduct, db.AiModel, error) {
	parent, err := productByKey(ctx, q, product)
	if err != nil {
		return db.AiProduct{}, db.AiModel{}, err
	}
	row, err := q.GetAiModelByKey(ctx, db.GetAiModelByKeyParams{ProductID: parent.ID, ModelKey: key})
	if errors.Is(err, sql.ErrNoRows) {
		return db.AiProduct{}, db.AiModel{}, errNoModel
	}
	if err != nil {
		return db.AiProduct{}, db.AiModel{}, fmt.Errorf("catalogue: read model: %w", err)
	}
	return parent, row, nil
}
