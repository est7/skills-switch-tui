package cli

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/plugin"
	"github.com/est7/skills-switch-tui/internal/resource"
	"github.com/est7/skills-switch-tui/internal/userresource"
	"github.com/spf13/cobra"
)

type pluginRuntime struct {
	catalog     catalog.Catalog
	projectRoot string
	userHome    string
	resources   resource.Layout
	translator  i18n.Translator
	manager     plugin.Manager
}

func loadPluginRuntime(options *rootOptions) (pluginRuntime, error) {
	base, err := loadCatalogRuntime(options)
	if err != nil {
		return pluginRuntime{}, err
	}
	userHome, err := resolveUserHome()
	if err != nil {
		return pluginRuntime{}, err
	}
	projectRoot, err := resolveProjectRoot(options.projectRoot, false)
	if err != nil {
		return pluginRuntime{}, err
	}
	mcpCatalog, err := loadMCPCatalog(base.resources.MCPCatalogFile())
	if err != nil {
		return pluginRuntime{}, err
	}
	hookBundles, hookBundlesErr := hooks.LoadBundles(base.resources.Root)
	userResCatalogs := make(map[userresource.Kind]userresource.Catalog)
	for _, descriptor := range userresource.Descriptors() {
		discovered, discoverErr := userresource.Discover(base.resources.UserResourceRoot(descriptor.Directory), descriptor.Kind, base.catalog.Clients)
		if discoverErr != nil {
			return pluginRuntime{}, discoverErr
		}
		userResCatalogs[descriptor.Kind] = discovered
	}
	manager := plugin.NewManager(plugin.Config{
		ResourcesRoot:  base.resources.Root,
		PluginsRoot:    base.resources.PluginsRoot(),
		ProjectRoot:    projectRoot,
		UserHome:       userHome,
		Clients:        base.catalog.Clients,
		Skills:         base.catalog,
		MCP:            mcpCatalog,
		HookBundles:    hookBundles,
		HookBundlesErr: hookBundlesErr,
		UserResources:  userResCatalogs,
		RunnerProgram:  hooks.RunnerProgram,
	})
	return pluginRuntime{
		catalog:     base.catalog,
		projectRoot: projectRoot,
		userHome:    userHome,
		resources:   base.resources,
		translator:  base.translator,
		manager:     manager,
	}, nil
}

func pluginManagerFromRuntime(rt runtime) plugin.Manager {
	hookBundles, hookBundlesErr := hooks.LoadBundles(rt.resources.Root)
	userResCatalogs := make(map[userresource.Kind]userresource.Catalog, len(rt.userResources))
	for kind, managed := range rt.userResources {
		userResCatalogs[kind] = managed.catalog
	}
	return plugin.NewManager(plugin.Config{
		ResourcesRoot:  rt.resources.Root,
		PluginsRoot:    rt.resources.PluginsRoot(),
		ProjectRoot:    rt.projectRoot,
		UserHome:       rt.userHome,
		Clients:        rt.catalog.Clients,
		Skills:         rt.catalog,
		MCP:            rt.mcpCatalog,
		MCPCatalogErr:  rt.mcpCatalogErr,
		HookBundles:    hookBundles,
		HookBundlesErr: hookBundlesErr,
		UserResources:  userResCatalogs,
		RunnerProgram:  hooks.RunnerProgram,
	})
}

func newPluginCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:     "plugin",
		Aliases: []string{"plugins"},
		Short:   "Manage composite plugins across skills, MCP, hooks, and file resources",
		Args:    cobra.NoArgs,
	}
	command.AddCommand(newPluginListCommand(options))
	command.AddCommand(newPluginShowCommand(options))
	command.AddCommand(newPluginValidateCommand(options))
	command.AddCommand(newPluginToggleCommand(options, true))
	command.AddCommand(newPluginToggleCommand(options, false))
	return command
}

type pluginListOutput struct {
	Root    string            `json:"root"`
	Project string            `json:"project,omitempty"`
	Plugins []plugin.ListItem `json:"plugins"`
}

func newPluginListCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"query"},
		Short:   "List composite plugins and client state",
		Args:    cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			items, err := rt.manager.List()
			if err != nil {
				return err
			}
			if items == nil {
				items = []plugin.ListItem{}
			}
			output := pluginListOutput{
				Root:    rt.resources.PluginsRoot(),
				Project: rt.projectRoot,
				Plugins: items,
			}
			if outputJSON {
				return writeJSON(command, output)
			}
			fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(i18n.PluginRootLabel, humanText(output.Root)))
			if len(items) == 0 {
				fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(i18n.PluginEmpty))
				return nil
			}
			clientIDs := rt.catalog.Clients.IDs()
			writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(writer, "%s\t%s\t", rt.translator.Text(i18n.PluginHeader), rt.translator.Text(i18n.PluginItemsHeader))
			for _, cid := range clientIDs {
				fmt.Fprintf(writer, "%s\t", humanText(strings.ToUpper(string(cid))))
			}
			fmt.Fprintln(writer, rt.translator.Text(i18n.DescriptionHeader))
			for _, item := range items {
				fmt.Fprintf(writer, "%s\t%d\t", humanText(item.ID), item.ResourceCount)
				for _, cid := range clientIDs {
					cell := string(item.Clients[cid])
					if item.RequiresProject {
						cell = "needs-project"
					}
					fmt.Fprintf(writer, "%s\t", humanText(cell))
				}
				fmt.Fprintln(writer, humanText(item.Description))
			}
			return writer.Flush()
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func newPluginShowCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:     "show <id>",
		Aliases: []string{"inspect", "query"},
		Short:   "Inspect one composite plugin, its resources, and per-client status",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			inspection, err := rt.manager.Inspect(args[0])
			if err != nil {
				return err
			}
			if outputJSON {
				return writeJSON(command, inspection)
			}
			out := command.OutOrStdout()
			header := humanText(inspection.ID)
			if inspection.Description != "" {
				header += "  " + humanText(inspection.Description)
			}
			fmt.Fprintln(out, header)
			fmt.Fprintln(out, humanText(inspection.Path))

			clientIDs := rt.catalog.Clients.IDs()
			writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
			fmt.Fprintf(writer, "%s\t%s\t%s",
				rt.translator.Text(i18n.KindHeader),
				rt.translator.Text(i18n.ResourceHeader),
				rt.translator.Text(i18n.ScopeHeader),
			)
			for _, cid := range clientIDs {
				fmt.Fprintf(writer, "\t%s", humanText(strings.ToUpper(string(cid))))
			}
			fmt.Fprintln(writer)
			for _, member := range inspection.Resources {
				fmt.Fprintf(writer, "%s\t%s\t%s", humanText(string(member.Kind)), humanText(member.ID), humanText(string(member.Scope)))
				for _, cid := range clientIDs {
					fmt.Fprintf(writer, "\t%s", humanText(string(member.Clients[cid].State)))
				}
				fmt.Fprintln(writer)
			}
			if err := writer.Flush(); err != nil {
				return err
			}

			for _, member := range inspection.Resources {
				for _, cid := range clientIDs {
					view := member.Clients[cid]
					if view.Reason != "" || view.Target != "" {
						var detailParts []string
						if view.Target != "" {
							detailParts = append(detailParts, view.Target)
						}
						if view.Reason != "" {
							detailParts = append(detailParts, view.Reason)
						}
						fmt.Fprintf(out, "  %s:%s (%s): %s\n",
							humanText(string(member.Kind)),
							humanText(member.ID),
							humanText(string(cid)),
							humanText(strings.Join(detailParts, " — ")),
						)
					}
				}
			}

			if len(inspection.SharedWith) > 0 {
				fmt.Fprintf(out, "%s:\n", rt.translator.Text(i18n.PluginSharedWithHeader))
				keys := make([]string, 0, len(inspection.SharedWith))
				for key := range inspection.SharedWith {
					keys = append(keys, key)
				}
				sort.Strings(keys)
				for _, key := range keys {
					fmt.Fprintf(out, "  %s: %s\n", humanText(key), humanText(strings.Join(inspection.SharedWith[key], ", ")))
				}
			}
			return nil
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func newPluginValidateCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:     "validate [id]",
		Aliases: []string{"check"},
		Short:   "Validate one or all composite plugin manifests and SSOT references",
		Args:    cobra.MaximumNArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			var report plugin.ValidationReport
			if len(args) == 1 {
				report, err = rt.manager.Validate(args[0])
			} else {
				report, err = rt.manager.ValidateAll()
			}
			if err != nil {
				return err
			}
			if report.Issues == nil {
				report.Issues = []plugin.ValidationIssue{}
			}
			if outputJSON {
				if err := writeJSON(command, report); err != nil {
					return err
				}
			} else if report.Valid {
				fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(i18n.PluginValid))
			} else {
				writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
					rt.translator.Text(i18n.PluginHeader),
					rt.translator.Text(i18n.KindHeader),
					rt.translator.Text(i18n.ResourceHeader),
					rt.translator.Text(i18n.HookMessageHeader),
				)
				for _, issue := range report.Issues {
					fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
						humanText(issue.Plugin),
						humanText(string(issue.Kind)),
						humanText(issue.Resource),
						humanText(issue.Message),
					)
				}
				if err := writer.Flush(); err != nil {
					return err
				}
			}
			if !report.Valid {
				return &ExitError{Code: 1}
			}
			return nil
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func newPluginToggleCommand(options *rootOptions, enabled bool) *cobra.Command {
	var clients []string
	var dryRun bool
	var outputJSON bool
	verb := "enable"
	short := "Atomically enable a composite plugin across selected or compatible clients"
	if !enabled {
		verb = "disable"
		short = "Atomically disable a composite plugin across selected or compatible clients"
	}
	command := &cobra.Command{
		Use:   verb + " <id>",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			var requestedClients []client.ID
			if len(clients) > 0 {
				requestedClients, err = parseClients(clients, rt.catalog, rt.translator)
				if err != nil {
					return err
				}
			}
			var beforeCommit func(plugin.ApplyResult) error
			if !enabled && !outputJSON && !dryRun {
				beforeCommit = func(planned plugin.ApplyResult) error {
					return writePluginShifts(command, rt.translator, planned.Shifts)
				}
			}
			result, err := rt.manager.Apply(plugin.ApplyRequest{
				PluginID:     args[0],
				Clients:      requestedClients,
				Enabled:      enabled,
				DryRun:       dryRun,
				BeforeCommit: beforeCommit,
			})
			if err != nil {
				return err
			}
			if result.Shifts == nil {
				result.Shifts = []hooks.IndexShift{}
			}
			if outputJSON {
				return writeJSON(command, result)
			}
			if dryRun && !enabled && len(result.Shifts) > 0 {
				if err := writePluginShifts(command, rt.translator, result.Shifts); err != nil {
					return err
				}
			}
			clientNames := make([]string, len(result.Clients))
			for index, cid := range result.Clients {
				clientNames[index] = string(cid)
			}
			var key i18n.Key
			switch {
			case dryRun && enabled:
				key = i18n.PluginDryRunEnable
			case dryRun:
				key = i18n.PluginDryRunDisable
			case enabled && result.Changed:
				key = i18n.EnabledResource
			case enabled:
				key = i18n.PluginAlreadyEnabled
			case result.Changed:
				key = i18n.DisabledResource
			default:
				key = i18n.PluginAlreadyDisabled
			}
			fmt.Fprintln(command.OutOrStdout(), rt.translator.Text(key, result.Plugin, strings.Join(clientNames, ",")))
			for _, warning := range result.Warnings {
				fmt.Fprintln(command.ErrOrStderr(), rt.translator.Text(i18n.PluginWarning, humanText(warning)))
			}
			return nil
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "target client (repeatable; default every compatible client)")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "preflight and print planned changes without modifying disk")
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func writePluginShifts(command *cobra.Command, translator i18n.Translator, shifts []hooks.IndexShift) error {
	if len(shifts) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(command.OutOrStdout(), translator.Text(i18n.PluginDisableShifts, len(shifts))); err != nil {
		return err
	}
	for _, shift := range shifts {
		if _, err := fmt.Fprintf(command.OutOrStdout(), "  %s\n", humanText(shift.String())); err != nil {
			return err
		}
	}
	return nil
}

