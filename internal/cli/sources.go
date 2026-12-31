package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/project"
	"github.com/loaful/agentrig/internal/projection"
	"github.com/loaful/agentrig/internal/source"
	"github.com/spf13/cobra"
)

func newSourceCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "sources",
		Short: "Manage catalog source repositories",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newSourceListCommand(options))
	command.AddCommand(newSourceAddCommand(options))
	command.AddCommand(newUpdateCommand(options))
	command.AddCommand(newSourceRemoveCommand(options))
	command.AddCommand(newSourceMigrateCommand(options))
	return command
}

type migrationView struct {
	Source     string                 `json:"source"`
	Target     string                 `json:"target,omitempty"`
	Path       string                 `json:"path"`
	TargetPath string                 `json:"targetPath,omitempty"`
	Status     source.MigrationStatus `json:"status"`
	Reason     string                 `json:"reason,omitempty"`
}

func migrationStateKey(status source.MigrationStatus) i18n.Key {
	switch status {
	case source.MigrationMoved:
		return i18n.MigrateMoved
	case source.MigrationFailed:
		return i18n.MigrateFailed
	case source.MigrationRolledBack:
		return i18n.MigrateRolledBack
	case source.MigrationRollbackFailed:
		return i18n.MigrateRollbackFailed
	default:
		return i18n.MigrateSkipped
	}
}

func newSourceMigrateCommand(options *rootOptions) *cobra.Command {
	var dryRun bool
	command := &cobra.Command{
		Use:   "migrate",
		Short: "Move vendor checkouts registered under a bare repository name under their owner",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			runtime, err := loadCatalogRuntime(options)
			if err != nil {
				return err
			}
			lifecycle, err := sourceLifecycle(options, runtime)
			if err != nil {
				return err
			}
			outcome, migrateErr := lifecycle.Migrate(command.Context(), runtime.catalog.Sources, dryRun)
			views := make([]migrationView, 0, len(outcome.Migrations))
			for _, migration := range outcome.Migrations {
				views = append(views, migrationView{
					Source:     migration.SourceID,
					Target:     migration.TargetID,
					Path:       migration.Path,
					TargetPath: migration.TargetPath,
					Status:     migration.Status,
					Reason:     migration.Reason,
				})
			}
			if migrateErr != nil {
				return newCLIError(ErrCodeInternal, "%s", migrateErr.Error()).
					WithDetails(views).
					WithDetailsText(renderMigrationText(runtime.translator, views, dryRun)).
					WithCause(migrateErr)
			}
			return emitSuccess(command, options, views, emitOptions{complete: true}, func(w io.Writer) error {
				if len(views) == 0 {
					_, err := fmt.Fprint(w, runtime.translator.Text(i18n.MigrateNothingToDo))
					return err
				}
				_, err := io.WriteString(w, renderMigrationText(runtime.translator, views, dryRun))
				return err
			})
		},
	}
	command.Flags().BoolVar(&dryRun, "dry-run", false, "report the planned moves without changing anything")
	return command
}

func renderMigrationText(translator i18n.Translator, views []migrationView, dryRun bool) string {
	if len(views) == 0 {
		return ""
	}
	var b strings.Builder
	writer := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintf(writer, "%s\t%s\t%s\n",
		translator.Text(i18n.SourceHeader),
		translator.Text(i18n.TargetHeader),
		translator.Text(i18n.StateHeader),
	)
	relinked := false
	for _, view := range views {
		state := ""
		if !dryRun || view.Status == source.MigrationSkipped {
			state = translator.Text(migrationStateKey(view.Status))
			if view.Reason != "" {
				state += ": " + view.Reason
			}
		}
		if view.Status == source.MigrationMoved {
			relinked = true
		}
		fmt.Fprintf(writer, "%s\t%s\t%s\n", view.Source, view.Target, state)
	}
	_ = writer.Flush()
	if relinked {
		fmt.Fprint(&b, translator.Text(i18n.MigrateRelinkNotice))
	}
	return b.String()
}

type sourceRemoveOutput struct {
	ID string `json:"id"`
}

func newSourceRemoveCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:     "remove <source-id>",
		Aliases: []string{"delete", "del", "rm"},
		Short:   "Remove a clean vendor submodule and its catalog policy",
		Args:    exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadCatalogRuntime(options)
			if err != nil {
				return err
			}
			selected, err := selectVendorSources(runtime.catalog, args, runtime.translator)
			if err != nil {
				return err
			}
			lifecycle, err := sourceLifecycle(options, runtime)
			if err != nil {
				return err
			}
			if err := lifecycle.Remove(command.Context(), selected[0]); err != nil {
				return err
			}
			return emitSuccess(command, options, sourceRemoveOutput{ID: selected[0].ID}, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprint(w, runtime.translator.Text(i18n.SourceRemoved, selected[0].ID))
				return err
			})
		},
	}
	return command
}

