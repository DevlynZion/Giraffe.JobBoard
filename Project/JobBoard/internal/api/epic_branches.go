package api

import (
	"encoding/json"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/epic"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Put(APIPrefix+"/epics/{id}/branch", setEpicBranchHandler(deps))
		r.Post(APIPrefix+"/tickets/{id}/merge-override", overrideMergeHandler(deps))
	})
}

type setEpicBranchRequest struct {
	Branch     json.RawMessage `json:"branch"`
	BaseBranch *string         `json:"base_branch"`
}

type overrideMergeRequest struct {
	To     string `json:"to"`
	Reason string `json:"reason"`
}

type epicMergeTicketView struct {
	ID         string `json:"id"`
	State      string `json:"state"`
	WaitingFor int64  `json:"waiting_for"`
}

func viewEpicMergeTicket(m *epic.MergeTicket) *epicMergeTicketView {
	if m == nil {
		return nil
	}
	return &epicMergeTicketView{ID: m.Ref, State: string(m.State), WaitingFor: m.WaitingFor}
}

func setEpicBranchHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		var req setEpicBranchRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		var branch *string
		if err := json.Unmarshal(req.Branch, &branch); err != nil {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: epic.FieldBranch, Reason: "must be a branch name, or null to remove the epic's branch"}))
			return
		}
		e, err := deps.Epics.SetBranch(r.Context(), epicActor(r, principal, raw), r.PathValue("id"), branch, req.BaseBranch)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewEpic(e), principal.Name)
	}
}

func overrideMergeHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := epicCaller(w, r, deps)
		if !ok {
			return
		}
		var req overrideMergeRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		actor := epic.AdminActor{Actor: epicActor(r, principal, raw), StepUpID: StepUpID(r)}
		t, err := deps.Epics.OverrideMerge(r.Context(), actor, r.PathValue("id"), req.To, req.Reason)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}
