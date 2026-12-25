package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/validate"
)

const (
	standardInput = "-"
	fieldComment  = "comment"
)

type commentSource struct {
	message string
	file    string
}

func (s *commentSource) addFlags(cmd *cobra.Command) {
	cmd.Flags().StringVarP(&s.message, "message", "m", "", "text of the comment in Markdown")
	cmd.Flags().StringVar(&s.file, "file", "", "file with the text of the comment in Markdown, or - for standard input")
}

func (s *commentSource) read(cmd *cobra.Command, rest []string) (string, error) {
	given := 0
	if cmd.Flags().Changed("message") {
		given++
	}
	file := s.file
	if cmd.Flags().Changed("file") {
		given++
	}
	if len(rest) > 0 {
		if rest[0] != standardInput {
			return "", invalidInput(fieldComment, fmt.Sprintf("unexpected argument %q; give the text of the comment with -m", rest[0]))
		}
		file = standardInput
		given++
	}
	if given != 1 {
		return "", invalidInput(fieldComment, "give the text of the comment in one way: -m <text>, --file <file>, or - for standard input")
	}
	text := s.message
	if !cmd.Flags().Changed("message") {
		raw, err := readUpTo(validate.MaxCommentBytes+1, cmd.InOrStdin(), file)
		if err != nil {
			failed := invalidInput(fieldComment, "the comment cannot be read")
			failed.Err = err
			return "", failed
		}
		text = string(raw)
	}
	return text, validate.Comment(text)
}

func readUpTo(limit int64, stdin io.Reader, file string) ([]byte, error) {
	if strings.TrimSpace(file) == "" {
		return nil, errors.New("no file name given")
	}
	source := stdin
	if file != standardInput {
		opened, err := os.Open(filepath.Clean(file))
		if err != nil {
			return nil, err
		}
		defer func() { _ = opened.Close() }()
		source = opened
	}
	return io.ReadAll(io.LimitReader(source, limit))
}

func newCommentCommand(a *app) *cobra.Command {
	var source commentSource
	cmd := &cobra.Command{
		Use:   "comment <ticket> [-m <text> | --file <file> | -]",
		Short: "Comment on a ticket, or edit or remove a comment",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			text, err := source.read(cmd, args[1:])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecret(fieldComment, text)
			got, err := api.AddComment(cmd.Context(), args[0], client.CommentText{Body: text, ConfirmPossibleSecret: true})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Added comment %d to %s", got.Data.ID, got.Data.Ticket), got.Data)
		},
	}
	source.addFlags(cmd)
	cmd.AddCommand(newCommentEditCommand(a))
	cmd.AddCommand(newCommentRemoveCommand(a))
	return cmd
}

func newCommentEditCommand(a *app) *cobra.Command {
	var source commentSource
	var revision int64
	cmd := &cobra.Command{
		Use:   "edit <comment-id> --revision <n> [-m <text> | --file <file> | -]",
		Short: "Replace the text of a comment you wrote",
		Long: "Replace the text of a comment you wrote. --revision names the revision of the comment your text is based\n" +
			"on. When the comment is at another revision, or none is named, nothing changes and the exit code is that\n" +
			"of conflict; read the comment again before you repeat the command.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := itemID(fieldComment, args[0])
			if err != nil {
				return err
			}
			text, err := source.read(cmd, args[1:])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			a.warnOfSecret(fieldComment, text)
			got, err := api.EditComment(cmd.Context(), id, client.CommentEdit{
				Revision:    revision,
				CommentText: client.CommentText{Body: text, ConfirmPossibleSecret: true},
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(
				fmt.Sprintf("Edited comment %d of %s; it is at revision %d", got.Data.ID, got.Data.Ticket, got.Data.Revision), got.Data)
		},
	}
	source.addFlags(cmd)
	cmd.Flags().Int64Var(&revision, "revision", 0, "revision of the comment that the new text is based on")
	return cmd
}

func newCommentRemoveCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "remove <comment-id>",
		Short: "Remove a comment; the ticket keeps a note that it was there",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := itemID(fieldComment, args[0])
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := api.RemoveComment(cmd.Context(), id)
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Removed comment %d from %s", got.Data.ID, got.Data.Ticket), got.Data)
		},
	}
}
