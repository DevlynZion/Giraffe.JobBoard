package cli

import "github.com/spf13/cobra"

func newContractCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "contract",
		Short: "Print the contract version and the table of error and exit codes",
		Args:  cobra.NoArgs,
		RunE: func(*cobra.Command, []string) error {
			return a.out.Contract()
		},
	}
}
