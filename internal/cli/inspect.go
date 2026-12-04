package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/systemprompt"
	"github.com/est7/skills-switch-tui/internal/tui"
	"github.com/est7/skills-switch-tui/internal/userresource"
	"github.com/spf13/cobra"
)

func newTUICommand(options *rootOptions) *cobra.Command {
	return &cobra.Command{
		Use:   "tui",
		Short: "Open the interactive terminal UI",
		Args:  cobra.NoArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			return runTUI(options)
		},
	}
}

func runTUI(options *rootOptions) error {
	runtime, err := loadRuntime(options)
	if err != nil {
		return err
	}
	userResources := make(map[userresource.Kind]tui.UserResourceSet, len(runtime.userResources))
	for kind, managed := range runtime.userResources {
		userResources[kind] = tui.UserResourceSet{Catalog: managed.catalog, Manager: managed.manager}
	}
	hookBundles, hookBundlesErr := hooks.LoadBundles(runtime.resources.Root)
	model := tui.NewModel(runtime.catalog, runtime.projectRoot, runtime.projection, &runtime.manager, runtime.translator, tui.Resources{
		MCPCatalog:    runtime.mcpCatalog,
		MCPManager:    runtime.mcpManager,
		Prompts:       runtime.prompts,
		PromptManager: runtime.promptMgr,
		UserResources: userResources,
		HookBundles: tui.HookBundleSet{
			ResourcesRoot: runtime.resources.Root,
			Bundles:       hookBundles,
			LoadErr:       hookBundlesErr,
		},
		Plugins: tui.PluginSet{
			ResourcesRoot: runtime.resources.Root,
			PluginsRoot:   runtime.resources.PluginsRoot(),
		},
		UserHome: runtime.userHome,
	})
	return tui.Run(model)
}

type clientProjectionView struct {
	Supported bool   `json:"supported"`
	State     string `json:"state"`
	Target    string `json:"target"`
}

type showOutput struct {
	ID            string                          `json:"id"`
	Name          string                          `json:"name"`
	Description   string                          `json:"description,omitempty"`
	MetadataIssue string                          `json:"metadataIssue,omitempty"`
	Source        string                          `json:"source"`
	Path          string                          `json:"path"`
	Archived      bool                            `json:"archived"`
	Clients       map[string]clientProjectionView `json:"clients"`
}

func newShowCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:     "show <skill-id>",
		Aliases: []string{"query"},
		Short:   "Show one skill and its project projections",
		Args:    cobra.ExactArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			runtime, err := loadRuntime(options)
			if err != nil {
				return err
			}
			skill, ok := runtime.catalog.Skill(args[0])
			if !ok {
				return errors.New(runtime.translator.Text(i18n.UnknownSkill, args[0]))
			}
			source, _ := runtime.catalog.Source(skill.SourceID)
			result := showOutput{
				ID:            skill.ID,
				Name:          skill.Name,
				Description:   skill.Description,
				MetadataIssue: skill.MetadataIssue,
				Source:        skill.SourceID,
				Path:          skill.Path,
				Archived:      source.IsArchived(),
				Clients:       make(map[string]clientProjectionView),
			}
			for _, client := range skillClientIDs(runtime.catalog.Clients, projection.ScopeProject) {
				state, stateErr := runtime.projection.State(skill, client)
				if stateErr != nil {
					return stateErr
				}
				target, targetErr := runtime.projection.TargetPath(skill, client)
				if targetErr != nil {
					return targetErr
				}
				result.Clients[string(client)] = clientProjectionView{
					Supported: skill.Supports(client),
					State:     string(state),
					Target:    target,
				}
			}
			if outputJSON {
				return writeJSON(command, result)
			}
			fmt.Fprintf(command.OutOrStdout(), "%s\n%s\n%s\n", result.ID, result.Description, result.Path)
			if result.MetadataIssue != "" {
				fmt.Fprintf(command.OutOrStdout(), "%s: %s\n", runtime.translator.Text(i18n.MetadataIssueLabel), result.MetadataIssue)
			}
			writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(writer, "%s\t%s\t%s\n", runtime.translator.Text(i18n.ClientHeader), runtime.translator.Text(i18n.StateHeader), runtime.translator.Text(i18n.PathHeader))
			for _, client := range skillClientIDs(runtime.catalog.Clients, projection.ScopeProject) {
				view := result.Clients[string(client)]
				fmt.Fprintf(writer, "%s\t%s\t%s\n", client, view.State, view.Target)
			}
			return writer.Flush()
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

