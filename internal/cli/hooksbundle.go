package cli

import (
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/resource"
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
		return hooksRuntime{}, usageError("%s", err.Error())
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
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newHooksBundleListCommand(options))
	command.AddCommand(newHooksBundleToggleCommand(options, true))
	command.AddCommand(newHooksBundleToggleCommand(options, false))
	return command
}

type hooksBundleListOutput struct {
	Root       string            `json:"root"`
	PolicyPath string            `json:"policyPath"`
	Items      []hooksBundleView `json:"items"`
	Total      int               `json:"total"`
	Truncated  bool              `json:"truncated"`
}

type hooksBundleView struct {
	ID          string            `json:"id"`
	Description string            `json:"description,omitempty"`
	Handlers    []string          `json:"handlers"`
	Clients     map[string]string `json:"clients"`
}

func newHooksBundleListCommand(options *rootOptions) *cobra.Command {
	var lf listFlags
	command := &cobra.Command{
		Use:   "list",
		Short: "List hook bundles and their client projection state",
		Args:  noArgs(),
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
				program = ""
			}
			states, err := hooks.InspectStates(rt.userHome, rt.layout.Root, rt.registry, program, bundles, clientIDs)
			if err != nil {
				return err
			}
			all := make([]hooksBundleView, 0, len(bundles))
			for _, bundle := range bundles {
				handlers := make([]string, 0, len(bundle.Handlers))
				for _, handler := range bundle.Handlers {
					handlers = append(handlers, handler.ID)
				}
				clientStates := make(map[string]string, len(clientIDs))
				for _, clientID := range clientIDs {
					clientStates[string(clientID)] = string(states[bundle.ID][clientID])
				}
				all = append(all, hooksBundleView{
					ID:          bundle.ID,
					Description: sanitizeListSnippet(bundle.Description, MaxListSnippetRunes),
					Handlers:    handlers,
					Clients:     clientStates,
				})
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			output := hooksBundleListOutput{
				Root:       hooks.BundlesRoot(rt.layout.Root),
				PolicyPath: hooks.PolicyPath(rt.layout.Root),
				Items:      items,
				Total:      total,
				Truncated:  truncated,
			}
			return emitSuccess(command, options, output, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				fmt.Fprintln(w, rt.translator.Text(i18n.HooksBundleRootLabel, humanText(output.Root)))
				if len(items) == 0 {
					_, err := fmt.Fprintln(w, rt.translator.Text(i18n.HooksBundleEmpty))
					return err
				}
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t", rt.translator.Text(i18n.HooksBundleHeader))
				for _, clientID := range clientIDs {
					fmt.Fprintf(writer, "%s\t", humanText(strings.ToUpper(string(clientID))))
				}
				fmt.Fprintln(writer, rt.translator.Text(i18n.DescriptionHeader))
				for _, item := range items {
					fmt.Fprintf(writer, "%s\t", humanText(item.ID))
					for _, clientID := range clientIDs {
						fmt.Fprintf(writer, "%s\t", humanText(item.Clients[string(clientID)]))
					}
					fmt.Fprintln(writer, humanText(item.Description))
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				if truncated {
					fmt.Fprintf(w, "showing %d of %d (pass --limit 0 for all)\n", len(items), total)
				}
				return nil
			})
		},
	}
	registerListFlags(command, &lf)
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
	verb := "enable"
	short := "Install a user-global hook bundle into selected or all compatible clients"
	if !enabled {
		verb = "disable"
		short = "Remove a user-global hook bundle from selected or all compatible clients"
	}
	command := &cobra.Command{
		Use:   verb + " <bundle-id>",
		Short: short,
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadHooksRuntime(options)
			if err != nil {
				return err
			}
			bundle, err := hooks.LoadBundle(rt.layout.Root, args[0])
			if err != nil {
				if os.IsNotExist(err) || strings.Contains(err.Error(), "no such file") {
					return notFoundError("%s", err.Error()).
						WithNextAction("rig hooks bundle list").
						WithCause(err)
				}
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
			format := resolveFormat(command, options)
			var beforeCommit func(hooks.ApplyResult) error
			if !enabled && format == FormatText {
				beforeCommit = func(planned hooks.ApplyResult) error {
					if len(planned.Shifts) == 0 {
						return nil
					}
					var shiftBuf strings.Builder
					if _, err := fmt.Fprintln(&shiftBuf, rt.translator.Text(i18n.HooksBundleDisableShifts, len(planned.Shifts))); err != nil {
						return err
					}
					for _, shift := range planned.Shifts {
						if _, err := fmt.Fprintf(&shiftBuf, "  %s\n", humanText(shift.String())); err != nil {
							return err
						}
					}
					return emitTextNotice(command, shiftBuf.String())
				}
			}
			result, err := manager.ApplyWithNotice(operations, beforeCommit)
			if err != nil {
				return err
			}
			var data any
			if enabled {
				data = hooksBundleEnableOutput{
					Action:     verb,
					Bundle:     bundle.ID,
					Changed:    result.Changed,
					Clients:    clientNames,
					Operations: result.Operations,
					Warnings:   result.Warnings,
				}
			} else {
				shifts := result.Shifts
				if shifts == nil {
					shifts = []hooks.IndexShift{}
				}
				data = hooksBundleDisableOutput{
					Action:     verb,
					Bundle:     bundle.ID,
					Changed:    result.Changed,
					Clients:    clientNames,
					Operations: result.Operations,
					Shifts:     shifts,
					Warnings:   result.Warnings,
				}
			}
			var warningStrings []string
			for _, warning := range result.Warnings {
				warningStrings = append(warningStrings, humanText(warning))
			}
			return emitSuccess(command, options, data, emitOptions{complete: true, warnings: warningStrings}, func(w io.Writer) error {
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
				_, err := fmt.Fprintln(w, rt.translator.Text(key, bundle.ID, strings.Join(clientNames, ",")))
				return err
			})
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "target client with a user hook adapter (repeatable; default every compatible client)")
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
			return nil, preconditionError("%s", translator.Text(i18n.NoCompatibleClients, bundle.ID))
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
			return nil, preconditionError("%s", translator.Text(i18n.ResourceIncompatible, bundle.ID, clientID))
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
