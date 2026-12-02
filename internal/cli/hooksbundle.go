package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/resource"
	"github.com/spf13/cobra"
)

type hooksRuntime struct {
	translator i18n.Translator
	layout     resource.Layout
	registry   client.Registry
	userHome   string
}

func loadHooksRuntime(options *rootOptions) (hooksRuntime, error) {
	translator, err := i18n.FromEnvironment(options.language)
	if err != nil {
		return hooksRuntime{}, err
	}
	resourcesRoot, err := resolveResourcesRoot(options.resourcesRoot)
	if err != nil {
		return hooksRuntime{}, err
	}
	layout, err := resource.NewLayout(resourcesRoot)
	if err != nil {
		return hooksRuntime{}, err
	}
	registry, err := client.LoadRegistry(layout.RegistryFile())
	if err != nil {
		return hooksRuntime{}, err
	}
	userHome, err := resolveUserHome()
	if err != nil {
		return hooksRuntime{}, err
	}
	return hooksRuntime{
		translator: translator,
		layout:     layout,
		registry:   registry,
		userHome:   userHome,
	}, nil
}

func newHooksBundleCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "bundle",
		Short: "Manage user-global hook bundles",
		Args:  cobra.NoArgs,
	}
	command.AddCommand(newHooksBundleListCommand(options))
	command.AddCommand(newHooksBundleToggleCommand(options, true))
	command.AddCommand(newHooksBundleToggleCommand(options, false))
	return command
}

type hooksBundleListOutput struct {
	Root       string            `json:"root"`
	PolicyPath string            `json:"policyPath"`
	Bundles    []hooksBundleView `json:"bundles"`
}

type hooksBundleView struct {
	ID          string            `json:"id"`
	Description string            `json:"description,omitempty"`
	Handlers    []string          `json:"handlers"`
	Clients     map[string]string `json:"clients"`
}

func newHooksBundleListCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:   "list",
		Short: "List hook bundles and their client projection state",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			rt, err := loadHooksRuntime(options)
			if err != nil {
				return err
			}
			bundles, err := hooks.LoadBundles(rt.layout.Root)
			if err != nil {
				return err
			}
			clientIDs := rt.registry.IDsFor(client.CapabilityUserHooks)
			program, err := hooks.RunnerProgram()
			if err != nil {
				// Without a usable skills-switch on PATH, read-only list still
				// inspects projections without flagging runner path drift,
				// matching `hooks audit`.
				program = ""
			}
			states, err := hooks.InspectStates(rt.userHome, rt.layout.Root, rt.registry, program, bundles, clientIDs)
			if err != nil {
				return err
			}
			output := hooksBundleListOutput{
				Root:       hooks.BundlesRoot(rt.layout.Root),
				PolicyPath: hooks.PolicyPath(rt.layout.Root),
				Bundles:    make([]hooksBundleView, 0, len(bundles)),
			}
			for _, bundle := range bundles {
				handlers := make([]string, 0, len(bundle.Handlers))
				for _, handler := range bundle.Handlers {
					handlers = append(handlers, handler.ID)
				}
				clientStates := make(map[string]string, len(clientIDs))
				for _, clientID := range clientIDs {
					clientStates[string(clientID)] = string(states[bundle.ID][clientID])
				}
				output.Bundles = append(output.Bundles, hooksBundleView{
					ID:          bundle.ID,
					Description: bundle.Description,
					Handlers:    handlers,
					Clients:     clientStates,
				})
			}
			if outputJSON {
				return writeJSON(command, output)
			}
			fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(i18n.HooksBundleRootLabel, humanText(output.Root)))
			if len(output.Bundles) == 0 {
				fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(i18n.HooksBundleEmpty))
				return nil
			}
			writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(writer, "%s\t", rt.translator.Text(i18n.HooksBundleHeader))
			for _, clientID := range clientIDs {
				fmt.Fprintf(writer, "%s\t", humanText(strings.ToUpper(string(clientID))))
			}
			fmt.Fprintln(writer, rt.translator.Text(i18n.DescriptionHeader))
			for _, item := range output.Bundles {
				fmt.Fprintf(writer, "%s\t", humanText(item.ID))
				for _, clientID := range clientIDs {
					fmt.Fprintf(writer, "%s\t", humanText(item.Clients[string(clientID)]))
				}
				fmt.Fprintln(writer, humanText(item.Description))
			}
			return writer.Flush()
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

type hooksBundleEnableOutput struct {
	Action     string                  `json:"action"`
	Bundle     string                  `json:"bundle"`
	Changed    bool                    `json:"changed"`
	Clients    []string                `json:"clients"`
	Operations []hooks.OperationResult `json:"operations"`
	Warnings   []string                `json:"warnings,omitempty"`
}

type hooksBundleDisableOutput struct {
	Action     string                  `json:"action"`
	Bundle     string                  `json:"bundle"`
	Changed    bool                    `json:"changed"`
	Clients    []string                `json:"clients"`
	Operations []hooks.OperationResult `json:"operations"`
	Shifts     []hooks.IndexShift      `json:"shifts"`
	Warnings   []string                `json:"warnings,omitempty"`
}

