package api

import (
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/activity"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

var errActivityNotConfigured = errors.New("api: the activity service is not configured")

func init() {
	Register(func(r *Router) {
		r.Get(APIPrefix+"/boards/{key}/activity", activityHandler(r.Deps()))
	})
}

type activityEntryView struct {
	historyEntryView
	Ticket string `json:"ticket,omitempty"`
	Epic   string `json:"epic,omitempty"`
}

func activityFilter(r *http.Request) (activity.Filter, error) {
	query := r.URL.Query()
	var filter activity.Filter
	var err error
	if filter.Ticket, err = singleQuery(query, activity.FieldTicket); err != nil {
		return activity.Filter{}, err
	}
	if filter.Epic, err = singleQuery(query, activity.FieldEpic); err != nil {
		return activity.Filter{}, err
	}
	return filter, nil
}

func activityHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.Activity == nil {
			WriteError(w, r, errActivityNotConfigured)
			return
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		filter, err := activityFilter(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		list, err := deps.Activity.List(r.Context(), principal, r.PathValue("key"), filter, page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]activityEntryView, 0, len(list.Entries))
		for _, e := range list.Entries {
			views = append(views, activityEntryView{historyEntryView: viewHistoryEntry(e.HistoryEntry), Ticket: e.Ticket, Epic: e.Epic})
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: views, NextCursor: list.NextCursor})
	}
}
