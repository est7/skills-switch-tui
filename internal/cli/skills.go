package cli

import (
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/projection"
	"github.com/spf13/cobra"
)

func newSkillsCommand(options *rootOptions) *cobra.Command {
	command := &cobra.Command{
		Use:   "skills",
		Short: "List catalog skills and delete local skills or groups",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			return runGroupDefault(command, options)
		},
	}
	command.AddCommand(newListCommand(options))
	command.AddCommand(newSkillDiscoverCommand(options))
	command.AddCommand(newSkillAdoptCommand(options))
	command.AddCommand(newShowCommand(options))
	command.AddCommand(newEnableCommand(options, true))
	command.AddCommand(newEnableCommand(options, false))
	command.AddCommand(newSkillCreateCommand(options))
	command.AddCommand(newSkillDeleteCommand(options))
	command.AddCommand(newSkillPruneCommand(options))
	command.AddCommand(newSkillTagCommand(options))
	return command
}

type adoptedSkillOutput struct {
	Path     string                    `json:"path"`
	SkillID  string                    `json:"skillId"`
	SSOTPath string                    `json:"ssotPath"`
	Status   projection.AdoptionStatus `json:"status"`
	Reason   string                    `json:"reason"`
}

func adoptionStatusKey(status projection.AdoptionStatus) i18n.Key {
	switch status {
	case projection.AdoptionAdopted:
		return i18n.AdoptAdopted
	case projection.AdoptionFailed:
		return i18n.AdoptFailed
	case projection.AdoptionStranded:
		return i18n.AdoptStranded
	default:
		return i18n.AdoptRefused
	}
}

func newSkillAdoptCommand(options *rootOptions) *cobra.Command {
	var scope, group string
	command := &cobra.Command{
		Use:   "adopt <path>...",
		Short: "Adopt unmanaged Skills into the local catalog",
		Args:  minArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadRuntime(options)
			if err != nil {
				return err
			}
			adoptions, adoptErr := runtime.projection.AdoptSkills(args, scope, group)
			result := make([]adoptedSkillOutput, 0, len(adoptions))
			for _, adoption := range adoptions {
				result = append(result, adoptedSkillOutput{
					Path:     adoption.Path,
					SkillID:  adoption.SkillID,
					SSOTPath: adoption.SSOTPath,
					Status:   adoption.Status,
					Reason:   adoption.Reason,
				})
			}
			if adoptErr != nil {
				return newCLIError(ErrCodeInternal, "%s", adoptErr.Error()).
					WithDetails(result).
					WithDetailsText(renderAdoptionTable(runtime.translator, result)).
					WithCause(adoptErr)
			}
			return emitSuccess(command, options, result, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := io.WriteString(w, renderAdoptionTable(runtime.translator, result))
				return err
			})
		},
	}
	command.Flags().StringVar(&scope, "scope", "shared", "local scope: shared or a registered client id")
	command.Flags().StringVar(&group, "group", "", "group directory (default: a standalone group named after the Skill)")
	return command
}

func renderAdoptionTable(translator i18n.Translator, result []adoptedSkillOutput) string {
	var b strings.Builder
	writer := tabwriter.NewWriter(&b, 0, 4, 2, ' ', 0)
	fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n",
		translator.Text(i18n.PathHeader),
		translator.Text(i18n.SkillHeader),
		translator.Text(i18n.TargetHeader),
		translator.Text(i18n.StateHeader),
		translator.Text(i18n.ReasonHeader),
	)
	for _, adoption := range result {
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n",
			adoption.Path,
			adoption.SkillID,
			adoption.SSOTPath,
			translator.Text(adoptionStatusKey(adoption.Status)),
			adoption.Reason,
		)
	}
	_ = writer.Flush()
	return b.String()
}

type discoveredSkillOutput struct {
	Client string `json:"client"`
	Scope  string `json:"scope"`
	Name   string `json:"name"`
	Path   string `json:"path"`
}

type discoverListOutput struct {
	Items     []discoveredSkillOutput `json:"items"`
	Total     int                     `json:"total"`
	Truncated bool                    `json:"truncated"`
}

