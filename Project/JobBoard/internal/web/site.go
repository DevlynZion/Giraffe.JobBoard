package web

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	contentSecurityPolicy = "default-src 'self'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'"

	headerHTMXRequest        = "HX-Request"
	headerHTMXBoosted        = "HX-Boosted"
	headerHTMXHistoryRestore = "HX-History-Restore-Request"
	headerHTMXCurrentURL     = "HX-Current-URL"
	headerHTMXRedirect       = "HX-Redirect"
)

type Site struct {
	assets assetSet
	pages  pageSet
	deps   api.Deps
}

type pageHandler func(w http.ResponseWriter, r *http.Request, p auth.Principal) error

var registrations []func(*Site, *api.Router)

func register(fn func(*Site, *api.Router)) {
	registrations = append(registrations, fn)
}

func New() (*Site, error) {
	assets, err := loadAssets(assetFiles)
	if err != nil {
		return nil, err
	}
	pages, err := parsePages(templateFiles, assets)
	if err != nil {
		return nil, err
	}
	return &Site{assets: assets, pages: pages}, nil
}

func (s *Site) Routes(r *api.Router) {
	s.deps = r.Deps()
	r.PublicGet(assetPrefix+"{file}", s.assets.serve)
	for _, reg := range registrations {
		reg(s, r)
	}
}

func (s *Site) handle(r *api.Router, method, pattern string, h pageHandler) {
	s.handleWithin(r, method, pattern, 0, h)
}

func (s *Site) handleWithin(r *api.Router, method, pattern string, timeout time.Duration, h pageHandler) {
	r.Handle(api.Route{
		Method:       method,
		Pattern:      pattern,
		WriteTimeout: timeout,
		Protected:    true,
		Fail:         s.fail,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			setPageHeaders(w)
			p, ok := auth.PrincipalFrom(req.Context())
			if !ok || p.SessionID == 0 {
				s.fail(w, req, errs.ErrIdentityNotResolved)
				return
			}
			if err := h(w, req, p); err != nil {
				s.fail(w, req, err)
			}
		}),
	})
}

func (s *Site) fail(w http.ResponseWriter, r *http.Request, err error) {
	if contract.CodeOf(err) == contract.IdentityNotResolved {
		redirectToSignIn(w, r)
		return
	}
	setPageHeaders(w)
	code, message := api.PublicError(r, err)
	api.SetRetryAfter(w, err)
	if r.Header.Get(headerHTMXRequest) != "" {
		http.Error(w, message, code.HTTPStatus())
		return
	}
	v := view{Title: "Something went wrong", Data: message}
	if p, ok := auth.PrincipalFrom(r.Context()); ok {
		v.Account = p.Name
		v.CSRF = csrfToken(r)
	}
	if renderErr := s.pages.write(w, code.HTTPStatus(), "error", layoutTemplate, v); renderErr != nil {
		_, message := api.PublicError(r, renderErr)
		http.Error(w, message, http.StatusInternalServerError)
	}
}

func redirectToSignIn(w http.ResponseWriter, r *http.Request) {
	setPageHeaders(w)
	if r.Header.Get(headerHTMXRequest) != "" {
		w.Header().Set(headerHTMXRedirect, signInURL(currentPage(r)))
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	next := ""
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		next = r.URL.RequestURI()
	}
	http.Redirect(w, r, signInURL(next), http.StatusSeeOther)
}

func currentPage(r *http.Request) string {
	current, err := url.Parse(r.Header.Get(headerHTMXCurrentURL))
	if err != nil || !strings.HasPrefix(current.Path, "/") {
		return ""
	}
	return current.RequestURI()
}

func signInURL(next string) string {
	if next == "" || next == "/" {
		return signInPath
	}
	return signInPath + "?" + url.Values{"next": {next}}.Encode()
}

func setPageHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", contentSecurityPolicy)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cache-Control", "no-store")
	h.Set("Vary", headerHTMXRequest)
}

func csrfToken(r *http.Request) string {
	value, ok := session.FromRequest(r)
	if !ok {
		return ""
	}
	return session.CSRFToken(value)
}
