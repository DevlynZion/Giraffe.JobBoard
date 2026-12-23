package api

import (
	"context"
	"mime"
	"net"
	"net/http"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/session"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	HeaderAuthorization = "Authorization"
	HeaderTokenSource   = "Jobboard-Token-Source"
	HeaderCSRF          = session.CSRFHeader
	bearerScheme        = "bearer"
)

type Authenticator interface {
	Authenticate(r *http.Request) (auth.Principal, error)
}

type TokenVerifier interface {
	Authenticate(ctx context.Context, p token.Presented) (auth.Principal, error)
}

type SessionVerifier interface {
	Authenticate(ctx context.Context, p session.Presented) (auth.Principal, error)
}

type credentialAuthenticator struct {
	tokens   TokenVerifier
	sessions SessionVerifier
}

func NewTokenAuthenticator(v TokenVerifier) Authenticator {
	return NewAuthenticator(v, nil)
}

func NewAuthenticator(tokens TokenVerifier, sessions SessionVerifier) Authenticator {
	return credentialAuthenticator{tokens: tokens, sessions: sessions}
}

var (
	errTokenRequired = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "an API token is required: send Authorization: Bearer jbt_..."})
	errCSRF          = errs.With(errs.ErrForbidden, errs.Details{Field: HeaderCSRF, Reason: "a request signed in with the web session cookie needs its CSRF token in the X-CSRF-Token header or the csrf_token form field"})
)

func (a credentialAuthenticator) Authenticate(r *http.Request) (auth.Principal, error) {
	header := strings.TrimSpace(r.Header.Get(HeaderAuthorization))
	if header != "" && a.tokens != nil {
		return a.tokens.Authenticate(r.Context(), token.Presented{
			Token:         bearerToken(header),
			Source:        token.ParseSource(r.Header.Get(HeaderTokenSource)),
			ClientVersion: r.Header.Get(HeaderClientVersion),
			SourceIP:      remoteHost(r.RemoteAddr),
		})
	}
	if header == "" && a.sessions != nil {
		if value, ok := session.FromRequest(r); ok {
			return a.sessionPrincipal(r, value)
		}
	}
	return auth.Principal{}, errTokenRequired
}

func (a credentialAuthenticator) sessionPrincipal(r *http.Request, value string) (auth.Principal, error) {
	p, err := a.sessions.Authenticate(r.Context(), session.Presented{Value: value, SourceIP: remoteHost(r.RemoteAddr)})
	if err != nil {
		return auth.Principal{}, err
	}
	if !csrfExempt(r.Method) && !session.ValidCSRF(value, presentedCSRF(r)) {
		return auth.Principal{}, errCSRF
	}
	return p, nil
}

func csrfExempt(method string) bool {
	return method == http.MethodGet || method == http.MethodHead
}

func presentedCSRF(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get(HeaderCSRF)); v != "" {
		return v
	}
	mediaType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if mediaType != "application/x-www-form-urlencoded" {
		return ""
	}
	if err := r.ParseForm(); err != nil {
		return ""
	}
	return r.PostForm.Get(session.CSRFField)
}

func presentsCredential(r *http.Request) bool {
	_, cookie := session.FromRequest(r)
	return cookie || strings.TrimSpace(r.Header.Get(HeaderAuthorization)) != ""
}

func bearerToken(header string) string {
	scheme, rest, ok := strings.Cut(header, " ")
	if !ok || !strings.EqualFold(scheme, bearerScheme) {
		return ""
	}
	return strings.TrimSpace(rest)
}

func remoteHost(addr string) string {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

func fromLoopback(r *http.Request) bool {
	ip := net.ParseIP(remoteHost(r.RemoteAddr))
	return ip != nil && ip.IsLoopback()
}

func (h *Handler) authenticate(r *http.Request) (*http.Request, error) {
	if h.authn == nil {
		return nil, errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "this instance has no authenticator"})
	}
	p, err := h.authn.Authenticate(r)
	if err != nil {
		return nil, err
	}
	if p.AccountID == 0 {
		return nil, errs.ErrIdentityNotResolved
	}
	return r.WithContext(auth.WithPrincipal(r.Context(), p)), nil
}

func (h *Handler) authenticateAndLimit(r *http.Request) (*http.Request, error) {
	var lockout error
	if h.limit != nil {
		lockout = h.limit.CheckSource(remoteHost(r.RemoteAddr))
	}
	authed, err := h.authenticate(r)
	if err != nil {
		if lockout != nil && contract.CodeOf(err) != contract.Internal {
			return nil, lockout
		}
		return nil, err
	}
	if h.limit != nil {
		p, _ := PrincipalFrom(authed)
		if err := h.limit.Allow(p.AccountID); err != nil {
			return nil, err
		}
	}
	return authed, nil
}

func PrincipalFrom(r *http.Request) (auth.Principal, bool) {
	return auth.PrincipalFrom(r.Context())
}
