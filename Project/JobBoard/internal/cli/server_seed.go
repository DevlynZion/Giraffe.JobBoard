//go:build !e2e

package cli

import "github.com/spf13/cobra"

func addTestServerCommands(*cobra.Command, *app, *hostFlags) {}
