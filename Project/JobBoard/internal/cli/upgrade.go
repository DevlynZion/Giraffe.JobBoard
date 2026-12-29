package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/update"
)

const (
	clientConfigFile = "config.json"
	updateCheckFile  = "update-check"
	updateCheckWait  = 3 * time.Second
	upgradeWait      = 15 * time.Minute
	notByProgram     = "the command changes the jobboard program on this machine, not a board"
	noUpdateCheck    = "jobboard/no-update-check"
)

type clientConfig struct {
	UpdateCheck *bool `json:"update_check"`
}

type upgradeData struct {
	Version         string `json:"version"`
	PreviousVersion string `json:"previous_version"`
	Upgraded        bool   `json:"upgraded"`
	Program         string `json:"program"`
}

func newUpgradeCommand(a *app) *cobra.Command {
	return withoutUpdateCheck(&cobra.Command{
		Use:   "upgrade",
		Short: "Install the latest release of jobboard on this machine",
		Long: "Download the latest release from GitHub, check its signature and checksum, and replace this program with\n" +
			"it. When a check fails nothing changes, and no option skips the checks. No GitHub account is used.\n\n" +
			"jobboard also looks for a new release by itself, at most once a day, and only tells you about it. To turn\n" +
			`that off, put {"update_check": false} in ` + clientConfigFile + " in the user configuration folder.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseBoard(cmd, notByProgram); err != nil {
				return err
			}
			interruptible, stop := a.interrupts(cmd.Context())
			defer stop()
			ctx, cancel := context.WithTimeout(interruptible, upgradeWait)
			defer cancel()
			return a.upgrade(ctx)
		},
	})
}

func (a *app) upgrade(ctx context.Context) error {
	current, ok := update.ParseVersion(a.info.Version)
	if !ok {
		return &client.Error{Code: contract.Conflict, Message: fmt.Sprintf(
			"nothing changed: this jobboard is a development build (%s), not a release; install a release from the project page", a.info.Version)}
	}
	program, err := a.programFile()
	if err != nil {
		return err
	}
	latest, err := a.releases.Latest(ctx)
	if errors.Is(err, update.ErrNoRelease) {
		return &client.Error{Code: contract.NotFound, Message: "nothing changed: " + err.Error()}
	}
	if err != nil {
		return fmt.Errorf("nothing changed: look for the latest release: %w", err)
	}
	data := upgradeData{Version: current.String(), PreviousVersion: current.String(), Program: program}
	if !current.OlderThan(latest.Version) {
		return a.out.Message(fmt.Sprintf("jobboard %s is up to date; the latest release is %s", current, latest.Version), data)
	}
	a.out.Notice(fmt.Sprintf("downloading jobboard %s", latest.Version))
	body, err := a.releases.Download(ctx, latest)
	if err != nil {
		return fmt.Errorf("nothing changed: %w", err)
	}
	update.CleanUp(program)
	if err := update.Replace(program, body); err != nil {
		return fmt.Errorf("the program was not replaced: %w", err)
	}
	data.Version, data.Upgraded = latest.Version.String(), true
	if solos, err := soloInstances(); err == nil && len(solos) > 0 {
		a.out.Notice("an instance that is running keeps the old version until you restart it: jobboard instance stop, then jobboard instance start")
	}
	return a.out.Message(fmt.Sprintf("Upgraded jobboard from %s to %s", current, latest.Version), data)
}

func (a *app) programFile() (string, error) {
	program, err := a.program()
	if err == nil {
		program, err = filepath.EvalSymlinks(program)
	}
	if err != nil {
		return "", fmt.Errorf("find the jobboard program: %w", err)
	}
	return program, nil
}

func withoutUpdateCheck(cmd *cobra.Command) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[noUpdateCheck] = "true"
	return cmd
}

func checksForUpdates(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if c.Hidden || c.Annotations[noUpdateCheck] != "" {
			return false
		}
	}
	return true
}

func (a *app) updateNotice(cmd *cobra.Command) {
	current, released := update.ParseVersion(a.info.Version)
	if !released || a.out.Quiet || !checksForUpdates(cmd) {
		return
	}
	dir, err := paths.ConfigDir()
	if err != nil {
		return
	}
	wanted, configErr := updateCheckWanted(dir)
	if (configErr == nil && !wanted) || !takeNotice(dir, updateCheckFile, a.now()) {
		return
	}
	if configErr != nil {
		a.out.Notice("jobboard does not look for new releases, because its configuration cannot be read: " + configErr.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckWait)
	defer cancel()
	latest, err := a.releases.Latest(ctx)
	if err == nil && current.OlderThan(latest.Version) {
		a.out.Notice(fmt.Sprintf("jobboard %s is available, and this is %s; install it with: jobboard upgrade", latest.Version, current))
	}
}

func updateCheckWanted(dir string) (bool, error) {
	path := filepath.Join(dir, clientConfigFile)
	body, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	var config clientConfig
	if err := json.Unmarshal([]byte(strings.TrimPrefix(string(body), "\ufeff")), &config); err != nil {
		return false, fmt.Errorf("%s: %w", path, err)
	}
	return config.UpdateCheck == nil || *config.UpdateCheck, nil
}
