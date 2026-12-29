package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const issueImportPath = APIPrefix + "/boards/{key}/import-issues"

var errIssueImportNotConfigured = errors.New("api: the issue import is not configured")

func init() {
	Register(func(r *Router) {
		r.Handle(Route{Method: http.MethodPost, Pattern: issueImportPath, Handler: importIssuesHandler(r.Deps()), WriteTimeout: BackupWriteTimeout})
	})
}

type importIssuesRequest struct {
	ConfirmPossibleSecret bool `json:"confirm_possible_secret"`
}

func importIssuesHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.IssueImports == nil {
			WriteError(w, r, errIssueImportNotConfigured)
			return
		}
		raw, err := peekBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		var req importIssuesRequest
		if len(raw) > 0 {
			if err := DecodeJSON(r, &req); err != nil {
				WriteError(w, r, err)
				return
			}
		}
		result, err := deps.IssueImports.Run(r.Context(), boardActor(r, principal, raw), r.PathValue("key"), req.ConfirmPossibleSecret)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, result, principal.Name)
	}
}
