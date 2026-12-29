package api

import (
	"encoding/hex"
	"errors"
	"net/http"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/auth"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/backup"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
)

const (
	backupsPath        = APIPrefix + "/backups"
	BackupWriteTimeout = 10 * time.Minute
)

var errBackupsNotConfigured = errors.New("api: the backup service is not configured")

func init() {
	Register(func(r *Router) {
		deps := r.Deps()
		r.Get(backupsPath, listBackupsHandler(deps))
		r.Handle(Route{Method: http.MethodPost, Pattern: backupsPath, Handler: createBackupHandler(deps), WriteTimeout: BackupWriteTimeout})
	})
}

type backupView struct {
	ID            int64  `json:"id"`
	Kind          string `json:"kind"`
	Path          string `json:"path"`
	StartedAt     string `json:"started_at"`
	FinishedAt    string `json:"finished_at,omitempty"`
	SizeBytes     int64  `json:"size_bytes,omitempty"`
	SHA256        string `json:"sha256,omitempty"`
	SchemaVersion int64  `json:"schema_version"`
	Epoch         int64  `json:"epoch"`
	Error         string `json:"error,omitempty"`
}

func viewBackup(b backup.Backup) backupView {
	return backupView{
		ID:            b.ID,
		Kind:          string(b.Kind),
		Path:          b.Path,
		StartedAt:     formatTime(b.StartedAt),
		FinishedAt:    optionalTimestamp(b.FinishedAt),
		SizeBytes:     b.SizeBytes,
		SHA256:        hex.EncodeToString(b.SHA256),
		SchemaVersion: b.SchemaVersion,
		Epoch:         b.Epoch,
		Error:         b.Error,
	}
}

func backupCaller(w http.ResponseWriter, r *http.Request, deps Deps) (auth.Principal, bool) {
	principal, ok := auth.PrincipalFrom(r.Context())
	if !ok {
		WriteError(w, r, errs.ErrIdentityNotResolved)
		return auth.Principal{}, false
	}
	if deps.Backups == nil {
		WriteError(w, r, errBackupsNotConfigured)
		return auth.Principal{}, false
	}
	return principal, true
}

func listBackupsHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := backupCaller(w, r, deps)
		if !ok {
			return
		}
		backups, err := deps.Backups.List(r.Context(), principal)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		views := make([]backupView, 0, len(backups))
		for _, b := range backups {
			views = append(views, viewBackup(b))
		}
		WriteData(w, http.StatusOK, views)
	}
}

func createBackupHandler(deps Deps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		principal, ok := backupCaller(w, r, deps)
		if !ok {
			return
		}
		raw, err := peekBody(r)
		if err != nil {
			WriteError(w, r, err)
			return
		}
		b, err := deps.Backups.Create(r.Context(), boardActor(r, principal, raw))
		if err != nil {
			WriteError(w, r, err)
			return
		}
		WriteActed(w, http.StatusCreated, viewBackup(b), principal.Name)
	}
}