type clientStatus struct {
	Client       string `json:"client"`
	Enabled      int    `json:"enabled"`
	Disabled     int    `json:"disabled"`
	Issues       int    `json:"issues"`
	Incompatible int    `json:"incompatible"`
}

type statusOutput struct {
	Project string         `json:"project"`
	Clients []clientStatus `json:"clients"`
}

func newStatusCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:   "status",
		Short: "Summarize project projection state by client",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			runtime, err := loadDoctorRuntime(options)
			if err != nil {
				return err
			}
			result, err := buildStatus(runtime)
			if err != nil {
				return err
			}
			if outputJSON {
				return writeJSON(command, result)
			}
			writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\n",
				runtime.translator.Text(i18n.ClientHeader),
				runtime.translator.Text(i18n.EnabledHeader),
				runtime.translator.Text(i18n.DisabledHeader),
				runtime.translator.Text(i18n.IssuesHeader),
				runtime.translator.Text(i18n.IncompatibleHeader),
			)
			for _, client := range result.Clients {
				fmt.Fprintf(writer, "%s\t%d\t%d\t%d\t%d\n", client.Client, client.Enabled, client.Disabled, client.Issues, client.Incompatible)
			}
			return writer.Flush()
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func buildStatus(runtime runtime) (statusOutput, error) {
	result := statusOutput{Project: runtime.projectRoot}
	for _, client := range skillClientIDs(runtime.catalog.Clients, projection.ScopeProject) {
		summary := clientStatus{Client: string(client)}
		for _, source := range runtime.catalog.Sources {
			if source.IsArchived() {
				continue
			}
			for _, skill := range source.Skills {
				state, err := runtime.projection.State(skill, client)
				if err != nil {
					return statusOutput{}, err
				}
				switch {
				case state == projection.StateEnabled || state == projection.StateGlobal:
					summary.Enabled++
				case state == projection.StateDisabled:
					summary.Disabled++
				case state == projection.StateIncompatible:
					summary.Incompatible++
				case isSkillIssueState(state):
					summary.Issues++
				}
			}
		}
		result.Clients = append(result.Clients, summary)
	}
	return result, nil
}

type doctorIssue struct {
	Kind     string `json:"kind"`
	Resource string `json:"resource"`
	Client   string `json:"client"`
	Scope    string `json:"scope,omitempty"`
	State    string `json:"state"`
	Path     string `json:"path"`
	Detail   string `json:"detail,omitempty"`
}

type doctorOutput struct {
	Healthy       bool          `json:"healthy"`
	Project       string        `json:"project"`
	ResourcesRoot string        `json:"resourcesRoot"`
	Issues        []doctorIssue `json:"issues"`
}

