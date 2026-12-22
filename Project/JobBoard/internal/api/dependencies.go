package api

import (
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(APIPrefix+"/tickets/{id}/dependencies", addDependencyHandler(deps))
		r.Delete(APIPrefix+"/tickets/{id}/dependencies/{blocker}", removeDependencyHandler(deps))
	})
}

type addDependencyRequest struct {
	Blocker string `json:"blocker"`
}

func addDependencyHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		var req addDependencyRequest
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
		t, err := deps.Tickets.AddDependency(r.Context(), actor, r.PathValue("id"), req.Blocker)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}

func removeDependencyHandler(deps Deps) http.HandlerFunc {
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
		t, err := deps.Tickets.RemoveDependency(r.Context(), actor, r.PathValue("id"), r.PathValue("blocker"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewTicket(t), principal.Name)
	}
}
