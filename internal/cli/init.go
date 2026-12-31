package cli

import (
	"fmt"
	"io"

	"github.com/loaful/agentrig/internal/bootstrap"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/spf13/cobra"
)

func newInitCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "init",
		Short: "Initialize agent resources directory layout",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			resourcesRoot, err := resolveResourcesRoot(options.resourcesRoot)
			if err != nil {
				return err
			}
			result, err := (bootstrap.Manager{ResourcesRoot: resourcesRoot}).Initialize(command.Context())
			if err != nil {
				return err
			}
			translator, err := i18n.FromEnvironment(options.language)
			if err != nil {
				return usageError("%s", err.Error())
			}
			return emitSuccess(command, options, result, emitOptions{complete: true}, func(w io.Writer) error {
				key := i18n.ResourcesAlreadyReady
				if result.Created {
					key = i18n.InitializedResources
				}
				_, err := fmt.Fprint(w, translator.Text(key, result.ResourcesRoot))
				return err
			})
		},
	}
	return command
}
