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

type hostFlags struct {
	dataDir string
}

func (h *hostFlags) dir() (string, error) {
	if h.dataDir != "" {
		return h.dataDir, nil
	}
	dir, err := defaultDataDir()
	if err != nil {
		return "", fmt.Errorf("no default instance data folder (%w): pass --data-dir", err)
	}
	return dir, nil
}

func newServerCommand(a *app) *cobra.Command {
	host := &hostFlags{}
	server := &cobra.Command{
		Use:   "server",
		Short: "Run and manage the JobBoard instance on this host",
		Long: "Run and manage the JobBoard instance on this host. These commands work on the instance's data folder,\n" +
			"so they need access to it; --data-dir names it. They need no sign-in, except for a backup of a running\n" +
			"instance. restore needs the instance stopped, and import needs it stopped or in maintenance mode; the\n" +
			"other commands also work while it runs.",
		Example: "  jobboard server run\n" +
			"  jobboard server status --data-dir /srv/jobboard\n" +
			"  jobboard server backup",
		Args: cobra.NoArgs,
	}
	server.PersistentFlags().StringVar(&host.dataDir, "data-dir", "", dataDirUsage)
	server.AddCommand(newServerRunCommand(a, host))
	server.AddCommand(newServerStatusCommand(a, host))
	server.AddCommand(newServerBackupCommand(a, host))
	server.AddCommand(newServerRestoreCommand(a, host))
	server.AddCommand(newServerExportCommand(a, host))
	server.AddCommand(newServerImportCommand(a, host))
	server.AddCommand(newServerMaintenanceCommand(a, host))
	server.AddCommand(newServerRecoveryCodeCommand(a, host))
	server.AddCommand(newServerGitHubCommand(a, host))
	addTestServerCommands(server, a, host)
	return server
}

func newServerRunCommand(a *app, host *hostFlags) *cobra.Command {
	var profile string
	var port int
	cmd := &cobra.Command{
		Use:   "run",
		Short: "Run the instance in the foreground until interrupted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := host.dir()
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
	cmd.Flags().IntVar(&port, "port", instance.DefaultPort, "loopback port to listen on; 0 picks a free port; when not given, the port in instance.json is used")
	cmd.Flags().StringVar(&profile, "profile", "solo", "deployment profile; only solo for now (Team is on hold)")
	return cmd
}

func defaultDataDir() (string, error) {
	root, err := paths.SoloInstancesDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(root, instance.DefaultDirName), nil
}