func newSkillDiscoverCommand(options *rootOptions) *cobra.Command {
	var rawScope string
	var lf listFlags
	command := &cobra.Command{
		Use:   "discover",
		Short: "Discover unmanaged Skills in registered client target directories",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			scopes, err := parseSkillDiscoveryScopes(rawScope)
			if err != nil {
				return err
			}
			runtime, err := loadRuntime(options)
			if err != nil {
				return err
			}
			discovered, err := runtime.projection.DiscoverUnmanagedSkills(scopes...)
			if err != nil {
				return err
			}
			all := make([]discoveredSkillOutput, 0, len(discovered))
			for _, skill := range discovered {
				all = append(all, discoveredSkillOutput{
					Client: string(skill.Client),
					Scope:  string(skill.Scope),
					Name:   skill.Name,
					Path:   skill.Path,
				})
			}
			items, total, truncated := paginate(all, lf.limit, lf.offset)
			out := discoverListOutput{Items: items, Total: total, Truncated: truncated}
			return emitSuccess(command, options, out, emitOptions{complete: !truncated, isList: true}, func(w io.Writer) error {
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n",
					runtime.translator.Text(i18n.ClientHeader),
					runtime.translator.Text(i18n.ScopeHeader),
					runtime.translator.Text(i18n.NameHeader),
					runtime.translator.Text(i18n.PathHeader),
				)
				for _, skill := range items {
					fmt.Fprintf(writer, "%s\t%s\t%s\t%s\n", skill.Client, skill.Scope, skill.Name, skill.Path)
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
	command.Flags().StringVar(&rawScope, "scope", "all", "discovery scope: project, global, or all")
	registerListFlags(command, &lf)
	return command
}

func parseSkillDiscoveryScopes(raw string) ([]projection.Scope, error) {
	switch strings.TrimSpace(raw) {
	case "all":
		return []projection.Scope{projection.ScopeProject, projection.ScopeGlobal}, nil
	case string(projection.ScopeProject):
		return []projection.Scope{projection.ScopeProject}, nil
	case string(projection.ScopeGlobal):
		return []projection.Scope{projection.ScopeGlobal}, nil
	default:
		return nil, usageError("unknown discovery scope %q: expected project, global, or all", raw)
	}
}

type pruneOutput struct {
	Applied  bool         `json:"applied"`
	Orphaned []prunedLink `json:"orphaned"`
	Pruned   []prunedLink `json:"pruned"`
}

// newSkillPruneCommand removes projections in the selected scope whose skill
// disappeared from its source. It lists candidates by default and only removes
// them with --yes.
func newSkillPruneCommand(options *rootOptions) *cobra.Command {
	var assumeYes bool
	var rawScope string
	command := &cobra.Command{
		Use:   "prune",
		Short: "Remove projections whose Skill left its source",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			scope, scopeErr := parseSkillScope(rawScope)
			if scopeErr != nil {
				return scopeErr
			}
			runtime, err := loadRuntime(options)
			if err != nil {
				return err
			}
			orphans, err := runtime.projection.OrphanedProjectionsAt(activeSources(runtime.catalog), scope)
			if err != nil {
				return err
			}
			if !assumeYes {
				out := pruneOutput{Applied: false, Orphaned: toPrunedLinks(orphans), Pruned: []prunedLink{}}
				return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
					if len(orphans) == 0 {
						_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.PruneNoOrphans))
						return err
					}
					if _, err := fmt.Fprintln(w, runtime.translator.Text(i18n.PruneDryRunSummary, len(orphans))); err != nil {
						return err
					}
					return writeOrphanTableTo(w, runtime.translator, orphans)
				})
			}
			pruned, pruneErr := runtime.projection.PruneOrphans(orphans)
			out := pruneOutput{Applied: true, Orphaned: toPrunedLinks(orphans), Pruned: toPrunedLinks(pruned)}
			if pruneErr != nil {
				return newCLIError(ErrCodeInternal, "%s", pruneErr.Error()).WithDetails(out).WithCause(pruneErr)
			}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				if len(pruned) == 0 {
					_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.PruneNoOrphans))
					return err
				}
				if _, err := fmt.Fprintln(w, runtime.translator.Text(i18n.UpdatePrunedSummary, len(pruned))); err != nil {
					return err
				}
				return writeOrphanTableTo(w, runtime.translator, pruned)
			})
		},
	}
	command.Flags().BoolVar(&assumeYes, "yes", false, "remove the orphaned projections (default: list only)")
	command.Flags().StringVar(&rawScope, "scope", string(projection.ScopeProject), "projection scope: project or global")
	return command
}

