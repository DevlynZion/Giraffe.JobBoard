package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/redact"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errRedactionsNotConfigured = errors.New("api: the redaction service is not configured")

func init() {
	Register(func(r *Router) {
		r.Post(APIPrefix+"/redactions", redactHandler(r.Deps()))
	})
}

type redactRequest struct {
	Type    string `json:"type"`
	ID      int64  `json:"id"`
	Ticket  string `json:"ticket"`
	Epic    string `json:"epic"`
	Version string `json:"version"`
	Reason  string `json:"reason"`
}

type redactionView struct {
	Type       string  `json:"type"`
	ID         int64   `json:"id,omitempty"`
	Ticket     string  `json:"ticket,omitempty"`
	Epic       string  `json:"epic,omitempty"`
	Tombstone  string  `json:"tombstone"`
	Reason     string  `json:"reason"`
	RedactedBy string  `json:"redacted_by"`
	RedactedAt string  `json:"redacted_at"`
	Activity   []int64 `json:"activity"`
}

func redactHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Redactions == nil {
			WriteError(w, r, errRedactionsNotConfigured)
			return
		}
		var req redactRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := redact.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
			},
			StepUpID: StepUpID(r),
		}
		target := redact.Target{Kind: redact.Kind(req.Type), ID: req.ID, Ticket: req.Ticket, Epic: req.Epic, Version: req.Version}
		done, err := deps.Redactions.Redact(r.Context(), actor, target, req.Reason)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, redactionView{
			Type:       string(done.Kind),
			ID:         done.ID,
			Ticket:     done.Ticket,
			Epic:       done.Epic,
			Tombstone:  done.Tombstone,
			Reason:     done.Reason,
			RedactedBy: done.RedactedBy,
			RedactedAt: timestamp(done.RedactedAt),
			Activity:   done.Entries,
		}, principal.Name)
	}
}
