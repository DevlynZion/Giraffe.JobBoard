package cli

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	flagBoard        = "board"
	wholeInstance    = "the whole instance"
	durationSettings = "_ms"
)

func newSettingsCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "settings",
		Short: "Read the settings of the instance or a board, and change them as a human",
		Long: "Read the settings of the instance or a board, and change them as a human. Without --board every command\n" +
			"is about the whole instance, also in a repository linked to a board.",
	}
	cmd.AddCommand(newSettingsGetCommand(a))
	cmd.AddCommand(newSettingsSetCommand(a))
	cmd.AddCommand(newSettingsUnsetCommand(a))
	return cmd
}

func (a *app) givenBoard(cmd *cobra.Command) (string, error) {
	if !cmd.Flags().Changed(flagBoard) {
		return "", nil
	}
	return boardKey(a.flags.board)
}

func (a *app) chosenBoard(cmd *cobra.Command) (string, error) {
	if board, err := a.givenBoard(cmd); err != nil || board != "" {
		return board, err
	}
	return a.board()
}

func refuseBoard(cmd *cobra.Command, reason string) error {
	if !cmd.Flags().Changed(flagBoard) {
		return nil
	}
	return invalidInput(flagBoard, "leave out --"+flagBoard+": "+reason)
}

func boardKey(given string) (string, error) {
	key := strings.ToUpper(strings.TrimSpace(given))
	if key == "" {
		return "", invalidInput(flagBoard, "the board key must not be empty")
	}
	return key, nil
}

func settingsPlace(board string) string {
	if board == "" {
		return wholeInstance
	}
	return "board " + board
}

func newSettingsGetCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "get [<key>]",
		Short: "Show all settings, or one, with where each value comes from",
		Long: "Show all settings, or one, with where each value comes from: the board, the instance or the built-in\n" +
			"default. --board shows the values that apply on that board, with the settings only a board has.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			board, err := a.givenBoard(cmd)
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			settings, err := api.Settings(cmd.Context(), board)
			if err != nil {
				return err
			}
			if len(args) == 0 {
				return a.out.Settings(settings)
			}
			i := slices.IndexFunc(settings, func(s client.Setting) bool { return s.Key == args[0] })
			if i < 0 {
				message := settingsPlace(board) + " has no setting " + strconv.Quote(args[0])
				if board == "" {
					message += "; a setting that only boards have needs --board"
				}
				return invalidInput("key", message)
			}
			return a.out.Setting(settings[i])
		},
	}
}

func newSettingsSetCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "set <key> <value>",
		Short: "Change a setting, after you confirm it in the browser",
		Long: "Change a setting for the whole instance, or with --board only for that board, after you confirm it in the\n" +
			"browser. A value is a whole number, true, false or a word. A setting that ends in _ms takes\n" + spanForm + ",\n" +
			"or a whole number of milliseconds.",
		Example: "  jobboard settings set auto_close_after_ms 12h --board GJ",
		Args:    cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			board, err := a.givenBoard(cmd)
			if err != nil {
				return err
			}
			value, err := settingValue(args[0], args[1])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Setting], error) {
				return api.SetSetting(cmd.Context(), board, args[0], value, opts...)
			})
			if err != nil {
				return err
			}
			text := fmt.Sprintf("Set %s to %s for %s", got.Data.Key, output.SettingValue(got.Data), settingsPlace(board))
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
}

func newSettingsUnsetCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "unset <key> --board <KEY>",
		Short: "Remove a board's own value of a setting, after you confirm it in the browser",
		Long: "Remove a board's own value of a setting, after you confirm it in the browser. The value of the instance or\n" +
			"the built-in default applies again.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			board, err := a.givenBoard(cmd)
			if err != nil {
				return err
			}
			if board == "" {
				return invalidInput(flagBoard, "name the board with --board; only a board's own value can be removed")
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Setting], error) {
				return api.UnsetSetting(cmd.Context(), board, args[0], opts...)
			})
			if err != nil {
				return err
			}
			text := fmt.Sprintf("Removed %s from board %s; now %s (%s)", got.Data.Key, board, output.SettingValue(got.Data), got.Data.Source)
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
}

func settingValue(key, given string) (any, error) {
	switch given {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	if number, err := strconv.ParseInt(given, 10, 64); err == nil {
		return number, nil
	}
	if !strings.HasSuffix(key, durationSettings) {
		return given, nil
	}
	span, err := parseSpan(given)
	if err != nil || span < 0 || span%time.Millisecond != 0 {
		return nil, invalidInput(key, key+" must be "+spanForm+", or a whole number of milliseconds, not "+strconv.Quote(given))
	}
	return span.Milliseconds(), nil
}
