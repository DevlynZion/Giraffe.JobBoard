package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errEpicsNotConfigured = errors.New("api: the epic service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/boards/{key}/epics", createEpicHandler(deps))
		r.Get(APIPrefix+"/boards/{key}/epics", listEpicsHandler(deps))
		r.Get(APIPrefix+"/epics/{id}", showEpicHandler(deps))
		r.Patch(APIPrefix+"/epics/{id}", editEpicHandler(deps))
		r.Delete(APIPrefix+"/epics/{id}", deleteEpicHandler(deps))
		r.Post(APIPrefix+"/epics/{id}/close", closeEpicHandler(deps))
		r.Post(APIPrefix+"/epics/{id}/reopen", reopenEpicHandler(deps))
		r.Put(APIPrefix+"/tickets/{id}/epic", setTicketEpicHandler(deps))
	})
}

type createEpicRequest struct {
	Title                 string `json:"title"`
	Description           string `json:"description"`
	Colour                string `json:"colour"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type editEpicRequest struct {
	Revision              int64   `json:"revision"`
	Title                 *string `json:"title"`
	Description           *string `json:"description"`
	Colour                *string `json:"colour"`
	ConfirmPossibleSecret bool    `json:"confirm_possible_secret"`
}

type closeEpicRequest struct {
	ConfirmOpenTickets bool `json:"confirm_open_tickets"`
}

type setTicketEpicRequest struct {
	Epic json.RawMessage `json:"epic"`
}

type epicColumnsView struct {
	Backlog    int64 `json:"backlog"`
	Ready      int64 `json:"ready"`
	InProgress int64 `json:"in_progress"`
	Review     int64 `json:"review"`
	Done       int64 `json:"done"`
}

type epicProgressView struct {
	Columns  epicColumnsView `json:"columns"`
	Closed   int64           `json:"closed"`
	Finished int64           `json:"finished"`
	Total    int64           `json:"total"`
	Percent  *int64          `json:"percent,omitempty"`
	Blocked  int64           `json:"blocked"`
	Flagged  int64           `json:"flagged"`
}

type epicSummaryView struct {
	ID          string               `json:"id"`
	Board       string               `json:"board"`
	Number      int64                `json:"number"`
	Title       string               `json:"title"`
	Colour      string               `json:"colour"`
	State       string               `json:"state"`
	Branch      string               `json:"branch,omitempty"`
	BaseBranch  string               `json:"base_branch"`
	MergeTicket *epicMergeTicketView `json:"merge_ticket,omitempty"`
	Progress    epicProgressView     `json:"progress"`
	Revision    int64                `json:"revision"`
	CreatedAt   string               `json:"created_at"`
	CreatedBy   string               `json:"created_by,omitempty"`
	UpdatedAt   string               `json:"updated_at"`
	UpdatedBy   string               `json:"updated_by,omitempty"`
	ClosedAt    string               `json:"closed_at,omitempty"`
	ClosedBy    string               `json:"closed_by,omitempty"`
}

type epicView struct {
	epicSummaryView
	Description string `json:"description"`
}

func viewEpicSummary(e epic.Summary) epicSummaryView {
	p := e.Progress
	v := epicSummaryView{
		ID:          e.Ref,
		Board:       e.BoardKey,
		Number:      e.Number,
		Title:       e.Title,
		Colour:      e.Colour,
		State:       string(e.State),
		Branch:      e.Branch,
		BaseBranch:  e.BaseBranch,
		MergeTicket: viewEpicMergeTicket(e.MergeTicket),
		Progress: epicProgressView{
			Columns:  epicColumnsView{Backlog: p.Backlog, Ready: p.Ready, InProgress: p.InProgress, Review: p.Review, Done: p.Done},
			Closed:   p.Closed,
			Finished: p.Finished(),
			Total:    p.Total,
			Blocked:  p.Blocked,
			Flagged:  p.Flagged,
		},
		Revision:  e.Revision,
		CreatedAt: timestamp(e.CreatedAt),
		CreatedBy: e.CreatedBy,
		UpdatedAt: timestamp(e.UpdatedAt),
		UpdatedBy: e.UpdatedBy,
		ClosedAt:  optionalTimestamp(e.ClosedAt),
		ClosedBy:  e.ClosedBy,
	}
	if percent, ok := p.Percent(); ok {
		v.Progress.Percent = &percent
	}
	return v
}

func viewEpic(e epic.Epic) epicView {
	return epicView{epicSummaryView: viewEpicSummary(e.Summary), Description: e.Description}
}

func epicCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Epics == nil {
		WriteError(w, r, errEpicsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func epicActor(r *http.Request, principal auth.Principal, raw []byte) ticket.Actor {
	return ticket.Actor{
		Principal: principal,
		Meta: write.Meta{
			Interface:   write.InterfaceAPI,
			RequestKey:  IdempotencyKey(r),
			RequestHash: write.RequestHash(r.Method, r.URL.Path, raw),
		},
	}
}

func createEpicHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		var req createEpicRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		e, err := deps.Epics.Create(r.Context(), epicActor(r, principal, raw), r.PathValue("key"), epic.Fields(req))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, viewEpic(e), principal.Name)
	}
}

func listEpicsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		list, err := deps.Epics.List(r.Context(), principal.AccountID, r.PathValue("key"), page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]epicSummaryView, 0, len(list.Epics))
		for _, e := range list.Epics {
			views = append(views, viewEpicSummary(e))
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: views, NextCursor: list.NextCursor})
	}
}

func showEpicHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		e, err := deps.Epics.Show(r.Context(), principal.AccountID, r.PathValue("id"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewEpic(e))
	}
}

func editEpicHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		var req editEpicRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		patch := epic.Patch{Title: req.Title, Description: req.Description, Colour: req.Colour, ConfirmPossibleSecret: req.ConfirmPossibleSecret}
		e, err := deps.Epics.Edit(r.Context(), epicActor(r, principal, raw), r.PathValue("id"), patch, req.Revision)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewEpic(e), principal.Name)
	}
}

func closeEpicHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		var req closeEpicRequest
		raw, err := decodeOptionalBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		e, err := deps.Epics.Close(r.Context(), epicActor(r, principal, raw), r.PathValue("id"), req.ConfirmOpenTickets)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewEpic(e), principal.Name)
	}
}

func reopenEpicHandler(deps Deps) http.HandlerFunc {
	return bodylessEpicHandler(deps, func(ctx context.Context, a ticket.Actor, id string) (epic.Epic, error) {
		return deps.Epics.Reopen(ctx, a, id)
	})
}

func deleteEpicHandler(deps Deps) http.HandlerFunc {
	return bodylessEpicHandler(deps, func(ctx context.Context, a ticket.Actor, id string) (epic.Epic, error) {
		return deps.Epics.Delete(ctx, a, id)
	})
}

func bodylessEpicHandler(deps Deps, change func(context.Context, ticket.Actor, string) (epic.Epic, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		e, err := change(r.Context(), epicActor(r, principal, nil), r.PathValue("id"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewEpic(e), principal.Name)
	}
}

func setTicketEpicHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		var req setTicketEpicRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		var id *string
		if err := json.Unmarshal(req.Epic, &id); err != nil {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: epic.FieldEpic, Reason: "must be an epic ID, or null to take the ticket out of its epic"}))
			return
		}
		if id == nil {
			id = new(string)
		}
		t, err := deps.Epics.SetTicketEpic(r.Context(), epicActor(r, principal, raw), r.PathValue("id"), *id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}
