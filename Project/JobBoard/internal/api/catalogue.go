package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
)

var errCatalogueNotConfigured = errors.New("api: the AI catalogue service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		products := APIPrefix + "/catalogue/products"
		models := products + "/{product}/models"
		r.Get(products, listCatalogueHandler(deps))
		r.Post(products, catalogueHandler(deps, http.StatusCreated, addProduct))
		r.Patch(products+"/{product}", catalogueHandler(deps, http.StatusOK, editProduct))
		r.Post(products+"/{product}/retire", catalogueHandler(deps, http.StatusOK, retireProduct))
		r.Post(models, catalogueHandler(deps, http.StatusCreated, addModel))
		r.Patch(models+"/{model}", catalogueHandler(deps, http.StatusOK, editModel))
		r.Post(models+"/{model}/retire", catalogueHandler(deps, http.StatusOK, retireModel))
	})
}

type aiProductView struct {
	Key         string          `json:"key"`
	DisplayName string          `json:"display_name"`
	Detect      catalogue.Signs `json:"detect"`
	Source      string          `json:"source"`
	State       string          `json:"state"`
	UpdatedAt   string          `json:"updated_at"`
}

type aiModelView struct {
	Product     string `json:"product"`
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
	Source      string `json:"source"`
	State       string `json:"state"`
	UpdatedAt   string `json:"updated_at"`
}

type listedAIProductView struct {
	aiProductView
	Models []aiModelView `json:"models"`
}

type addProductRequest struct {
	Key         string          `json:"key"`
	DisplayName string          `json:"display_name"`
	Detect      catalogue.Signs `json:"detect"`
}

type editProductRequest struct {
	DisplayName *string          `json:"display_name"`
	Detect      *catalogue.Signs `json:"detect"`
}

type addModelRequest struct {
	Key         string `json:"key"`
	DisplayName string `json:"display_name"`
}

type editModelRequest struct {
	DisplayName string `json:"display_name"`
}

func viewProduct(p catalogue.Product) aiProductView {
	return aiProductView{
		Key:         p.Key,
		DisplayName: p.DisplayName,
		Detect:      p.Detect,
		Source:      p.Source,
		State:       p.State,
		UpdatedAt:   time.UnixMilli(p.UpdatedAt).UTC().Format(time.RFC3339Nano),
	}
}

func viewModel(product string, m catalogue.Model) aiModelView {
	return aiModelView{
		Product:     product,
		Key:         m.Key,
		DisplayName: m.DisplayName,
		Source:      m.Source,
		State:       m.State,
		UpdatedAt:   time.UnixMilli(m.UpdatedAt).UTC().Format(time.RFC3339Nano),
	}
}

func listCatalogueHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if _, ok := auth.PrincipalFrom(r.Context()); !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Catalogue == nil {
			WriteError(w, r, errCatalogueNotConfigured)
			return
		}
		retired := false
		if raw := r.URL.Query().Get("include_retired"); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: "include_retired", Reason: "must be true or false"}))
				return
			}
			retired = v
		}
		products, err := deps.Catalogue.List(r.Context(), retired)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]listedAIProductView, 0, len(products))
		for _, p := range products {
			view := listedAIProductView{aiProductView: viewProduct(p), Models: make([]aiModelView, 0, len(p.Models))}
			for _, m := range p.Models {
				view.Models = append(view.Models, viewModel(p.Key, m))
			}
			views = append(views, view)
		}
		WriteData(w, http.StatusOK, views)
	}
}

type catalogueCall[T any] func(r *http.Request, s *catalogue.Service, a stepup.Actor) (T, error)

func catalogueHandler[T any](deps Deps, status int, call catalogueCall[T]) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Catalogue == nil {
			WriteError(w, r, errCatalogueNotConfigured)
			return
		}
		raw, err := peekBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		view, err := call(r, deps.Catalogue, boardActor(r, principal, raw))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, status, view, principal.Name)
	}
}

func addProduct(r *http.Request, s *catalogue.Service, a stepup.Actor) (aiProductView, error) {
	var req addProductRequest
	if err := DecodeJSON(r, &req); err != nil {
		return aiProductView{}, err
	}
	p, err := s.AdminAddProduct(r.Context(), a, catalogue.NewProduct(req))
	return viewProduct(p), err
}

func editProduct(r *http.Request, s *catalogue.Service, a stepup.Actor) (aiProductView, error) {
	var req editProductRequest
	if err := DecodeJSON(r, &req); err != nil {
		return aiProductView{}, err
	}
	p, err := s.AdminEditProduct(r.Context(), a, r.PathValue("product"), catalogue.ProductEdit(req))
	return viewProduct(p), err
}

func retireProduct(r *http.Request, s *catalogue.Service, a stepup.Actor) (aiProductView, error) {
	p, err := s.AdminRetireProduct(r.Context(), a, r.PathValue("product"))
	return viewProduct(p), err
}

func addModel(r *http.Request, s *catalogue.Service, a stepup.Actor) (aiModelView, error) {
	var req addModelRequest
	if err := DecodeJSON(r, &req); err != nil {
		return aiModelView{}, err
	}
	product := r.PathValue("product")
	m, err := s.AdminAddModel(r.Context(), a, product, req.Key, req.DisplayName)
	return viewModel(product, m), err
}

func editModel(r *http.Request, s *catalogue.Service, a stepup.Actor) (aiModelView, error) {
	var req editModelRequest
	if err := DecodeJSON(r, &req); err != nil {
		return aiModelView{}, err
	}
	product := r.PathValue("product")
	m, err := s.AdminEditModel(r.Context(), a, product, r.PathValue("model"), req.DisplayName)
	return viewModel(product, m), err
}

func retireModel(r *http.Request, s *catalogue.Service, a stepup.Actor) (aiModelView, error) {
	product := r.PathValue("product")
	m, err := s.AdminRetireModel(r.Context(), a, product, r.PathValue("model"))
	return viewModel(product, m), err
}
