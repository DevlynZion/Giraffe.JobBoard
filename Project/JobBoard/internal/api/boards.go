package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

var errBoardsNotConfigured = errors.New("api: the board service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(APIPrefix+"/boards", listBoardsHandler(deps))
		r.Post(APIPrefix+"/boards", createBoardHandler(deps))
		r.Get(APIPrefix+"/boards/{key}", getBoardHandler(deps))
		r.Patch(APIPrefix+"/boards/{key}", updateBoardHandler(deps))
		r.Delete(APIPrefix+"/boards/{key}", deleteBoardHandler(deps))
		r.Post(APIPrefix+"/boards/{key}/archive", archiveBoardHandler(deps, true))
		r.Post(APIPrefix+"/boards/{key}/restore", archiveBoardHandler(deps, false))
	})
}

type boardView struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
	Repository    string `json:"repository,omitempty"`
	KeyEditable   bool   `json:"key_editable"`
	Archived      bool   `json:"archived"`
	ArchivedAt    string `json:"archived_at,omitempty"`
	CreatedAt     string `json:"created_at"`
	UpdatedAt     string `json:"updated_at"`
}

func viewBoard(b board.Board) boardView {
	v := boardView{
		Key:           b.Key,
		Name:          b.Name,
		DefaultBranch: b.DefaultBranch,
		Repository:    b.Repository,
		KeyEditable:   b.KeyEditable(),
		Archived:      b.Archived,
		CreatedAt:     b.CreatedAt.UTC().Format(time.RFC3339Nano),
		UpdatedAt:     b.UpdatedAt.UTC().Format(time.RFC3339Nano),
	}
	if b.Archived {
		v.ArchivedAt = b.ArchivedAt.UTC().Format(time.RFC3339Nano)
	}
	return v
}

type createBoardRequest struct {
	Key           string `json:"key"`
	Name          string `json:"name"`
	DefaultBranch string `json:"default_branch"`
}

type updateBoardRequest struct {
	Key           *string `json:"key"`
	Name          *string `json:"name"`
	DefaultBranch *string `json:"default_branch"`
}

func boardCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Boards == nil {
		WriteError(w, r, errBoardsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func boardActor(r *http.Request, p auth.Principal, body []byte) board.Actor {
	return board.Actor{
		Principal: p,
		Meta: write.Meta{
			Interface:   write.InterfaceAPI,
			RequestKey:  IdempotencyKey(r),
			RequestHash: write.RequestHash(r.Method, r.URL.Path, body),
		},
		StepUpID: StepUpID(r),
		SourceIP: remoteHost(r.RemoteAddr),
	}
}

func listBoardsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := boardCaller(w, r, deps)
		if !ok {
			return
		}
		archived := false
		if raw := r.URL.Query().Get("archived"); raw != "" {
			v, err := strconv.ParseBool(raw)
			if err != nil {
				WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: "archived", Reason: "must be true or false"}))
				return
			}
			archived = v
		}
		boards, err := deps.Boards.List(r.Context(), principal.AccountID, archived)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]boardView, 0, len(boards))
		for _, b := range boards {
			views = append(views, viewBoard(b))
		}
		WriteData(w, http.StatusOK, views)
	}
}

func getBoardHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := boardCaller(w, r, deps)
		if !ok {
			return
		}
		b, err := deps.Boards.Get(r.Context(), principal.AccountID, r.PathValue("key"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewBoard(b))
	}
}

func createBoardHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := boardCaller(w, r, deps)
		if !ok {
			return
		}
		var req createBoardRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		b, err := deps.Boards.Create(r.Context(), boardActor(r, principal, raw), req.Key, req.Name, req.DefaultBranch)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, viewBoard(b), principal.Name)
	}
}

func updateBoardHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := boardCaller(w, r, deps)
		if !ok {
			return
		}
		var req updateBoardRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		changes := board.Changes{Key: req.Key, Name: req.Name, DefaultBranch: req.DefaultBranch}
		b, err := deps.Boards.Update(r.Context(), boardActor(r, principal, raw), r.PathValue("key"), changes)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewBoard(b), principal.Name)
	}
}

func archiveBoardHandler(deps Deps, archive bool) http.HandlerFunc {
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
		call := deps.Boards.Restore
		if archive {
			call = deps.Boards.Archive
		}
		b, err := call(r.Context(), boardActor(r, principal, raw), r.PathValue("key"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewBoard(b), principal.Name)
	}
}

func deleteBoardHandler(deps Deps) http.HandlerFunc {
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
		b, err := deps.Boards.Delete(r.Context(), boardActor(r, principal, raw), r.PathValue("key"))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewBoard(b), principal.Name)
	}
}
