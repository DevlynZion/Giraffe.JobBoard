package cli

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/cli/output"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	flagOlderThan = "older-than"
	flagBefore    = "before"
	flagAll       = "all"
	momentForm    = "a date such as 2026-06-01, which means midnight UTC, or an RFC 3339 time"
	choiceFlags   = "(--older-than 30d | --before 2026-06-01 | --all)"
)

var agePattern = regexp.MustCompile(`^([0-9]{1,5})(d|w|m|mo|y)$`)

func newClearoutCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "clearout",
		Short: "Delete closed tickets of the board by the age of their closing, as a human",
	}
	cmd.AddCommand(newClearoutPreviewCommand(a))
	cmd.AddCommand(newClearoutRunCommand(a))
	cmd.AddCommand(newClearoutUndoCommand(a))
	return cmd
}

type clearoutFlags struct {
	olderThan string
	before    string
	all       bool
}

func (f *clearoutFlags) add(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringVar(&f.olderThan, flagOlderThan, "", "tickets closed longer ago than this: days, weeks, months or years, e.g. 7d, 4w, 6m or 1y")
	flags.StringVar(&f.before, flagBefore, "", "tickets closed before "+momentForm)
	flags.BoolVar(&f.all, flagAll, false, "all closed tickets")
}

func (f *clearoutFlags) choice(cmd *cobra.Command) (client.ClearoutChoice, error) {
	given := 0
	for _, set := range []bool{cmd.Flags().Changed(flagOlderThan), cmd.Flags().Changed(flagBefore), f.all} {
		if set {
			given++
		}
	}
	if given != 1 {
		return client.ClearoutChoice{}, invalidInput("closed_before", "choose exactly one of --"+flagOlderThan+", --"+flagBefore+" and --"+flagAll)
	}
	switch {
	case f.all:
		return client.ClearoutChoice{All: true}, nil
	case cmd.Flags().Changed(flagOlderThan):
		age, err := clearoutAge(f.olderThan)
		return client.ClearoutChoice{OlderThan: age}, err
	default:
		before, err := parseMoment(flagBefore, f.before)
		return client.ClearoutChoice{ClosedBefore: before}, err
	}
}

func clearoutAge(given string) (string, error) {
	match := agePattern.FindStringSubmatch(strings.TrimSpace(given))
	if match == nil || strings.Trim(match[1], "0") == "" {
		return "", invalidInput(flagOlderThan, "--"+flagOlderThan+" must be a number of days, weeks, months or years such as 7d, 4w, 6m or 1y, not "+strconv.Quote(given))
	}
	unit := match[2]
	if unit == "m" {
		unit = "mo"
	}
	return match[1] + unit, nil
}

func parseMoment(flag, given string) (time.Time, error) {
	given = strings.TrimSpace(given)
	at, err := time.Parse(time.DateOnly, given)
	if err != nil {
		at, err = time.Parse(time.RFC3339, given)
	}
	if err != nil || at.IsZero() {
		return time.Time{}, invalidInput(flag, "--"+flag+" must be "+momentForm+", not "+strconv.Quote(given))
	}
	return at.UTC(), nil
}

func newClearoutPreviewCommand(a *app) *cobra.Command {
	var chosen clearoutFlags
	cmd := &cobra.Command{
		Use:   "preview " + choiceFlags,
		Short: "Show how many closed tickets a clear-out would delete, and change nothing",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, preview, err := a.previewClearout(cmd, &chosen)
			if err != nil {
				return err
			}
			return a.out.ClearoutPreview(preview)
		},
	}
	chosen.add(cmd)
	return cmd
}

func (a *app) previewClearout(cmd *cobra.Command, chosen *clearoutFlags) (*client.Client, client.ClearoutPreview, error) {
	choice, err := chosen.choice(cmd)
	if err != nil {
		return nil, client.ClearoutPreview{}, err
	}
	board, err := a.chosenBoard(cmd)
	if err != nil {
		return nil, client.ClearoutPreview{}, err
	}
	api, _, err := a.signedInClient(cmd.Context())
	if err != nil {
		return nil, client.ClearoutPreview{}, err
	}
	preview, err := api.PreviewClearout(cmd.Context(), board, choice)
	return api, preview, err
}

func newClearoutRunCommand(a *app) *cobra.Command {
	var chosen clearoutFlags
	cmd := &cobra.Command{
		Use:   "run " + choiceFlags,
		Short: "Delete the closed tickets of the board that were closed before a moment you choose",
		Long: "Show how many closed tickets and epics of the board would be deleted, and delete them after you confirm it\n" +
			"in the browser. Open tickets are never deleted. Until the grace period of the instance is over,\n" +
			"\"jobboard clearout undo\" brings them back; then they are gone for good. The instance takes a backup first\n" +
			"when it has no recent one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, preview, err := a.previewClearout(cmd, &chosen)
			if err != nil {
				return err
			}
			if preview.Tickets == 0 && preview.Epics == 0 {
				return a.out.ClearoutPreview(preview)
			}
			a.out.Prompt(output.ClearoutPreviewText(preview))
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Clearout], error) {
				return api.RunClearout(cmd.Context(), preview, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(clearedText(got.Data), got.Data)
		},
	}
	chosen.add(cmd)
	return cmd
}

func clearedText(done client.Clearout) string {
	text := fmt.Sprintf("Cleared out %s of board %s as clear-out %d", output.ClearoutCounts(done.Tickets, done.Epics), done.Board, done.ID)
	if done.GraceSeconds != nil && *done.GraceSeconds > 0 {
		text += fmt.Sprintf("\nFor %s of running time, \"jobboard clearout undo %d\" brings them back",
			output.Span(time.Duration(*done.GraceSeconds)*time.Second), done.ID)
	}
	return text
}

func newClearoutUndoCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "undo <clear-out-id>",
		Short: "Bring back the tickets of a clear-out within its grace period, after you confirm it in the browser",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := refuseBoard(cmd, "a clear-out is named by its ID alone"); err != nil {
				return err
			}
			id, err := itemID("clear-out", args[0])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Clearout], error) {
				return api.UndoClearout(cmd.Context(), id, opts...)
			})
			if err != nil {
				return err
			}
			text := fmt.Sprintf("Undid clear-out %d: brought back %s of board %s", got.Data.ID, output.ClearoutCounts(got.Data.Tickets, got.Data.Epics), got.Data.Board)
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
}
