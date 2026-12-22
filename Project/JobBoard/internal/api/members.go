package api

import (
	"net/http"
)

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Put(APIPrefix+"/boards/{key}/members/{account}/triage", triageHandler(deps, true))
		r.Delete(APIPrefix+"/boards/{key}/members/{account}/triage", triageHandler(deps, false))
	})
}

func triageHandler(deps Deps, grant bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := boardCaller(w, r, deps)
		if !ok {
			return
		}
		raw, err := readBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		call := deps.Boards.RevokeTriage
		if grant {
			call = deps.Boards.GrantTriage
		}
		member, err := call(r.Context(), boardActor(r, principal, raw), r.PathValue("key"), r.PathValue("account"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, member, principal.Name)
	}
}
