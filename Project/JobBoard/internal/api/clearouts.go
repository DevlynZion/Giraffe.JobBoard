package api

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/clearout"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	clearoutsPath       = APIPrefix + "/boards/{key}/clearouts"
	clearoutPreviewPath = clearoutsPath + "/preview"
	clearoutUndoPath    = APIPrefix + "/clearouts/{id}/undo"
)

var errClearoutsNotConfigured = errors.New("api: the clear-out service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Post(clearoutPreviewPath, previewClearoutHandler(deps))
		r.Handle(Route{Method: http.MethodPost, Pattern: clearoutsPath, Handler: runClearoutHandler(deps), WriteTimeout: BackupWriteTimeout})
		r.Post(clearoutUndoPath, undoClearoutHandler(deps))
	})
}

type previewClearoutRequest struct {
	OlderThan    string `json:"older_than"`
	ClosedBefore string `json:"closed_before"`
	All          bool   `json:"all"`
}

type runClearoutRequest struct {
	ClosedBefore string           `json:"closed_before"`
	All          bool             `json:"all"`
	Expected     *clearout.Counts `json:"expected"`
}

type clearoutPreviewView struct {
	Board          string `json:"board"`
	ClosedBefore   string `json:"closed_before,omitempty"`
	All            bool   `json:"all"`
	Tickets        int64  `json:"tickets"`
	Epics          int64  `json:"epics"`
	OldestClosedAt string `json:"oldest_closed_at,omitempty"`
	NewestClosedAt string `json:"newest_closed_at,omitempty"`
	Description    string `json:"description"`
}

type clearoutView struct {
	ID           int64  `json:"id"`
	Board        string `json:"board"`
	ClosedBefore string `json:"closed_before,omitempty"`
	Tickets      int64  `json:"tickets"`
	Epics        int64  `json:"epics"`
	CreatedAt    string `json:"created_at"`
	GraceSeconds *int64 `json:"grace_seconds,omitempty"`
	UndoneAt     string `json:"undone_at,omitempty"`
}

func viewClearoutPreview(p clearout.Preview) clearoutPreviewView {
	return clearoutPreviewView{
		Board:          p.Board,
		ClosedBefore:   optionalTimestamp(p.Cutoff.Time()),
		All:            p.Cutoff.All(),
		Tickets:        p.Counts.Tickets,
		Epics:          p.Counts.Epics,
		OldestClosedAt: optionalTimestamp(p.Oldest),
		NewestClosedAt: optionalTimestamp(p.Newest),
		Description:    p.Description,
	}
}

func viewClearout(c clearout.Clearout) clearoutView {
	v := clearoutView{
		ID:           c.ID,
		Board:        c.Board,
		ClosedBefore: optionalTimestamp(c.ClosedBefore),
		Tickets:      c.Counts.Tickets,
		Epics:        c.Counts.Epics,
		CreatedAt:    timestamp(c.CreatedAt),
		UndoneAt:     optionalTimestamp(c.UndoneAt),
	}
	if c.UndoneAt.IsZero() {
		grace := int64(c.Grace / time.Second)
		v.GraceSeconds = &grace
	}
	return v
}

func clearoutCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Clearouts == nil {
		WriteError(w, r, errClearoutsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func previewClearoutHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := clearoutCaller(w, r, deps)
		if !ok {
			return
		}
		var req previewClearoutRequest
		if err := DecodeJSON(r, &req); err != nil {
			WriteError(w, r, err)
			return
		}
		choice := clearout.Choice{OlderThan: req.OlderThan, ClosedBefore: req.ClosedBefore, All: req.All}
		p, err := deps.Clearouts.Preview(r.Context(), principal, r.PathValue("key"), choice)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteData(w, http.StatusOK, viewClearoutPreview(p))
	}
}

func runClearoutHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := clearoutCaller(w, r, deps)
		if !ok {
			return
		}
		var req runClearoutRequest
		raw, err := decodeBody(r, &req)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		if req.Expected == nil {
			WriteError(w, r, errs.With(errs.ErrInvalidInput, errs.Details{Field: "expected", Reason: "give the numbers of tickets and epics the preview showed"}))
			return
		}
		cutoff, err := clearout.Choice{ClosedBefore: req.ClosedBefore, All: req.All}.Resolve(time.Now())
		if err != nil {
			WriteError(w, r, err)
			return
		}
		c, err := deps.Clearouts.Run(r.Context(), boardActor(r, principal, raw), r.PathValue("key"), cutoff, *req.Expected)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, viewClearout(c), principal.Name)
	}
}

func undoClearoutHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := clearoutCaller(w, r, deps)
		if !ok {
			return
		}
		id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
		if err != nil || id <= 0 {
			WriteError(w, r, errs.With(errs.ErrNotFound, errs.Details{Field: "clearout", Reason: "no such clear-out"}))
			return
		}
		raw, err := readBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		c, err := deps.Clearouts.Undo(r.Context(), boardActor(r, principal, raw), id)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusOK, viewClearout(c), principal.Name)
	}
}
