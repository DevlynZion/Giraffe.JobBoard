package web

import (
	"net/http"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/authz"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/catalogue"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	cataloguePath = settingsPath + "/catalogue/products"
	productPath   = cataloguePath + "/{product}"
	modelsPath    = productPath + "/models"
	modelPath     = modelsPath + "/{model}"

	fieldEntryKey    = "key"
	fieldEntryName   = "display_name"
	fieldEntryDetect = "detect"
	fieldEnv         = "env"
	fieldEnvPrefixes = "env_prefixes"
	fieldProcesses   = "processes"
)

var (
	errNoProduct = errs.With(errs.ErrNotFound, errs.Details{Field: "product", Reason: "no such AI product"})
	errNoModel   = errs.With(errs.ErrNotFound, errs.Details{Field: "model", Reason: "this AI product has no such model"})
	errBuiltin   = errs.With(errs.ErrConflict, errs.Details{Reason: "built-in entries are updated by releases and can only be retired"})
)

type catalogueView struct {
	Products []productRows
	Done     string
}

type productRows struct {
	entryRow
	Models []entryRow
}

type entryRow struct {
	Key    string
	Name   string
	Path   string
	Custom bool
	Retire bool
}

type entryForm struct {
	Title       string
	Path        string
	New         bool
	Product     bool
	Key         string
	Name        string
	Env         string
	EnvPrefixes string
	Processes   string
	Problems    map[string]string
}

var catalogueWrites = []adminWrite{
	{path: cataloguePath, do: (*Site).addProduct, refused: (*Site).refusedEntry},
	{path: productPath + "/edit", do: (*Site).editProduct, refused: (*Site).refusedEntry},
	{path: productPath + "/retire", do: (*Site).retireProduct},
	{path: modelsPath, do: (*Site).addModel, refused: (*Site).refusedEntry},
	{path: modelPath + "/edit", do: (*Site).editModel, refused: (*Site).refusedEntry},
	{path: modelPath + "/retire", do: (*Site).retireModel},
}

func init() {
	register(func(s *Site, r *api.Router) {
		for _, pattern := range []string{cataloguePath + "/new", productPath + "/edit", modelsPath + "/new", modelPath + "/edit"} {
			s.handle(r, http.MethodGet, pattern, s.withSettings(s.entryDialog))
		}
	})
}

func newEntryRow(key, name, path, source, state string) entryRow {
	return entryRow{Key: key, Name: name, Path: path, Custom: source == catalogue.SourceCustom, Retire: state == catalogue.StateCurrent}
}

func (s *Site) catalogue(r *http.Request, done string) (catalogueView, error) {
	products, err := s.deps.Catalogue.List(r.Context(), true)
	if err != nil {
		return catalogueView{}, err
	}
	out := catalogueView{Done: done}
	for _, p := range products {
		path := cataloguePath + "/" + p.Key
		rows := productRows{entryRow: newEntryRow(p.Key, p.DisplayName, path, p.Source, p.State)}
		for _, m := range p.Models {
			rows.Models = append(rows.Models, newEntryRow(m.Key, m.DisplayName, path+"/models/"+m.Key, m.Source, m.State))
		}
		out.Products = append(out.Products, rows)
	}
	return out, nil
}

func (s *Site) entryDialog(w http.ResponseWriter, r *http.Request, _ auth.Principal) error {
	form, err := s.entryForm(r)
	if err != nil {
		return err
	}
	return s.fragment(w, "settings", "catalogue_entry", form)
}

func (s *Site) entryForm(r *http.Request) (entryForm, error) {
	form := entryForm{Path: strings.TrimSuffix(r.URL.EscapedPath(), "/new")}
	key, model := r.PathValue("product"), r.PathValue("model")
	if key == "" {
		form.Title, form.New, form.Product = "Add an AI agent product", true, true
		return form, nil
	}
	product, err := s.product(r, key)
	if err != nil {
		return entryForm{}, err
	}
	switch {
	case model != "":
		for _, m := range product.Models {
			if m.Key == model {
				if m.Source != catalogue.SourceCustom {
					return entryForm{}, errBuiltin
				}
				form.Title, form.Name = "Edit model "+m.Key+" of "+product.DisplayName, m.DisplayName
				return form, nil
			}
		}
		return entryForm{}, errNoModel
	case strings.HasSuffix(r.URL.Path, "/edit"):
		if product.Source != catalogue.SourceCustom {
			return entryForm{}, errBuiltin
		}
		form.Title, form.Product, form.Name = "Edit AI agent product "+product.Key, true, product.DisplayName
		form.Env = strings.Join(product.Detect.Env, "\n")
		form.EnvPrefixes = strings.Join(product.Detect.EnvPrefixes, "\n")
		form.Processes = strings.Join(product.Detect.Processes, "\n")
	default:
		form.Title, form.New = "Add a model of "+product.DisplayName, true
	}
	return form, nil
}

