package api

import (
	"bytes"
	"io"
	"net/http"
	"strconv"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/close", closeTicketHandler(deps))
		r.Post(APIPrefix+"/tickets/{id}/reopen", reopenTicketHandler(deps))
		r.Get(APIPrefix+"/boards/{key}/archive", listArchiveHandler(deps))
	})
}

type closeTicketRequest struct {
	Reason                string `json:"reason"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type reopenTicketRequest struct {
	To string `json:"to"`
}

type archivedTicketView struct {
	ID          string `json:"id"`
	Number      int64  `json:"number"`
	Title       string `json:"title"`
	Column      string `json:"column"`
	Priority    string `json:"priority"`
	CloseReason string `json:"close_reason,omitempty"`
	DoneAt      string `json:"done_at,omitempty"`
	ClosedAt    string `json:"closed_at"`
	ClosedBy    string `json:"closed_by,omitempty"`
}

type pageEnvelope struct {
	Data       any    `json:"data"`
	NextCursor string `json:"next_cursor,omitempty"`
}

func decodeOptionalBody(r *http.Request, v any) ([]byte, error) {
	raw, err := readBody(r)
	if err != nil {
		return nil, err
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return raw, nil
	}
	r.Body = io.NopCloser(bytes.NewReader(raw))
	return raw, DecodeJSON(r, v)
}

func closeTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req closeTicketRequest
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
		closing := ticket.Closing{Reason: req.Reason, ConfirmPossibleSecret: req.ConfirmPossibleSecret}
		t, err := deps.Tickets.Close(r.Context(), actor, r.PathValue("id"), closing)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}

func reopenTicketHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req reopenTicketRequest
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
		t, err := deps.Tickets.Reopen(r.Context(), actor, r.PathValue("id"), req.To)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}

func listArchiveHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		query := r.URL.Query()
		page := ticket.Page{Cursor: query.Get(ticket.FieldCursor)}
		if raw := query.Get(ticket.FieldLimit); raw != "" {
			limit, err := strconv.Atoi(raw)
			if err != nil || limit < 1 || limit > ticket.MaxPageLimit {
				WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldLimit, Reason: "must be a whole number from 1 to " + strconv.Itoa(ticket.MaxPageLimit)}))
				return
			}
			page.Limit = limit
		}
		list, err := deps.Tickets.ArchiveList(r.Context(), principal.AccountID, r.PathValue("key"), page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]archivedTicketView, 0, len(list.Tickets))
		for _, t := range list.Tickets {
			views = append(views, archivedTicketView{
				ID:          t.Ref,
				Number:      t.Number,
				Title:       t.Title,
				Column:      string(t.Column),
				Priority:    string(t.Priority),
				CloseReason: t.CloseReason,
				DoneAt:      optionalTimestamp(t.DoneAt),
				ClosedAt:    timestamp(t.ClosedAt),
				ClosedBy:    t.ClosedBy,
			})
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: views, NextCursor: list.NextCursor})
	}
}
