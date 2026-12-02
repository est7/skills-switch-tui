package cli

import (
	"errors"
	"os"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/resource"
	"github.com/spf13/cobra"
)

// newHooksRunCommand is the stable command every managed native hook entry
// runs: it applies policy.yaml and runs the bundle handler. Its stdout,
// stderr, and exit code are the hook's own, so it prints nothing else and
// returns an ExitError carrying the handler's exit code.
func newHooksRunCommand(options *rootOptions) *cobra.Command {
	var clientID string
	command := &cobra.Command{
		Use:   "run --client <id> <bundle>/<handler>",
		Short: "Run a hook bundle handler under policy.yaml (the command native hook config calls)",
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			if clientID == "" {
				return errors.New("--client is required")
			}
			resourcesRoot, err := resolveResourcesRoot(options.resourcesRoot)
			if err != nil {
				return err
			}
			layout, err := resource.NewLayout(resourcesRoot)
			if err != nil {
				return err
			}
			registry, err := client.LoadRegistry(layout.RegistryFile())
			if err != nil {
				return err
			}
			outcome, err := hooks.Run(command.Context(), hooks.RunOptions{
				ResourcesRoot: layout.Root,
				Clients:       registry,
				Client:        client.ID(clientID),
				Target:        args[0],
				Stdin:         command.InOrStdin(),
				Environ:       os.Environ(),
			})
			if err != nil {
				return err
			}
			if _, err := command.OutOrStdout().Write(outcome.Stdout); err != nil {
				return err
			}
			if _, err := command.ErrOrStderr().Write(outcome.Stderr); err != nil {
				return err
			}
			if outcome.Code != 0 {
				return &ExitError{Code: outcome.Code}
			}
			return nil
		},
	}
	command.Flags().StringVar(&clientID, "client", "", "client whose native hook calls this command")
	return command
}
