package cli

import (
	"regexp"
	"strconv"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	redactComment     = "comment"
	redactDescription = "description"
	redactActivity    = "activity"
	flagVersion       = "version"
)

var epicIDPattern = regexp.MustCompile(`(?i)^\s*[a-z]+-e[0-9]+\s*$`)

func newRedactCommand(a *app) *cobra.Command {
	var description, activity bool
	var version, reason string
	cmd := &cobra.Command{
		Use:   "redact (<comment-id> | <ticket-or-epic> --description | <activity-id> --activity) --reason <text>",
		Short: "Replace a comment, description or history entry with a visible note for good, as a human",
		Long: "Replace a comment with all its versions, a description or a history entry with a note that names you and\n" +
			"the reason, after you confirm it in the browser. The content cannot be brought back. The reason stays\n" +
			"visible, so do not quote the content in it. Earlier backups still hold the content: revoke a leaked\n" +
			"credential too. \"jobboard history <ticket-or-epic>\" shows the IDs of the history entries and the hashes of\n" +
			"earlier descriptions.",
		Example: "  jobboard redact 17 --reason \"leaked token\"\n" +
			"  jobboard redact GJ-42 --description --reason \"personal data\"\n" +
			"  jobboard redact 230 --activity --reason \"personal data in an old title\"",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := refuseBoard(cmd, "the ID alone names what to redact"); err != nil {
				return err
			}
			target, err := redactionTarget(args[0], description, activity)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed(flagVersion) {
				if !description || version == "" {
					return invalidInput(flagVersion, "--"+flagVersion+" names a version of a description; give it with --description")
				}
				target.Version = version
			}
			target.Reason = reason
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Redaction], error) {
				return api.Redact(cmd.Context(), target, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(redactedText(got.Data), got.Data)
		},
	}
	flags := cmd.Flags()
	flags.BoolVar(&description, redactDescription, false, "redact the description of the ticket or epic")
	flags.BoolVar(&activity, redactActivity, false, "the ID is that of a history entry, not of a comment")
	flags.StringVar(&version, flagVersion, "", "hash of the earlier description to redact, as history shows it (default: the current one)")
	flags.StringVar(&reason, "reason", "", "why, one line that stays visible")
	_ = cmd.MarkFlagRequired("reason")
	cmd.MarkFlagsMutuallyExclusive(redactDescription, redactActivity)
	return cmd
}

func redactionTarget(given string, description, activity bool) (client.RedactionTarget, error) {
	if description {
		if epicIDPattern.MatchString(given) {
			return client.RedactionTarget{Type: redactDescription, Epic: given}, nil
		}
		if _, err := strconv.ParseInt(given, 10, 64); err == nil || given == "" {
			return client.RedactionTarget{}, invalidInput("ticket", "--description needs the ID of a ticket or epic, such as GJ-42, not "+strconv.Quote(given))
		}
		return client.RedactionTarget{Type: redactDescription, Ticket: given}, nil
	}
	kind := redactComment
	if activity {
		kind = redactActivity
	}
	id, err := strconv.ParseInt(given, 10, 64)
	if err != nil || id < 1 {
		return client.RedactionTarget{}, invalidInput("id", "the ID of a comment or history entry is a positive whole number, not "+strconv.Quote(given)+
			"; for the description of a ticket or epic add --description")
	}
	return client.RedactionTarget{Type: kind, ID: id}, nil
}

func redactedText(done client.Redaction) string {
	place := done.Ticket
	if place == "" {
		place = done.Epic
	}
	var text string
	switch done.Type {
	case redactDescription:
		return "Redacted a description of " + place
	case redactActivity:
		text = "Redacted history entry "
	default:
		text = "Redacted comment "
	}
	text += strconv.FormatInt(done.ID, 10)
	if place != "" {
		text += " of " + place
	}
	return text
}
