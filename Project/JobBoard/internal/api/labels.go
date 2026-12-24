package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/labels", addLabelHandler(deps))
		r.Delete(APIPrefix+"/tickets/{id}/labels/{name...}", removeLabelHandler(deps))
		r.Get(APIPrefix+"/boards/{key}/labels", listLabelsHandler(deps))
	})
}

type addLabelRequest struct {
	Name                  string `json:"name"`
	ConfirmPossibleSecret bool   `json:"confirm_possible_secret"`
}

type labelView struct {
	Name string `json:"name"`
}

func addLabelHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req addLabelRequest
		raw, err := decodeBody(r, &req)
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
		label := ticket.LabelName{Name: req.Name, ConfirmPossibleSecret: req.ConfirmPossibleSecret}
		t, err := deps.Tickets.AddLabel(r.Context(), actor, r.PathValue("id"), label)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}

func removeLabelHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		actor := ticket.Actor{
			Principal: principal,
			Meta: write.Meta{
				Interface:   write.InterfaceAPI,
				RequestKey:  IdempotencyKey(r),
				RequestHash: write.RequestHash(r.Method, r.URL.Path, nil),
			},
		}
		t, err := deps.Tickets.RemoveLabel(r.Context(), actor, r.PathValue("id"), r.PathValue("name"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}

func listLabelsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		names, err := deps.Tickets.ListLabels(r.Context(), principal.AccountID, r.PathValue("key"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		labels := make([]labelView, 0, len(names))
		for _, name := range names {
			labels = append(labels, labelView{Name: name})
		}
		WriteData(w, http.StatusOK, labels)
	}
}
