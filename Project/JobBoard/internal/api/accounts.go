package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
)

const accountsPath = APIPrefix + "/accounts"

var errAccountsNotConfigured = errors.New("api: the account administration is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(accountsPath, listAccountsHandler(deps))
		r.Post(accountsPath+"/{name}/disable", disableAccountHandler(deps))
		r.Post(accountsPath+"/{name}/enable", enableAccountHandler(deps))
	})
}

type accountView struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	DisplayName    string `json:"display_name,omitempty"`
	Kind           string `json:"kind"`
	State          string `json:"state"`
	CreatedAt      string `json:"created_at"`
	LastActiveAt   string `json:"last_active_at,omitempty"`
	DisabledAt     string `json:"disabled_at,omitempty"`
	DisabledBy     string `json:"disabled_by,omitempty"`
	DisabledReason string `json:"disabled_reason,omitempty"`
}

type disableAccountRequest struct {
	Reason string `json:"reason"`
}

func viewAccount(a account.Listed) accountView {
	return accountView{
		ID:             a.ID,
		Name:           a.Name,
		DisplayName:    a.DisplayName,
		Kind:           string(a.Kind),
		State:          string(a.State),
		CreatedAt:      formatTime(a.CreatedAt),
		LastActiveAt:   optionalTimestamp(a.LastActiveAt),
		DisabledAt:     optionalTimestamp(a.DisabledAt),
		DisabledBy:     a.DisabledByName,
		DisabledReason: a.DisabledReason,
	}
}

func accountsCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Accounts == nil {
		WriteError(w, r, errAccountsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func listAccountsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := accountsCaller(w, r, deps)
		if !ok {
			return
		}
		includeDisabled := false
		if raw := r.URL.Query().Get("include_disabled"); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: "include_disabled", Reason: "must be true or false"}))
				return
			}
			includeDisabled = v
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		list, err := deps.Accounts.List(r.Context(), principal, includeDisabled, page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]accountView, 0, len(list.Accounts))
		for _, a := range list.Accounts {
			views = append(views, viewAccount(a))
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: views, NextCursor: list.NextCursor})
	}
}

func disableAccountHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req disableAccountRequest
		changeAccount(w, r, deps, &req, func(ctx context.Context, a stepup.Actor, name string) (account.Listed, error) {
			return deps.Accounts.Disable(ctx, a, name, req.Reason)
		})
	}
}

func enableAccountHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		changeAccount(w, r, deps, nil, func(ctx context.Context, a stepup.Actor, name string) (account.Listed, error) {
			return deps.Accounts.Enable(ctx, a, name)
		})
	}
}

func changeAccount(w http.ResponseWriter, r *http.Request, deps Deps, req any, change func(context.Context, stepup.Actor, string) (account.Listed, error)) {
	principal, ok := accountsCaller(w, r, deps)
	if !ok {
		return
	}
	var raw []byte
	var err error
	if req == nil {
		raw, err = readBody(r)
	} else {
		raw, err = decodeBody(r, req)
	}
	if err != nil {
		WriteError(w, r, err)
		return
	}
	changed, err := change(r.Context(), boardActor(r, principal, raw), r.PathValue("name"))
	if err != nil {
		WriteError(w, r, err)
		return
	}
	WriteActed(w, http.StatusOK, viewAccount(changed), principal.Name)
}
