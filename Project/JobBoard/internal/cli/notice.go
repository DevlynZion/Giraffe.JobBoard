package cli

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

const (
	noticeFile     = "version-notice"
	noticeInterval = 24 * time.Hour
)

func (a *app) versionNotice(failed error) {
	if a.connected == nil || a.out.Quiet || failed != nil && output.CodeOf(failed) == contract.ClientTooOld {
		return
	}
	notice := a.connected.Compatibility().Notice()
	if notice == "" {
		return
	}
	dir, err := paths.ConfigDir()
	if err == nil && takeNotice(dir, noticeFile, a.now()) {
		a.out.Notice(notice)
	}
}

func takeNotice(dir, file string, now time.Time) bool {
	path := filepath.Join(dir, file)
	release, err := filelock.TryLock(path + ".lock")
	if err != nil {
		return false
	}
	defer func() { _ = release() }()
	if raw, err := os.ReadFile(filepath.Clean(path)); err == nil {
		last, err := time.Parse(time.RFC3339, strings.TrimSpace(string(raw)))
		if err == nil && !last.After(now) && now.Sub(last) < noticeInterval {
			return false
		}
	}
	return os.WriteFile(path, []byte(now.UTC().Format(time.RFC3339)+"\n"), 0o600) == nil
}
