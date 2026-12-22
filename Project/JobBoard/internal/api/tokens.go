package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth/token"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

const (
	whoAmIPath        = APIPrefix + "/whoami"
	tokensPath        = APIPrefix + "/tokens"
	accountTokensPath = APIPrefix + "/accounts/{name}/tokens"
)

var errTokensNotConfigured = errors.New("api: the token service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(whoAmIPath, whoAmIHandler(deps))
		r.Get(tokensPath, listTokensHandler(deps))
		r.Post(tokensPath, createTokenHandler(deps))
		r.Delete(tokensPath+"/{id}", revokeTokenHandler(deps))
		r.Get(accountTokensPath, listAccountTokensHandler(deps))
		r.Delete(accountTokensPath+"/{id}", revokeAccountTokenHandler(deps))
	})
}

type whoAmIView struct {
	Account     string   `json:"account"`
	Kind        string   `json:"kind"`
	Boards      []string `json:"boards"`
	WorktreeUID string   `json:"worktree_uid,omitempty"`
	TokenID     int64    `json:"token_id,omitempty"`
}

type createTokenRequest struct {
	Label     string `json:"label"`
	ExpiresAt string `json:"expires_at"`
}

type tokenView struct {
	ID         int64  `json:"id"`
	Label      string `json:"label,omitempty"`
	Hint       string `json:"hint"`
	CreatedAt  string `json:"created_at"`
	LastUsedAt string `json:"last_used_at,omitempty"`
	ExpiresAt  string `json:"expires_at,omitempty"`
}

type newTokenView struct {
	tokenView
	Token string `json:"token,omitempty"`
}

type revokedTokenView struct {
	ID int64 `json:"id"`
}

func viewToken(t account.Token) tokenView {
	return tokenView{
		ID:         t.ID,
		Label:      t.Label,
		Hint:       t.Hint,
		CreatedAt:  formatTime(t.CreatedAt),
		LastUsedAt: optionalTimestamp(t.LastUsedAt),
		ExpiresAt:  optionalTimestamp(t.ExpiresAt),
	}
}

func viewTokens(list []account.Token) []tokenView {
	views := make([]tokenView, 0, len(list))
	for _, t := range list {
		views = append(views, viewToken(t))
	}
	return views
}

func tokensCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.AccountTokens == nil {
		WriteError(w, r, errTokensNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func tokenActor(r *http.Request, p auth.Principal) account.TokenActor {
	return account.TokenActor{
		Principal: p,
		Meta:      write.Meta{Interface: write.InterfaceAPI},
		StepUpID:  StepUpID(r),
		SourceIP:  remoteHost(r.RemoteAddr),
	}
}

func tokenWriter(r *http.Request, p auth.Principal, body []byte) account.TokenActor {
	a := tokenActor(r, p)
	a.Meta.RequestKey = IdempotencyKey(r)
	a.Meta.RequestHash = write.RequestHash(r.Method, r.URL.Path, body)
	return a
}

func whoAmIHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := tokensCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := deps.AccountTokens.WhoAmI(r.Context(), principal)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, whoAmIView{
			Account:     id.Account,
			Kind:        string(id.Kind),
			Boards:      id.Boards,
			WorktreeUID: id.WorktreeUID,
			TokenID:     id.TokenID,
		})
	}
}

func listTokensHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := tokensCaller(w, r, deps)
		if !ok {
			return
		}
		list, err := deps.AccountTokens.ListOwn(r.Context(), principal)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewTokens(list))
	}
}

func listAccountTokensHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := tokensCaller(w, r, deps)
		if !ok {
			return
		}
		list, err := deps.AccountTokens.ListOf(r.Context(), tokenActor(r, principal), r.PathValue("name"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewTokens(list))
	}
}

func createTokenHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := tokensCaller(w, r, deps)
		if !ok {
			return
		}
		var req createTokenRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		var expiry *time.Time
		if req.ExpiresAt != "" {
			at, err := time.Parse(time.RFC3339Nano, req.ExpiresAt)
			if err != nil {
				WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: "expires_at", Reason: "must be an RFC 3339 time, such as 2027-01-31T00:00:00Z"}))
				return
			}
			expiry = &at
		}
		created, err := deps.AccountTokens.Create(r.Context(), tokenWriter(r, principal, raw), req.Label, expiry)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, newTokenView{tokenView: viewToken(created.Token), Token: created.Plain}, principal.Name)
	}
}

func revokeTokenHandler(deps Deps) http.HandlerFunc {
	return revokeHandler(deps, func(r *http.Request, a account.TokenActor, id int64) error {
		return deps.AccountTokens.RevokeOwn(r.Context(), a, id)
	})
}

func revokeAccountTokenHandler(deps Deps) http.HandlerFunc {
	return revokeHandler(deps, func(r *http.Request, a account.TokenActor, id int64) error {
		return deps.AccountTokens.RevokeOf(r.Context(), a, r.PathValue("name"), id)
	})
}

func revokeHandler(deps Deps, revoke func(*http.Request, account.TokenActor, int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := tokensCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			WriteError(w, r, token.ErrNoToken)
			return
		}
		raw, err := readBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if err := revoke(r, tokenWriter(r, principal, raw), id); err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, revokedTokenView{ID: id}, principal.Name)
	}
}
