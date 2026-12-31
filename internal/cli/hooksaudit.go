package cli

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/x/ansi"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/hooks"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/resource"
	"github.com/spf13/cobra"
)

// newHooksAuditCommand reports every hook each client can run. It only
// reads: it loads the client registry directly instead of the Skill
// catalog, so it works on a home rig never initialized, and it
// takes no lock and creates nothing.
func newHooksAuditCommand(options *rootOptions) *cobra.Command {
	var clients []string
	command := &cobra.Command{
		Use:   "audit",
		Short: "Audit every hook each client can run, read-only",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			translator, err := i18n.FromEnvironment(options.language)
			if err != nil {
				return usageError("%s", err.Error())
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
			only, err := parseUserHookClients(clients, registry, translator)
			if err != nil {
				return err
			}
			projectRoot, err := resolveAuditProject(options.projectRoot, translator)
			if err != nil {
				return err
			}
			userHome, err := resolveUserHome()
			if err != nil {
				return err
			}
			program, err := hooks.RunnerProgram()
			if err != nil {
				program = ""
			}
			report, err := hooks.Audit(hooks.Options{
				UserHome:      userHome,
				ProjectRoot:   projectRoot,
				ResourcesRoot: layout.Root,
				Clients:       registry,
				Only:          only,
				RunnerProgram: program,
			})
			if err != nil {
				return err
			}
			if report.Complete {
				return emitSuccess(command, options, report, emitOptions{complete: true}, func(w io.Writer) error {
					return renderHooksAudit(w, report, auditPaths{home: userHome, project: projectRoot}, translator)
				})
			}
			erroredCount := 0
			for _, src := range report.Sources {
				if src.State == hooks.SourceError {
					erroredCount++
				}
			}
			msg := translator.Text(i18n.HooksAuditIncomplete, erroredCount)
			if resolveFormat(command, options) == FormatText {
				var buf bytes.Buffer
				if err := renderHooksAudit(&buf, report, auditPaths{home: userHome, project: projectRoot}, translator); err != nil {
					return err
				}
				if err := emitRaw(command, []byte(ansi.Strip(buf.String())), nil); err != nil {
					return err
				}
				return incompleteError(msg, report, true)
			}
			return incompleteError(msg, report, false)
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "client to audit (repeatable; default every client with a user hook adapter)")
	return command
}

func parseUserHookClients(values []string, registry client.Registry, translator i18n.Translator) ([]client.ID, error) {
	ids := make([]client.ID, 0, len(values))
	for _, value := range values {
		id := client.ID(value)
		if !registry.Has(id) {
			return nil, usageError("%s", translator.Text(i18n.UnknownClient, value)).
				WithHint("check registered clients with `rig status`")
		}
		if !registry.Supports(id, client.CapabilityUserHooks) {
			return nil, preconditionError("%s", translator.Text(i18n.ClientLacksUserHooks, value))
		}
		ids = append(ids, id)
	}
	return ids, nil
}

func resolveAuditProject(configured string, translator i18n.Translator) (string, error) {
	if configured == "" {
		directory, err := os.Getwd()
		if err != nil {
			return "", fmt.Errorf("get current directory: %w", err)
		}
		return directory, nil
	}
	directory, err := filepath.Abs(configured)
	if err != nil {
		return "", fmt.Errorf("resolve project directory: %w", err)
	}
	info, err := os.Stat(directory)
	if err != nil {
		if os.IsNotExist(err) {
			return "", notFoundError("project directory not found: %s", directory)
		}
		return "", err
	}
	if !info.IsDir() {
		return "", usageError("%s", translator.Text(i18n.ProjectNotDirectory, directory))
	}
	return directory, nil
}

func renderHooksAudit(out io.Writer, report hooks.Report, paths auditPaths, translator i18n.Translator) error {
	writer := tabwriter.NewWriter(out, 0, 4, 2, ' ', 0)
	items := map[client.ID][]hooks.Item{}
	var clients []client.ID
	seen := map[client.ID]bool{}
	note := func(id client.ID) {
		if !seen[id] {
			seen[id] = true
			clients = append(clients, id)
		}
	}
	for _, source := range report.Sources {
		note(source.Client)
	}
	for _, item := range report.Items {
		note(item.Client)
		items[item.Client] = append(items[item.Client], item)
	}
	counts := map[hooks.State]int{}
	for index, id := range clients {
		if index > 0 {
			fmt.Fprintln(writer)
		}
		fmt.Fprintf(writer, "%s\n", humanText(strings.ToUpper(string(id))))
		if len(items[id]) == 0 {
			fmt.Fprintf(writer, "  %s\n", translator.Text(i18n.HooksAuditNoHooks))
			continue
		}
		fmt.Fprintf(writer, "  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			translator.Text(i18n.ScopeHeader), translator.Text(i18n.SourceHeader), translator.Text(i18n.HookEventHeader),
			translator.Text(i18n.HookTypeHeader), translator.Text(i18n.TargetHeader), translator.Text(i18n.HookOwnerHeader),
			translator.Text(i18n.StateHeader), translator.Text(i18n.HookTrustHeader), translator.Text(i18n.ReasonHeader))
		for _, item := range items[id] {
			counts[item.State]++
			trust := "-"
			if item.Trust != nil {
				trust = string(item.Trust.Status)
			}
			humanRow(writer, string(item.Scope), hookSourceLabel(item.Source, paths), hookEventLabel(item), string(item.Type),
				hookTarget(item, paths), string(item.Owner), string(item.State), trust, hookReasons(item.DisabledBy))
		}
	}
	var errored []hooks.Source
	for _, source := range report.Sources {
		if source.State == hooks.SourceError {
			errored = append(errored, source)
		}
	}
	if len(errored) > 0 {
		fmt.Fprintf(writer, "\n%s\n  %s\t%s\t%s\n", translator.Text(i18n.HooksAuditSourceErrors),
			translator.Text(i18n.ClientHeader), translator.Text(i18n.PathHeader), translator.Text(i18n.HookErrorHeader))
		for _, source := range errored {
			humanRow(writer, string(source.Client), paths.short(source.Path), humanError(source.Error))
		}
	}
	if len(report.Diagnostics) > 0 {
		fmt.Fprintf(writer, "\n%s\n  %s\t%s\t%s\t%s\n", translator.Text(i18n.HooksAuditDiagnostics),
			translator.Text(i18n.ClientHeader), translator.Text(i18n.HookCodeHeader), translator.Text(i18n.PathHeader), translator.Text(i18n.HookMessageHeader))
		for _, diagnostic := range report.Diagnostics {
			path := "-"
			if diagnostic.Path != "" {
				path = paths.short(diagnostic.Path)
			}
			humanRow(writer, string(diagnostic.Client), diagnostic.Code, path, diagnostic.Message)
		}
	}
	fmt.Fprintf(writer, "\n%s\n", translator.Text(i18n.HooksAuditSummary, len(report.Items),
		counts[hooks.StateEnabled], counts[hooks.StateDisabled], counts[hooks.StateGated], counts[hooks.StateUnknown]))
	if !report.Complete {
		fmt.Fprintf(writer, "%s\n", translator.Text(i18n.HooksAuditIncomplete, len(errored)))
	}
	return writer.Flush()
}

func hookSourceLabel(source hooks.ItemSource, paths auditPaths) string {
	label := paths.short(source.Path)
	switch {
	case source.Plugin != "":
		label = source.Plugin
	case source.Package != "":
		label = packageLabel(source.Package)
	case source.Hook != "":
		return source.Hook + " (" + label + ")"
	}
	if source.Version != "" {
		label += "@" + source.Version
	}
	return label
}

func hookEventLabel(item hooks.Item) string {
	if item.Matcher == nil || *item.Matcher == "" {
		return item.Event
	}
	return item.Event + " (" + *item.Matcher + ")"
}

func hookTarget(item hooks.Item, paths auditPaths) string {
	switch item.Type {
	case hooks.TypeCommand, hooks.TypeModule:
		if item.Command == "" && item.Source.Target != "" {
			return paths.short(item.Source.Target)
		}
		if item.Command == "" {
			return "-"
		}
		if executable, ok := shellExecutable(item.Command); ok {
			return paths.short(executable)
		}
		return shellPlaceholder
	case hooks.TypeHTTP:
		if parsed, err := url.Parse(item.URL); err == nil && parsed.Host != "" {
			return parsed.Host
		}
	case hooks.TypeMCPTool:
		return item.Server + "/" + item.Tool
	}
	return "-"
}

func hookReasons(causes []hooks.Cause) string {
	if len(causes) == 0 {
		return "-"
	}
	reasons := make([]string, len(causes))
	for index, cause := range causes {
		reasons[index] = cause.Setting + "=" + cause.Value
	}
	return strings.Join(reasons, "; ")
}

type auditPaths struct {
	home    string
	project string
}

func (p auditPaths) short(path string) string {
	separator := string(filepath.Separator)
	if relative, ok := strings.CutPrefix(path, p.project+separator); ok {
		return "." + separator + relative
	}
	if relative, ok := strings.CutPrefix(path, p.home+separator); ok {
		return "~" + separator + relative
	}
	return path
}

func humanRow(writer io.Writer, cells ...string) {
	for index, cell := range cells {
		cells[index] = humanText(cell)
	}
	fmt.Fprintf(writer, "  %s\n", strings.Join(cells, "\t"))
}
