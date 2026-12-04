package cli

import (
	"errors"
	"fmt"
	"strings"
	"text/tabwriter"

	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/userresource"
	"github.com/spf13/cobra"
)

func newUserResourceCommand(options *rootOptions, descriptor userresource.Descriptor) *cobra.Command {
	command := &cobra.Command{Use: descriptor.Command, Short: descriptor.CommandSummary, Args: cobra.NoArgs}
	command.AddCommand(newUserResourceListCommand(options, descriptor))
	command.AddCommand(newUserResourceToggleCommand(options, descriptor, true))
	command.AddCommand(newUserResourceToggleCommand(options, descriptor, false))
	if descriptor.Kind == userresource.KindHook {
		command.AddCommand(newHooksAuditCommand(options))
		command.AddCommand(newHooksBundleCommand(options))
		command.AddCommand(newHooksPolicyCommand(options))
		command.AddCommand(newHooksRunCommand(options))
	}
	return command
}

type userResourceView struct {
	ID      string            `json:"id"`
	Kind    string            `json:"kind"`
	Scope   string            `json:"scope,omitempty"`
	Clients map[string]string `json:"clients"`
}

func parseUserResourceScope(descriptor userresource.Descriptor, raw string) (userresource.Scope, error) {
	scope := userresource.Scope(strings.TrimSpace(raw))
	if !descriptor.SupportsScope(scope) {
		valid := make([]string, 0, len(descriptor.Scopes))
		for _, target := range descriptor.Scopes {
			valid = append(valid, string(target.Scope))
		}
		return "", fmt.Errorf("unknown %s scope %q: expected %s", descriptor.Kind, raw, strings.Join(valid, " or "))
	}
	return scope, nil
}

func newUserResourceListCommand(options *rootOptions, descriptor userresource.Descriptor) *cobra.Command {
	rawScope := string(descriptor.DefaultScope)
	var outputJSON bool
	short := "List user-global resources and client state"
	if descriptor.IsMultiScope() {
		short = "List resources and client state in one projection scope"
	} else if descriptor.DefaultScope == userresource.ScopeProject {
		short = "List project resources and client state"
	}
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"query"},
		Short:   short,
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			scope, err := parseUserResourceScope(descriptor, rawScope)
			if err != nil {
				return err
			}
			capability, err := descriptor.CapabilityFor(scope)
			if err != nil {
				return err
			}
			runtime, err := loadUserResourceRuntime(options, descriptor.Kind, scope)
			if err != nil {
				return err
			}
			clientIDs := runtime.catalog.Clients.IDsFor(capability)
			result := make([]userResourceView, 0, len(runtime.resources.Resources))
			for _, resource := range runtime.resources.Resources {
				item := userResourceView{
					ID:      resource.ID,
					Kind:    string(descriptor.Kind),
					Clients: make(map[string]string, len(clientIDs)),
				}
				if descriptor.IsMultiScope() {
					item.Scope = string(scope)
				}
				for _, clientID := range clientIDs {
					state, err := runtime.manager.StateAt(resource, clientID, scope)
					if err != nil {
						return err
					}
					item.Clients[string(clientID)] = string(state)
				}
				result = append(result, item)
			}
			if outputJSON {
				return writeJSON(command, result)
			}
			writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(writer, "%s\t", runtime.translator.Text(i18n.ResourceHeader))
			for _, clientID := range clientIDs {
				fmt.Fprintf(writer, "%s\t", strings.ToUpper(string(clientID)))
			}
			fmt.Fprintln(writer)
			for _, item := range result {
				fmt.Fprintf(writer, "%s\t", item.ID)
				for _, clientID := range clientIDs {
					fmt.Fprintf(writer, "%s\t", item.Clients[string(clientID)])
				}
				fmt.Fprintln(writer)
			}
			return writer.Flush()
		},
	}
	if descriptor.IsMultiScope() {
		command.Flags().StringVar(&rawScope, "scope", string(descriptor.DefaultScope), "projection scope: project or global")
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

type userResourceToggleOutput struct {
	Action  string   `json:"action"`
	Kind    string   `json:"kind"`
	Scope   string   `json:"scope,omitempty"`
	ID      string   `json:"id"`
	Clients []string `json:"clients"`
}

func newUserResourceToggleCommand(options *rootOptions, descriptor userresource.Descriptor, enabled bool) *cobra.Command {
	var clients []string
	rawScope := string(descriptor.DefaultScope)
	var outputJSON bool
	verb := "enable"
	short := "Enable a user-global resource for selected clients"
	if descriptor.IsMultiScope() {
		short = "Enable a resource in one projection scope for selected clients"
	} else if descriptor.DefaultScope == userresource.ScopeProject {
		short = "Enable a project resource for selected clients"
	}
	if !enabled {
		verb = "disable"
		short = "Disable a user-global resource for selected clients"
		if descriptor.IsMultiScope() {
			short = "Disable a resource in one projection scope for selected clients"
		} else if descriptor.DefaultScope == userresource.ScopeProject {
			short = "Disable a project resource for selected clients"
		}
	}
	command := &cobra.Command{
		Use:   verb + " <resource-id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			scope, err := parseUserResourceScope(descriptor, rawScope)
			if err != nil {
				return err
			}
			capability, err := descriptor.CapabilityFor(scope)
			if err != nil {
				return err
			}
			runtime, err := loadUserResourceRuntime(options, descriptor.Kind, scope)
			if err != nil {
				return err
			}
			resource, ok := runtime.resources.Resource(args[0])
			if !ok {
				return fmt.Errorf("unknown %s %q", descriptor.Kind, args[0])
			}
			selected, err := parseClientsForCapability(clients, runtime.catalog, runtime.translator, capability)
			if err != nil {
				return err
			}
			operations := make([]userresource.Operation, 0, len(selected))
			for _, clientID := range selected {
				if !resource.Supports(clientID) {
					return errors.New(runtime.translator.Text(i18n.ResourceIncompatible, resource.ID, clientID))
				}
				operations = append(operations, userresource.Operation{Resource: resource, Client: clientID, Enabled: enabled, Scope: scope})
			}
			if err := runtime.manager.Apply(operations); err != nil {
				return err
			}
			clientNames := make([]string, len(selected))
			for index, clientID := range selected {
				clientNames[index] = string(clientID)
			}
			if outputJSON {
				output := userResourceToggleOutput{Action: verb, Kind: string(descriptor.Kind), ID: resource.ID, Clients: clientNames}
				if descriptor.IsMultiScope() {
					output.Scope = string(scope)
				}
				return writeJSON(command, output)
			}
			key := i18n.EnabledResource
			if !enabled {
				key = i18n.DisabledResource
			}
			fmt.Fprintln(command.OutOrStdout(), runtime.translator.Text(key, resource.ID, strings.Join(clientNames, ",")))
			return nil
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "registered target client (repeatable)")
	if descriptor.IsMultiScope() {
		command.Flags().StringVar(&rawScope, "scope", string(descriptor.DefaultScope), "projection scope: project or global")
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}