func newSkillCreateCommand(options *rootOptions) *cobra.Command {
	var group, scope, description string
	command := &cobra.Command{
		Use:   "create <name>",
		Short: "Scaffold a new local Skill skeleton",
		Args:  exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadSourceMutationRuntime(options)
			if err != nil {
				return err
			}
			if scope != "shared" {
				if err := runtime.catalog.Clients.Require(client.ID(scope), client.CapabilitySkills); err != nil {
					return usageError("%s", err.Error())
				}
			}
			skillDir, err := catalog.ScaffoldLocalSkill(runtime.resources.SkillsRoot(), scope, group, args[0], description)
			if err != nil {
				return err
			}
			target, _ := catalog.ResolveLocalSkillTarget(runtime.resources.SkillsRoot(), scope, group, args[0])
			out := map[string]any{"id": target.ID, "path": skillDir, "changed": true}
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.SkillCreated, skillDir))
				return err
			})
		},
	}
	command.Flags().StringVar(&group, "group", "", "group directory (default: a standalone group named after the Skill)")
	command.Flags().StringVar(&scope, "scope", "shared", "local scope (shared or a registered client id)")
	command.Flags().StringVar(&description, "description", "", "Skill description for the frontmatter")
	return command
}

type localDeletion struct {
	path           string
	skills         []catalog.Skill
	isGroup        bool
	prunedSourceID string
}

// resolveLocalDeletion maps a Skill or source id to a removable local target.
// Vendor sources are removed with `sources remove`; vendor skills are read-only;
// archived references are never removable.
func resolveLocalDeletion(loaded catalog.Catalog, id string, translator i18n.Translator) (localDeletion, error) {
	if skill, ok := loaded.Skill(id); ok {
		source, hasSource := loaded.Source(skill.SourceID)
		if source.IsVendor() {
			return localDeletion{}, preconditionError("%s", translator.Text(i18n.DeleteReadOnlySkill)).
				WithNextAction("rig sources remove " + shellQuoteArg(skill.SourceID))
		}
		if source.IsArchived() {
			return localDeletion{}, preconditionError("%s", translator.Text(i18n.DeleteArchivedUnsupported))
		}
		prunedSourceID := ""
		if hasSource && (len(source.Skills) <= 1 || filepath.Clean(skill.Path) == filepath.Clean(source.Path)) {
			prunedSourceID = skill.SourceID
		}
		return localDeletion{path: skill.Path, skills: []catalog.Skill{skill}, prunedSourceID: prunedSourceID}, nil
	}
	if source, ok := loaded.Source(id); ok {
		if source.IsVendor() {
			return localDeletion{}, preconditionError("%s", translator.Text(i18n.DeleteVendorViaSourceRemove, id)).
				WithNextAction("rig sources remove " + shellQuoteArg(id))
		}
		if source.IsArchived() {
			return localDeletion{}, preconditionError("%s", translator.Text(i18n.DeleteArchivedUnsupported))
		}
		return localDeletion{path: source.Path, skills: source.Skills, isGroup: true, prunedSourceID: source.ID}, nil
	}
	return localDeletion{}, notFoundError("%s", translator.Text(i18n.DeleteUnknownTarget, id)).
		WithNextAction("rig skills list")
}

type skillDeleteOutput struct {
	ID          string   `json:"id"`
	Group       bool     `json:"group"`
	Path        string   `json:"path"`
	DryRun      bool     `json:"dryRun,omitempty"`
	Changed     bool     `json:"changed"`
	Retirements []string `json:"retirements,omitempty"`
	Warnings    []string `json:"warnings,omitempty"`
}

