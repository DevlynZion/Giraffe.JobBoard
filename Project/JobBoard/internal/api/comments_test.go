package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type commentBody struct {
	Data    commentView `json:"data"`
	ActedAs string      `json:"acted_as"`
}

type commentsBody struct {
	Data       []commentView `json:"data"`
	NextCursor string        `json:"next_cursor"`
}

func decodeComment(t *testing.T, rec *httptest.ResponseRecorder, status int) commentBody {
	t.Helper()
	if rec.Code != status {
		t.Fatalf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), status)
	}
	var b commentBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	return b
}

func (f *ticketsFixture) comments(query string) commentsBody {
	f.t.Helper()
	rec := f.call(http.MethodGet, APIPrefix+"/tickets/gj-1/comments"+query, boardsAlice, "")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("comments%s = %d %s", query, rec.Code, rec.Body.String())
	}
	var b commentsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		f.t.Fatal(err)
	}
	return b
}

func TestCommentsOverTheAPI(t *testing.T) {
	f := newTicketsFixture(t)
	created := f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"Login form"}`)
	if strings.Contains(created.Body.String(), "comment_page") {
		t.Errorf("a write answered with comments: %s", created.Body.String())
	}
	if rec := f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1/comments", boardsAlice, ""); strings.TrimSpace(rec.Body.String()) != `{"data":[]}` {
		t.Errorf("no comments = %d %s", rec.Code, rec.Body.String())
	}
	added := decodeComment(t, f.call(http.MethodPost, APIPrefix+"/tickets/gj-1/comments", boardsRobot, `{"body":"Started"}`), http.StatusCreated)
	if c := added.Data; added.ActedAs != "robot" || c.ID != 1 || c.Ticket != "GJ-1" || c.Author != "robot" || c.Body != "Started" || c.Revision != 1 || c.CreatedAt == "" || c.EditedAt != "" || c.Removed {
		t.Errorf("added = %+v", added)
	}
	decodeComment(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/comments", boardsAlice, `{"body":"Thanks"}`), http.StatusCreated)
	edited := decodeComment(t, f.call(http.MethodPatch, APIPrefix+"/comments/1", boardsRobot, `{"body":"Half done","revision":1}`), http.StatusOK)
	if c := edited.Data; edited.ActedAs != "robot" || c.Body != "Half done" || c.Revision != 2 || c.EditedAt == "" {
		t.Errorf("edited = %+v", edited)
	}
	removed := decodeComment(t, f.call(http.MethodDelete, APIPrefix+"/comments/1", boardsAlice, ""), http.StatusOK)
	if c := removed.Data; removed.ActedAs != "alice" || !c.Removed || c.RemovedBy != "alice" || c.RemovedAt == "" || c.Body != "" || c.Author != "robot" {
		t.Errorf("removed = %+v", removed)
	}
	first := f.comments("?limit=1")
	if len(first.Data) != 1 || first.Data[0] != removed.Data || first.NextCursor == "" {
		t.Fatalf("first page = %+v", first)
	}
	second := f.comments("?limit=1&cursor=" + first.NextCursor)
	if len(second.Data) != 1 || second.Data[0].Body != "Thanks" || second.NextCursor != "" {
		t.Errorf("second page = %+v", second)
	}
	shown := decodeTicket(t, f.call(http.MethodGet, APIPrefix+"/tickets/GJ-1", boardsAlice, ""), http.StatusOK)
	if p := shown.Data.CommentPage; shown.Data.Comments != 1 || p == nil || len(p.Items) != 2 || p.Items[0] != removed.Data || p.NextCursor != "" {
		t.Errorf("shown = %d, %+v", shown.Data.Comments, p)
	}
}

func TestCommentRefusals(t *testing.T) {
	f := newTicketsFixture(t)
	decodeTicket(t, f.call(http.MethodPost, APIPrefix+"/boards/GJ/tickets", boardsAlice, `{"title":"T"}`), http.StatusCreated)
	decodeComment(t, f.call(http.MethodPost, APIPrefix+"/tickets/GJ-1/comments", boardsAlice, `{"body":"Mine"}`), http.StatusCreated)
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
		code                                 string
	}{
		{"no body", http.MethodPost, "/tickets/GJ-1/comments", boardsAlice, `{}`, http.StatusBadRequest, "invalid_input"},
		{"too large", http.MethodPost, "/tickets/GJ-1/comments", boardsAlice, `{"body":"` + strings.Repeat("x", 65537) + `"}`, http.StatusRequestEntityTooLarge, "too_large"},
		{"secret", http.MethodPost, "/tickets/GJ-1/comments", boardsAlice, `{"body":"ghp_` + strings.Repeat("aB3", 12) + `"}`, http.StatusUnprocessableEntity, "possible_secret"},
		{"add by a non-member", http.MethodPost, "/tickets/GJ-1/comments", boardsBob, `{"body":"x"}`, http.StatusNotFound, "not_found"},
		{"list by a non-member", http.MethodGet, "/tickets/GJ-1/comments", boardsBob, "", http.StatusNotFound, "not_found"},
		{"bad limit", http.MethodGet, "/tickets/GJ-1/comments?limit=201", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"bad cursor", http.MethodGet, "/tickets/GJ-1/comments?cursor=x", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
		{"edit by another account", http.MethodPatch, "/comments/1", boardsRobot, `{"body":"x","revision":1}`, http.StatusForbidden, "forbidden"},
		{"edit without a revision", http.MethodPatch, "/comments/1", boardsAlice, `{"body":"x"}`, http.StatusConflict, "conflict"},
		{"edit a bad ID", http.MethodPatch, "/comments/x", boardsAlice, `{"body":"x","revision":1}`, http.StatusBadRequest, "invalid_input"},
		{"remove by another agent", http.MethodDelete, "/comments/1", boardsRobot, "", http.StatusForbidden, "forbidden"},
		{"remove a missing comment", http.MethodDelete, "/comments/9", boardsAlice, "", http.StatusNotFound, "not_found"},
		{"remove a bad ID", http.MethodDelete, "/comments/0", boardsAlice, "", http.StatusBadRequest, "invalid_input"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, APIPrefix+c.path, c.account, c.payload)
			if rec.Code != c.status || decodeErr(t, rec).Error.Code != c.code {
				t.Errorf("status = %d, body %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.code)
			}
		})
	}
}
