package instance

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/fsperm"
	instancesvc "github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	FileName         = "instance.json"
	SecretsDirName   = "secrets"
	BackupsDirName   = "backups"
	FileFormat       = 1
	DefaultHost      = "localhost"
	DefaultPort      = 7744
	DefaultDirName   = "default"
	ownerOnlyDirMode = 0o700
)

type Listen struct {
	Host string `json:"host"`
	Port int    `json:"port"`
}

type Paths struct {
	Data       string `json:"data"`
	TaskDB     string `json:"task_db"`
	SecurityDB string `json:"security_db"`
	Secrets    string `json:"secrets"`
	Backups    string `json:"backups"`
}

type GitHubApp struct {
	AppID          int64 `json:"app_id"`
	InstallationID int64 `json:"installation_id"`
}

type File struct {
	Format  int        `json:"format"`
	Profile string     `json:"profile"`
	Listen  Listen     `json:"listen"`
	Paths   Paths      `json:"paths"`
	GitHub  *GitHubApp `json:"github,omitempty"`
}

func ReadFile(dataDir string) (File, bool, error) {
	body, err := readDataFile(dataDir, FileName)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, false, nil
	}
	if err != nil {
		return File{}, false, fmt.Errorf("instance: read %s: %w", FileName, err)
	}
	var f File
	if err := json.Unmarshal(body, &f); err != nil {
		return File{}, false, fmt.Errorf("instance: parse %s: %w", FileName, err)
	}
	if f.Format > FileFormat {
		return File{}, false, fmt.Errorf("instance: %s has format %d, but this jobboard knows only up to %d", FileName, f.Format, FileFormat)
	}
	return f, true, nil
}

func WriteFile(dataDir string, f File) error {
	f.Format = FileFormat
	body, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return fmt.Errorf("instance: encode %s: %w", FileName, err)
	}
	return writeOwnerOnly(dataDir, FileName, append(body, '\n'))
}

func writeOwnerOnly(dir, fileName string, body []byte) error {
	tmp, err := os.CreateTemp(dir, fileName+".*.tmp")
	if err != nil {
		return fmt.Errorf("instance: write %s: %w", fileName, err)
	}
	name := tmp.Name()
	_, werr := tmp.Write(body)
	cerr := tmp.Close()
	if err := errors.Join(werr, cerr, ownerOnlyFile(name)); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("instance: write %s: %w", fileName, err)
	}
	if err := retrySoon(func() error { return os.Rename(name, filepath.Join(dir, fileName)) }); err != nil {
		_ = os.Remove(name)
		return fmt.Errorf("instance: write %s: %w", fileName, err)
	}
	return nil
}

func instancePaths(dataDir string, f File) (Paths, error) {
	paths := dataPaths(dataDir)
	if !strings.EqualFold(strings.TrimSpace(f.Profile), instancesvc.ProfileTeam) || f.Paths.Backups == "" {
		return paths, nil
	}
	if !filepath.IsAbs(f.Paths.Backups) {
		return Paths{}, fmt.Errorf("instance: %s: the backups folder %q must be an absolute path", FileName, f.Paths.Backups)
	}
	paths.Backups = filepath.Clean(f.Paths.Backups)
	return paths, nil
}

func dataPaths(dataDir string) Paths {
	return Paths{
		Data:       dataDir,
		TaskDB:     filepath.Join(dataDir, store.TaskFileName),
		SecurityDB: filepath.Join(dataDir, store.SecurityFileName),
		Secrets:    filepath.Join(dataDir, SecretsDirName),
		Backups:    filepath.Join(dataDir, BackupsDirName),
	}
}

func makeOwnerOnlyDir(dir string, logger *slog.Logger) error {
	_, statErr := os.Stat(dir)
	existed := statErr == nil
	if err := os.MkdirAll(dir, ownerOnlyDirMode); err != nil {
		return err
	}
	changed, err := fsperm.OwnerOnlyDir(dir)
	if err != nil {
		return err
	}
	if existed && changed {
		logger.Warn("tightened folder permissions to owner-only", "path", dir)
	}
	return nil
}

func ownerOnlyFile(name string) error {
	_, err := fsperm.OwnerOnlyFile(name)
	return err
}

func readDataFile(dataDir, name string) ([]byte, error) {
	root, err := os.OpenRoot(dataDir)
	if err != nil {
		return nil, err
	}
	body, err := root.ReadFile(name)
	return body, errors.Join(err, root.Close())
}
