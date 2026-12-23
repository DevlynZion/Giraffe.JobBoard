package api

import (
	"net/http"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/board"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/clearout"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newClearoutsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	for _, q := range []string{
		`INSERT INTO board (id, key, name, created_at, updated_at) VALUES (1, 'GJ', 'Giraffe', 1, 1), (2, 'ZB', 'Zebra', 1, 1)`,
		`INSERT INTO board_member (board_id, account_id, added_at) VALUES (1, 1, 1), (1, 3, 1), (2, 1, 1)`,
		`INSERT INTO ticket (id, board_id, number, title, stage, closed, closed_at, rank, created_at, updated_at) VALUES (1, 1, 1, 'Old', 'done', 1, 1000, 'a', 1, 1), (2, 1, 2, 'Open', 'done', 0, NULL, 'b', 1, 1)`,
	} {
		if _, err := f.store.Task.Writer.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	pipeline := write.New(f.store, time.Now)
	dataDir := filepath.Dir(f.store.Task.Path)
	backups := backup.New(f.store, pipeline, f.stepUps, dataDir, filepath.Join(dataDir, "backups"))
	backups.Logger = quietLogger()
	deps := Deps{
		StepUps:   f.stepUps,
		Boards:    board.New(f.store, pipeline, f.stepUps),
		Clearouts: clearout.New(f.store, pipeline, f.stepUps, backups, func() int64 { return 5000 }),
	}
	h, err := buildHandler(quietLogger(), deps, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

var clearoutTimes = regexp.MustCompile(`"(created_at|undone_at)":"[^"]+"`)

func TestClearoutPreviewRunAndUndoOverHTTP(t *testing.T) {
	f := newClearoutsFixture(t)
	const path = APIPrefix + "/boards/GJ/clearouts"
	rec := f.call(http.MethodPost, path+"/preview", boardsAlice, `{"closed_before":"2026-06-01"}`, "")
	want := `{"data":{"board":"GJ","closed_before":"2026-06-01T00:00:00Z","all":false,"tickets":1,"epics":0,"oldest_closed_at":"1970-01-01T00:00:01Z","newest_closed_at":"1970-01-01T00:00:01Z","description":"Clear out 1 closed ticket on board GJ, closed before 1 June 2026"}}`
	if rec.Code != http.StatusOK || rec.Body.String() != want+"\n" {
		t.Errorf("preview: status %d, body %s, want %s", rec.Code, rec.Body.String(), want)
	}
	rec = f.admin(http.MethodPost, path, `{"closed_before":"2026-06-01T00:00:00Z","expected":{"tickets":1,"epics":0}}`)
	want = `{"data":{"id":1,"board":"GJ","closed_before":"2026-06-01T00:00:00Z","tickets":1,"epics":0,"created_at":"*","grace_seconds":604800},"acted_as":"alice"}`
	if got := clearoutTimes.ReplaceAllString(rec.Body.String(), `"$1":"*"`); rec.Code != http.StatusCreated || got != want+"\n" {
		t.Errorf("run: status %d, body %s, want %s", rec.Code, got, want)
	}
	rec = f.admin(http.MethodPost, APIPrefix+"/clearouts/1/undo", "")
	want = `{"data":{"id":1,"board":"GJ","closed_before":"2026-06-01T00:00:00Z","tickets":1,"epics":0,"created_at":"*","undone_at":"*"},"acted_as":"alice"}`
	if got := clearoutTimes.ReplaceAllString(rec.Body.String(), `"$1":"*"`); rec.Code != http.StatusOK || got != want+"\n" {
		t.Errorf("undo: status %d, body %s, want %s", rec.Code, got, want)
	}
	rec = f.admin(http.MethodPost, path, `{"all":true,"expected":{"tickets":1,"epics":0}}`)
	if rec.Code != http.StatusCreated {
		t.Errorf("run for all: status %d, body %s", rec.Code, rec.Body.String())
	}
}

func TestClearoutRefusalsOverHTTP(t *testing.T) {
	f := newClearoutsFixture(t)
	const path = APIPrefix + "/boards/GJ/clearouts"
	for _, c := range []struct {
		name, method, path, account, payload string
		status                               int
	}{
		{"agent previews", http.MethodPost, path + "/preview", boardsRobot, `{"all":true}`, http.StatusForbidden},
		{"agent runs", http.MethodPost, path, boardsRobot, `{"all":true,"expected":{"tickets":1,"epics":0}}`, http.StatusForbidden},
		{"agent undoes", http.MethodPost, APIPrefix + "/clearouts/1/undo", boardsRobot, "", http.StatusForbidden},
		{"no caller", http.MethodPost, path + "/preview", "", `{"all":true}`, http.StatusUnauthorized},
		{"no choice", http.MethodPost, path + "/preview", boardsAlice, `{}`, http.StatusBadRequest},
		{"bad JSON", http.MethodPost, path + "/preview", boardsAlice, `{`, http.StatusBadRequest},
		{"unknown board", http.MethodPost, APIPrefix + "/boards/XX/clearouts/preview", boardsAlice, `{"all":true}`, http.StatusNotFound},
		{"no counts", http.MethodPost, path, boardsAlice, `{"all":true}`, http.StatusBadRequest},
		{"an age does not run", http.MethodPost, path, boardsAlice, `{"older_than":"7d","expected":{"tickets":1,"epics":0}}`, http.StatusBadRequest},
		{"other counts", http.MethodPost, path, boardsAlice, `{"all":true,"expected":{"tickets":2,"epics":0}}`, http.StatusConflict},
		{"unknown clear-out", http.MethodPost, APIPrefix + "/clearouts/9/undo", boardsAlice, "", http.StatusNotFound},
		{"bad clear-out ID", http.MethodPost, APIPrefix + "/clearouts/x/undo", boardsAlice, "", http.StatusNotFound},
		{"agent deletes a board", http.MethodDelete, APIPrefix + "/boards/ZB", boardsRobot, "", http.StatusForbidden},
		{"board with tickets", http.MethodDelete, APIPrefix + "/boards/GJ", boardsAlice, "", http.StatusConflict},
	} {
		t.Run(c.name, func(t *testing.T) {
			rec := f.call(c.method, c.path, c.account, c.payload, "")
			if rec.Code != c.status || decodeErr(t, rec).Error.Code == "step_up_required" {
				t.Errorf("status = %d, body %s, want %d", rec.Code, rec.Body.String(), c.status)
			}
		})
	}
}

func TestDeleteABoardOverHTTP(t *testing.T) {
	f := newClearoutsFixture(t)
	if b := decodeBoard(t, f.admin(http.MethodDelete, APIPrefix+"/boards/ZB", ""), http.StatusOK); b.Data.Key != "ZB" || b.ActedAs != "alice" {
		t.Errorf("deleted = %+v", b)
	}
	if rec := f.call(http.MethodGet, APIPrefix+"/boards/ZB", boardsAlice, "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("get after delete: status %d", rec.Code)
	}
}

func TestClearoutsWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodPost, APIPrefix+"/boards/GJ/clearouts/preview", body(`{"all":true}`), withKey()); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
