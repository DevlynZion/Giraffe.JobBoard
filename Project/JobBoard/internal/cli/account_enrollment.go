package cli

import (
	"context"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/platform/credstore"
)

const fieldCredential = "credential"

type createdCredential struct {
	client.NewEnrollmentCredential
	Saved bool `json:"saved"`
}

func newEnrollmentCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "enrollment",
		Short: "Manage the credentials with which agents enroll on the board, as a human",
	}
	cmd.AddCommand(newEnrollmentCreateCommand(a))
	cmd.AddCommand(newEnrollmentListCommand(a))
	cmd.AddCommand(newEnrollmentRevokeCommand(a))
	return cmd
}

func newEnrollmentCreateCommand(a *app) *cobra.Command {
	var lifetime string
	var limits client.EnrollmentLimits
	var save bool
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an enrollment credential for the board",
		Long: "Create an enrollment credential for the board, after you confirm it in the browser. It is printed only once.\n" +
			"With --save it is kept in this user's protected credential storage instead, where agents on this machine\n" +
			"use it to enroll.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if cmd.Flags().Changed("lifetime") {
				given, err := parseLifetime("lifetime", lifetime)
				if err != nil {
					return err
				}
				limits.LifetimeSeconds = int64(given / time.Second)
			}
			if cmd.Flags().Changed("max-uses") && limits.MaxUses < 1 {
				return invalidInput("max-uses", "--max-uses must be at least 1")
			}
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, instance, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			var creds credstore.Store
			if save {
				if creds, err = a.credentials(); err != nil {
					return err
				}
			}
			got, err := a.createEnrollment(cmd.Context(), api, board, limits)
			if err != nil {
				return err
			}
			created := createdCredential{NewEnrollmentCredential: got.Data}
			text := fmt.Sprintf("Created enrollment credential %d for board %s, for %d uses until %s",
				created.ID, created.Board, created.MaxUses, instant(created.ExpiresAt))
			switch {
			case created.Credential == "":
				a.out.Warning(fmt.Sprintf("the answer with the credential was lost; revoke credential %d and create another", created.ID))
			case save:
				if err := a.keepEnrollment(creds, instance, created.NewEnrollmentCredential); err != nil {
					return err
				}
				created.Credential, created.Saved = "", true
				text += "\nSaved for the agents on this machine"
			default:
				text += "\nCredential: " + created.Credential
			}
			return a.out.As(got.ActedAs).Message(text, created)
		},
	}
	cmd.Flags().StringVar(&lifetime, "lifetime", "", "how long it works, e.g. 30d or 12h (default: the instance's setting)")
	cmd.Flags().Int64Var(&limits.MaxUses, "max-uses", 0, "how many agents can enroll with it (default: the instance's setting)")
	cmd.Flags().BoolVar(&save, "save", false, "store it for the agents on this machine instead of printing it")
	return cmd
}

func (a *app) createEnrollment(ctx context.Context, api *client.Client, board string, limits client.EnrollmentLimits) (client.Acted[client.NewEnrollmentCredential], error) {
	return withStepUp(ctx, a, api, func(opts ...client.WriteOption) (client.Acted[client.NewEnrollmentCredential], error) {
		return api.CreateEnrollmentCredential(ctx, board, limits, opts...)
	})
}

func (a *app) keepEnrollment(creds credstore.Store, instance client.Instance, created client.NewEnrollmentCredential) error {
	key := credstore.EnrollKey(instance.UID, created.Board)
	old, lookup := creds.Get(credstore.Service, key)
	if err := creds.Set(credstore.Service, key, created.Credential); err != nil {
		return fmt.Errorf("enrollment credential %d was created but cannot be stored; revoke it with \"jobboard enrollment revoke %d --board %s\": %w",
			created.ID, created.ID, created.Board, err)
	}
	if lookup == nil && old != "" && old != created.Credential {
		a.out.Notice(fmt.Sprintf("the credential stored before for board %s was replaced but may still work; find it with \"jobboard enrollment list --board %s\" and revoke it if nobody needs it", created.Board, created.Board))
	}
	return nil
}

func newEnrollmentListCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List the enrollment credentials of the board, newest first",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			credentials, err := api.EnrollmentCredentials(cmd.Context(), board)
			if err != nil {
				return err
			}
			return a.out.EnrollmentCredentials(credentials)
		},
	}
}

func newEnrollmentRevokeCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "revoke <credential-id>",
		Short: "Revoke an enrollment credential; agents that enrolled with it keep working",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := itemID(fieldCredential, args[0])
			if err != nil {
				return err
			}
			board, err := a.chosenBoard()
			if err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.EnrollmentCredential], error) {
				return api.RevokeEnrollmentCredential(cmd.Context(), board, id, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Revoked enrollment credential %d of board %s", got.Data.ID, got.Data.Board), got.Data)
		},
	}
}