func newHooksBundleToggleCommand(options *rootOptions, enabled bool) *cobra.Command {
	var clients []string
	var outputJSON bool
	verb := "enable"
	short := "Install a user-global hook bundle into selected or all compatible clients"
	if !enabled {
		verb = "disable"
		short = "Remove a user-global hook bundle from selected or all compatible clients"
	}
	command := &cobra.Command{
		Use:   verb + " <bundle-id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadHooksRuntime(options)
			if err != nil {
				return err
			}
			bundle, err := hooks.LoadBundle(rt.layout.Root, args[0])
			if err != nil {
				return err
			}
			selected, err := selectBundleClients(clients, bundle, rt.registry, rt.translator)
			if err != nil {
				return err
			}
			program, err := hooks.RunnerProgram()
			if err != nil {
				return err
			}
			manager, err := hooks.NewBundleManager(rt.userHome, rt.layout.Root, rt.registry, program)
			if err != nil {
				return err
			}
			operations := make([]hooks.BundleOperation, 0, len(selected))
			clientNames := make([]string, 0, len(selected))
			for _, clientID := range selected {
				operations = append(operations, hooks.BundleOperation{
					Bundle:  bundle.ID,
					Client:  clientID,
					Enabled: enabled,
				})
				clientNames = append(clientNames, string(clientID))
			}
			var beforeCommit func(hooks.ApplyResult) error
			if !enabled && !outputJSON {
				beforeCommit = func(planned hooks.ApplyResult) error {
					if len(planned.Shifts) == 0 {
						return nil
					}
					if _, err := fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(i18n.HooksBundleDisableShifts, len(planned.Shifts))); err != nil {
						return err
					}
					for _, shift := range planned.Shifts {
						if _, err := fmt.Fprintf(command.OutOrStdout(), "  %s\n", humanText(shift.String())); err != nil {
							return err
						}
					}
					return nil
				}
			}
			result, err := manager.ApplyWithNotice(operations, beforeCommit)
			if err != nil {
				return err
			}
			if outputJSON {
				if enabled {
					return writeJSON(command, hooksBundleEnableOutput{
						Action:     verb,
						Bundle:     bundle.ID,
						Changed:    result.Changed,
						Clients:    clientNames,
						Operations: result.Operations,
						Warnings:   result.Warnings,
					})
				}
				shifts := result.Shifts
				if shifts == nil {
					shifts = []hooks.IndexShift{}
				}
				return writeJSON(command, hooksBundleDisableOutput{
					Action:     verb,
					Bundle:     bundle.ID,
					Changed:    result.Changed,
					Clients:    clientNames,
					Operations: result.Operations,
					Shifts:     shifts,
					Warnings:   result.Warnings,
				})
			}
			var key i18n.Key
			switch {
			case enabled && result.Changed:
				key = i18n.EnabledResource
			case enabled:
				key = i18n.HooksBundleAlreadyEnabled
			case result.Changed:
				key = i18n.DisabledResource
			default:
				key = i18n.HooksBundleAlreadyDisabled
			}
			fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(key, bundle.ID, strings.Join(clientNames, ",")))
			for _, warning := range result.Warnings {
				fmt.Fprintln(command.ErrOrStderr(), rt.translator.Text(i18n.HooksBundleWarning, humanText(warning)))
			}
			return nil
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "target client with a user hook adapter (repeatable; default every compatible client)")
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func selectBundleClients(values []string, bundle hooks.Bundle, registry client.Registry, translator i18n.Translator) ([]client.ID, error) {
	if len(values) == 0 {
		var compatible []client.ID
		for _, clientID := range registry.IDsFor(client.CapabilityUserHooks) {
			def, ok := registry.Definition(clientID)
			if ok && bundle.Supports(def.UserHooksAdapter) {
				compatible = append(compatible, clientID)
			}
		}
		if len(compatible) == 0 {
			return nil, errors.New(translator.Text(i18n.NoCompatibleClients, bundle.ID))
		}
		return compatible, nil
	}
	parsed, err := parseUserHookClients(values, registry, translator)
	if err != nil {
		return nil, err
	}
	seen := make(map[client.ID]bool, len(parsed))
	selected := make([]client.ID, 0, len(parsed))
	for _, clientID := range parsed {
		if seen[clientID] {
			continue
		}
		seen[clientID] = true
		def, _ := registry.Definition(clientID)
		if !bundle.Supports(def.UserHooksAdapter) {
			return nil, errors.New(translator.Text(i18n.ResourceIncompatible, bundle.ID, clientID))
		}
		selected = append(selected, clientID)
	}
	return selected, nil
}

func localizeHooksBundleCommands(command *cobra.Command, translator i18n.Translator) {
	for _, child := range command.Commands() {
		switch child.Name() {
		case "list":
			child.Short = translator.Text(i18n.HooksBundleListShort)
		case "enable":
			child.Short = translator.Text(i18n.HooksBundleEnableShort)
		case "disable":
			child.Short = translator.Text(i18n.HooksBundleDisableShort)
		}
		localizeOutputFlags(child, translator)
		if flag := child.Flags().Lookup("client"); flag != nil {
			flag.Usage = translator.Text(i18n.HooksBundleClientFlag)
		}
	}
}
