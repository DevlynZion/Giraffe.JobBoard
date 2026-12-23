package cli

import (
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	fieldToken  = "token"
	flagAccount = "account"
)

func newTokenCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "token",
		Short: "List, create and revoke API tokens",
	}
	cmd.AddCommand(newTokenListCommand(a))
	cmd.AddCommand(newTokenCreateCommand(a))
	cmd.AddCommand(newTokenRevokeCommand(a))
	return cmd
}

func newTokenListCommand(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List your API tokens, never the tokens themselves",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := checkOwner(cmd, account); err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			list := func(opts ...client.WriteOption) ([]client.APIToken, error) {
				return api.TokensOf(cmd.Context(), account, opts...)
			}
			if account == "" {
				list = func(...client.WriteOption) ([]client.APIToken, error) { return api.Tokens(cmd.Context()) }
			}
			tokens, err := withStepUp(cmd.Context(), a, api, list)
			if err != nil {
				return err
			}
			return a.out.Tokens(tokens)
		},
	}
	addOwnerFlag(cmd, &account)
	return cmd
}

func newTokenCreateCommand(a *app) *cobra.Command {
	var lifetime string
	cmd := &cobra.Command{
		Use:   "create <label>",
		Short: "Create an API token for yourself, as a human",
		Long: "Create an API token for yourself, after you confirm it in the browser. It is printed only once. Whoever has\n" +
			"it can act as you. Agents get their token by enrolling.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var expiresAt time.Time
			if cmd.Flags().Changed("lifetime") {
				given, err := parseLifetime("lifetime", lifetime)
				if err != nil {
					return err
				}
				expiresAt = a.now().UTC().Truncate(time.Second).Add(given)
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.NewAPIToken], error) {
				return api.CreateToken(cmd.Context(), args[0], expiresAt, opts...)
			})
			if err != nil {
				return err
			}
			until := "which never expires"
			if !got.Data.ExpiresAt.IsZero() {
				until = "until " + instant(got.Data.ExpiresAt)
			}
			text := fmt.Sprintf("Created token %d, %s", got.Data.ID, until)
			if got.Data.Token == "" {
				a.out.Warning(fmt.Sprintf("the answer with the token was lost; revoke token %d and create another", got.Data.ID))
			} else {
				text += "\nToken: " + got.Data.Token
			}
			return a.out.As(got.ActedAs).Message(text, got.Data)
		},
	}
	cmd.Flags().StringVar(&lifetime, "lifetime", "", "how long it works, e.g. 90d or 12h (default: it never expires)")
	return cmd
}

func newTokenRevokeCommand(a *app) *cobra.Command {
	var account string
	cmd := &cobra.Command{
		Use:   "revoke <token-id>",
		Short: "Revoke an API token, so it stops working at once",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := itemID(fieldToken, args[0])
			if err != nil {
				return err
			}
			if err := checkOwner(cmd, account); err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.RevokedToken], error) {
				if account == "" {
					return api.RevokeToken(cmd.Context(), id, opts...)
				}
				return api.RevokeTokenOf(cmd.Context(), account, id, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message(fmt.Sprintf("Revoked token %d", got.Data.ID), got.Data)
		},
	}
	addOwnerFlag(cmd, &account)
	return cmd
}

func addOwnerFlag(cmd *cobra.Command, account *string) {
	cmd.Flags().StringVar(account, flagAccount, "", "the account whose tokens are meant; another one's needs a confirmation by a human (default: your own)")
}

func checkOwner(cmd *cobra.Command, account string) error {
	if account == "" && cmd.Flags().Changed(flagAccount) {
		return invalidInput(flagAccount, "--"+flagAccount+" must name an account")
	}
	return nil
}
