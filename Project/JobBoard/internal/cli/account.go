package cli

import (
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	spanForm    = "a number of days such as 30d, or hours, minutes and seconds such as 12h30m"
	maxSpanDays = 36500
)

func newAccountCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "account",
		Short: "List, disable, enable and clean up accounts, as a human",
	}
	cmd.AddCommand(newAccountListCommand(a))
	cmd.AddCommand(newAccountDisableCommand(a))
	cmd.AddCommand(newAccountEnableCommand(a))
	cmd.AddCommand(newAccountCleanUpCommand(a))
	return cmd
}

func newAccountListCommand(a *app) *cobra.Command {
	var disabled bool
	var page client.PageOptions
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the accounts of the instance, by name",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			accounts, err := api.Accounts(cmd.Context(), disabled, page)
			if err != nil {
				return err
			}
			return a.out.Accounts(accounts)
		},
	}
	cmd.Flags().BoolVar(&disabled, "disabled", false, "show disabled accounts too")
	addRowFlags(cmd, &page, "accounts")
	return cmd
}

func newAccountDisableCommand(a *app) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "disable <name>",
		Short: "Disable an account, so its tokens stop working",
		Long: "Disable an account, after you confirm it in the browser. Its tokens stop working and a disabled agent's\n" +
			"tickets lose the assignment; its history is kept. The last active human cannot be disabled.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Account], error) {
				return api.DisableAccount(cmd.Context(), args[0], reason, opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Disabled "+accountLabel(got.Data), got.Data)
		},
	}
	cmd.Flags().StringVar(&reason, "reason", "", "why, one line shown with the account and in history")
	return cmd
}

func newAccountEnableCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "enable <name>",
		Short: "Enable a disabled account again, after you confirm it in the browser",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.Account], error) {
				return api.EnableAccount(cmd.Context(), args[0], opts...)
			})
			if err != nil {
				return err
			}
			return a.out.As(got.ActedAs).Message("Enabled "+accountLabel(got.Data), got.Data)
		},
	}
}

func accountLabel(account client.Account) string {
	return account.Name + " (" + account.Kind + ")"
}

func parseLifetime(field, given string) (time.Duration, error) {
	lifetime, err := parseSpan(given)
	if err != nil || lifetime < time.Second || lifetime%time.Second != 0 {
		return 0, invalidInput(field, "--"+field+" must be "+spanForm+" and at most "+strconv.Itoa(maxSpanDays)+"d, not "+strconv.Quote(given))
	}
	return lifetime, nil
}

func parseSpan(given string) (time.Duration, error) {
	count, inDays := strings.CutSuffix(given, "d")
	if !inDays {
		return time.ParseDuration(given)
	}
	days, err := strconv.ParseInt(count, 10, 64)
	if err != nil {
		return 0, err
	}
	if days < 0 || days > maxSpanDays {
		return 0, strconv.ErrRange
	}
	return time.Duration(days) * 24 * time.Hour, nil
}
