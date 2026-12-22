package api

import (
	"net/http"
	"strconv"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errSubtaskPatch = errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldSubtask, Reason: "must change exactly one of text, done or position"})

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/subtasks", addSubtaskHandler(deps))
		r.Patch(APIPrefix+"/subtasks/{sid}", editSubtaskHandler(deps))
		r.Delete(APIPrefix+"/subtasks/{sid}", removeSubtaskHandler(deps))
	})
}

type addSubtaskRequest struct {
	Text                  string                  `json:"text"`
	Position              *subtaskPositionRequest `json:"position"`
	ConfirmPossibleSecret bool                    `json:"confirm_possible_secret"`
}

type editSubtaskRequest struct {
	Text                  *string                 `json:"text"`
	Done                  *bool                   `json:"done"`
	Position              *subtaskPositionRequest `json:"position"`
	ConfirmPossibleSecret bool                    `json:"confirm_possible_secret"`
}

type subtaskPositionRequest struct {
	Before int64 `json:"before"`
	After  int64 `json:"after"`
	Top    bool  `json:"top"`
	Bottom bool  `json:"bottom"`
}

type subtaskView struct {
	ID       int64  `json:"id"`
	Text     string `json:"text"`
	Done     bool   `json:"done"`
	Position string `json:"position"`
}

func viewSubtasks(items []ticket.Subtask) []subtaskView {
	out := make([]subtaskView, 0, len(items))
	for _, s := range items {
		out = append(out, subtaskView(s))
	}
	return out
}

func subtaskID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("sid"), 10, 64)
	if err != nil || id < 1 {
		return 0, errs.With(errs.ErrInvalidInput, errs.Details{Field: ticket.FieldSubtask, Reason: "a subtask ID is a positive whole number"})
	}
	return id, nil
}

func addSubtaskHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req addSubtaskRequest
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
		text := ticket.SubtaskText{Text: req.Text, ConfirmPossibleSecret: req.ConfirmPossibleSecret}
		s, err := deps.Tickets.AddSubtask(r.Context(), actor, r.PathValue("id"), text, (*ticket.SubtaskPosition)(req.Position))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, subtaskView(s), principal.Name)
	}
}

func editSubtaskHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req editSubtaskRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		id, err := subtaskID(r)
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
		var s ticket.Subtask
		switch {
		case req.Text != nil && req.Done == nil && req.Position == nil:
			s, err = deps.Tickets.EditSubtask(r.Context(), actor, id, ticket.SubtaskText{Text: *req.Text, ConfirmPossibleSecret: req.ConfirmPossibleSecret})
		case req.Done != nil && req.Text == nil && req.Position == nil:
			s, err = deps.Tickets.SetSubtaskDone(r.Context(), actor, id, *req.Done)
		case req.Position != nil && req.Text == nil && req.Done == nil:
			s, err = deps.Tickets.MoveSubtask(r.Context(), actor, id, ticket.SubtaskPosition(*req.Position))
		default:
			err = errSubtaskPatch
		}
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, subtaskView(s), principal.Name)
	}
}

func removeSubtaskHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := subtaskID(r)
		if err != nil {
			WriteError(w, r, err)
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
		s, err := deps.Tickets.RemoveSubtask(r.Context(), actor, id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, subtaskView(s), principal.Name)
	}
}
