package web

import (
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/clisignin"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/passkey"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	signInPath   = "/signin"
	signOutPath  = "/signout"
	joinPath     = "/join"
	recoverPath  = "/recover"
	passkeysPath = "/account/passkeys"
	pageTime     = "2006-01-02 15:04 UTC"
)

var (
	errPasskeysNotConfigured    = errors.New("web: passkeys are not configured")
	errWebSessionsNotConfigured = errors.New("web: web sessions are not configured")
	errCLISignInsNotConfigured  = errors.New("web: CLI sign-in is not configured")
	errNoSuchPasskey            = errs.With(errs.ErrNotFound, errs.Details{Field: "passkey", Reason: "no such passkey"})
)

func init() {
	register(func(s *Site, r *api.Router) {
		s.handlePublic(r, signInPath, func(r *http.Request) (string, view) {
			return "signin", view{Title: "Sign in", Data: signInPage{Next: localPath(r.URL.Query().Get("next"))}}
		})
		s.handlePublic(r, joinPath, func(r *http.Request) (string, view) {
			q := r.URL.Query()
			return "join", view{Title: "Join JobBoard", Data: joinPage{Code: q.Get("code"), Bootstrap: q.Get("bootstrap") == "1"}}
		})
		s.handlePublic(r, recoverPath, func(r *http.Request) (string, view) {
			return "recover", view{Title: "Recover your account", Data: recoverPage{Code: r.URL.Query().Get("code")}}
		})
		s.handle(r, http.MethodPost, signOutPath, s.signOut)
		s.handle(r, http.MethodGet, passkeysPath, s.passkeys)
		s.handle(r, http.MethodPatch, passkeysPath+"/{id}", s.renamePasskey)
		s.handle(r, http.MethodDelete, passkeysPath+"/{id}", s.removePasskey)
		s.handle(r, http.MethodGet, clisignin.WebPath+"{id}", s.cliSignIn)
	})
}

type signInPage struct {
	Next string
}

type joinPage struct {
	Code      string
	Bootstrap bool
}

type recoverPage struct {
	Code string
}

type passkeyRow struct {
	ID       int64
	Name     string
	Created  string
	LastUsed string
	Only     bool
}

func (s *Site) handlePublic(r *api.Router, pattern string, page func(*http.Request) (string, view)) {
	r.PublicGet(pattern, func(w http.ResponseWriter, req *http.Request) {
		if target := s.passkeyAddress(req); target != "" {
			setPageHeaders(w)
			w.Header().Set("Location", target)
			w.WriteHeader(http.StatusSeeOther)
			return
		}
		name, v := page(req)
		if err := s.pages.write(w, http.StatusOK, name, layoutTemplate, v); err != nil {
			s.fail(w, req, err)
		}
	})
}

func (s *Site) passkeyAddress(r *http.Request) string {
	if s.deps.Passkeys == nil || len(s.deps.Passkeys.Origins) == 0 {
		return ""
	}
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip == nil || !ip.IsLoopback() {
		return ""
	}
	return s.deps.Passkeys.Origins[0] + r.URL.RequestURI()
}

func localPath(next string) string {
	if !strings.HasPrefix(next, "/") || strings.HasPrefix(next, "//") || strings.Contains(next, `\`) {
		return "/"
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" {
		return "/"
	}
	return u.String()
}

func (s *Site) signOut(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.WebSessions == nil {
		return errWebSessionsNotConfigured
	}
	if err := s.deps.WebSessions.End(r.Context(), p.SessionID); err != nil {
		return err
	}
	http.SetCookie(w, session.ExpiredCookie(session.SecureFor(r)))
	if r.Header.Get(headerHTMXRequest) != "" {
		w.Header().Set(headerHTMXRedirect, signInPath)
		w.WriteHeader(http.StatusNoContent)
		return nil
	}
	http.Redirect(w, r, signInPath, http.StatusSeeOther)
	return nil
}

func (s *Site) passkeys(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	rows, err := s.passkeyRows(r, p)
	if err != nil {
		return err
	}
	return s.render(w, r, p, "passkeys", view{Title: "Your passkeys", Data: rows})
}

func (s *Site) renamePasskey(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	return s.changePasskey(w, r, p, func(id int64) error {
		if err := r.ParseForm(); err != nil {
			return errs.With(errs.ErrInvalidInput, errs.Details{Reason: "the form could not be read"})
		}
		host, _, err := net.SplitHostPort(r.RemoteAddr)
		if err != nil {
			host = r.RemoteAddr
		}
		return s.deps.Passkeys.RenamePasskey(r.Context(), p, id, r.PostForm.Get("name"), passkey.Client{SourceIP: host, UserAgent: r.UserAgent()})
	})
}

func (s *Site) removePasskey(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	return s.changePasskey(w, r, p, func(id int64) error {
		return s.deps.Passkeys.RevokePasskey(r.Context(), p, id)
	})
}

func (s *Site) changePasskey(w http.ResponseWriter, r *http.Request, p auth.Principal, change func(id int64) error) error {
	if s.deps.Passkeys == nil {
		return errPasskeysNotConfigured
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id <= 0 {
		return errNoSuchPasskey
	}
	if err := change(id); err != nil {
		return err
	}
	rows, err := s.passkeyRows(r, p)
	if err != nil {
		return err
	}
	return s.fragment(w, "passkeys", "passkey_list", rows)
}

func (s *Site) passkeyRows(r *http.Request, p auth.Principal) ([]passkeyRow, error) {
	if s.deps.Passkeys == nil {
		return nil, errPasskeysNotConfigured
	}
	keys, err := s.deps.Passkeys.ListPasskeys(r.Context(), p.AccountID)
	if err != nil {
		return nil, err
	}
	rows := make([]passkeyRow, 0, len(keys))
	for _, k := range keys {
		if !k.RevokedAt.IsZero() {
			continue
		}
		rows = append(rows, passkeyRow{ID: k.ID, Name: k.Name, Created: pageTimeOf(k.CreatedAt), LastUsed: pageTimeOf(k.LastUsedAt)})
	}
	if len(rows) == 1 {
		rows[0].Only = true
	}
	return rows, nil
}

func pageTimeOf(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(pageTime)
}

func (s *Site) cliSignIn(w http.ResponseWriter, r *http.Request, p auth.Principal) error {
	if s.deps.CLISignIns == nil {
		return errCLISignInsNotConfigured
	}
	request, err := s.deps.CLISignIns.Get(r.Context(), p, r.PathValue("id"))
	if err != nil {
		return err
	}
	return s.render(w, r, p, "cli_signin", view{Title: "Sign in a terminal", Data: request})
}
