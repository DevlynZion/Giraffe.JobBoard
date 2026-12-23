package cli

import (
	"github.com/spf13/cobra"

	"github.com/DevlynZion/Giraffe.JobBoard/Project/JobBoard/internal/client"
)

const (
	flagName             = "name"
	flagDetectEnv        = "detect-env"
	flagDetectEnvPrefix  = "detect-env-prefix"
	flagDetectProcess    = "detect-process"
	builtinEntriesReturn = "The next start of the instance gives a built-in entry the values of the release again."
)

func newCatalogueCommand(a *app) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "catalogue",
		Short: "List the AI products and models tickets can request, and change them as a human",
	}
	cmd.AddCommand(newCatalogueListCommand(a))
	cmd.AddCommand(newCatalogueAddCommand(a))
	cmd.AddCommand(newCatalogueEditCommand(a))
	cmd.AddCommand(newCatalogueRetireCommand(a))
	return cmd
}

func refuseCatalogueBoard(cmd *cobra.Command) error {
	return refuseBoard(cmd, "the catalogue is the same for "+wholeInstance)
}

func newCatalogueListCommand(a *app) *cobra.Command {
	var retired bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the AI products with their models",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := refuseCatalogueBoard(cmd); err != nil {
				return err
			}
			api, _, err := a.signedInClient(cmd.Context())
			if err != nil {
				return err
			}
			products, err := api.Catalogue(cmd.Context(), retired)
			if err != nil {
				return err
			}
			return a.out.Catalogue(products)
		},
	}
	cmd.Flags().BoolVar(&retired, "retired", false, "show retired products and models too")
	return cmd
}

type detectFlags struct {
	signs client.DetectSigns
}

func (d *detectFlags) add(cmd *cobra.Command) {
	flags := cmd.Flags()
	flags.StringSliceVar(&d.signs.Env, flagDetectEnv, nil, "environment variable that shows the product is running; repeat it or separate several with commas")
	flags.StringSliceVar(&d.signs.EnvPrefixes, flagDetectEnvPrefix, nil, "start of the names of such environment variables")
	flags.StringSliceVar(&d.signs.Processes, flagDetectProcess, nil, "name of a process that shows the product is running")
}

func (d *detectFlags) given(cmd *cobra.Command, args []string) (*client.DetectSigns, error) {
	for _, name := range []string{flagDetectEnv, flagDetectEnvPrefix, flagDetectProcess} {
		if !cmd.Flags().Changed(name) {
			continue
		}
		if len(args) > 1 {
			return nil, invalidInput("detect", "--"+name+" is for products; a model has no detection signs")
		}
		return &d.signs, nil
	}
	return nil, nil
}

func newCatalogueAddCommand(a *app) *cobra.Command {
	var name string
	var detect detectFlags
	cmd := &cobra.Command{
		Use:   "add <product> [<model>] --name <name>",
		Short: "Add an AI product, or a model to a product, after you confirm it in the browser",
		Args:  cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			signs, err := detect.given(cmd, args)
			if err != nil {
				return err
			}
			return a.changeCatalogue(cmd, args, "Added",
				func(api *client.Client, opts ...client.WriteOption) (client.Acted[client.AIProduct], error) {
					return api.AddAIProduct(cmd.Context(), client.NewAIProduct{Key: args[0], DisplayName: name, Detect: signs}, opts...)
				},
				func(api *client.Client, opts ...client.WriteOption) (client.Acted[client.AIModel], error) {
					return api.AddAIModel(cmd.Context(), args[0], args[1], name, opts...)
				})
		},
	}
	cmd.Flags().StringVar(&name, flagName, "", "name to show for it")
	_ = cmd.MarkFlagRequired(flagName)
	detect.add(cmd)
	return cmd
}

func newCatalogueEditCommand(a *app) *cobra.Command {
	var name string
	var detect detectFlags
	cmd := &cobra.Command{
		Use:   "edit <product> [<model>]",
		Short: "Change the name of an AI product or model, or a product's detection signs, after you confirm it in the browser",
		Long: "Change the name of an AI product or model, or a product's detection signs, after you confirm it in the\n" +
			"browser. The --detect flags given replace all signs of the product; an empty value removes them.\n" + builtinEntriesReturn,
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			signs, err := detect.given(cmd, args)
			if err != nil {
				return err
			}
			edit := client.AIProductEdit{Detect: signs}
			if cmd.Flags().Changed(flagName) {
				edit.DisplayName = &name
			}
			if edit == (client.AIProductEdit{}) {
				return invalidInput(flagName, "nothing to change: give --name or, for a product, a --detect flag")
			}
			return a.changeCatalogue(cmd, args, "Changed",
				func(api *client.Client, opts ...client.WriteOption) (client.Acted[client.AIProduct], error) {
					return api.EditAIProduct(cmd.Context(), args[0], edit, opts...)
				},
				func(api *client.Client, opts ...client.WriteOption) (client.Acted[client.AIModel], error) {
					return api.EditAIModel(cmd.Context(), args[0], args[1], name, opts...)
				})
		},
	}
	cmd.Flags().StringVar(&name, flagName, "", "new name to show for it")
	detect.add(cmd)
	return cmd
}

func newCatalogueRetireCommand(a *app) *cobra.Command {
	return &cobra.Command{
		Use:   "retire <product> [<model>]",
		Short: "Retire an AI product or model for good, after you confirm it in the browser",
		Long: "Retire an AI product or model for good, after you confirm it in the browser. It stays on existing tickets\n" +
			"and can no longer be chosen.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return a.changeCatalogue(cmd, args, "Retired",
				func(api *client.Client, opts ...client.WriteOption) (client.Acted[client.AIProduct], error) {
					return api.RetireAIProduct(cmd.Context(), args[0], opts...)
				},
				func(api *client.Client, opts ...client.WriteOption) (client.Acted[client.AIModel], error) {
					return api.RetireAIModel(cmd.Context(), args[0], args[1], opts...)
				})
		},
	}
}

type catalogueChange[T any] func(api *client.Client, opts ...client.WriteOption) (client.Acted[T], error)

func (a *app) changeCatalogue(cmd *cobra.Command, args []string, done string, product catalogueChange[client.AIProduct], model catalogueChange[client.AIModel]) error {
	if err := refuseCatalogueBoard(cmd); err != nil {
		return err
	}
	api, _, err := a.signedInClient(cmd.Context())
	if err != nil {
		return err
	}
	if len(args) == 1 {
		got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.AIProduct], error) {
			return product(api, opts...)
		})
		if err != nil {
			return err
		}
		return a.out.As(got.ActedAs).Message(done+" AI product "+got.Data.Key, got.Data)
	}
	got, err := withStepUp(cmd.Context(), a, api, func(opts ...client.WriteOption) (client.Acted[client.AIModel], error) {
		return model(api, opts...)
	})
	if err != nil {
		return err
	}
	return a.out.As(got.ActedAs).Message(done+" AI model "+got.Data.Key+" of "+got.Data.Product, got.Data)
}
