package api

import (
	"encoding/json"
	"net/http"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/ticket"
)

func init() {
	Register(func(r *Router) {
		r.Get(APIPrefix+"/tickets/{id}/history", ticketHistoryHandler(r.Deps()))
	})
}

type historyEntryView struct {
	ID        int64           `json:"id"`
	At        string          `json:"at"`
	Actor     *personView     `json:"actor,omitempty"`
	Interface string          `json:"interface"`
	Action    string          `json:"action"`
	Field     string          `json:"field,omitempty"`
	OldValue  json.RawMessage `json:"old_value,omitempty"`
	NewValue  json.RawMessage `json:"new_value,omitempty"`
	Message   string          `json:"message,omitempty"`
	Redacted  bool            `json:"redacted"`
}

func viewHistoryEntry(e ticket.HistoryEntry) historyEntryView {
	return historyEntryView{
		ID:        e.ID,
		At:        timestamp(e.At),
		Actor:     viewPerson(e.Actor),
		Interface: e.Interface,
		Action:    e.Action,
		Field:     e.Field,
		OldValue:  e.OldValue,
		NewValue:  e.NewValue,
		Message:   e.Message,
		Redacted:  e.Redacted,
	}
}

func ticketHistoryHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := ticketCaller(w, r, deps)
		if !ok {
			return
		}
		page, err := pageQuery(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		history, err := deps.Tickets.History(r.Context(), principal.AccountID, r.PathValue("id"), page)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]historyEntryView, 0, len(history.Entries))
		for _, e := range history.Entries {
			views = append(views, viewHistoryEntry(e))
		}
		writeJSON(w, http.StatusOK, pageEnvelope{Data: views, NextCursor: history.NextCursor})
	}
}
