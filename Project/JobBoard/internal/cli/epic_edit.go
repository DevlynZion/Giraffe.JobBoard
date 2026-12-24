package cli

import (
	"context"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/contract"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

func newEpicCreateCommand(a *app) *cobra.Command {
	var epic client.NewEpic
	var descriptionFile, branch string
	cmd := &cobra.Command{
		Use:   "create --title <title>",
		Short: "Create an epic, with --branch also with its own integration branch (humans only)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			withBranch := cmd.Flags().Changed("branch")
			if withBranch {
				if branch, err = branchName("branch", branch); err != nil {
					return err
				}
			}
			if cmd.Flags().Changed("description-file") {
				if epic.Description, err = readDescription(cmd.InOrStdin(), descriptionFile); err != nil {
					return err
				}
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecretIn(placeEpic, "title", epic.Title)
			a.warnOfSecretIn(placeEpic, "description", epic.Description)
			epic.ConfirmPossibleSecret = true
			got, err := api.CreateEpic(cmd.Context(), board, epic)
			if err != nil {
				return err
			}
			created, text := got.Data, "Created "+got.Data.ID
			if withBranch {
				created, text = a.branchNewEpic(cmd.Context(), api, created, branch)
			}
			return a.out.As(got.ActedAs).Message(text, created)
		},
	}
	flags := cmd.Flags()
	flags.StringVar(&epic.Title, "title", "", "title, one line")
	flags.StringVar(&descriptionFile, "description-file", "", "file with the description in Markdown, or - for standard input")
	flags.StringVar(&branch, "branch", "", "integration branch the epic's tickets merge into, e.g. epic/login (humans only)")
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func (a *app) branchNewEpic(ctx context.Context, api *client.Client, epic client.Epic, branch string) (client.Epic, string) {
	got, err := api.SetEpicBranch(ctx, epic.ID, client.EpicBranch{Branch: &branch})
	if err != nil {
		a.out.Warning(epic.ID + " is created, but its branch " + branch + " is not set: " + err.Error())
		return epic, "Created " + epic.ID
	}
	return got.Data, "Created " + epic.ID + " with " + branchText(got.Data)
}

func branchName(field, given string) (string, error) {
	name := strings.TrimSpace(given)
	return name, validate.BranchName(field, name)
}

func newEpicEditCommand(a *app) *cobra.Command {
	var edit client.EpicEdit
	var descriptionFile string
	cmd := &cobra.Command{
		Use:   "edit <epic>",
		Short: "Change the title, description or colour of an epic",
		Long: "Change only the fields that are given. When somebody else changed the epic in the meantime, a new title or\n" +
			"description is refused with the exit code of conflict; read the epic again before you repeat the command.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("description-file") {
				description, err := readDescription(cmd.InOrStdin(), descriptionFile)
				if err != nil {
					return err
				}
				edit.Description = &description
			}
			if edit == (client.EpicEdit{}) {
				return &client.Error{Code: contract.InvalidInput, Message: "nothing to change: give at least one field, e.g. --title"}
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			before, err := api.Epic(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			edit.Revision = before.Revision
			if edit.Title != nil {
				a.warnOfSecretIn(placeEpic, "title", *edit.Title)
			}
			if edit.Description != nil {
				a.warnOfSecretIn(placeEpic, "description", *edit.Description)
			}
			edit.ConfirmPossibleSecret = edit.Title != nil || edit.Description != nil
			got, err := api.EditEpic(cmd.Context(), args[0], edit)
			if err != nil {
				return err
			}
			text := fmt.Sprintf("Edited %s, now at revision %d", got.Data.ID, got.Data.Revision)
			if got.Data.Revision == before.Revision {
				text = got.Data.ID + " already has these values; nothing changed"
			}
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
	flags := cmd.Flags()
	flags.Var(givenText{&edit.Title}, "title", "new title, one line")
	flags.StringVar(&descriptionFile, "description-file", "", "file with the new description in Markdown, or - for standard input")
	flags.Var(givenText{&edit.Colour}, "colour", "blue, orange, green, red, purple, teal, pink, yellow, indigo, lime, brown or cyan")
	return cmd
}