func (s *Site) product(r *http.Request, key string) (catalogue.Product, error) {
	products, err := s.deps.Catalogue.List(r.Context(), true)
	if err != nil {
		return catalogue.Product{}, err
	}
	for _, p := range products {
		if p.Key == key {
			return p, nil
		}
	}
	return catalogue.Product{}, errNoProduct
}

func (s *Site) editable(c *adminCall) error {
	if err := authz.Can(c.r.Context(), c.actor.Principal, authz.ChangeInstanceSettings, authz.Target{StepUpConfirmed: true}); err != nil {
		return err
	}
	_, err := s.entryForm(c.r)
	return err
}

func (s *Site) refusedEntry(c *adminCall, refusal error) (adminAnswer, error) {
	problems := fieldProblem(refusal, fieldEntryKey, fieldEntryName, fieldEntryDetect)
	if problems == nil {
		return adminAnswer{}, refusal
	}
	form, err := s.entryForm(c.r)
	if err != nil {
		return adminAnswer{}, err
	}
	form.Problems = problems
	form.Key, form.Name = c.form.Get(fieldEntryKey), c.form.Get(fieldEntryName)
	form.Env, form.EnvPrefixes, form.Processes = c.form.Get(fieldEnv), c.form.Get(fieldEnvPrefixes), c.form.Get(fieldProcesses)
	return adminAnswer{target: settingsDialogHost, name: "catalogue_entry", data: form}, nil
}

func (c *adminCall) lines(name string) []string {
	var out []string
	for line := range strings.Lines(unixLines(c.form.Get(name))) {
		if line = strings.TrimSpace(line); line != "" {
			out = append(out, line)
		}
	}
	return out
}

func (c *adminCall) signs() catalogue.Signs {
	return catalogue.Signs{Env: c.lines(fieldEnv), EnvPrefixes: c.lines(fieldEnvPrefixes), Processes: c.lines(fieldProcesses)}
}

func (s *Site) changedCatalogue(c *adminCall, done string, err error) (adminAnswer, error) {
	if err != nil {
		return adminAnswer{}, err
	}
	products, err := s.catalogue(c.r, done)
	return adminAnswer{target: "#catalogue", name: "catalogue", data: products}, err
}

func (s *Site) addProduct(c *adminCall) (adminAnswer, error) {
	p, err := s.deps.Catalogue.AdminAddProduct(c.r.Context(), c.actor, catalogue.NewProduct{
		Key: strings.TrimSpace(c.form.Get(fieldEntryKey)), DisplayName: c.form.Get(fieldEntryName), Detect: c.signs(),
	})
	return s.changedCatalogue(c, "Added "+p.DisplayName+".", err)
}

func (s *Site) editProduct(c *adminCall) (adminAnswer, error) {
	if err := s.editable(c); err != nil {
		return adminAnswer{}, err
	}
	name, signs := c.form.Get(fieldEntryName), c.signs()
	p, err := s.deps.Catalogue.AdminEditProduct(c.r.Context(), c.actor, c.r.PathValue("product"), catalogue.ProductEdit{DisplayName: &name, Detect: &signs})
	return s.changedCatalogue(c, "Saved "+p.DisplayName+".", err)
}

func (s *Site) retireProduct(c *adminCall) (adminAnswer, error) {
	p, err := s.deps.Catalogue.AdminRetireProduct(c.r.Context(), c.actor, c.r.PathValue("product"))
	return s.changedCatalogue(c, "Retired "+p.DisplayName+".", err)
}

func (s *Site) addModel(c *adminCall) (adminAnswer, error) {
	m, err := s.deps.Catalogue.AdminAddModel(c.r.Context(), c.actor, c.r.PathValue("product"), strings.TrimSpace(c.form.Get(fieldEntryKey)), c.form.Get(fieldEntryName))
	return s.changedCatalogue(c, "Added "+m.DisplayName+".", err)
}

func (s *Site) editModel(c *adminCall) (adminAnswer, error) {
	if err := s.editable(c); err != nil {
		return adminAnswer{}, err
	}
	m, err := s.deps.Catalogue.AdminEditModel(c.r.Context(), c.actor, c.r.PathValue("product"), c.r.PathValue("model"), c.form.Get(fieldEntryName))
	return s.changedCatalogue(c, "Saved "+m.DisplayName+".", err)
}

func (s *Site) retireModel(c *adminCall) (adminAnswer, error) {
	m, err := s.deps.Catalogue.AdminRetireModel(c.r.Context(), c.actor, c.r.PathValue("product"), c.r.PathValue("model"))
	return s.changedCatalogue(c, "Retired "+m.DisplayName+".", err)
}
