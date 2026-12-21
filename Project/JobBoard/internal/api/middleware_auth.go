package api

import (
	"context"
	"net"
	"net/http"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	HeaderAuthorization = "Authorization"
	HeaderTokenSource   = "Jobboard-Token-Source"
	bearerScheme        = "bearer"
)

type Authenticator interface {
	Authenticate(r *http.Request) (auth.Principal, error)
}

type TokenVerifier interface {
	Authenticate(ctx context.Context, p token.Presented) (auth.Principal, error)
}

type tokenAuthenticator struct {
	verifier TokenVerifier
}

func NewTokenAuthenticator(v TokenVerifier) Authenticator {
	return tokenAuthenticator{verifier: v}
}

var errTokenRequired = errs.With(errs.ErrIdentityNotResolved, errs.Details{Reason: "an API token is required: send Authorization: Bearer jbt_..."})

func (a tokenAuthenticator) Authenticate(r *http.Request) (auth.Principal, error) {
	header := strings.TrimSpace(r.Header.Get(HeaderAuthorization))
	if header == "" {
		return auth.Principal{}, errTokenRequired
	}
	return a.verifier.Authenticate(r.Context(), token.Presented{
		Token:         bearerToken(header),
		Source:        token.ParseSource(r.Header.Get(HeaderTokenSource)),
		ClientVersion: r.Header.Get(HeaderClientVersion),
		SourceIP:      remoteHost(r.RemoteAddr),
	})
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
