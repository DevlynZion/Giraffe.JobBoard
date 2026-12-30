package instance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/github"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/errs"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/service/write"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/store"
)

const (
	GitHubKeyFileName = "github-app.pem"
	EventGitHubSetApp = "github.set_app"
)

var errNeverStarted = errs.With(errs.ErrNotFound, errs.Details{Field: "instance", Reason: "this data folder has no instance yet; start it once with jobboard server run"})

type gitHubAppDetails struct {
	OnHost         bool  `json:"on_host"`
	AppID          int64 `json:"app_id"`
	InstallationID int64 `json:"installation_id"`
}

func GitHubKeyPath(dataDir string) string {
	return filepath.Join(dataDir, SecretsDirName, GitHubKeyFileName)
}

func SetGitHubApp(ctx context.Context, dataDir string, app GitHubApp, keyPEM []byte, appVersion string) (err error) {
	if _, err := github.NewCredential(app.AppID, app.InstallationID, keyPEM); err != nil {
		return err
	}
	dataDir, err = existingDataDir(dataDir)
	if err != nil {
		return err
	}
	unlock, err := lockDataDir(ctx, dataDir)
	switch {
	case err == nil:
		defer func() { err = errors.Join(err, unlock()) }()
	case !errors.Is(err, ErrRunning) || !serving(dataDir):
		return err
	}
	file, found, err := ReadFile(dataDir)
	if err != nil {
		return err
	}
	if !found {
		return errNeverStarted
	}
	if err := recordGitHubApp(ctx, dataDir, app, appVersion); err != nil {
		return err
	}
	secrets := filepath.Join(dataDir, SecretsDirName)
	if err := makeOwnerOnlyDir(secrets, slog.New(slog.DiscardHandler)); err != nil {
		return fmt.Errorf("instance: create secrets folder: %w", err)
	}
	if err := writeOwnerOnly(secrets, GitHubKeyFileName, keyPEM); err != nil {
		return err
	}
	file.GitHub = &app
	return WriteFile(dataDir, file)
}

func recordGitHubApp(ctx context.Context, dataDir string, app GitHubApp, appVersion string) (err error) {
	details, err := json.Marshal(gitHubAppDetails{OnHost: true, AppID: app.AppID, InstallationID: app.InstallationID})
	if err != nil {
		return fmt.Errorf("instance: GitHub App event details: %w", err)
	}
	st, err := store.Open(ctx, dataDir, store.Options{AppVersion: appVersion, ExistingOnly: true})
	if err != nil {
		return fmt.Errorf("instance: open data folder %q: %w", dataDir, err)
	}
	defer func() {
		if cerr := st.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("instance: close stores: %w", cerr))
		}
	}()
	return st.SecurityWrite(ctx, func(sec *store.Security) error {
		return sec.AppendEvent(ctx, store.SecurityEvent{
			At: time.Now(), Event: EventGitHubSetApp, Interface: string(write.InterfaceCLI), Details: details,
		})
	})
}

func gitHubConfigured(dataDir string) bool {
	file, _, err := ReadFile(dataDir)
	if err != nil || file.GitHub == nil {
		return false
	}
	_, err = os.Stat(GitHubKeyPath(dataDir))
	return err == nil
}

func gitHubCredential(dataDir string) github.Source {
	return func() (github.Credential, error) {
		file, _, err := ReadFile(dataDir)
		if err != nil {
			return github.Credential{}, err
		}
		if file.GitHub == nil {
			return github.Credential{}, github.ErrNotConfigured
		}
		key, err := readDataFile(filepath.Join(dataDir, SecretsDirName), GitHubKeyFileName)
		if errors.Is(err, fs.ErrNotExist) {
			return github.Credential{}, fmt.Errorf("instance: %s is missing: %w", GitHubKeyPath(dataDir), github.ErrNotConfigured)
		}
		if err != nil {
			return github.Credential{}, fmt.Errorf("instance: read %s: %w", GitHubKeyFileName, err)
		}
		credential, err := github.NewCredential(file.GitHub.AppID, file.GitHub.InstallationID, key)
		if err != nil {
			return github.Credential{}, fmt.Errorf("instance: the GitHub App in %s and %s: %w", FileName, GitHubKeyFileName, err)
		}
		return credential, nil
	}
}
