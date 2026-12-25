package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/instance"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/sanitize"
)

type exportData struct {
	Path          string   `json:"path"`
	FormatVersion int      `json:"format_version"`
	Scope         string   `json:"scope"`
	Boards        []string `json:"boards"`
}

type importData struct {
	InstanceUID     string           `json:"instance_uid"`
	Boards          []string         `json:"boards"`
	AccountsAdded   []string         `json:"accounts_added"`
	AccountsMatched []string         `json:"accounts_matched"`
	Settings        []string         `json:"instance_settings"`
	Rows            map[string]int64 `json:"rows"`
}

func newServerExportCommand(a *app, host *hostFlags) *cobra.Command {
	var board string
	cmd := &cobra.Command{
		Use:   "export <folder>",
		Short: "Export the instance, or one board, to move it to another instance",
		Long: "Export the instance, or one board, to a new or empty folder, to import it into another instance with\n" +
			"jobboard server import. The instance may be running. Tokens, passkeys and other credentials are never\n" +
			"exported, but all tickets, texts and account names are. The history also names worktree IDs and\n" +
			"folders, token labels and the reasons why accounts were disabled. Keep the folder private.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := host.dir()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			if cmd.Flags().Changed("board") && strings.TrimSpace(board) == "" {
				return fmt.Errorf("--board needs a board key")
			}
			out, err := instance.Export(ctx, dir, board, args[0], a.info.Version)
			if err != nil {
				return err
			}
			m := out.Manifest
			return a.out.Message(
				fmt.Sprintf("Exported %s to %s", boardList(m.Boards), sanitize.Line(out.Path)),
				exportData{Path: out.Path, FormatVersion: m.FormatVersion, Scope: m.Scope, Boards: m.Boards},
			)
		},
	}
	cmd.Flags().StringVar(&board, "board", "", "key of the only board to export; without it the whole instance is exported")
	return cmd
}

func newServerImportCommand(a *app, host *hostFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "import <folder>",
		Short: "Import an export of another instance",
		Long: "Import an export made with jobboard server export into this instance, which must be stopped or in\n" +
			"maintenance mode. Boards keep their keys and ticket numbers; a key that this instance has or had is\n" +
			"refused. Accounts with a name that this instance knows are taken to be the same account, the others are\n" +
			"added without credentials. Everything is imported, or nothing.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			dir, err := host.dir()
			if err != nil {
				return err
			}
			ctx := cmd.Context()
			if ctx == nil {
				ctx = context.Background()
			}
			out, err := instance.Import(ctx, dir, args[0], a.info.Version)
			if err != nil {
				return err
			}
			text := fmt.Sprintf("Imported %s with %d tickets.", boardList(out.Boards), out.Rows["ticket"])
			if len(out.AccountsMatched) > 0 {
				text += "\nTaken to be the same accounts here: " + sanitize.Line(strings.Join(out.AccountsMatched, ", "))
			}
			if len(out.AccountsAdded) > 0 {
				text += "\nAdded without credentials: " + sanitize.Line(strings.Join(out.AccountsAdded, ", ")) +
					"\nA human among them signs in with a code from jobboard server recovery-code <account>; agents enroll again."
			}
			if out.HumansAdded {
				text += "\nThe added humans are now members of every board of this instance."
			}
			if len(out.Settings) > 0 {
				text += "\nInstance settings taken over: " + strings.Join(out.Settings, ", ")
			}
			return a.out.Message(text, importData{
				InstanceUID: out.InstanceUID, Boards: out.Boards, AccountsAdded: out.AccountsAdded, AccountsMatched: out.AccountsMatched, Settings: out.Settings, Rows: out.Rows,
			})
		},
	}
}

func boardList(keys []string) string {
	switch len(keys) {
	case 0:
		return "no boards"
	case 1:
		return "board " + keys[0]
	}
	return fmt.Sprintf("%d boards (%s)", len(keys), strings.Join(keys, ", "))
}