func localizePluginCommands(command *cobra.Command, translator i18n.Translator) {
	for _, child := range command.Commands() {
		switch child.Name() {
		case "list":
			child.Short = translator.Text(i18n.PluginListShort)
		case "show":
			child.Short = translator.Text(i18n.PluginShowShort)
		case "validate":
			child.Short = translator.Text(i18n.PluginValidateShort)
		case "enable":
			child.Short = translator.Text(i18n.PluginEnableShort)
		case "disable":
			child.Short = translator.Text(i18n.PluginDisableShort)
		}
		localizeOutputFlags(child, translator)
		if flag := child.Flags().Lookup("client"); flag != nil {
			flag.Usage = translator.Text(i18n.PluginClientFlag)
		}
		if flag := child.Flags().Lookup("dry-run"); flag != nil {
			flag.Usage = translator.Text(i18n.PluginDryRunFlag)
		}
	}
}

func pluginIssuePath(pluginsRoot, pluginID string) string {
	if pluginID == "" {
		return pluginsRoot
	}
	if strings.HasSuffix(pluginID, plugin.ManifestExt) || strings.Contains(pluginID, ".") {
		return filepath.Join(pluginsRoot, pluginID)
	}
	return filepath.Join(pluginsRoot, pluginID+plugin.ManifestExt)
}

func pluginIssueDetail(issue plugin.ValidationIssue) string {
	switch {
	case issue.Kind != "" && issue.Resource != "":
		return fmt.Sprintf("%s %s: %s", issue.Kind, issue.Resource, issue.Message)
	case issue.Kind != "":
		return fmt.Sprintf("%s: %s", issue.Kind, issue.Message)
	default:
		return issue.Message
	}
}
