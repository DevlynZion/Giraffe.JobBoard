package cli

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

func newBoardCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "board",
		Short: "List and show boards, and create, change, archive, restore or delete one as a human",
	}
	cmd.AddCommand(newBoardListCommand(a))
	cmd.AddCommand(newBoardShowCommand(a))
	cmd.AddCommand(newBoardCreateCommand(a))
	cmd.AddCommand(newBoardEditCommand(a))
	cmd.AddCommand(newBoardActionCommand(a, "archive", "Archive a board, which hides it", "",
		"Archived", (*client.Client).ArchiveBoard))
	cmd.AddCommand(newBoardActionCommand(a, "restore", "Bring an archived board back", "",
		"Restored", (*client.Client).RestoreBoard))
	cmd.AddCommand(newBoardActionCommand(a, "delete", "Delete a board without tickets for good",
		"\nA board that still has tickets cannot be deleted: close them, clear them out with \"jobboard clearout run\"\n"+
			"and wait until the clear-out can no longer be undone. The key of a deleted board is never used again.",
		"Deleted", (*client.Client).DeleteBoard))
	return cmd
}

func (a *app) namedBoard(args []string) (string, error) {
	if len(args) == 0 {
		return a.chosenBoard()
	}
	key, err := boardKey(args[0])
	if err != nil {
		return "", err
	}
	other, err := a.givenBoard()
	if err != nil {
		return "", err
	}
	if other != "" && other != key {
		return "", invalidInput(flagBoard, "the command names board "+key+" but --board names "+other)
	}
	return key, nil
}

func newBoardListCommand(a *app) *cobra.Command {
	var archived bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the boards you are a member of",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseBoard(cmd, "the list has every board you are a member of"); err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			boards, err := api.Boards(cmd.Context(), archived)
			if err != nil {
				return err
			}
			return a.out.Boards(boards)
		},
	}
	cmd.Flags().BoolVar(&archived, "archived", false, "list the archived boards instead")
	return cmd
}

func newBoardShowCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "show [<KEY>]",
		Short: "Show a board; without a key, the repository's",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := a.namedBoard(args)
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			board, err := api.Board(cmd.Context(), key)
			if err != nil {
				return err
			}
			return a.out.Board(board)
		},
	}
}

func newBoardCreateCommand(a *app) *cobra.Command {
	var board client.NewBoard
	cmd := &cobra.Command{
		Use:   "create <KEY> --name <name>",
		Short: "Create a board, after you confirm it in the browser",
		Long: "Create a board, after you confirm it in the browser. The key is 2 to 6 letters and starts the ID of every\n" +
			"ticket, as in GJ-42. It cannot change once the board has a ticket.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var err error
			if board.Key, err = a.namedBoard(args); err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Board], error) {
				return api.CreateBoard(cmd.Context(), board, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Created board "+got.Data.Key, got.Data)
		},
	}
	cmd.Flags().StringVar(&board.Name, flagName, "", "name to show for the board")
	cmd.Flags().StringVar(&board.DefaultBranch, "default-branch", "", "branch that finished work is merged into (default: main)")
	_ = cmd.MarkFlagRequired(flagName)
	return cmd
}

func newBoardEditCommand(a *app) *cobra.Command {
	var key, name, defaultBranch string
	cmd := &cobra.Command{
		Use:   "edit [<KEY>]",
		Short: "Change a board's name, default branch or key, after you confirm it in the browser",
		Long: "Change a board's name, default branch or key, after you confirm it in the browser; without a key, the\n" +
			"repository's board. The key can change only until the board has its first ticket.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			board, err := a.namedBoard(args)
			if err != nil {
				return err
			}
			var edit client.BoardEdit
			if cmd.Flags().Changed("key") {
				if key, err = boardKey(key); err != nil {
					return err
				}
				edit.Key = &key
			}
			if cmd.Flags().Changed(flagName) {
				edit.Name = &name
			}
			if cmd.Flags().Changed("default-branch") {
				edit.DefaultBranch = &defaultBranch
			}
			if edit == (client.BoardEdit{}) {
				return invalidInput(flagName, "nothing to change: give --name, --default-branch or --key")
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Board], error) {
				return api.EditBoard(cmd.Context(), board, edit, opts...)
			})
			if err != nil {
				return err
			}
			text := "Changed board " + board
			if got.Data.Key != board {
				text += ", now " + got.Data.Key
			}
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
	cmd.Flags().StringVar(&name, flagName, "", "new name to show for the board")
	cmd.Flags().StringVar(&defaultBranch, "default-branch", "", "new branch that finished work is merged into")
	cmd.Flags().StringVar(&key, "key", "", "new key, 2 to 6 letters")
	return cmd
}

type changeBoard func(api *client.Client, ctx context.Context, key string, opts ...client.WriteOption) (client.Acted[client.Board], error)

func newBoardActionCommand(a *app, verb, short, more, done string, change changeBoard) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " <KEY>",
		Short: short + ", after you confirm it in the browser",
		Long:  short + ", after you confirm it in the browser." + more,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			key, err := a.namedBoard(args)
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Board], error) {
				return change(api, cmd.Context(), key, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(done+" board "+got.Data.Key, got.Data)
		},
	}
}
