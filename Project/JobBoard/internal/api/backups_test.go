package api

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
)

func newBackupsFixture(t *testing.T) *boardsFixture {
	t.Helper()
	f := newBoardsFixture(t)
	dataDir := filepath.Dir(f.store.Task.Path)
	backups := backup.New(f.store, write.New(f.store, time.Now), f.stepUps, dataDir, filepath.Join(dataDir, "backups"))
	backups.Logger = quietLogger()
	h, err := buildHandler(quietLogger(), Deps{StepUps: f.stepUps, Backups: backups}, openapiFragments(), registered())
	if err != nil {
		t.Fatal(err)
	}
	h.authn = boardsAuthenticator{}
	f.handler = h
	return f
}

func (f *boardsFixture) backups() []backupView {
	f.t.Helper()
	rec := f.call(http.MethodGet, backupsPath, boardsAlice, "", "")
	var body struct {
		Data []backupView `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || rec.Code != http.StatusOK || body.Data == nil {
		f.t.Fatalf("list: status %d, body %s (%v)", rec.Code, rec.Body.String(), err)
	}
	return body.Data
}

func TestTakeAndListBackupsOverHTTP(t *testing.T) {
	f := newBackupsFixture(t)
	if got := f.backups(); len(got) != 0 {
		t.Fatalf("backups = %+v, want none", got)
	}
	rec := f.admin(http.MethodPost, backupsPath, "")
	var created struct {
		Data    backupView `json:"data"`
		ActedAs string     `json:"acted_as"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil || rec.Code != http.StatusCreated {
		t.Fatalf("create: status %d, body %s (%v)", rec.Code, rec.Body.String(), err)
	}
	b := created.Data
	if created.ActedAs != "alice" || b.Kind != "manual" || len(b.SHA256) != 64 || b.SizeBytes == 0 || b.FinishedAt == "" || b.Epoch != 1 || b.SchemaVersion < 1 || b.Error != "" {
		t.Errorf("created = %+v", created)
	}
	if got := f.backups(); len(got) != 1 || got[0] != b {
		t.Errorf("backups = %+v, want %+v", got, b)
	}
}

func TestBackupRefusalsOverHTTP(t *testing.T) {
	f := newBackupsFixture(t)
	for _, c := range []struct {
		name, method, account string
		status                int
	}{
		{"agent lists", http.MethodGet, boardsRobot, http.StatusForbidden},
		{"agent takes one", http.MethodPost, boardsRobot, http.StatusForbidden},
		{"no caller", http.MethodGet, "", http.StatusUnauthorized},
	} {
		rec := f.call(c.method, backupsPath, c.account, "", "")
		if rec.Code != c.status || decodeErr(t, rec).Error.Code == "step_up_required" {
			t.Errorf("%s: status %d, body %s, want %d", c.name, rec.Code, rec.Body.String(), c.status)
		}
	}
}

func TestBackupsWithoutServiceIsInternal(t *testing.T) {
	h, _ := newTestHandler(t)
	if rec := do(t, h, http.MethodGet, backupsPath, nil, nil); rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}
