package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/securitylog"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const securityLogPath = APIPrefix + "/security-log"

var errSecurityLogNotConfigured = errors.New("api: the security log service is not configured")

func init() {
	Register(func(r *Router) {
		r.Get(securityLogPath, securityLogHandler(r.Deps()))
	})
}

type securityEntryView struct {
	ID        int64           `json:"id"`
	At        string          `json:"at"`
	Event     string          `json:"event"`
	Account   string          `json:"account,omitempty"`
	TokenID   int64           `json:"token_id,omitempty"`
	SessionID int64           `json:"session_id,omitempty"`
	Interface string          `json:"interface,omitempty"`
	SourceIP  string          `json:"source_ip,omitempty"`
	Board     string          `json:"board,omitempty"`
	Details   json.RawMessage `json:"details,omitempty"`
}

func viewSecurityEntries(entries []store.SecurityEvent) []securityEntryView {
	views := make([]securityEntryView, 0, len(entries))
	for _, e := range entries {
		views = append(views, securityEntryView{
			ID:        e.ID,
			At:        formatTime(e.At),
			Event:     e.Event,
			Account:   e.AccountName,
			TokenID:   e.TokenID,
			SessionID: e.SessionID,
			Interface: e.Interface,
			SourceIP:  e.SourceIP,
			Board:     e.BoardKey,
			Details:   e.Details,
		})
	}
	return views
}

func securityLogFilter(r *http.Request) (securitylog.Filter, error) {
	query := r.URL.Query()
	var filter securitylog.Filter
	for _, field := range []struct {
		name string
		out  *string
	}{
		{securitylog.FieldEvent, &filter.Event},
		{securitylog.FieldAccount, &filter.Account},
		{securitylog.FieldBoard, &filter.Board},
		{securitylog.FieldSince, &filter.Since},
	} {
		var err error
		if *field.out, err = singleQuery(query, field.name); err != nil {
			return securitylog.Filter{}, err
		}
	}
	return filter, nil
}

func securityLogHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := auth.PrincipalFrom(r.Context())
		if !ok {
			WriteError(w, r, errs.ErrIdentityNotResolved)
			return
		}
		if deps.SecurityLog == nil {
			WriteError(w, r, errSecurityLogNotConfigured)
			return
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		filter, err := securityLogFilter(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		list, err := deps.SecurityLog.List(r.Context(), principal, filter, page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: viewSecurityEntries(list.Entries), NextCursor: list.NextCursor})
	}
}