type sourceView struct {
	ID                 string                      `json:"id"`
	Kind               string                      `json:"kind"`
	Scope              string                      `json:"scope"`
	Path               string                      `json:"path"`
	Skills             int                         `json:"skills"`
	Availability       string                      `json:"availability"`
	AvailabilityDetail string                      `json:"availabilityDetail,omitempty"`
	Branch             string                      `json:"branch,omitempty"`
	SkillPaths         []string                    `json:"skillPaths,omitempty"`
	SparsePaths        []string                    `json:"sparsePaths,omitempty"`
	DiscoveryStrategy  catalog.DiscoveryStrategy   `json:"discoveryStrategy,omitempty"`
	DiscoveryPriority  []catalog.DiscoveryStrategy `json:"discoveryPriority,omitempty"`
}

type sourceListOutput struct {
	Items     []sourceView `json:"items"`
	Total     int          `json:"total"`
	Truncated bool         `json:"truncated"`
}

func newSourceListCommand(options *rootOptions) *cobra.Command {
	var includeArchive bool
	var lf listFlags
	command := &cobra.Command{
		Use:     "list",
		Aliases: []string{"query"},
		Short:   "List catalog sources",
		Args:    noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			runtime, err := loadCatalogRuntime(options)
			if err != nil {
				return err
			}
			all := make([]sourceView, 0, len(runtime.catalog.Sources))
			for _, catalogSource := range runtime.catalog.Sources {
				if catalogSource.IsArchived() && !includeArchive {
					continue
				}
				all = append(all, sourceView{
					ID:                 catalogSource.ID,
					Kind:               string(catalogSource.Kind),
					Scope:              catalogSource.Scope,
					Path:               catalogSource.Path,
					Skills:             len(catalogSource.Skills),
					Availability:       sourceAvailability(catalogSource),
					AvailabilityDetail: catalogSource.AvailabilityDetail,
					Branch:             catalogSource.Branch,
					SkillPaths:         catalogSource.SkillPaths,
					SparsePaths:        catalogSource.SparsePaths,
					DiscoveryStrategy:  catalogSource.DiscoveryStrategy,
					DiscoveryPriority:  catalogSource.DiscoveryPriority,
				})
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := sourceListOutput{Items: items, Total: total, Truncated: truncated}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
					runtime.translator.Text(i18n.SourceHeader),
					runtime.translator.Text(i18n.KindHeader),
					runtime.translator.Text(i18n.SkillsHeader),
					runtime.translator.Text(i18n.BranchHeader),
					runtime.translator.Text(i18n.DiscoveryHeader),
					runtime.translator.Text(i18n.StateHeader),
					runtime.translator.Text(i18n.PathHeader),
				)
				for _, item := range items {
					fmt.Fprintf(writer, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n",
						item.ID,
						item.Kind,
						item.Skills,
						item.Branch,
						item.DiscoveryStrategy,
						item.Availability,
						item.Path,
					)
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
	command.Flags().BoolVar(&includeArchive, "archive", false, "include archived sources")
	registerListFlags(command, &lf)
	return command
}

func sourceAvailability(source catalog.Source) string {
	if source.IsCheckoutMissing() {
		return string(catalog.SourceCheckoutMissing)
	}
	if source.IsDiscoveryFailed() {
		return string(catalog.SourceDiscoveryFailed)
	}
	return "available"
}

type sourceAddOutput struct {
	ID     string `json:"id"`
	URL    string `json:"url"`
	Branch string `json:"branch"`
	Scope  string `json:"scope"`
}

func newSourceAddCommand(options *rootOptions) *cobra.Command {
	var name string
	var branch string
	var clientScope string
	var skillPaths []string
	var sparsePaths []string
	var discoveryPriority []string
	command := &cobra.Command{
		Use:     "add <git-url>",
		Aliases: []string{"create"},
		Short:   "Add a vendor repository as a git submodule",
		Args:    exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadSourceMutationRuntime(options)
			if err != nil {
				return err
			}
			scope := "shared"
			if clientScope != "" {
				if !runtime.catalog.Clients.Has(catalog.Client(clientScope)) {
					return usageError("%s", runtime.translator.Text(i18n.UnknownClient, clientScope))
				}
				scope = clientScope
			}
			cleanSparsePaths := make([]string, 0, len(sparsePaths))
			for _, path := range sparsePaths {
				if path = strings.TrimSpace(path); path != "" {
					cleanSparsePaths = append(cleanSparsePaths, path)
				}
			}
			cleanSkillPaths := make([]string, 0, len(skillPaths))
			for _, path := range skillPaths {
				if path = strings.TrimSpace(path); path != "" {
					cleanSkillPaths = append(cleanSkillPaths, path)
				}
			}
			cleanDiscoveryPriority := make([]catalog.DiscoveryStrategy, 0, len(discoveryPriority))
			for _, strategy := range discoveryPriority {
				if strategy = strings.TrimSpace(strategy); strategy != "" {
					cleanDiscoveryPriority = append(cleanDiscoveryPriority, catalog.DiscoveryStrategy(strategy))
				}
			}
			repositoryURL := args[0]
			if ref, parseErr := source.ParseSourceRef(args[0]); parseErr == nil {
				repositoryURL = ref.CloneURL
				if name == "" {
					name = ref.Name
				}
				if !command.Flags().Changed("branch") && ref.Branch != "" {
					branch = ref.Branch
				}
				if len(cleanSkillPaths) == 0 && len(cleanDiscoveryPriority) == 0 && ref.Subpath != "" {
					cleanSkillPaths = []string{ref.Subpath}
				}
			}
			if name == "" {
				return usageError("%s", runtime.translator.Text(i18n.SourceNameRequired))
			}
			if err := runtime.manager.Add(command.Context(), source.AddRequest{
				Name:              name,
				URL:               repositoryURL,
				Branch:            branch,
				Scope:             scope,
				SkillPaths:        cleanSkillPaths,
				SparsePaths:       cleanSparsePaths,
				DiscoveryPriority: cleanDiscoveryPriority,
			}); err != nil {
				return err
			}
			sourceID := catalog.ScopedSourceID(catalog.SourceVendor, scope, name)
			out := sourceAddOutput{ID: sourceID, URL: source.SanitizeURL(repositoryURL), Branch: branch, Scope: scope}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprint(w, runtime.translator.Text(i18n.SourceAdded, sourceID))
				return err
			})
		},
	}
	command.Flags().StringVar(&name, "name", "", "source name as owner/repo (derived from the remote when omitted)")
	command.Flags().StringVar(&branch, "branch", "main", "tracked branch")
	command.Flags().StringVar(&clientScope, "client", "", "restrict the entire source to one registered client")
	command.Flags().StringSliceVar(&skillPaths, "skill-path", nil, "authoritative Skill directory path (repeatable)")
	command.Flags().StringSliceVar(&sparsePaths, "sparse", nil, "additional sparse-checkout path (repeatable)")
	command.Flags().StringSliceVar(&discoveryPriority, "discovery-priority", nil, "source discovery strategy priority (repeatable)")
	return command
}

