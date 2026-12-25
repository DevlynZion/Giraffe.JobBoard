package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/stepup"
)

const (
	HeaderStepUp = stepup.Header

	stepUpsPath = APIPrefix + "/step-ups"
)

var (
	errStepUpsNotConfigured = errors.New("api: step-up confirmation is not configured")
	errStepUpNeedsSession   = errs.With(errs.ErrForbidden, errs.Details{Field: "web_session", Reason: "a step-up is decided in a signed-in web session, not with an API token"})
)

func init() {
	Register(func(r *Router) {
		stepUps := r.Deps().StepUps
		r.LongPoll(http.MethodGet, stepUpsPath+"/{id}", stepUpHandler(r.Deps()))
		r.Post(stepUpsPath+"/{id}/approve", decideStepUpHandler(stepUps, stepUps.Approve))
		r.Post(stepUpsPath+"/{id}/reject", decideStepUpHandler(stepUps, stepUps.Reject))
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

func decideStepUpHandler(stepUps *stepup.Service, decide func(ctx context.Context, publicID string, webSessionID int64) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if stepUps == nil {
			WriteError(w, r, errStepUpsNotConfigured)
			return
		}
		if principal.SessionID == 0 {
			WriteError(w, r, errStepUpNeedsSession)
			return
		}
		id := r.PathValue("id")
		if _, err := stepUps.Get(r.Context(), principal.AccountID, id); err != nil {
			WriteError(w, r, err)
			return
		}
		if err := decide(r.Context(), id, principal.SessionID); err != nil {
			WriteError(w, r, err)
			return
		}
		decided, err := stepUps.Get(r.Context(), principal.AccountID, id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewStepUp(decided), principal.Name)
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
