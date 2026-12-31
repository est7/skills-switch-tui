package cli

import (
	"fmt"
	"io"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/userresource"
	"github.com/spf13/cobra"
)

func newUserResourceCommand(options *rootOptions, descriptor userresource.Descriptor) *cobra.Command {
	command := &cobra.Command{
		Use:   descriptor.Command,
		Short: descriptor.CommandSummary,
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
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

type userResourceListOutput struct {
	Kind      string             `json:"kind"`
	Scope     string             `json:"scope,omitempty"`
	Items     []userResourceView `json:"items"`
	Total     int                `json:"total"`
	Truncated bool               `json:"truncated"`
}

func parseUserResourceScope(descriptor userresource.Descriptor, raw string) (userresource.Scope, error) {
	scope := userresource.Scope(strings.TrimSpace(raw))
	if !descriptor.SupportsScope(scope) {
		valid := make([]string, 0, len(descriptor.Scopes))
		for _, target := range descriptor.Scopes {
			valid = append(valid, string(target.Scope))
		}
		return "", usageError("unknown %s scope %q: expected %s", descriptor.Kind, raw, strings.Join(valid, " or "))
	}
	return scope, nil
}

func newUserResourceListCommand(options *rootOptions, descriptor userresource.Descriptor) *cobra.Command {
	rawScope := string(descriptor.DefaultScope)
	var lf listFlags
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
		Args:    noArgs(),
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
			all := make([]userResourceView, 0, len(runtime.resources.Resources))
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
				all = append(all, item)
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := userResourceListOutput{
				Kind:      string(descriptor.Kind),
				Items:     items,
				Total:     total,
				Truncated: truncated,
			}
			if descriptor.IsMultiScope() {
				out.Scope = string(scope)
			}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t", runtime.translator.Text(i18n.ResourceHeader))
				for _, clientID := range clientIDs {
					fmt.Fprintf(writer, "%s\t", strings.ToUpper(string(clientID)))
				}
				fmt.Fprintln(writer)
				for _, item := range items {
					fmt.Fprintf(writer, "%s\t", item.ID)
					for _, clientID := range clientIDs {
						fmt.Fprintf(writer, "%s\t", item.Clients[string(clientID)])
					}
					fmt.Fprintln(writer)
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
	if descriptor.IsMultiScope() {
		command.Flags().StringVar(&rawScope, "scope", string(descriptor.DefaultScope), "projection scope: project or global")
	}
	registerListFlags(command, &lf)
	return command
}

type userResourceToggleOutput struct {
	Action  string   `json:"action"`
	Kind    string   `json:"kind"`
	Scope   string   `json:"scope,omitempty"`
	ID      string   `json:"id"`
	Changed bool     `json:"changed"`
	Clients []string `json:"clients"`
}

func newUserResourceToggleCommand(options *rootOptions, descriptor userresource.Descriptor, enabled bool) *cobra.Command {
	var clients []string
	rawScope := string(descriptor.DefaultScope)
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
		Args:  exactArgs(1),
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
				return notFoundError("unknown %s %q", descriptor.Kind, args[0]).
					WithNextAction(fmt.Sprintf("rig %s list", descriptor.Command))
			}
			selected, err := parseClientsForCapability(clients, runtime.catalog, runtime.translator, capability)
			if err != nil {
				return err
			}
			operations := make([]userresource.Operation, 0, len(selected))
			for _, clientID := range selected {
				if !resource.Supports(clientID) {
					return preconditionError("%s", runtime.translator.Text(i18n.ResourceIncompatible, resource.ID, clientID))
				}
				operations = append(operations, userresource.Operation{Resource: resource, Client: clientID, Enabled: enabled, Scope: scope})
			}
			changed, err := runtime.manager.ApplyWithResult(operations)
			if err != nil {
				return err
			}
			clientNames := make([]string, len(selected))
			for index, clientID := range selected {
				clientNames[index] = string(clientID)
			}
			output := userResourceToggleOutput{Action: verb, Kind: string(descriptor.Kind), ID: resource.ID, Changed: changed, Clients: clientNames}
			if descriptor.IsMultiScope() {
				output.Scope = string(scope)
			}
			return emitSuccess(command, options, output, emitOptions{complete: true}, func(w io.Writer) error {
				key := i18n.EnabledResource
				if !enabled {
					key = i18n.DisabledResource
				}
				_, err := fmt.Fprintln(w, runtime.translator.Text(key, resource.ID, strings.Join(clientNames, ",")))
				return err
			})
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "registered target client (repeatable)")
	if descriptor.IsMultiScope() {
		command.Flags().StringVar(&rawScope, "scope", string(descriptor.DefaultScope), "projection scope: project or global")
	}
	return command
}
