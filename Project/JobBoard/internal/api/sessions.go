package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	sessionActive = "active"
	sessionEnded  = "ended"
)

var errAgentSessionsNotConfigured = errors.New("api: the agent session service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(APIPrefix+"/sessions/{public_id}", agentSessionHandler(deps))
		r.Post(APIPrefix+"/sessions/{public_id}/heartbeat", heartbeatHandler(deps))
		r.Post(APIPrefix+"/sessions/{public_id}/end", endAgentSessionHandler(deps))
	})
}

type endAgentSessionRequest struct {
	Reason string `json:"reason"`
}

type agentSessionView struct {
	SessionID  string `json:"session_id"`
	Ticket     string `json:"ticket"`
	Kind       string `json:"kind"`
	State      string `json:"state"`
	LastSeenAt string `json:"last_seen_at,omitempty"`
	EndedAt    string `json:"ended_at,omitempty"`
	EndReason  string `json:"end_reason,omitempty"`
}

type heartbeatView struct {
	IntervalMS     int64 `json:"interval_ms"`
	StaleTimeoutMS int64 `json:"stale_timeout_ms"`
}

func viewAgentSession(s claim.Session) agentSessionView {
	state := sessionEnded
	if s.Active() {
		state = sessionActive
	}
	return agentSessionView{
		SessionID:  s.ID,
		Ticket:     s.Ticket,
		Kind:       s.Kind,
		State:      state,
		LastSeenAt: optionalTimestamp(s.LastSeenAt),
		EndedAt:    optionalTimestamp(s.EndedAt),
		EndReason:  s.EndReason,
	}
}

func agentSessionCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.AgentSessions == nil {
		WriteError(w, r, errAgentSessionsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func agentSessionHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := agentSessionCaller(w, r, deps)
		if !ok {
			return
		}
		s, err := deps.AgentSessions.State(r.Context(), principal, r.PathValue("public_id"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewAgentSession(s))
	}
}

func heartbeatHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := agentSessionCaller(w, r, deps)
		if !ok {
			return
		}
		h, err := deps.AgentSessions.Heartbeat(r.Context(), principal, r.PathValue("public_id"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, heartbeatView{IntervalMS: h.Interval.Milliseconds(), StaleTimeoutMS: h.StaleTimeout.Milliseconds()}, principal.Name)
	}
}

func endAgentSessionHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := agentSessionCaller(w, r, deps)
		if !ok {
			return
		}
		var req endAgentSessionRequest
		if err := DecodeJSON(r, &req); err != nil {
			WriteError(w, r, err)
			return
		}
		s, err := deps.AgentSessions.End(r.Context(), principal, r.PathValue("public_id"), req.Reason)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewAgentSession(s), principal.Name)
	}
}
