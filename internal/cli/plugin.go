package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/plugin"
	"github.com/loaful/agentrig/internal/resource"
	"github.com/loaful/agentrig/internal/userresource"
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
		Use:   "plugins",
		Short: "Manage composite plugins across skills, MCP, hooks, and file resources",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newPluginListCommand(options))
	command.AddCommand(newPluginShowCommand(options))
	command.AddCommand(newPluginValidateCommand(options))
	command.AddCommand(newPluginToggleCommand(options, true))
	command.AddCommand(newPluginToggleCommand(options, false))
	return command
}

type pluginListOutput struct {
	Root      string            `json:"root"`
	Project   string            `json:"project,omitempty"`
	Items     []plugin.ListItem `json:"items"`
	Total     int               `json:"total"`
	Truncated bool              `json:"truncated"`
}

func newPluginListCommand(options *rootOptions) *cobra.Command {
	var lf listFlags
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"query"},
		Short:   "List composite plugins and client state",
		Args:    noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			all, err := rt.manager.List()
			if err != nil {
				return err
			}
			for i := range all {
				all[i].Description = sanitizeListSnippet(all[i].Description, MaxListSnippetRunes)
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			output := pluginListOutput{
				Root:      rt.resources.PluginsRoot(),
				Project:   rt.projectRoot,
				Items:     items,
				Total:     total,
				Truncated: truncated,
			}
			return emitSuccess(command, options, output, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				fmt.Fprintln(w, rt.translator.Text(i18n.PluginRootLabel, humanText(output.Root)))
				if len(items) == 0 {
					_, err := fmt.Fprintln(w, rt.translator.Text(i18n.PluginEmpty))
					return err
				}
				clientIDs := rt.catalog.Clients.IDs()
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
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

func newPluginShowCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:     "show <id>",
		Aliases: []string{"inspect", "query"},
		Short:   "Inspect one composite plugin, its resources, and per-client status",
		Args:    exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			inspection, err := rt.manager.Inspect(args[0])
			if err != nil {
				return classifyPluginError(err, args[0])
			}
			return emitSuccess(command, options, inspection, emitOptions{complete: true}, func(w io.Writer) error {
				header := humanText(inspection.ID)
				if inspection.Description != "" {
					header += "  " + humanText(inspection.Description)
				}
				fmt.Fprintln(w, header)
				fmt.Fprintln(w, humanText(inspection.Path))

				clientIDs := rt.catalog.Clients.IDs()
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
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
							fmt.Fprintf(w, "  %s:%s (%s): %s\n",
								humanText(string(member.Kind)),
								humanText(member.ID),
								humanText(string(cid)),
								humanText(strings.Join(detailParts, " — ")),
							)
						}
					}
				}
				if len(inspection.SharedWith) > 0 {
					fmt.Fprintf(w, "%s:\n", rt.translator.Text(i18n.PluginSharedWithHeader))
					keys := make([]string, 0, len(inspection.SharedWith))
					for key := range inspection.SharedWith {
						keys = append(keys, key)
					}
					sort.Strings(keys)
					for _, key := range keys {
						fmt.Fprintf(w, "  %s: %s\n", humanText(key), humanText(strings.Join(inspection.SharedWith[key], ", ")))
					}
				}
				return nil
			})
		},
	}
	return command
}

func classifyPluginError(err error, id string) error {
	if err == nil {
		return nil
	}
	if os.IsNotExist(err) || strings.Contains(err.Error(), "unknown plugin") || strings.Contains(err.Error(), "no such file") {
		return notFoundError("%s", err.Error()).
			WithNextAction("rig plugins list").
			WithCause(err)
	}
	return err
}

func newPluginValidateCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:     "validate [id]",
		Aliases: []string{"check"},
		Short:   "Validate one or all composite plugin manifests and SSOT references",
		Args:    maxArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			rt, err := loadPluginRuntime(options)
			if err != nil {
				return err
			}
			var report plugin.ValidationReport
			if len(args) == 1 {
				report, err = rt.manager.Validate(args[0])
				if err != nil {
					return classifyPluginError(err, args[0])
				}
			} else {
				report, err = rt.manager.ValidateAll()
				if err != nil {
					return err
				}
			}
			if report.Issues == nil {
				report.Issues = []plugin.ValidationIssue{}
			}
			if report.Valid {
				return emitSuccess(command, options, report, emitOptions{complete: true}, func(w io.Writer) error {
					_, err := fmt.Fprintln(w, rt.translator.Text(i18n.PluginValid))
					return err
				})
			}
			return checkFailedError(
				fmt.Sprintf("plugin validation failed with %d issue(s)", len(report.Issues)),
				report,
				renderPluginValidationIssuesText(report, rt.translator),
			)
		},
	}
	return command
}

func renderPluginValidationIssuesText(report plugin.ValidationReport, translator i18n.Translator) string {
	var b strings.Builder
	writer := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
		translator.Text(i18n.PluginHeader),
		translator.Text(i18n.KindHeader),
		translator.Text(i18n.ResourceHeader),
		translator.Text(i18n.HookMessageHeader),
	)
	for _, issue := range report.Issues {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
			humanText(issue.Plugin),
			humanText(string(issue.Kind)),
			humanText(issue.Resource),
			humanText(issue.Message),
		)
	}
	_ = writer.Flush()
	return b.String()
}

func newPluginToggleCommand(options *rootOptions, enabled bool) *cobra.Command {
	var clients []string
	var dryRun bool
	verb := "enable"
	short := "Atomically enable a composite plugin across selected or compatible clients"
	if !enabled {
		verb = "disable"
		short = "Atomically disable a composite plugin across selected or compatible clients"
	}
	command := &cobra.Command{
		Use:   verb + " <id>",
		Short: short,
		Args:  exactArgs(1),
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
			format := resolveFormat(command, options)
			var beforeCommit func(plugin.ApplyResult) error
			if !enabled && format == FormatText && !dryRun {
				beforeCommit = func(planned plugin.ApplyResult) error {
					var shiftBuf strings.Builder
					if err := writePluginShiftsTo(&shiftBuf, rt.translator, planned.Shifts); err != nil {
						return err
					}
					return emitTextNotice(command, shiftBuf.String())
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
				return classifyPluginError(err, args[0])
			}
			if result.Shifts == nil {
				result.Shifts = []hooks.IndexShift{}
			}
			var warningStrings []string
			for _, warning := range result.Warnings {
				warningStrings = append(warningStrings, humanText(warning))
			}
			return emitSuccess(command, options, result, emitOptions{complete: true, warnings: warningStrings}, func(w io.Writer) error {
				if dryRun && !enabled && len(result.Shifts) > 0 {
					if err := writePluginShiftsTo(w, rt.translator, result.Shifts); err != nil {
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
				_, err := fmt.Fprintln(w, rt.translator.Text(key, result.Plugin, strings.Join(clientNames, ",")))
				return err
			})
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "target client (repeatable; default every compatible client)")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "preflight and print planned changes without modifying disk")
	return command
}

func writePluginShiftsTo(w io.Writer, translator i18n.Translator, shifts []hooks.IndexShift) error {
	if len(shifts) == 0 {
		return nil
	}
	if _, err := fmt.Fprintln(w, translator.Text(i18n.PluginDisableShifts, len(shifts))); err != nil {
		return err
	}
	for _, shift := range shifts {
		if _, err := fmt.Fprintf(w, "  %s\n", humanText(shift.String())); err != nil {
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
