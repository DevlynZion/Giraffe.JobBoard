package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
)

const HeaderStepUp = stepup.Header

var errStepUpsNotConfigured = errors.New("api: step-up confirmation is not configured")

func init() {
	Register(func(r *Router) {
		r.LongPoll(http.MethodGet, APIPrefix+"/step-ups/{id}", stepUpHandler(r.Deps()))
	})
}

type stepUpView struct {
	ID          string          `json:"id"`
	Action      string          `json:"action"`
	Params      json.RawMessage `json:"params"`
	Description string          `json:"description"`
	Status      string          `json:"status"`
	CreatedAt   string          `json:"created_at"`
	ExpiresAt   string          `json:"expires_at"`
	DecidedAt   string          `json:"decided_at,omitempty"`
	URL         string          `json:"url"`
}

func StepUpID(r *http.Request) string {
	return strings.TrimSpace(r.Header.Get(HeaderStepUp))
}

func stepUpHandler(deps Deps) http.HandlerFunc {
	wait := deps.StepUpWait
	if wait <= 0 || wait > stepup.MaxWait {
		wait = stepup.MaxWait
	}
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.StepUps == nil {
			WriteError(w, r, errStepUpsNotConfigured)
			return
		}
		current, err := deps.StepUps.Wait(r.Context(), principal.AccountID, r.PathValue("id"), wait)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewStepUp(current))
	}
}

func viewStepUp(s stepup.StepUp) stepUpView {
	v := stepUpView{
		ID:          s.ID,
		Action:      s.Action,
		Params:      s.Params,
		Description: s.Description,
		Status:      string(s.Status),
		CreatedAt:   s.CreatedAt.UTC().Format(time.RFC3339Nano),
		ExpiresAt:   s.ExpiresAt.UTC().Format(time.RFC3339Nano),
		URL:         s.URL,
	}
	if !s.DecidedAt.IsZero() {
		v.DecidedAt = s.DecidedAt.UTC().Format(time.RFC3339Nano)
	}
	return v
}