func newSkillDeleteCommand(options *rootOptions) *cobra.Command {
	var confirmID string
	var dryRun bool
	var ignoredYes bool
	var clients []string
	command := &cobra.Command{
		Use:     "delete <skill-or-group-id>",
		Aliases: []string{"remove", "rm", "del"},
		Short:   "Delete a local Skill or group directory from the resource SSOT",
		Args:    exactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			id := args[0]
			if len(clients) > 0 {
				return usageError("--client cannot limit cleanup when deleting a shared provider; omit it to retire every projection")
			}
			if !dryRun {
				if confirmID == "" {
					if ignoredYes {
						return confirmationError(id, "-y/--yes does not authorize irreversible SSOT deletion of %s; pass --confirm %s", id, id)
					}
					translator, terr := i18n.FromEnvironment(options.language)
					if terr != nil {
						return usageError("%s", terr.Error())
					}
					return confirmationError(id, "%s", translator.Text(i18n.DeleteNeedsConfirmation, id))
				}
				if confirmID != id {
					return confirmationError(id, "--confirm %q does not match target %q", confirmID, id)
				}
			}
			runtime, err := loadRuntime(options)
			if err != nil {
				return err
			}
			plan, err := resolveLocalDeletion(runtime.catalog, id, runtime.translator)
			if err != nil {
				return err
			}
			if dryRun {
				retirements, preflightErr := runtime.projection.PreflightRetire(runtime.projection.DisableEverywhere(plan.skills))
				if preflightErr != nil {
					return preflightErr
				}
				if localErr := catalog.PreflightRemoveLocalResource(runtime.catalog.Root, plan.path); localErr != nil {
					return localErr
				}
				out := skillDeleteOutput{
					ID:          id,
					Group:       plan.isGroup,
					Path:        plan.path,
					DryRun:      true,
					Changed:     false,
					Retirements: retirements,
				}
				return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
					if _, err := fmt.Fprintf(w, "would delete %s (%s)\n", id, plan.path); err != nil {
						return err
					}
					for _, slot := range retirements {
						if _, err := fmt.Fprintf(w, "  retire projection %s\n", slot); err != nil {
							return err
						}
					}
					return nil
				})
			}
			warnings, err := runtime.projection.RetireAndRemove(runtime.projection.DisableEverywhere(plan.skills), plan.path, func() (func() error, error) {
				return catalog.StageRemoveLocalResource(runtime.catalog.Root, plan.path)
			})
			if err != nil {
				return err
			}
			var prunedSources, prunedSkills []string
			if plan.prunedSourceID != "" {
				prunedSources = []string{plan.prunedSourceID}
			}
			if !plan.isGroup {
				prunedSkills = []string{id}
			}
			if tagErr := catalog.CleanupTagReferences(runtime.catalog.Root, prunedSources, prunedSkills); tagErr != nil {
				warnings = append(warnings, fmt.Sprintf("cleanup tag references: %v", tagErr))
			}
			out := skillDeleteOutput{ID: id, Group: plan.isGroup, Path: plan.path, Changed: true, Warnings: warnings}
			return emitSuccess(command, options, out, emitOptions{complete: true, warnings: warnings}, func(w io.Writer) error {
				resultKey := i18n.DeletedSkill
				if plan.isGroup {
					resultKey = i18n.DeletedSource
				}
				_, err := fmt.Fprintln(w, runtime.translator.Text(resultKey, id))
				return err
			})
		},
	}
	command.Flags().StringVar(&confirmID, "confirm", "", "confirm irreversible SSOT deletion by repeating the exact target id")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "preview the deletion target without modifying disk")
	command.Flags().BoolVarP(&ignoredYes, "yes", "y", false, "never authorizes SSOT deletion; accepted only to emit a clear confirmation_required error")
	_ = command.Flags().MarkHidden("yes")
	command.Flags().StringSliceVar(&clients, "client", nil, "limit projection cleanup to these clients (default all)")
	return command
}
