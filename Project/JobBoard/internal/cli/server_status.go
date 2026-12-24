package cli

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

const (
	hostRunning      = "running"
	hostNotAnswering = "not_answering"
	hostStopped      = "stopped"

	hostAnswerWait = 5 * time.Second
)

type serverStatusData struct {
	State       string      `json:"state"`
	Name        string      `json:"name,omitempty"`
	Address     string      `json:"address"`
	Profile     string      `json:"profile,omitempty"`
	Epoch       int64       `json:"epoch,omitempty"`
	Maintenance *bool       `json:"maintenance,omitempty"`
	LastBackup  *backupData `json:"last_backup,omitempty"`
	DataDir     string      `json:"data_dir"`
}

func newServerStatusCommand(a *app, host *hostFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether the instance runs, its address, epoch, maintenance mode and last backup",
		Long: "Show whether the instance runs, its address, profile, epoch and maintenance mode, and the newest\n" +
			"successful backup that still has its files. It succeeds for a stopped instance too; with --json,\n" +
			"state is running, stopped or not_answering (the data folder is in use, but nothing answers).\n" +
			"While a start, stop, backup or restore is under way, it shows only the state, address and data folder.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := host.dir()
			if err != nil {
				return err
			}
			status, err := instance.Inspect(cmd.Context(), dir, a.info.Version)
			if err != nil {
				return err
			}
			state := hostStopped
			if status.InUse {
				state = hostRunning
				if a.checkHostAnswers(cmd.Context(), status) != nil {
					state = hostNotAnswering
				}
			}
			data := serverStatusData{
				State: state, Name: status.Name, Address: status.Address, Profile: status.Profile, Epoch: status.Epoch,
				DataDir: status.DataDir,
			}
			if status.Serving || !status.InUse {
				data.Maintenance = &status.Maintenance
			}
			if b := status.LastBackup; b != nil {
				data.LastBackup = hostBackup(*b)
			}
			return a.out.Message(describeHost(data), data)
		},
	}
}

func (a *app) checkHostAnswers(parent context.Context, host instance.HostStatus) error {
	if host.InUse && !host.Serving {
		return &client.Error{Code: contract.ConnectionError, Message: notAnswering(host.Address)}
	}
	ctx, cancel := context.WithTimeout(parent, hostAnswerWait)
	defer cancel()
	found, err := a.fetchInstance(ctx, host.Address)
	if err == nil && found.UID != host.UID {
		err = errors.New("another instance answers there")
	}
	if err != nil {
		return &client.Error{Code: contract.ConnectionError, Message: notAnswering(host.Address), Err: err}
	}
	return nil
}

func notAnswering(address string) string {
	return "the data folder is in use, but the instance does not answer at " + address +
		"; it may be starting or stopping, or a backup or restore may be running"
}

func describeHost(d serverStatusData) string {
	state := "running at " + d.Address
	switch d.State {
	case hostStopped:
		state = "not running (address when it runs: " + d.Address + ")"
	case hostNotAnswering:
		state = notAnswering(d.Address)
	}
	if d.Maintenance == nil {
		return fmt.Sprintf("%s\ndata folder: %s", state, d.DataDir)
	}
	maintenance := "off"
	if *d.Maintenance {
		maintenance = "on"
	}
	last := "none"
	if b := d.LastBackup; b != nil {
		last = fmt.Sprintf("%s (%s) in %s", b.StartedAt.Local().Format(time.RFC3339), b.Kind, b.Path)
	}
	return fmt.Sprintf("%s: %s\nprofile: %s\nepoch: %d\nmaintenance: %s\nlast backup: %s\ndata folder: %s",
		sanitize.Line(d.Name), state, d.Profile, d.Epoch, maintenance, last, d.DataDir)
}
