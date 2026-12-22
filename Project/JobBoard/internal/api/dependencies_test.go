package api

import (
	"net/http"
	"testing"
)

func TestDependenciesOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	for _, title := range []string{"Work", "Blocker"} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"`+title+`"}`), http.StatusCreated)
	}
	added := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/dependencies", boardsRobot, `{"blocker":"gj-2"}`), http.StatusOK)
	if added.ActedAs != "robot" || !added.Data.Blocked || len(added.Data.BlockedBy) != 1 || added.Data.BlockedBy[0].ID != "GJ-2" || added.Data.BlockedBy[0].Finished {
		t.Errorf("added = %+v", added)
	}
	blocker := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-2", boardsAlice, ""), http.StatusOK).Data
	if blocker.Blocked || len(blocker.Blocks) != 1 || blocker.Blocks[0].ID != "GJ-1" {
		t.Errorf("blocker = %+v", blocker)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-2/move", boardsAlice, `{"to":"done"}`), http.StatusOK)
	shown := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsAlice, ""), http.StatusOK).Data
	if shown.Blocked || len(shown.BlockedBy) != 1 || !shown.BlockedBy[0].Finished {
		t.Errorf("with a finished blocker = %+v", shown)
	}
	removed := decodeTicket(t, f.call(http.MethodDelete, APIPrefix+"/tickets/GJ-1/dependencies/GJ-2", boardsAlice, ""), http.StatusOK)
	if removed.ActedAs != "alice" || len(removed.Data.BlockedBy) != 0 {
		t.Errorf("removed = %+v", removed)
	}
}

func TestDependencyRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	for _, payload := range []string{`{"title":"Work","column":"ready"}`, `{"title":"Blocker"}`} {
		decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, payload), http.StatusCreated)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/dependencies", boardsAlice, `{"blocker":"GJ-2"}`), http.StatusOK)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
		code                                 string
	}{
		{"no blocker", http.MethodPost, "/tickets/GJ-1/dependencies", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"unknown field", http.MethodPost, "/tickets/GJ-1/dependencies", boardsAlice, `{"blocked_by":"GJ-2"}`, http.StatusBadRequest, "invalid_input"},
		{"itself", http.MethodPost, "/tickets/GJ-1/dependencies", boardsAlice, `{"blocker":"GJ-1"}`, http.StatusBadRequest, "invalid_input"},
		{"cycle", http.MethodPost, "/tickets/GJ-2/dependencies", boardsAlice, `{"blocker":"GJ-1"}`, http.StatusConflict, "conflict"},
		{"add by a non-member", http.MethodPost, "/tickets/GJ-1/dependencies", boardsBob, `{"blocker":"GJ-2"}`, http.StatusNotFound, "not_found"},
		{"remove in Ready by an agent", http.MethodDelete, "/tickets/GJ-1/dependencies/GJ-2", boardsRobot, "", http.StatusForbidden, "forbidden"},
		{"remove a missing blocker", http.MethodDelete, "/tickets/GJ-1/dependencies/GJ-9", boardsAlice, "", http.StatusNotFound, "not_found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
