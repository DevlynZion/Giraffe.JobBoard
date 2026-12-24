package api

import (
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestLabelsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Login form"}`), http.StatusCreated)
	if rec := f.call(http.MethodGet, APIPrefix+"/boards/GJ/labels", boardsAlice, ""); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"data":[]`) {
		t.Errorf("no labels yet = %d %s", rec.Code, rec.Body.String())
	}
	added := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/labels", boardsRobot, `{"name":" Area/UI & web "}`), http.StatusOK)
	if added.ActedAs != "robot" || !slices.Equal(added.Data.Labels, []string{"Area/UI & web"}) || added.Data.Revision != 2 {
		t.Errorf("added = %+v", added)
	}
	again := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/labels", boardsAlice, `{"name":"area/ui & WEB"}`), http.StatusOK)
	if !slices.Equal(again.Data.Labels, []string{"Area/UI & web"}) || again.Data.Revision != 2 {
		t.Errorf("added again = %+v", again.Data)
	}
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/labels", boardsAlice, `{"name":"api"}`), http.StatusOK)
	removed := decodeTicket(t, f.call(http.MethodDelete, APIPrefix+"/tickets/GJ-1/labels/area%2Fui%20%26%20web", boardsAlice, ""), http.StatusOK)
	if removed.ActedAs != "alice" || !slices.Equal(removed.Data.Labels, []string{"api"}) {
		t.Errorf("removed = %+v", removed)
	}
	rec := f.call(http.MethodGet, APIPrefix+"/boards/gj/labels", boardsRobot, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"data":[{"name":"api"},{"name":"Area/UI \u0026 web"}]`) {
		t.Errorf("board labels = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAnyLabelNameCanBeRemoved(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	for name, encoded := range map[string]string{
		"/":     "%2F",
		"//":    "%2F%2F",
		"/a/":   "%2Fa%2F",
		"...":   "...",
		"v1.2":  "v1.2",
		"100%":  "100%25",
		"a?b#c": "a%3Fb%23c",
	} {
		t.Run(name, func(t *testing.T) {
			added := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/labels", boardsAlice, `{"name":"`+name+`"}`), http.StatusOK)
			if !slices.Equal(added.Data.Labels, []string{name}) {
				t.Fatalf("added = %q", added.Data.Labels)
			}
			removed := decodeTicket(t, f.call(http.MethodDelete, APIPrefix+"/tickets/GJ-1/labels/"+encoded, boardsAlice, ""), http.StatusOK)
			if len(removed.Data.Labels) != 0 {
				t.Errorf("after removing %s: %q", encoded, removed.Data.Labels)
			}
		})
	}
}

func TestAConfirmedPossibleSecretIsALabel(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	name := "ghp_" + strings.Repeat("aB3", 12)
	added := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/labels", boardsAlice, `{"name":"`+name+`","confirm_possible_secret":true}`), http.StatusOK)
	if !slices.Equal(added.Data.Labels, []string{name}) {
		t.Errorf("added = %q", added.Data.Labels)
	}
	removed := decodeTicket(t, f.call(http.MethodDelete, APIPrefix+"/tickets/GJ-1/labels/"+name, boardsAlice, ""), http.StatusOK)
	if len(removed.Data.Labels) != 0 {
		t.Errorf("removed = %q", removed.Data.Labels)
	}
}

func TestAnExistingDotLabelCanBeRemoved(t *testing.T) {
	for name, encoded := range map[string]string{".": "%2E", "..": "%2E%2E"} {
		t.Run(name, func(t *testing.T) {
			f := newTicketsFixture(t)
			created := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
			for _, q := range []string{
				`INSERT INTO label (id, board_id, name, created_at) SELECT 1, id, '` + name + `', 1 FROM board WHERE key = 'GJ'`,
				`INSERT INTO ticket_label (ticket_id, label_id, added_at) SELECT id, 1, 1 FROM ticket`,
			} {
				if _, err := f.store.Task.Writer.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			removed := decodeTicket(t, f.call(http.MethodDelete, APIPrefix+"/tickets/GJ-1/labels/"+encoded, boardsAlice, ""), http.StatusOK)
			if len(removed.Data.Labels) != 0 || removed.Data.Revision != created.Data.Revision+1 {
				t.Errorf("after removing %s: %q, revision %d", encoded, removed.Data.Labels, removed.Data.Revision)
			}
		})
	}
}

func TestLabelRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
		code                                 string
	}{
		{"no name", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"control character", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{"name":"a\u0007b"}`, http.StatusBadRequest, "invalid_input"},
		{"too long", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{"name":"` + strings.Repeat("x", 51) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"possible secret", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{"name":"ghp_` + strings.Repeat("aB3", 12) + `"}`, http.StatusUnprocessableEntity, "possible_secret"},
		{"one dot", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{"name":"."}`, http.StatusBadRequest, "invalid_input"},
		{"two dots", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{"name":" .. "}`, http.StatusBadRequest, "invalid_input"},
		{"unknown field", http.MethodPost, "/tickets/GJ-1/labels", boardsAlice, `{"label":"x"}`, http.StatusBadRequest, "invalid_input"},
		{"add by a non-member", http.MethodPost, "/tickets/GJ-1/labels", boardsBob, `{"name":"x"}`, http.StatusNotFound, "not_found"},
		{"remove a missing label", http.MethodDelete, "/tickets/GJ-1/labels/x", boardsAlice, "", http.StatusNotFound, "not_found"},
		{"remove an empty name", http.MethodDelete, "/tickets/GJ-1/labels/", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"list by a non-member", http.MethodGet, "/boards/GJ/labels", boardsBob, "", http.StatusNotFound, "not_found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
