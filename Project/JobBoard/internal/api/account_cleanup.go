package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/account"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	cleanUpPath        = APIPrefix + "/accounts/cleanup"
	cleanUpPreviewPath = APIPrefix + "/accounts/cleanup-preview"
)

var errIdleAgentsNotConfigured = errors.New("api: the clean-up of unused agents is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(cleanUpPreviewPath, cleanUpPreviewHandler(deps))
		r.Post(cleanUpPath, cleanUpHandler(deps))
	})
}

type unusedAgentView struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	CreatedAt    string `json:"created_at"`
	LastActiveAt string `json:"last_active_at,omitempty"`
}

type cleanUpPreviewView struct {
	Accounts []unusedAgentView `json:"accounts"`
	Reason   string            `json:"reason"`
	More     bool              `json:"more"`
}

type cleanUpRequest struct {
	AccountIDs []int64 `json:"account_ids"`
}

func cleanUpCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.IdleAgents == nil {
		WriteError(w, r, errIdleAgentsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func viewCleanUpPreview(p account.IdlePreview) cleanUpPreviewView {
	view := cleanUpPreviewView{Accounts: make([]unusedAgentView, 0, len(p.Accounts)), Reason: p.Reason, More: p.More}
	for _, a := range p.Accounts {
		view.Accounts = append(view.Accounts, unusedAgentView{
			ID:           a.ID,
			Name:         a.Name,
			CreatedAt:    formatTime(a.CreatedAt),
			LastActiveAt: optionalTimestamp(a.LastActiveAt),
		})
	}
	return view
}

func cleanUpPreviewHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := cleanUpCaller(w, r, deps)
		if !ok {
			return
		}
		preview, err := deps.IdleAgents.Preview(r.Context(), principal)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewCleanUpPreview(preview))
	}
}

func cleanUpHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := cleanUpCaller(w, r, deps)
		if !ok {
			return
		}
		var req cleanUpRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		result, err := deps.IdleAgents.CleanUp(r.Context(), boardActor(r, principal, raw), req.AccountIDs)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, result, principal.Name)
	}
}