func newDoctorCommand(options *rootOptions) *cobra.Command {
	var outputJSON bool
	command := &cobra.Command{
		Use:   "doctor",
		Short: "Check catalog and project projection health",
		Args:  cobra.NoArgs,
		RunE: func(command *cobra.Command, _ []string) error {
			runtime, err := loadDoctorRuntime(options)
			if err != nil {
				return err
			}
			result, err := buildDoctor(runtime)
			if err != nil {
				return err
			}
			if outputJSON {
				if err := writeJSON(command, result); err != nil {
					return err
				}
			} else if result.Healthy {
				fmt.Fprintln(command.OutOrStdout(), runtime.translator.Text(i18n.DoctorHealthy))
			} else {
				writer := tabwriter.NewWriter(command.OutOrStdout(), 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\n", runtime.translator.Text(i18n.KindHeader), runtime.translator.Text(i18n.ResourceHeader), runtime.translator.Text(i18n.ClientHeader), runtime.translator.Text(i18n.ScopeHeader), runtime.translator.Text(i18n.StateHeader), runtime.translator.Text(i18n.PathHeader))
				for _, issue := range result.Issues {
					fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\n", issue.Kind, issue.Resource, issue.Client, issue.Scope, issue.State, issue.Path)
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				// The table has no room for a cause; print the ones that carry a
				// detail underneath it so a state like discovery-failed is
				// actionable without re-running with --json.
				for _, issue := range result.Issues {
					if issue.Detail == "" {
						continue
					}
					fmt.Fprintf(command.OutOrStdout(), "%s: %s\n", issue.Resource, issue.Detail)
				}
			}
			if !result.Healthy {
				return errors.New(runtime.translator.Text(i18n.DoctorFoundIssues, len(result.Issues)))
			}
			return nil
		},
	}
	command.Flags().BoolVar(&outputJSON, "json", false, "emit JSON")
	return command
}

func canonicalPathKey(path string) string {
	if path == "" {
		return ""
	}
	if canon, err := atomicfile.CanonicalPath(path); err == nil {
		return canon
	}
	return filepath.Clean(path)
}

func sameCanonicalPath(a, b string) bool {
	ca, cb := canonicalPathKey(a), canonicalPathKey(b)
	return ca != "" && ca == cb
}

type skillErrKey struct {
	client client.ID
	scope  projection.Scope
}

func skillTargetDir(runtime runtime, clientID client.ID, scope projection.Scope) (string, error) {
	if scope == projection.ScopeGlobal {
		return runtime.catalog.Clients.UserSkillsTargetDir(runtime.userHome, clientID)
	}
	return runtime.catalog.Clients.TargetDir(runtime.projectRoot, clientID)
}

func recordSkillIssueErr(
	result *doctorOutput,
	clientID client.ID,
	scope projection.Scope,
	resource string,
	targetPath string,
	err error,
	skillErrs map[skillErrKey]bool,
	invalidSkillPaths map[string]bool,
	invalidPathsByScope map[projection.Scope][]string,
) {
	key := skillErrKey{client: clientID, scope: scope}
	if skillErrs[key] {
		return
	}
	skillErrs[key] = true
	canonKey := canonicalPathKey(targetPath)
	if canonKey != "" && invalidSkillPaths[canonKey] {
		return
	}
	if canonKey != "" {
		invalidSkillPaths[canonKey] = true
	}
	if targetPath != "" {
		invalidPathsByScope[scope] = append(invalidPathsByScope[scope], targetPath)
	}
	if resource == "" {
		resource = "skills"
		if targetPath != "" {
			resource = filepath.Base(targetPath)
		}
	}
	result.Healthy = false
	result.Issues = append(result.Issues, doctorIssue{
		Kind:     "skill",
		Resource: resource,
		Client:   string(clientID),
		Scope:    string(scope),
		State:    "invalid",
		Path:     targetPath,
		Detail:   err.Error(),
	})
}

func validateSkillTargetDirs(
	runtime runtime,
	result *doctorOutput,
	skillErrs map[skillErrKey]bool,
	invalidSkillPaths map[string]bool,
	invalidPathsByScope map[projection.Scope][]string,
) {
	for _, clientID := range runtime.catalog.Clients.IDsFor(client.CapabilitySkills) {
		for _, scope := range []projection.Scope{projection.ScopeProject, projection.ScopeGlobal} {
			if !runtime.projection.SupportsScope(clientID, scope) {
				continue
			}
			targetDir, err := skillTargetDir(runtime, clientID, scope)
			if err != nil {
				continue
			}
			if _, lstatErr := os.Lstat(targetDir); errors.Is(lstatErr, os.ErrNotExist) {
				continue
			} else if lstatErr != nil {
				recordSkillIssueErr(result, clientID, scope, filepath.Base(targetDir), targetDir, lstatErr, skillErrs, invalidSkillPaths, invalidPathsByScope)
				continue
			}
			info, statErr := os.Stat(targetDir)
			if statErr != nil {
				recordSkillIssueErr(result, clientID, scope, filepath.Base(targetDir), targetDir, statErr, skillErrs, invalidSkillPaths, invalidPathsByScope)
				continue
			}
			if !info.IsDir() {
				recordSkillIssueErr(result, clientID, scope, filepath.Base(targetDir), targetDir, fmt.Errorf("skill projection directory %s exists and is not a directory", targetDir), skillErrs, invalidSkillPaths, invalidPathsByScope)
				continue
			}
			if _, readErr := os.ReadDir(targetDir); readErr != nil {
				recordSkillIssueErr(result, clientID, scope, filepath.Base(targetDir), targetDir, readErr, skillErrs, invalidSkillPaths, invalidPathsByScope)
			}
		}
	}
}

func recordOrphanInspectionError(
	runtime runtime,
	result *doctorOutput,
	scope projection.Scope,
	err error,
	invalidPathsByScope map[projection.Scope][]string,
) {
	msg := err.Error()
	for _, recorded := range invalidPathsByScope[scope] {
		if recorded != "" && strings.Contains(msg, recorded) {
			return
		}
	}
	var matchedClient string
	var matchedPath string
	resource := "projections"
	for _, clientID := range runtime.catalog.Clients.IDsFor(client.CapabilitySkills) {
		if !runtime.projection.SupportsScope(clientID, scope) {
			continue
		}
		targetDir, dirErr := skillTargetDir(runtime, clientID, scope)
		if dirErr != nil || targetDir == "" {
			continue
		}
		if strings.Contains(msg, targetDir) {
			matchedClient = string(clientID)
			matchedPath = targetDir
			resource = filepath.Base(targetDir)
			break
		}
	}
	result.Healthy = false
	result.Issues = append(result.Issues, doctorIssue{
		Kind:     "skill",
		Resource: resource,
		Client:   matchedClient,
		Scope:    string(scope),
		State:    "invalid",
		Path:     matchedPath,
		Detail:   msg,
	})
}

func buildDoctor(runtime runtime) (doctorOutput, error) {
	result := doctorOutput{
		Healthy:       true,
		Project:       runtime.projectRoot,
		ResourcesRoot: runtime.resources.Root,
	}
	skillErrs := make(map[skillErrKey]bool)
	invalidSkillPaths := make(map[string]bool)
	invalidPathsByScope := make(map[projection.Scope][]string)
	validateSkillTargetDirs(runtime, &result, skillErrs, invalidSkillPaths, invalidPathsByScope)

	for _, source := range runtime.catalog.Sources {
		if source.IsArchived() {
			continue
		}
		if source.IsCheckoutMissing() {
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{
				Kind: "source", Resource: source.ID, State: string(catalog.SourceCheckoutMissing), Path: source.Path,
				Detail: "configured vendor checkout is missing; run source update " + source.ID,
			})
		}
		if source.IsDiscoveryFailed() {
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{
				Kind: "source", Resource: source.ID, State: string(catalog.SourceDiscoveryFailed), Path: source.Path,
				Detail: source.AvailabilityDetail + "; its skills stay out of the catalog until this is fixed, or run source remove " + source.ID,
			})
		}
		for _, skill := range source.Skills {
			for _, clientID := range runtime.catalog.Clients.IDsFor(client.CapabilitySkills) {
				if runtime.projection.SupportsScope(clientID, projection.ScopeProject) && !skillErrs[skillErrKey{client: clientID, scope: projection.ScopeProject}] {
					projectHealth, err := runtime.projection.HealthAt(skill, clientID, projection.ScopeProject)
					if err != nil {
						targetPath, pathErr := runtime.projection.TargetPathAt(skill, clientID, projection.ScopeProject)
						if pathErr != nil {
							targetPath = ""
						}
						recordSkillIssueErr(&result, clientID, projection.ScopeProject, skill.ID, targetPath, err, skillErrs, invalidSkillPaths, invalidPathsByScope)
					} else if projectHealth.State != projection.StateDisabled && projectHealth.State != projection.StateIncompatible {
						projectState := projectHealth.State
						combinedState, stateErr := runtime.projection.State(skill, clientID)
						if stateErr != nil {
							if !skillErrs[skillErrKey{client: clientID, scope: projection.ScopeGlobal}] {
								recordSkillIssueErr(&result, clientID, projection.ScopeProject, skill.ID, projectHealth.Path, stateErr, skillErrs, invalidSkillPaths, invalidPathsByScope)
							}
						} else {
							if combinedState == projection.StateDuplicate {
								projectState = projection.StateDuplicate
							}
							if isSkillIssueState(projectState) {
								result.Healthy = false
								result.Issues = append(result.Issues, doctorIssue{
									Kind:     "skill",
									Resource: skill.ID,
									Client:   string(clientID),
									Scope:    string(projection.ScopeProject),
									State:    string(projectState),
									Path:     projectHealth.Path,
									Detail:   healthCauseDetail(projectHealth),
								})
							}
						}
					}
				}
				if runtime.projection.SupportsScope(clientID, projection.ScopeGlobal) && !skillErrs[skillErrKey{client: clientID, scope: projection.ScopeGlobal}] {
					globalHealth, err := runtime.projection.HealthAt(skill, clientID, projection.ScopeGlobal)
					if err != nil {
						targetPath, pathErr := runtime.projection.TargetPathAt(skill, clientID, projection.ScopeGlobal)
						if pathErr != nil {
							targetPath = ""
						}
						recordSkillIssueErr(&result, clientID, projection.ScopeGlobal, skill.ID, targetPath, err, skillErrs, invalidSkillPaths, invalidPathsByScope)
					} else if isSkillIssueState(globalHealth.State) {
						result.Healthy = false
						result.Issues = append(result.Issues, doctorIssue{
							Kind:     "skill",
							Resource: skill.ID,
							Client:   string(clientID),
							Scope:    string(projection.ScopeGlobal),
							State:    string(globalHealth.State),
							Path:     globalHealth.Path,
							Detail:   healthCauseDetail(globalHealth),
						})
					}
				}
			}
		}
	}
	active := activeSources(runtime.catalog)
	orphans, err := runtime.projection.OrphanedProjections(active)
	if err != nil {
		recordOrphanInspectionError(runtime, &result, projection.ScopeProject, err, invalidPathsByScope)
	} else {
		for _, orphan := range orphans {
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{Kind: "skill", Resource: orphan.Name, Client: string(orphan.Client), Scope: string(projection.ScopeProject), State: "orphaned", Path: orphan.Path})
		}
	}
	globalOrphans, err := runtime.projection.OrphanedProjectionsAt(active, projection.ScopeGlobal)
	if err != nil {
		recordOrphanInspectionError(runtime, &result, projection.ScopeGlobal, err, invalidPathsByScope)
	} else {
		for _, orphan := range globalOrphans {
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{Kind: "skill", Resource: orphan.Name, Client: string(orphan.Client), Scope: string(projection.ScopeGlobal), State: "orphaned", Path: orphan.Path})
		}
	}
	seenModifiedPaths := make(map[string]bool)
	for _, scope := range []projection.Scope{projection.ScopeProject, projection.ScopeGlobal} {
		modifiedOrphans, err := runtime.projection.OrphanedModifiedCopiesAt(active, scope)
		if err != nil {
			recordOrphanInspectionError(runtime, &result, scope, err, invalidPathsByScope)
			continue
		}
		for _, conflict := range modifiedOrphans {
			if seenModifiedPaths[conflict.Path] {
				continue
			}
			seenModifiedPaths[conflict.Path] = true
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{
				Kind:     "skill",
				Resource: conflict.Name,
				Client:   string(conflict.Client),
				Scope:    string(conflict.Scope),
				State:    string(projection.StateConflict),
				Path:     conflict.Path,
				Detail:   orphanedConflictDetail(conflict),
			})
		}
	}
	type mcpErrKey struct {
		client client.ID
		scope  mcp.Scope
	}
	mcpErrs := make(map[mcpErrKey]string)
	invalidMCPPaths := make(map[string]bool)
	recordMCPErr := func(clientID client.ID, scope mcp.Scope, targetPath string, stateErr error, fromStateAt bool) {
		key := mcpErrKey{client: clientID, scope: scope}
		if _, seen := mcpErrs[key]; seen {
			return
		}
		if targetPath == "" {
			targetPath, _, _ = runtime.mcpManager.TargetFile(clientID, scope)
		}
		errMsg := stateErr.Error()
		mcpErrs[key] = errMsg
		// Project-scope StateAt also inspects global config for mutual-exclusion/
		// duplicate checks. Deduplicate only when both scopes resolve to the same
		// canonical file or ValidateConfig confirms the project file itself is valid.
		if fromStateAt && scope == mcp.ScopeProject {
			if _, globalFailed := mcpErrs[mcpErrKey{client: clientID, scope: mcp.ScopeGlobal}]; globalFailed {
				globalPath, _, _ := runtime.mcpManager.TargetFile(clientID, mcp.ScopeGlobal)
				if sameCanonicalPath(targetPath, globalPath) {
					return
				}
				if _, projValErr := runtime.mcpManager.ValidateConfig(clientID, mcp.ScopeProject); projValErr == nil {
					return
				}
			}
		}
		canonKey := canonicalPathKey(targetPath)
		if canonKey != "" && invalidMCPPaths[canonKey] {
			return
		}
		if canonKey != "" {
			invalidMCPPaths[canonKey] = true
		}
		resource := "config"
		if targetPath != "" {
			resource = filepath.Base(targetPath)
		}
		result.Healthy = false
		result.Issues = append(result.Issues, doctorIssue{
			Kind:     "mcp",
			Resource: resource,
			Client:   string(clientID),
			Scope:    string(scope),
			State:    "invalid",
			Path:     targetPath,
			Detail:   errMsg,
		})
	}
	// Independently validate each client's global and project MCP configs so
	// malformed configs are reported even when the MCP catalog is empty.
	for _, clientID := range runtime.catalog.Clients.IDsFor(client.CapabilityMCP) {
		for _, scope := range []mcp.Scope{mcp.ScopeGlobal, mcp.ScopeProject} {
			if !runtime.mcpManager.SupportsScope(clientID, scope) {
				continue
			}
			if path, valErr := runtime.mcpManager.ValidateConfig(clientID, scope); valErr != nil {
				recordMCPErr(clientID, scope, path, valErr, false)
			}
		}
	}
	for _, name := range runtime.mcpCatalog.Names() {
		server, _ := runtime.mcpCatalog.Server(name)
		if secretIssues := mcp.SecretIssues(server); len(secretIssues) > 0 {
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{
				Kind: "mcp-catalog", Resource: name, State: "plaintext-secret", Path: runtime.mcpCatalog.Path,
				Detail: "replace " + strings.Join(secretIssues, ", ") + " with ${ENV_VAR} references",
			})
		}
		for _, clientID := range runtime.catalog.Clients.IDsFor(client.CapabilityMCP) {
			if runtime.mcpManager.SupportsScope(clientID, mcp.ScopeGlobal) {
				if _, failed := mcpErrs[mcpErrKey{client: clientID, scope: mcp.ScopeGlobal}]; !failed {
					state, err := runtime.mcpManager.StateAt(name, clientID, mcp.ScopeGlobal)
					if err != nil {
						recordMCPErr(clientID, mcp.ScopeGlobal, "", err, true)
					} else if state == mcp.StateConflict {
						path, _, pathErr := runtime.mcpManager.TargetFile(clientID, mcp.ScopeGlobal)
						if pathErr != nil {
							path = ""
						}
						result.Healthy = false
						result.Issues = append(result.Issues, doctorIssue{
							Kind:     "mcp",
							Resource: name,
							Client:   string(clientID),
							Scope:    string(mcp.ScopeGlobal),
							State:    string(state),
							Path:     path,
						})
					}
				}
			}
			if runtime.mcpManager.SupportsScope(clientID, mcp.ScopeProject) {
				if _, failed := mcpErrs[mcpErrKey{client: clientID, scope: mcp.ScopeProject}]; !failed {
					state, err := runtime.mcpManager.StateAt(name, clientID, mcp.ScopeProject)
					if err != nil {
						recordMCPErr(clientID, mcp.ScopeProject, "", err, true)
					} else if state == mcp.StateConflict || state == mcp.StateDuplicate {
						path, _, pathErr := runtime.mcpManager.TargetFile(clientID, mcp.ScopeProject)
						if pathErr != nil {
							path = ""
						}
						result.Healthy = false
						result.Issues = append(result.Issues, doctorIssue{
							Kind:     "mcp",
							Resource: name,
							Client:   string(clientID),
							Scope:    string(mcp.ScopeProject),
							State:    string(state),
							Path:     path,
						})
					}
				}
			}
		}
	}
	if runtime.promptsErr != nil {
		result.Healthy = false
		result.Issues = append(result.Issues, doctorIssue{
			Kind:     "system-prompt",
			Resource: "catalog",
			State:    "invalid",
			Path:     runtime.resources.SystemPromptsRoot(),
			Detail:   runtime.promptsErr.Error(),
		})
	}
	for _, group := range runtime.prompts.Groups {
		state, err := runtime.promptMgr.State(group)
		if err != nil {
			path, pathErr := runtime.catalog.Clients.UserPromptTargetDir(runtime.userHome, group.Client)
			if pathErr != nil {
				path = ""
			}
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{
				Kind:     "system-prompt",
				Resource: group.ID,
				Client:   string(group.Client),
				State:    "invalid",
				Path:     path,
				Detail:   err.Error(),
			})
			continue
		}
		if state != systemprompt.StatePartial && state != systemprompt.StateConflict && state != systemprompt.StateBroken && state != systemprompt.StateStale {
			continue
		}
		path, pathErr := runtime.catalog.Clients.UserPromptTargetDir(runtime.userHome, group.Client)
		if pathErr != nil {
			path = ""
		}
		result.Healthy = false
		result.Issues = append(result.Issues, doctorIssue{Kind: "system-prompt", Resource: group.ID, Client: string(group.Client), State: string(state), Path: path})
	}
	for _, descriptor := range userresource.Descriptors() {
		if discoverErr := runtime.userResourceErrs[descriptor.Kind]; discoverErr != nil {
			result.Healthy = false
			result.Issues = append(result.Issues, doctorIssue{
				Kind:     string(descriptor.Kind),
				Resource: "catalog",
				State:    "invalid",
				Path:     runtime.resources.UserResourceRoot(descriptor.Directory),
				Detail:   discoverErr.Error(),
			})
			continue
		}
		managed := runtime.userResources[descriptor.Kind]
		for _, resource := range managed.catalog.Resources {
			for _, scopeTarget := range descriptor.Scopes {
				for _, clientID := range runtime.catalog.Clients.IDsFor(scopeTarget.Capability) {
					state, err := managed.manager.StateAt(resource, clientID, scopeTarget.Scope)
					if err != nil {
						path, pathErr := managed.manager.TargetPathAt(resource, clientID, scopeTarget.Scope)
						if pathErr != nil {
							path = ""
						}
						result.Healthy = false
						result.Issues = append(result.Issues, doctorIssue{
							Kind:     string(descriptor.Kind),
							Resource: resource.ID,
							Client:   string(clientID),
							Scope:    string(scopeTarget.Scope),
							State:    "invalid",
							Path:     path,
							Detail:   err.Error(),
						})
						continue
					}
					if state != userresource.StateConflict && state != userresource.StateBroken {
						continue
					}
					path, pathErr := managed.manager.TargetPathAt(resource, clientID, scopeTarget.Scope)
					if pathErr != nil {
						path = ""
					}
					result.Healthy = false
					result.Issues = append(result.Issues, doctorIssue{
						Kind:     string(descriptor.Kind),
						Resource: resource.ID,
						Client:   string(clientID),
						Scope:    string(scopeTarget.Scope),
						State:    string(state),
						Path:     path,
					})
				}
			}
		}
	}
	pluginReport, err := pluginManagerFromRuntime(runtime).ValidateAll()
	if err != nil {
		result.Healthy = false
		result.Issues = append(result.Issues, doctorIssue{
			Kind:     "plugin",
			Resource: "catalog",
			State:    "invalid",
			Path:     runtime.resources.PluginsRoot(),
			Detail:   err.Error(),
		})
		return result, nil
	}
	for _, issue := range pluginReport.Issues {
		result.Healthy = false
		result.Issues = append(result.Issues, doctorIssue{
			Kind:     "plugin",
			Resource: issue.Plugin,
			State:    "invalid",
			Path:     pluginIssuePath(runtime.resources.PluginsRoot(), issue.Plugin),
			Detail:   pluginIssueDetail(issue),
		})
	}
	return result, nil
}

func isSkillIssueState(state projection.State) bool {
	switch state {
	case projection.StateIncompatibleEnabled,
		projection.StateConflict,
		projection.StateBroken,
		projection.StateStale,
		projection.StateDuplicate:
		return true
	default:
		return false
	}
}

func healthCauseDetail(health projection.Health) string {
	if health.Cause != nil {
		return health.Cause.Error()
	}
	return ""
}

func orphanedConflictDetail(conflict projection.OrphanedConflict) string {
	cause := "managed skill copy was modified locally"
	if conflict.Cause != nil {
		cause = conflict.Cause.Error()
	}
	if conflict.Target != "" {
		return fmt.Sprintf("orphaned %s (target: %s); inspect and remove manually", cause, conflict.Target)
	}
	return fmt.Sprintf("orphaned %s; inspect and remove manually", cause)
}

func writeJSON(command *cobra.Command, value any) error {
	encoder := json.NewEncoder(command.OutOrStdout())
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}
