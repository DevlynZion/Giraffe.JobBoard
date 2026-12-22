package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

type linkBody struct {
	Data    linkView `json:"data"`
	ActedAs string   `json:"acted_as"`
}

func decodeLink(t *testing.T, rec *httptest.ResponseRecorder) linkBody {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var b linkBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func TestLinksOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	created := decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	if created.Data.Links == nil || len(created.Data.Links) != 0 {
		t.Errorf("no links yet = %#v", created.Data.Links)
	}
	payload := `{"kind":"pr","value":"https://github.com/o/r.js/pull/12"}`
	pr := decodeLink(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsRobot, payload))
	if pr.ActedAs != "robot" || pr.Data.ID == 0 || pr.Data.Kind != "pr" || pr.Data.PullRequest == nil || *pr.Data.PullRequest != (linkPullRequestView{Owner: "o", Repo: "r.js", Number: 12}) {
		t.Errorf("pr = %+v", pr)
	}
	if again := decodeLink(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/links", boardsAlice, payload)); again.Data.ID != pr.Data.ID {
		t.Errorf("added again = %+v", again.Data)
	}
	branch := f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsAlice, `{"kind":"branch","value":"spike/a"}`)
	if decodeLink(t, branch); strings.Contains(branch.Body.String(), "pull_request") {
		t.Errorf("branch = %s", branch.Body.String())
	}
	shown := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsAlice, ""), http.StatusOK)
	if len(shown.Data.Links) != 2 || shown.Data.Links[0].ID != pr.Data.ID || shown.Data.Links[0].PullRequest == nil || shown.Data.Links[1].Value != "spike/a" {
		t.Errorf("shown links = %+v", shown.Data.Links)
	}
	path := APIPrefix + "/links/" + strconv.FormatInt(pr.Data.ID, 10)
	if removed := decodeLink(t, f.call(http.MethodDelete, path, boardsAlice, "")); removed.ActedAs != "alice" || removed.Data.ID != pr.Data.ID {
		t.Errorf("removed = %+v", removed)
	}
	if rec := f.call(http.MethodDelete, path, boardsAlice, ""); rec.Code != http.StatusNotFound {
		t.Errorf("removed twice = %d %s", rec.Code, rec.Body.String())
	}
}

func TestLinkRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	decodeLink(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/links", boardsAlice, `{"kind":"branch","value":"spike"}`))
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
		code                                 string
	}{
		{"no kind", http.MethodPost, "/tickets/GJ-1/links", boardsAlice, `{"value":"https://example.com"}`, http.StatusBadRequest, "invalid_input"},
		{"other scheme", http.MethodPost, "/tickets/GJ-1/links", boardsAlice, `{"kind":"url","value":"javascript:alert(1)"}`, http.StatusBadRequest, "invalid_input"},
		{"not a pull request", http.MethodPost, "/tickets/GJ-1/links", boardsAlice, `{"kind":"pr","value":"https://github.com/o/r"}`, http.StatusBadRequest, "invalid_input"},
		{"too long", http.MethodPost, "/tickets/GJ-1/links", boardsAlice, `{"kind":"url","value":"https://example.com/` + strings.Repeat("x", 2048) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"secret", http.MethodPost, "/tickets/GJ-1/links", boardsAlice, `{"kind":"url","value":"https://example.com/?t=ghp_` + strings.Repeat("aB3", 12) + `"}`, http.StatusUnprocessableEntity, "possible_secret"},
		{"unknown field", http.MethodPost, "/tickets/GJ-1/links", boardsAlice, `{"url":"x"}`, http.StatusBadRequest, "invalid_input"},
		{"add by a non-member", http.MethodPost, "/tickets/GJ-1/links", boardsBob, `{"kind":"branch","value":"x"}`, http.StatusNotFound, "not_found"},
		{"remove by a non-member", http.MethodDelete, "/links/1", boardsBob, "", http.StatusNotFound, "not_found"},
		{"remove a missing link", http.MethodDelete, "/links/99", boardsAlice, "", http.StatusNotFound, "not_found"},
		{"remove a bad ID", http.MethodDelete, "/links/x", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"remove a negative ID", http.MethodDelete, "/links/-1", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
