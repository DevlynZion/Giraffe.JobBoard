package api

import (
	"net/http"
)

const boardRepositoryPath = APIPrefix + "/boards/{key}/repository"

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Put(boardRepositoryPath, linkRepositoryHandler(deps))
		r.Delete(boardRepositoryPath, unlinkRepositoryHandler(deps))
	})
}

type linkRepositoryRequest struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
}

type linkedBoardView struct {
	boardView
	RepositoryDefaultBranch string `json:"repository_default_branch"`
}

func linkRepositoryHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := boardCaller(w, r, deps)
		if !ok {
			return
		}
		var req linkRepositoryRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		linked, err := deps.Boards.LinkRepository(r.Context(), boardActor(r, principal, raw), r.PathValue("key"), req.Owner, req.Name)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		view := linkedBoardView{boardView: viewBoard(linked.Board), RepositoryDefaultBranch: linked.RepositoryDefaultBranch}
		WriteActed(w, http.StatusOK, view, principal.Name)
	}
}

func unlinkRepositoryHandler(deps Deps) http.HandlerFunc {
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
		b, err := deps.Boards.UnlinkRepository(r.Context(), boardActor(r, principal, raw), r.PathValue("key"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewBoard(b), principal.Name)
	}
}
