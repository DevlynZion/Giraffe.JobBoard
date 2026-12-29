package web

import (
	"bytes"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/markdown"
)

const (
	layoutTemplate  = "layout"
	contentTemplate = "content"
)

//go:embed templates
var templateFiles embed.FS

type view struct {
	Title   string
	Account string
	CSRF    string
	Live    *live
	Data    any
}

type pageSet map[string]*template.Template

func parsePages(files fs.FS, assets assetSet) (pageSet, error) {
	shared, err := template.New("").Funcs(template.FuncMap{"asset": assets.url, "time": pageTimeOf, "priority": priorityName, "pulls": pullBadges, "column": columnName, "mark": textMark, "markdown": markdown.Render}).ParseFS(files, "templates/*.html", "templates/partials/*.html")
	if err != nil {
		return nil, fmt.Errorf("web: parse shared templates: %w", err)
	}
	names, err := fs.Glob(files, "templates/pages/*.html")
	if err != nil {
		return nil, fmt.Errorf("web: list pages: %w", err)
	}
	pages := pageSet{}
	for _, name := range names {
		page, err := shared.Clone()
		if err != nil {
			return nil, fmt.Errorf("web: clone templates: %w", err)
		}
		if _, err := page.ParseFS(files, name); err != nil {
			return nil, fmt.Errorf("web: parse page %s: %w", name, err)
		}
		pages[strings.TrimSuffix(path.Base(name), ".html")] = page
	}
	return pages, nil
}

func (s *Site) render(w http.ResponseWriter, r *http.Request, p auth.Principal, page string, v view) error {
	v.Account = p.Name
	v.CSRF = csrfToken(r)
	name := layoutTemplate
	if wantsFragment(r) {
		name = contentTemplate
	}
	return s.pages.write(w, http.StatusOK, page, name, v)
}

func (s *Site) fragment(w http.ResponseWriter, page, name string, data any) error {
	return s.pages.write(w, http.StatusOK, page, name, data)
}

func wantsFragment(r *http.Request) bool {
	h := r.Header
	return h.Get(headerHTMXRequest) != "" && h.Get(headerHTMXBoosted) == "" && h.Get(headerHTMXHistoryRestore) == ""
}

func (ps pageSet) write(w http.ResponseWriter, status int, page, name string, data any) error {
	t, ok := ps[page]
	if !ok {
		return fmt.Errorf("web: no page %q", page)
	}
	var out bytes.Buffer
	if err := t.ExecuteTemplate(&out, name, data); err != nil {
		return fmt.Errorf("web: render page %s: %w", page, err)
	}
	setPageHeaders(w)
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(out.Bytes())
	return nil
}
