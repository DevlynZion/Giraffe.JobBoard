package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type subtaskBody struct {
	Data    subtaskView `json:"data"`
	ActedAs string      `json:"acted_as"`
}

func decodeSubtask(t *testing.T, rec *httptest.ResponseRecorder, status int) subtaskBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b subtaskBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestSubtasksOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	created := f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Login form"}`)
	if !strings.Contains(created.Body.String(), `"subtasks":{"total":0,"done":0,"items":[]}`) {
		t.Errorf("no subtasks yet = %s", created.Body.String())
	}
	first := decodeSubtask(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/subtasks", boardsRobot, `{"text":" Write tests "}`), http.StatusCreated)
	if first.ActedAs != "robot" || first.Data.ID == 0 || first.Data.Text != "Write tests" || first.Data.Done {
		t.Errorf("added = %+v", first)
	}
	second := decodeSubtask(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/subtasks", boardsAlice, fmt.Sprintf(`{"text":"Plan","position":{"before":%d}}`, first.Data.ID)), http.StatusCreated)
	path := fmt.Sprintf("%s/subtasks/%d", APIPrefix, second.Data.ID)
	if got := decodeSubtask(t, f.call(http.MethodPatch, path, boardsAlice, `{"done":true}`), http.StatusOK); !got.Data.Done || got.ActedAs != "alice" {
		t.Errorf("checked = %+v", got)
	}
	if got := decodeSubtask(t, f.call(http.MethodPatch, path, boardsAlice, `{"text":"Plan it"}`), http.StatusOK); got.Data.Text != "Plan it" || !got.Data.Done {
		t.Errorf("edited = %+v", got)
	}
	decodeSubtask(t, f.call(http.MethodPatch, path, boardsAlice, `{"position":{"bottom":true}}`), http.StatusOK)
	shown := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsAlice, ""), http.StatusOK).Data.Subtasks
	if shown.Total != 2 || shown.Done != 1 || len(shown.Items) != 2 || shown.Items[0].ID != first.Data.ID || shown.Items[1].Text != "Plan it" {
		t.Errorf("ticket subtasks = %+v", shown)
	}
	if got := decodeSubtask(t, f.call(http.MethodDelete, path, boardsAlice, ""), http.StatusOK); got.Data.ID != second.Data.ID {
		t.Errorf("removed = %+v", got)
	}
	if got := decodeSubtask(t, f.call(http.MethodPatch, fmt.Sprintf("%s/subtasks/%d", APIPrefix, first.Data.ID), boardsAlice, `{"done":false}`), http.StatusOK); got.Data.Done {
		t.Errorf("unchecked = %+v", got)
	}
}

func TestLongestSubtaskText(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	for _, char := range []string{"x", "é"} {
		text := strings.Repeat(char, 500)
		added := decodeSubtask(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/subtasks", boardsAlice, `{"text":"  `+text+` "}`), http.StatusCreated)
		if added.Data.Text != text {
			t.Errorf("added = %q, want 500 × %s", added.Data.Text, char)
		}
		path := fmt.Sprintf("%s/subtasks/%d", APIPrefix, added.Data.ID)
		decodeSubtask(t, f.call(http.MethodPatch, path, boardsAlice, `{"text":"short"}`), http.StatusOK)
		if edited := decodeSubtask(t, f.call(http.MethodPatch, path, boardsAlice, `{"text":"`+text+`"}`), http.StatusOK); edited.Data.Text != text {
			t.Errorf("edited = %q, want 500 × %s", edited.Data.Text, char)
		}
	}
}

func TestSubtaskRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	added := decodeSubtask(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/subtasks", boardsAlice, `{"text":"a"}`), http.StatusCreated)
	path := fmt.Sprintf("/subtasks/%d", added.Data.ID)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
		code                                 string
	}{
		{"no text", http.MethodPost, "/tickets/GJ-1/subtasks", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"too long", http.MethodPost, "/tickets/GJ-1/subtasks", boardsAlice, `{"text":"` + strings.Repeat("x", 501) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"too long in multi-byte characters", http.MethodPost, "/tickets/GJ-1/subtasks", boardsAlice, `{"text":"` + strings.Repeat("é", 501) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"edit to a too long text", http.MethodPatch, path, boardsAlice, `{"text":"` + strings.Repeat("é", 501) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"possible secret", http.MethodPost, "/tickets/GJ-1/subtasks", boardsAlice, `{"text":"ghp_` + strings.Repeat("a1B2", 9) + `"}`, http.StatusUnprocessableEntity, "possible_secret"},
		{"empty position", http.MethodPost, "/tickets/GJ-1/subtasks", boardsAlice, `{"text":"x","position":{}}`, http.StatusBadRequest, "invalid_input"},
		{"add by a non-member", http.MethodPost, "/tickets/GJ-1/subtasks", boardsBob, `{"text":"x"}`, http.StatusNotFound, "not_found"},
		{"no change", http.MethodPatch, path, boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"two changes", http.MethodPatch, path, boardsAlice, `{"text":"b","done":true}`, http.StatusBadRequest, "invalid_input"},
		{"unknown field", http.MethodPatch, path, boardsAlice, `{"state":"done"}`, http.StatusBadRequest, "invalid_input"},
		{"edit by a non-member", http.MethodPatch, path, boardsBob, `{"done":true}`, http.StatusNotFound, "not_found"},
		{"edit a missing subtask", http.MethodPatch, "/subtasks/999", boardsAlice, `{"done":true}`, http.StatusNotFound, "not_found"},
		{"edit a bad ID", http.MethodPatch, "/subtasks/x", boardsAlice, `{"done":true}`, http.StatusBadRequest, "invalid_input"},
		{"remove a bad ID", http.MethodDelete, "/subtasks/0", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"remove by a non-member", http.MethodDelete, path, boardsBob, "", http.StatusNotFound, "not_found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
