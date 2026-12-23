package cli

import (
	"fmt"

	"github.com/spf13/cobra"
)

type versionData struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Built   string `json:"built"`
}

func newVersionCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the version, commit and build date",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return a.out.Message(
				fmt.Sprintf("jobboard %s\ncommit: %s\nbuilt: %s", a.info.Version, a.info.Commit, a.info.Date),
				versionData{Version: a.info.Version, Commit: a.info.Commit, Built: a.info.Date},
			)
		},
	}
}
