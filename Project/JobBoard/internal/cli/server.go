package cli

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/api"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/paths"
)

const dataDirUsage = "instance data folder (default: the per-user Solo instances folder, \"default\")"

var runInstance = instance.Run

type serverRunData struct {
	Status string `json:"status"`
}

func newServerCommand(a *app) *cobra.Command {
	server := &cobra.Command{
		Use:   "server",
		Short: "Run and manage the JobBoard instance on this host",
		Args:  cobra.NoArgs,
	}
	server.AddCommand(newServerRunCommand(a))
	server.AddCommand(newServerRecoveryCodeCommand(a))
	server.AddCommand(newServerMaintenanceCommand(a))
	server.AddCommand(newServerRestoreCommand(a))
	return server
}

func newServerRunCommand(a *app) *cobra.Command {
	var dataDir, profile string
	var port int
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the instance in the foreground until interrupted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := dataDirOrDefault(dataDir)
			if err != nil {
				return err
			}
			cfg := instance.Config{
				DataDir:    dir,
				Profile:    profile,
				AppVersion: a.info.Version,
				Stdout:     cmd.OutOrStdout(),
				Logger:     api.NewLogger(cmd.ErrOrStderr(), false),
			}
			if cmd.Flags().Changed("port") {
				cfg.Port = &port
			}
			parent := cmd.Context()
			if parent == nil {
				parent = context.Background()
			}
			ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
			defer stop()
			if !a.out.JSON {
				return runInstance(ctx, cfg)
			}
			cfg.Stdout = cmd.ErrOrStderr()
			if err := runInstance(ctx, cfg); err != nil {
				return err
			}
			return a.out.Message("", serverRunData{Status: "stopped"})
		},
	}
	cmd.Flags().StringVar(&dataDir, "data-dir", "", dataDirUsage)
	cmd.Flags().IntVar(&port, "port", instance.DefaultPort, "loopback port to listen on; 0 picks a free port; when not given, the port in instance.json is used")
	cmd.Flags().StringVar(&profile, "profile", "solo", "deployment profile; only solo for now (Team is on hold)")
	return cmd
}

func dataDirOrDefault(dir string) (string, error) {
	if dir != "" {
		return dir, nil
	}
	dir, err := defaultDataDir()
	if err != nil {
		return "", fmt.Errorf("no default instance data folder (%w): pass --data-dir", err)
	}
	return dir, nil
}

func defaultDataDir() (string, error) {
	root, err := paths.SoloInstancesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, instance.DefaultDirName), nil
}