func newUpdateCommand(options *rootOptions) *cobra.Command {
	var dryRun bool
	command := &cobra.Command{
		Use:     "update [source-id]",
		Aliases: []string{"up"},
		Short:   "Update vendor sources from their tracked branches",
		Args:    maxArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadCatalogRuntime(options)
			if err != nil {
				return err
			}
			selected, err := selectVendorSources(runtime.catalog, args, runtime.translator)
			if err != nil {
				return err
			}
			lifecycle, err := sourceLifecycle(options, runtime)
			if err != nil {
				return err
			}
			outcome, updateErr := lifecycle.Update(command.Context(), selected, dryRun)
			out := updateOutput{
				Updates:   outcome.Results,
				Pruned:    toPrunedLinks(outcome.Pruned),
				Refreshed: outcome.Refreshed,
				Failures:  updateFailures(updateErr),
			}
			if updateErr != nil {
				return newCLIError(ErrCodeInternal, "%s", updateErr.Error()).
					WithDetails(out).
					WithDetailsText(renderUpdateText(runtime.translator, outcome)).
					WithCause(updateErr)
			}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := io.WriteString(w, renderUpdateText(runtime.translator, outcome))
				return err
			})
		},
	}
	command.Flags().BoolVar(&dryRun, "dry-run", false, "inspect updates without changing submodules")
	return command
}

func renderUpdateText(translator i18n.Translator, outcome source.UpdateOutcome) string {
	var b strings.Builder
	writer := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n",
		translator.Text(i18n.SourceHeader),
		translator.Text(i18n.BranchHeader),
		translator.Text(i18n.CurrentHeader),
		translator.Text(i18n.RemoteHeader),
		translator.Text(i18n.ChangedHeader),
	)
	for _, result := range outcome.Results {
		changed := translator.Text(i18n.ChangedNo)
		if result.Changed {
			changed = translator.Text(i18n.ChangedYes)
		}
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n",
			result.SourceID,
			result.Branch,
			shortRevision(result.Current),
			shortRevision(result.Remote),
			changed,
		)
	}
	_ = writer.Flush()
	if len(outcome.Pruned) > 0 {
		fmt.Fprintln(&b, translator.Text(i18n.UpdatePrunedSummary, len(outcome.Pruned)))
		_ = writeOrphanTableTo(&b, translator, outcome.Pruned)
	}
	if len(outcome.Refreshed) > 0 {
		fmt.Fprintln(&b, translator.Text(i18n.UpdateRefreshedSummary, len(outcome.Refreshed)))
		rw := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
		fmt.Fprintf(rw, "%s\t%s\t%s\n",
			translator.Text(i18n.ClientHeader),
			translator.Text(i18n.ResourceHeader),
			translator.Text(i18n.PathHeader),
		)
		for _, item := range outcome.Refreshed {
			fmt.Fprintf(rw, "%s\t%s\t%s\n", item.Client, item.Name, item.Path)
		}
		_ = rw.Flush()
	}
	return b.String()
}

