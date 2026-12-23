package api

import (
	"errors"
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/claim"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errClaimsNotConfigured = errors.New("api: the claim service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/claim", claimTicketHandler(deps))
		r.Post(APIPrefix+"/tickets/{id}/release", releaseTicketHandler(deps))
	})
}

type claimTicketRequest struct {
	Branch           string `json:"branch"`
	ProcessID        int64  `json:"process_id"`
	ProcessStartedAt string `json:"process_started_at"`
}

type releaseTicketRequest struct {
	To string `json:"to"`
}

type claimedView struct {
	Ticket              ticketView `json:"ticket"`
	SessionID           string     `json:"session_id,omitempty"`
	HeartbeatIntervalMS int64      `json:"heartbeat_interval_ms,omitempty"`
	Note                string     `json:"note,omitempty"`
	Warnings            []string   `json:"warnings"`
}

func viewClaimed(c claim.Claimed) claimedView {
	return claimedView{
		Ticket:              viewTicket(c.Ticket),
		SessionID:           c.SessionID,
		HeartbeatIntervalMS: c.HeartbeatInterval.Milliseconds(),
		Note:                c.Note,
		Warnings:            append([]string{}, c.Warnings...),
	}
}

func claimCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Claims == nil {
		WriteError(w, r, errClaimsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func (req claimTicketRequest) options() (claim.Options, error) {
	opts := claim.Options{Branch: req.Branch, ProcessID: req.ProcessID}
	if req.ProcessStartedAt == "" {
		return opts, nil
	}
	started, err := time.Parse(time.RFC3339Nano, req.ProcessStartedAt)
	if err != nil {
		return claim.Options{}, errs.With(errs.ErrInvalidInput, errs.Details{Field: claim.FieldProcessStartedAt, Reason: "must be an RFC 3339 date and time"})
	}
	opts.ProcessStartedAt = started
	return opts, nil
}

func claimTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := claimCaller(w, r, deps)
		if !ok {
			return
		}
		var req claimTicketRequest
		raw, err := decodeOptionalBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		opts, err := req.options()
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		c, err := deps.Claims.Claim(r.Context(), actor, r.PathValue("id"), opts)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewClaimed(c), principal.Name)
	}
}

func releaseTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := claimCaller(w, r, deps)
		if !ok {
			return
		}
		var req releaseTicketRequest
		raw, err := decodeOptionalBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
		}
		t, err := deps.Claims.Release(r.Context(), actor, r.PathValue("id"), req.To)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}
