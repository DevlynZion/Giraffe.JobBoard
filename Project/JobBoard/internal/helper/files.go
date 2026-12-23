package helper

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/filelock"
)

const (
	sessionsFolder = "sessions"
	pidSuffix      = ".pid"
	lockSuffix     = ".pid.lock"
	atRiskSuffix   = ".at-risk"
	atRiskTmp      = ".at-risk.tmp"
	folderMode     = 0o700
	fileMode       = 0o600
)

var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

type Mark struct {
	WorktreeUID   string    `json:"worktree_uid"`
	LastHeartbeat time.Time `json:"last_heartbeat"`
	StaleAt       time.Time `json:"stale_at"`
}

type sessionFiles struct {
	base string
}

func filesOf(configDir, sessionID string) sessionFiles {
	return sessionFiles{base: filepath.Join(configDir, sessionsFolder, sessionID)}
}

func (f sessionFiles) reserve() (release func(), err error) {
	if err := os.MkdirAll(filepath.Dir(f.base), folderMode); err != nil {
		return nil, fmt.Errorf("helper: create the sessions folder: %w", err)
	}
	unlock, err := filelock.TryLock(f.base + lockSuffix)
	if err != nil {
		return nil, fmt.Errorf("helper: lock the agent session: %w", err)
	}
	release = func() {
		_ = os.Remove(f.base + pidSuffix)
		f.dropLock(unlock)
	}
	if err := os.WriteFile(f.base+pidSuffix, []byte(strconv.Itoa(os.Getpid())+"\n"), fileMode); err != nil {
		release()
		return nil, fmt.Errorf("helper: write the pid file: %w", err)
	}
	return release, nil
}

func (f sessionFiles) helperRuns() bool {
	unlock, err := filelock.TryLock(f.base + lockSuffix)
	if err != nil {
		return errors.Is(err, filelock.ErrLocked)
	}
	f.dropLock(unlock)
	return false
}

func (f sessionFiles) dropLock(unlock func() error) {
	removed := os.Remove(f.base+lockSuffix) == nil
	_ = unlock()
	if !removed {
		_ = os.Remove(f.base + lockSuffix)
	}
}

func (f sessionFiles) mark(m Mark) error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	tmp := f.base + atRiskTmp
	err = os.WriteFile(tmp, append(body, '\n'), fileMode)
	if err == nil {
		err = os.Rename(tmp, f.base+atRiskSuffix)
	}
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}

func (f sessionFiles) unmark() error {
	err := os.Remove(f.base + atRiskSuffix)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func AtRisk(configDir string, now time.Time) ([]Mark, error) {
	entries, err := os.ReadDir(filepath.Join(configDir, sessionsFolder))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("helper: read the sessions folder: %w", err)
	}
	var marks []Mark
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), atRiskSuffix)
		if !ok {
			continue
		}
		files := filesOf(configDir, id)
		body, err := os.ReadFile(filepath.Clean(files.base + atRiskSuffix))
		if err != nil {
			continue
		}
		var m Mark
		if json.Unmarshal(body, &m) != nil {
			continue
		}
		if !now.Before(m.StaleAt) && !files.helperRuns() {
			_ = files.unmark()
			_ = os.Remove(files.base + pidSuffix)
			continue
		}
		marks = append(marks, m)
	}
	return marks, nil
}