type updateOutput struct {
	Updates   []source.UpdateResult      `json:"updates"`
	Pruned    []prunedLink               `json:"pruned"`
	Refreshed []projection.RefreshedCopy `json:"refreshed,omitempty"`
	Failures  []updateFailure            `json:"failures"`
}

type updateFailure struct {
	Source    string `json:"source,omitempty"`
	Path      string `json:"path,omitempty"`
	Operation string `json:"operation,omitempty"`
	Error     string `json:"error"`
}

func updateFailures(err error) []updateFailure {
	if err == nil {
		return []updateFailure{}
	}
	failures := make([]updateFailure, 0)
	var visit func(error)
	visit = func(candidate error) {
		if joined, ok := candidate.(interface{ Unwrap() []error }); ok {
			for _, nested := range joined.Unwrap() {
				visit(nested)
			}
			return
		}
		var attributed *source.SourceError
		if errors.As(candidate, &attributed) {
			failures = append(failures, updateFailure{
				Source: attributed.SourceID, Path: attributed.Path, Operation: attributed.Operation, Error: source.SanitizeOutput(attributed.Err.Error()),
			})
			return
		}
		failures = append(failures, updateFailure{Error: source.SanitizeOutput(candidate.Error())})
	}
	visit(err)
	return failures
}

type prunedLink struct {
	Client string `json:"client"`
	Scope  string `json:"scope"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Target string `json:"target"`
}

func toPrunedLinks(orphans []projection.Orphan) []prunedLink {
	links := make([]prunedLink, 0, len(orphans))
	for _, orphan := range orphans {
		links = append(links, prunedLink{
			Client: string(orphan.Client),
			Scope:  string(orphan.Scope),
			Name:   orphan.Name,
			Path:   orphan.Path,
			Target: orphan.Target,
		})
	}
	return links
}

func sourceLifecycle(options *rootOptions, runtime catalogRuntime) (source.Lifecycle, error) {
	start := options.projectRoot
	if start == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return source.Lifecycle{}, fmt.Errorf("get current directory: %w", err)
		}
		start = cwd
	}
	projectRoot, _ := project.FindRoot(start)
	userHome, err := resolveUserHome()
	if err != nil {
		return source.Lifecycle{}, err
	}
	return source.Lifecycle{Manager: runtime.manager, ProjectRoot: projectRoot, UserHome: userHome}, nil
}

func writeOrphanTableTo(w io.Writer, translator i18n.Translator, orphans []projection.Orphan) error {
	writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(writer, "%s\t%s\t%s\n",
		translator.Text(i18n.ClientHeader),
		translator.Text(i18n.ResourceHeader),
		translator.Text(i18n.PathHeader),
	)
	for _, orphan := range orphans {
		fmt.Fprintf(writer, "%s\t%s\t%s\n", orphan.Client, orphan.Name, orphan.Path)
	}
	return writer.Flush()
}

func selectVendorSources(loaded catalog.Catalog, args []string, translator i18n.Translator) ([]catalog.Source, error) {
	if len(args) == 1 {
		selected, ok := loaded.Source(args[0])
		if !ok {
			return nil, notFoundError("%s", translator.Text(i18n.UnknownSource, args[0])).
				WithNextAction("rig sources list")
		}
		if selected.IsArchived() || !selected.IsVendor() {
			return nil, preconditionError("%s", translator.Text(i18n.SourceNotVendor, selected.ID))
		}
		return []catalog.Source{selected}, nil
	}
	selected := make([]catalog.Source, 0)
	for _, candidate := range loaded.Sources {
		if candidate.IsVendor() {
			selected = append(selected, candidate)
		}
	}
	if len(selected) == 0 {
		return nil, notFoundError("%s", translator.Text(i18n.NoVendorSources)).
			WithNextAction("rig sources add <owner/repo>")
	}
	return selected, nil
}

func shortRevision(revision string) string {
	if len(revision) <= 12 {
		return revision
	}
	return revision[:12]
}
