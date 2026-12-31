package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/i18n"
	"github.com/loaful/agentrig/internal/mcp"
	"github.com/loaful/agentrig/internal/project"
	"github.com/loaful/agentrig/internal/projection"
	"github.com/loaful/agentrig/internal/resource"
	"github.com/loaful/agentrig/internal/source"
	"github.com/loaful/agentrig/internal/systemprompt"
	"github.com/loaful/agentrig/internal/userresource"
	"github.com/spf13/cobra"
)

type rootOptions struct {
	resourcesRoot string
	projectRoot   string
	language      string
	outputJSON    bool
	outputPretty  bool
	rawFields     string
	fields        []string
	showVersion   bool
}

type runtime struct {
	catalog          catalog.Catalog
	projectRoot      string
	userHome         string
	projection       projection.Manager
	translator       i18n.Translator
	resources        resource.Layout
	manager          source.Manager
	mcpCatalog       mcp.Catalog
	mcpCatalogErr    error
	mcpManager       mcp.Manager
	prompts          systemprompt.Catalog
	promptsErr       error
	promptMgr        systemprompt.Manager
	userResources    map[userresource.Kind]managedUserResource
	userResourceErrs map[userresource.Kind]error
}

type managedUserResource struct {
	catalog userresource.Catalog
	manager userresource.Manager
}

type mcpRuntime struct {
	catalog     catalog.Catalog
	projectRoot string
	userHome    string
	translator  i18n.Translator
	mcpCatalog  mcp.Catalog
	mcpManager  mcp.Manager
}

type promptRuntime struct {
	translator i18n.Translator
	prompts    systemprompt.Catalog
	promptMgr  systemprompt.Manager
}

type userResourceRuntime struct {
	catalog    catalog.Catalog
	translator i18n.Translator
	resources  userresource.Catalog
	manager    userresource.Manager
}

type catalogRuntime struct {
	catalog    catalog.Catalog
	translator i18n.Translator
	resources  resource.Layout
	manager    source.Manager
}

func NewRootCommand(version string) *cobra.Command {
	command, _ := newRootCommandWithOptions(version)
	return command
}

func newRootCommandWithOptions(version string) (*cobra.Command, *rootOptions) {
	defaultLanguage := os.Getenv("RIG_LANG")
	if defaultLanguage == "" {
		defaultLanguage = "auto"
	}
	options := &rootOptions{language: defaultLanguage}
	translator, _ := i18n.FromEnvironment(defaultLanguage)
	command := &cobra.Command{
		Use:           "rig",
		Short:         translator.Text(i18n.RootShort),
		Args:          noArgs(),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return validateCommandInputs(cmd, options, args)
		},
		RunE: func(command *cobra.Command, _ []string) error {
			if options.showVersion {
				return emitVersion(command, options, version)
			}
			if options.outputPretty {
				return command.Help()
			}
			if options.outputJSON || len(options.fields) > 0 {
				doc := buildRootSchema(command, version)
				return emitSuccess(command, options, doc, emitOptions{complete: true}, nil)
			}
			if isInteractiveCommand(command) {
				return runTUI(command, options)
			}
			if resolveFormat(command, options) == FormatText {
				return command.Help()
			}
			doc := buildRootSchema(command, version)
			return emitSuccess(command, options, doc, emitOptions{complete: true}, nil)
		},
	}
	command.CompletionOptions.DisableDefaultCmd = true
	command.SetFlagErrorFunc(func(target *cobra.Command, err error) error {
		return usageError("%s", err.Error()).WithNextAction(target.CommandPath() + " --help")
	})
	command.PersistentFlags().StringVar(&options.resourcesRoot, "resources", "", translator.Text(i18n.ResourcesFlag))
	command.PersistentFlags().StringVar(&options.projectRoot, "project", "", translator.Text(i18n.ProjectFlag))
	command.PersistentFlags().StringVar(&options.language, "lang", defaultLanguage, translator.Text(i18n.LanguageFlag))
	command.PersistentFlags().BoolVar(&options.outputJSON, "json", false, translator.Text(i18n.EmitJSONFlag))
	command.PersistentFlags().BoolVar(&options.outputPretty, "pretty", false, translator.Text(i18n.PrettyFlag))
	command.PersistentFlags().StringVar(&options.rawFields, "fields", "", translator.Text(i18n.FieldsFlag))
	command.Flags().BoolVar(&options.showVersion, "version", false, translator.Text(i18n.VersionFlag))

	command.AddCommand(newSkillsCommand(options))
	command.AddCommand(newSkillCommand(options))
	command.AddCommand(newResolveCommand(options))
	command.AddCommand(newStatusCommand(options))
	command.AddCommand(newInitCommand(options))
	command.AddCommand(newSourceCommand(options))
	command.AddCommand(newMCPCommand(options))
	command.AddCommand(newPromptCommand(options))
	for _, descriptor := range userresource.Descriptors() {
		command.AddCommand(newUserResourceCommand(options, descriptor))
	}
	command.AddCommand(newPluginCommand(options))
	command.AddCommand(newDoctorCommand(options))
	command.AddCommand(newTUICommand(options))
	command.AddCommand(newSchemaCommand(options, version))
	command.AddCommand(newVersionCommand(options, version))
	localizeCommandTree(command, translator)

	defaultHelp := command.HelpFunc()
	command.SetHelpFunc(func(target *cobra.Command, arguments []string) {
		if len(options.fields) == 0 && strings.TrimSpace(options.rawFields) != "" {
			options.fields = parseFieldsList(options.rawFields)
		}
		if resolveFormat(target, options) == FormatJSON {
			var doc any
			if target == command {
				doc = buildRootSchema(command, version)
			} else {
				doc = buildCommandSchema(target)
			}
			_ = emitSuccess(target, options, doc, emitOptions{complete: true}, nil)
			return
		}
		selected, err := i18n.FromEnvironment(options.language)
		if err != nil {
			selected = i18n.New(i18n.English)
		}
		localizeCommandTree(target.Root(), selected)
		if flag := target.Flags().Lookup("help"); flag != nil {
			flag.Usage = selected.Text(i18n.HelpFlag)
		}
		emitHelpText(target, func(c *cobra.Command) {
			defaultHelp(c, arguments)
		})
	})
	return command, options
}

func newListCommand(options *rootOptions) *cobra.Command {
	var includeArchive bool
	var rawScope string
	var filterTags []string
	var lf listFlags
	command := &cobra.Command{
		Use:   "list",
		Short: "List catalog skills and their current project state",
		Args:  noArgs(),
		RunE: func(command *cobra.Command, _ []string) error {
			scope, err := parseSkillScope(rawScope)
			if err != nil {
				return err
			}
			runtime, err := loadRuntimeWithProjectRequired(options, scope == projection.ScopeProject)
			if err != nil {
				return err
			}
			normalizedTags := make([]string, 0, len(filterTags))
			for _, rawTag := range filterTags {
				tag, ok := runtime.catalog.Tag(rawTag)
				if !ok {
					return notFoundError("%s", runtime.translator.Text(i18n.UnknownTag, rawTag)).
						WithNextAction("rig skills tag list")
				}
				normalizedTags = append(normalizedTags, tag.Name)
			}
			result, err := buildListOutput(runtime, includeArchive, scope, normalizedTags, lf)
			if err != nil {
				return err
			}
			return emitSuccess(command, options, result, emitOptions{complete: !result.Truncated, isList: true}, func(w io.Writer) error {
				skillClients := skillClientIDs(runtime.catalog.Clients, scope)
				showTags := len(runtime.catalog.Tags) > 0
				writer := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
				fmt.Fprintf(writer, "%s\t%s", runtime.translator.Text(i18n.SkillHeader), runtime.translator.Text(i18n.SourceHeader))
				if showTags {
					fmt.Fprintf(writer, "\t%s", runtime.translator.Text(i18n.TagsHeader))
				}
				for _, client := range skillClients {
					fmt.Fprintf(writer, "\t%s", strings.ToUpper(string(client)))
				}
				fmt.Fprintln(writer)
				for _, skill := range result.Items {
					fmt.Fprintf(writer, "%s\t%s", skill.ID, skill.Source)
					if showTags {
						tagsCell := "-"
						if len(skill.Tags) > 0 {
							tagsCell = strings.Join(skill.Tags, ",")
						}
						fmt.Fprintf(writer, "\t%s", tagsCell)
					}
					for _, client := range skillClients {
						fmt.Fprintf(writer, "\t%s", skill.Clients[string(client)])
					}
					fmt.Fprintln(writer)
				}
				if err := writer.Flush(); err != nil {
					return err
				}
				if result.Truncated {
					fmt.Fprintf(w, "showing %d of %d (pass --limit 0 for all)\n", len(result.Items), result.Total)
				}
				return nil
			})
		},
	}
	command.Flags().BoolVar(&includeArchive, "archive", false, "include archived sources")
	command.Flags().StringVar(&rawScope, "scope", string(projection.ScopeProject), "projection scope: project or global")
	command.Flags().StringSliceVar(&filterTags, "tag", nil, "filter by tag (repeatable; all specified tags must match)")
	registerListFlags(command, &lf)
	return command
}

func newEnableCommand(options *rootOptions, enabled bool) *cobra.Command {
	verb := "enable"
	short := "Enable a skill, source, or tag in one projection scope"
	if !enabled {
		verb = "disable"
		short = "Disable a skill, source, or tag in one projection scope"
	}
	var clients []string
	var sourceID string
	var tagName string
	var rawScope string
	command := &cobra.Command{
		Use:   verb + " [skill-id]",
		Short: short,
		Args:  maxArgs(1),
		RunE: func(command *cobra.Command, args []string) error {
			scope, scopeErr := parseSkillScope(rawScope)
			if scopeErr != nil {
				return scopeErr
			}
			selectorCount := 0
			if len(args) > 0 {
				selectorCount++
			}
			if sourceID != "" {
				selectorCount++
			}
			if tagName != "" {
				selectorCount++
			}
			if selectorCount != 1 {
				translator, translatorErr := i18n.FromEnvironment(options.language)
				if translatorErr != nil {
					return usageError("%s", translatorErr.Error())
				}
				return usageError("%s", translator.Text(i18n.SelectExactlyOne)).
					WithNextAction(command.CommandPath() + " --help")
			}
			runtime, err := loadRuntimeWithProjectRequired(options, scope == projection.ScopeProject)
			if err != nil {
				return err
			}
			capability := client.CapabilityProjectSkills
			if scope == projection.ScopeGlobal {
				capability = client.CapabilityGlobalSkills
			}
			parsedClients, err := parseClientsForCapability(clients, runtime.catalog, runtime.translator, capability)
			if err != nil {
				return err
			}
			skills, err := selectedSkills(runtime.catalog, args, sourceID, tagName, parsedClients, enabled, runtime.translator)
			if err != nil {
				return err
			}
			operations := make([]projection.Operation, 0, len(parsedClients))
			skippedGlobal := make([]skillToggleClient, 0)
			appliedUnique := make(map[string]bool)
			skippedUnique := make(map[string]bool)
			for _, clientID := range parsedClients {
				clientSkills := skills
				if (sourceID != "" || tagName != "") && enabled {
					clientSkills = compatibleSkills(skills, clientID)
					if len(clientSkills) == 0 {
						if tagName != "" {
							return preconditionError("%s", runtime.translator.Text(i18n.TagNoCompatibleSkills, tagName, clientID))
						}
						return preconditionError("%s", runtime.translator.Text(i18n.SourceNoCompatibleSkills, sourceID, clientID))
					}
				}
				if tagName != "" && scope == projection.ScopeProject {
					filtered := make([]catalog.Skill, 0, len(clientSkills))
					skippedIDs := make([]string, 0)
					for _, skill := range clientSkills {
						state, stateErr := runtime.projection.StateAt(skill, clientID, projection.ScopeProject)
						if stateErr != nil {
							return stateErr
						}
						peerLocked, peerErr := runtime.projection.PeerGloballyLocked(skill, clientID)
						if peerErr != nil {
							return peerErr
						}
						if enabled {
							if state == projection.StateGlobal || state == projection.StateDuplicate || peerLocked {
								skippedIDs = append(skippedIDs, skill.ID)
								skippedUnique[skill.ID] = true
								continue
							}
						} else if state == projection.StateGlobal || (state == projection.StateDisabled && peerLocked) {
							continue
						}
						filtered = append(filtered, skill)
					}
					if len(skippedIDs) > 0 {
						skippedGlobal = append(skippedGlobal, skillToggleClient{Client: string(clientID), Skills: skippedIDs})
					}
					clientSkills = filtered
				}
				for _, skill := range clientSkills {
					appliedUnique[skill.ID] = true
				}
				if len(clientSkills) > 0 {
					operations = append(operations, projection.Operation{Skills: clientSkills, Client: clientID, Enabled: enabled, Scope: scope})
				}
			}
			changed := false
			if len(operations) > 0 {
				var err error
				changed, err = runtime.projection.ApplyWithResult(operations)
				if err != nil {
					return err
				}
			}
			out := buildSkillToggleOutput(verb, scope, operations)
			out.Changed = changed
			out.SkippedGlobal = skippedGlobal
			return emitSuccess(command, options, out, emitOptions{complete: true}, func(w io.Writer) error {
				resultKey := i18n.EnabledResult
				if !enabled {
					resultKey = i18n.DisabledResult
				}
				clientNames := make([]string, 0, len(parsedClients))
				for _, clientID := range parsedClients {
					clientNames = append(clientNames, string(clientID))
				}
				count := len(skills)
				if tagName != "" && scope == projection.ScopeProject {
					count = len(appliedUnique)
				}
				if _, err := fmt.Fprint(w, runtime.translator.Text(resultKey, count, strings.Join(clientNames, ","))); err != nil {
					return err
				}
				if len(skippedUnique) > 0 {
					_, err := fmt.Fprintln(w, runtime.translator.Text(i18n.TagSkippedGlobalNote, len(skippedUnique)))
					return err
				}
				return nil
			})
		},
	}
	command.Flags().StringSliceVar(&clients, "client", nil, "registered target client (repeatable)")
	command.Flags().StringVar(&sourceID, "source", "", "operate on every compatible skill in a source")
	command.Flags().StringVar(&tagName, "tag", "", "operate on every compatible skill in a tag group")
	command.Flags().StringVar(&rawScope, "scope", string(projection.ScopeProject), "projection scope: project or global")
	return command
}

type skillToggleOutput struct {
	Action        string              `json:"action"`
	Scope         string              `json:"scope"`
	Changed       bool                `json:"changed"`
	Applied       []skillToggleClient `json:"applied"`
	SkippedGlobal []skillToggleClient `json:"skippedGlobal,omitempty"`
}

type skillToggleClient struct {
	Client string   `json:"client"`
	Skills []string `json:"skills"`
}

func buildSkillToggleOutput(action string, scope projection.Scope, operations []projection.Operation) skillToggleOutput {
	result := skillToggleOutput{Action: action, Scope: string(scope), Applied: make([]skillToggleClient, 0, len(operations))}
	for _, operation := range operations {
		ids := make([]string, 0, len(operation.Skills))
		for _, skill := range operation.Skills {
			ids = append(ids, skill.ID)
		}
		result.Applied = append(result.Applied, skillToggleClient{Client: string(operation.Client), Skills: ids})
	}
	return result
}

func parseSkillScope(raw string) (projection.Scope, error) {
	scope := projection.Scope(strings.TrimSpace(raw))
	if scope != projection.ScopeProject && scope != projection.ScopeGlobal {
		return "", usageError("unknown skill scope %q: expected project or global", raw)
	}
	return scope, nil
}

type listOutput struct {
	Project   string      `json:"project"`
	Scope     string      `json:"scope"`
	Items     []skillView `json:"items"`
	Total     int         `json:"total"`
	Truncated bool        `json:"truncated"`
}

type skillView struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Source      string            `json:"source"`
	Description string            `json:"description,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Clients     map[string]string `json:"clients"`
}

func buildListOutput(runtime runtime, includeArchive bool, scope projection.Scope, filterTags []string, lf listFlags) (listOutput, error) {
	all := make([]skillView, 0)
	skillClients := skillClientIDs(runtime.catalog.Clients, scope)
	for _, source := range runtime.catalog.Sources {
		if source.IsArchived() && !includeArchive {
			continue
		}
		for _, skill := range source.Skills {
			if !skillMatchesAllTags(skill, filterTags) {
				continue
			}
			view := skillView{
				ID:          skill.ID,
				Name:        skill.Name,
				Source:      skill.SourceID,
				Description: sanitizeListSnippet(skill.Description, MaxListSnippetRunes),
				Tags:        append([]string(nil), skill.Tags...),
				Clients:     make(map[string]string, len(skillClients)),
			}
			for _, client := range skillClients {
				state, err := runtime.projection.StateAt(skill, client, scope)
				if err != nil {
					return listOutput{}, err
				}
				view.Clients[string(client)] = string(state)
			}
			all = append(all, view)
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].ID < all[j].ID })
	items, total, truncated := paginate(all, lf.limit, lf.offset)
	return listOutput{
		Project:   runtime.projectRoot,
		Scope:     string(scope),
		Items:     items,
		Total:     total,
		Truncated: truncated,
	}, nil
}

func skillMatchesAllTags(skill catalog.Skill, tags []string) bool {
	for _, tag := range tags {
		if !skill.HasTag(tag) {
			return false
		}
	}
	return true
}

func skillClientIDs(registry client.Registry, scope projection.Scope) []client.ID {
	if scope == projection.ScopeGlobal {
		return registry.IDsFor(client.CapabilityGlobalSkills)
	}
	return registry.IDsFor(client.CapabilityProjectSkills)
}

func loadRuntime(options *rootOptions) (runtime, error) {
	return loadRuntimeWithOptions(options, true, false)
}

func loadDoctorRuntime(options *rootOptions) (runtime, error) {
	return loadRuntimeWithOptions(options, true, true)
}

func loadRuntimeWithProjectRequired(options *rootOptions, requireProject bool) (runtime, error) {
	return loadRuntimeWithOptions(options, requireProject, false)
}

func loadRuntimeWithOptions(options *rootOptions, requireProject bool, tolerateDiscoveryErrs bool) (runtime, error) {
	base, err := loadCatalogRuntime(options)
	if err != nil {
		return runtime{}, err
	}
	projectRoot, err := resolveProjectRoot(options.projectRoot, requireProject)
	if err != nil {
		return runtime{}, err
	}
	userHome, err := resolveUserHome()
	if err != nil {
		return runtime{}, err
	}
	mcpCatalogPath := base.resources.MCPCatalogFile()
	mcpCatalog, mcpCatalogErr := loadMCPCatalog(mcpCatalogPath)
	if mcpCatalogErr != nil {
		if !tolerateDiscoveryErrs {
			return runtime{}, mcpCatalogErr
		}
		mcpCatalog = mcp.Catalog{Path: mcpCatalogPath, Servers: make(map[string]mcp.Server)}
	}
	prompts, promptsErr := systemprompt.Discover(base.resources.SystemPromptsRoot(), base.catalog.Clients)
	if promptsErr != nil {
		if !tolerateDiscoveryErrs {
			return runtime{}, promptsErr
		}
		prompts = systemprompt.Catalog{Root: base.resources.SystemPromptsRoot()}
	}
	userResources := make(map[userresource.Kind]managedUserResource)
	var userResourceErrs map[userresource.Kind]error
	for _, descriptor := range userresource.Descriptors() {
		root := base.resources.UserResourceRoot(descriptor.Directory)
		resources, discoverErr := userresource.Discover(root, descriptor.Kind, base.catalog.Clients)
		if discoverErr != nil {
			if !tolerateDiscoveryErrs {
				return runtime{}, discoverErr
			}
			if userResourceErrs == nil {
				userResourceErrs = make(map[userresource.Kind]error)
			}
			userResourceErrs[descriptor.Kind] = discoverErr
			resources = userresource.Catalog{Kind: descriptor.Kind, Root: root}
		}
		userResources[descriptor.Kind] = managedUserResource{
			catalog: resources,
			manager: userresource.NewManager(projectRoot, userHome, base.catalog.Clients),
		}
	}
	return runtime{
		catalog:          base.catalog,
		projectRoot:      projectRoot,
		userHome:         userHome,
		projection:       projection.NewWithUserHome(projectRoot, userHome, base.catalog),
		translator:       base.translator,
		resources:        base.resources,
		manager:          base.manager,
		mcpCatalog:       mcpCatalog,
		mcpCatalogErr:    mcpCatalogErr,
		mcpManager:       mcp.NewManagerWithUserHome(projectRoot, userHome, mcpCatalog, base.catalog.Clients),
		prompts:          prompts,
		promptsErr:       promptsErr,
		promptMgr:        systemprompt.NewManager(userHome, base.catalog.Clients),
		userResources:    userResources,
		userResourceErrs: userResourceErrs,
	}, nil
}

func loadMCPCatalog(path string) (mcp.Catalog, error) {
	loaded := mcp.Catalog{Path: path, Servers: make(map[string]mcp.Server)}
	if _, statErr := os.Stat(path); statErr == nil {
		return mcp.LoadCatalog(path)
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return mcp.Catalog{}, fmt.Errorf("stat MCP catalog: %w", statErr)
	}
	return loaded, nil
}

func loadMCPRuntime(options *rootOptions, scope mcp.Scope) (mcpRuntime, error) {
	base, err := loadCatalogRuntime(options)
	if err != nil {
		return mcpRuntime{}, err
	}
	userHome, err := resolveUserHome()
	if err != nil {
		return mcpRuntime{}, err
	}
	projectRoot, err := resolveProjectRoot(options.projectRoot, scope == mcp.ScopeProject)
	if err != nil {
		return mcpRuntime{}, err
	}
	mcpCatalog, err := loadMCPCatalog(base.resources.MCPCatalogFile())
	if err != nil {
		return mcpRuntime{}, err
	}
	return mcpRuntime{
		catalog:     base.catalog,
		projectRoot: projectRoot,
		userHome:    userHome,
		translator:  base.translator,
		mcpCatalog:  mcpCatalog,
		mcpManager:  mcp.NewManagerWithUserHome(projectRoot, userHome, mcpCatalog, base.catalog.Clients),
	}, nil
}

func resolveProjectRoot(configured string, required bool) (string, error) {
	if configured != "" {
		info, err := os.Stat(configured)
		if err != nil {
			if os.IsNotExist(err) {
				return "", notFoundError("project directory not found: %s", configured).
					WithHint("pass an existing directory to --project or omit it to detect the current Git repository")
			}
			return "", fmt.Errorf("stat project directory %s: %w", configured, err)
		}
		if !info.IsDir() {
			return "", usageError("project path %s is not a directory", configured)
		}
		root, err := project.FindRoot(configured)
		if err != nil {
			if !required && errors.Is(err, project.ErrNotGitProject) {
				return "", nil
			}
			return "", err
		}
		return root, nil
	}
	start, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("get current directory: %w", err)
	}
	root, err := project.FindRoot(start)
	if err != nil {
		if !required && errors.Is(err, project.ErrNotGitProject) {
			return "", nil
		}
		return "", err
	}
	return root, nil
}

func loadUserResourceRuntime(options *rootOptions, kind userresource.Kind, scope userresource.Scope) (userResourceRuntime, error) {
	descriptor, err := userresource.Describe(kind)
	if err != nil {
		return userResourceRuntime{}, err
	}
	if !descriptor.SupportsScope(scope) {
		return userResourceRuntime{}, usageError("%s does not support %q scope", descriptor.Kind, scope)
	}
	base, err := loadCatalogRuntime(options)
	if err != nil {
		return userResourceRuntime{}, err
	}
	userHome, err := resolveUserHome()
	if err != nil {
		return userResourceRuntime{}, err
	}
	var projectRoot string
	if scope == userresource.ScopeProject {
		projectRoot, err = resolveProjectRoot(options.projectRoot, true)
		if err != nil {
			return userResourceRuntime{}, err
		}
	}
	root := base.resources.UserResourceRoot(descriptor.Directory)
	resources, err := userresource.Discover(root, kind, base.catalog.Clients)
	if err != nil {
		return userResourceRuntime{}, err
	}
	return userResourceRuntime{
		catalog:    base.catalog,
		translator: base.translator,
		resources:  resources,
		manager:    userresource.NewManager(projectRoot, userHome, base.catalog.Clients),
	}, nil
}

func loadPromptRuntime(options *rootOptions) (promptRuntime, error) {
	base, err := loadCatalogRuntime(options)
	if err != nil {
		return promptRuntime{}, err
	}
	userHome, err := resolveUserHome()
	if err != nil {
		return promptRuntime{}, err
	}
	prompts, err := systemprompt.Discover(base.resources.SystemPromptsRoot(), base.catalog.Clients)
	if err != nil {
		return promptRuntime{}, err
	}
	return promptRuntime{
		translator: base.translator,
		prompts:    prompts,
		promptMgr:  systemprompt.NewManager(userHome, base.catalog.Clients),
	}, nil
}

func loadCatalogRuntime(options *rootOptions) (catalogRuntime, error) {
	resourcesRoot, err := resolveResourcesRoot(options.resourcesRoot)
	if err != nil {
		return catalogRuntime{}, err
	}
	resources, err := resource.NewLayout(resourcesRoot)
	if err != nil {
		return catalogRuntime{}, err
	}
	clients, err := client.LoadRegistry(resources.RegistryFile())
	if err != nil {
		return catalogRuntime{}, err
	}
	loadedCatalog, err := catalog.Load(resources.SkillsRoot(), clients)
	if err != nil {
		return catalogRuntime{}, err
	}
	translator, err := i18n.FromEnvironment(options.language)
	if err != nil {
		return catalogRuntime{}, usageError("%s", err.Error())
	}
	return catalogRuntime{
		catalog:    loadedCatalog,
		translator: translator,
		resources:  resources,
		manager: source.Manager{
			SkillsRoot: resources.SkillsRoot(),
			Clients:    loadedCatalog.Clients,
		},
	}, nil
}

func loadSourceMutationRuntime(options *rootOptions) (catalogRuntime, error) {
	resourcesRoot, err := resolveResourcesRoot(options.resourcesRoot)
	if err != nil {
		return catalogRuntime{}, err
	}
	resources, err := resource.NewLayout(resourcesRoot)
	if err != nil {
		return catalogRuntime{}, err
	}
	if err := os.MkdirAll(resources.SkillsRoot(), 0o755); err != nil {
		return catalogRuntime{}, fmt.Errorf("create skills root: %w", err)
	}
	return loadCatalogRuntime(options)
}

func activeSources(loaded catalog.Catalog) []catalog.Source {
	sources := make([]catalog.Source, 0, len(loaded.Sources))
	for _, candidate := range loaded.Sources {
		if candidate.IsArchived() {
			continue
		}
		sources = append(sources, candidate)
	}
	return sources
}

func resolveResourcesRoot(configured string) (string, error) {
	if configured != "" {
		return filepath.Abs(configured)
	}
	if fromEnvironment := os.Getenv("RIG_RESOURCES"); fromEnvironment != "" {
		return filepath.Abs(fromEnvironment)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Join(home, ".agents", "resources"), nil
}

func resolveUserHome() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("resolve home directory: %w", err)
	}
	return filepath.Abs(home)
}

func parseClients(values []string, loaded catalog.Catalog, translator i18n.Translator) ([]catalog.Client, error) {
	if len(values) == 0 {
		return nil, usageError("%s", translator.Text(i18n.AtLeastOneClient))
	}
	seen := make(map[catalog.Client]bool)
	clients := make([]catalog.Client, 0, len(values))
	for _, value := range values {
		client := catalog.Client(value)
		if !loaded.Clients.Has(client) {
			return nil, usageError("%s", translator.Text(i18n.UnknownClient, value)).
				WithHint("check registered clients with `rig status`")
		}
		if !seen[client] {
			seen[client] = true
			clients = append(clients, client)
		}
	}
	return clients, nil
}

func parseClientsForCapability(values []string, loaded catalog.Catalog, translator i18n.Translator, capability client.Capability) ([]catalog.Client, error) {
	parsed, err := parseClients(values, loaded, translator)
	if err != nil {
		return nil, err
	}
	for _, clientID := range parsed {
		if err := loaded.Clients.Require(clientID, capability); err != nil {
			return nil, preconditionError("%s", err.Error())
		}
	}
	return parsed, nil
}

func localizeCommandTree(root *cobra.Command, translator i18n.Translator) {
	root.Short = translator.Text(i18n.RootShort)
	root.SetUsageTemplate(localizedUsageTemplate(translator))
	if flag := root.PersistentFlags().Lookup("resources"); flag != nil {
		flag.Usage = translator.Text(i18n.ResourcesFlag)
	}
	if flag := root.PersistentFlags().Lookup("project"); flag != nil {
		flag.Usage = translator.Text(i18n.ProjectFlag)
	}
	if flag := root.PersistentFlags().Lookup("lang"); flag != nil {
		flag.Usage = translator.Text(i18n.LanguageFlag)
	}
	if flag := root.PersistentFlags().Lookup("json"); flag != nil {
		flag.Usage = translator.Text(i18n.EmitJSONFlag)
	}
	if flag := root.PersistentFlags().Lookup("pretty"); flag != nil {
		flag.Usage = translator.Text(i18n.PrettyFlag)
	}
	if flag := root.PersistentFlags().Lookup("fields"); flag != nil {
		flag.Usage = translator.Text(i18n.FieldsFlag)
	}
	if flag := root.Flags().Lookup("version"); flag != nil {
		flag.Usage = translator.Text(i18n.VersionFlag)
	}
	for _, command := range root.Commands() {
		if descriptor, ok := userResourceDescriptorForCommand(command.Name()); ok {
			command.Short = translator.Text(userResourceCommandShortKeys[descriptor.Kind])
			localizeResourceCommands(command, translator)
			continue
		}
		switch command.Name() {
		case "version":
			command.Short = translator.Text(i18n.VersionShort)
		case "schema":
			command.Short = translator.Text(i18n.SchemaShort)
		case "status":
			command.Short = translator.Text(i18n.StatusShort)
			localizeOutputFlags(command, translator)
		case "init":
			command.Short = translator.Text(i18n.InitShort)
			localizeOutputFlags(command, translator)
		case "doctor":
			command.Short = translator.Text(i18n.DoctorShort)
			localizeOutputFlags(command, translator)
		case "tui":
			command.Short = translator.Text(i18n.TUIShort)
		case "sources":
			command.Short = translator.Text(i18n.SourceCommandShort)
			localizeSourceCommands(command, translator)
		case "skills":
			command.Short = translator.Text(i18n.SkillsCommandShort)
			localizeSkillsCommands(command, translator)
		case "skill":
			command.Short = translator.Text(i18n.SkillGuideCommandShort)
			localizeSkillGuideCommands(command, translator)
		case "resolve":
			command.Short = translator.Text(i18n.ResolveShort)
		case "mcp":
			command.Short = translator.Text(i18n.MCPCommandShort)
			localizeResourceCommands(command, translator)
		case "prompts":
			command.Short = translator.Text(i18n.PromptCommandShort)
			localizeResourceCommands(command, translator)
		case "plugins":
			command.Short = translator.Text(i18n.PluginCommandShort)
			localizePluginCommands(command, translator)
		case "help":
			command.Short = translator.Text(i18n.HelpCommandShort)
		}
	}
}

func localizeSkillsCommands(command *cobra.Command, translator i18n.Translator) {
	for _, child := range command.Commands() {
		switch child.Name() {
		case "list":
			child.Short = translator.Text(i18n.ListShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("tag"); flag != nil {
				flag.Usage = translator.Text(i18n.TagFilterFlag)
			}
		case "discover":
			child.Short = translator.Text(i18n.SkillsDiscoverShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("scope"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillsDiscoverScopeFlag)
			}
		case "adopt":
			child.Short = translator.Text(i18n.SkillsAdoptShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("scope"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillsAdoptScopeFlag)
			}
			if flag := child.Flags().Lookup("group"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillsAdoptGroupFlag)
			}
		case "show":
			child.Short = translator.Text(i18n.ShowShort)
			localizeOutputFlags(child, translator)
		case "enable":
			child.Short = translator.Text(i18n.EnableShort)
			localizeToggleFlags(child, translator)
			localizeOutputFlags(child, translator)
		case "disable":
			child.Short = translator.Text(i18n.DisableShort)
			localizeToggleFlags(child, translator)
			localizeOutputFlags(child, translator)
		case "create":
			child.Short = translator.Text(i18n.SkillsCreateShort)
			localizeOutputFlags(child, translator)
		case "delete":
			child.Short = translator.Text(i18n.SkillsDeleteShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("confirm"); flag != nil {
				flag.Usage = translator.Text(i18n.ConfirmDeleteFlag)
			}
			if flag := child.Flags().Lookup("client"); flag != nil {
				flag.Usage = translator.Text(i18n.ClientFlag)
			}
		case "prune":
			child.Short = translator.Text(i18n.SkillsPruneShort)
			localizeOutputFlags(child, translator)
		case "tag":
			localizeSkillTagCommands(child, translator)
		}
	}
}

func localizeSkillGuideCommands(command *cobra.Command, translator i18n.Translator) {
	for _, child := range command.Commands() {
		switch child.Name() {
		case "list":
			child.Short = translator.Text(i18n.SkillGuideListShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("text"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillGuideTextFlag)
			}
		case "show":
			child.Short = translator.Text(i18n.SkillGuideShowShort)
			if flag := child.Flags().Lookup("text"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillGuideTextFlag)
			}
		case "install":
			child.Short = translator.Text(i18n.SkillGuideInstallShort)
			if flag := child.Flags().Lookup("dir"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillGuideDirFlag)
			}
			if flag := child.Flags().Lookup("dry-run"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillGuideDryRunFlag)
			}
		}
	}
}

func localizeResourceCommands(command *cobra.Command, translator i18n.Translator) {
	descriptor, userResourceCommand := userResourceDescriptorForCommand(command.Name())
	for _, child := range command.Commands() {
		if userResourceCommand {
			listKey := i18n.UserResourceListShort
			enableKey := i18n.UserResourceEnableShort
			disableKey := i18n.UserResourceDisableShort
			if descriptor.IsMultiScope() {
				listKey = i18n.MultiScopeResourceListShort
				enableKey = i18n.MultiScopeResourceEnableShort
				disableKey = i18n.MultiScopeResourceDisableShort
			} else if descriptor.DefaultScope == userresource.ScopeProject {
				listKey = i18n.ProjectResourceListShort
				enableKey = i18n.ProjectResourceEnableShort
				disableKey = i18n.ProjectResourceDisableShort
			}
			switch child.Name() {
			case "list":
				child.Short = translator.Text(listKey)
			case "enable":
				child.Short = translator.Text(enableKey)
			case "disable":
				child.Short = translator.Text(disableKey)
			case "audit":
				child.Short = translator.Text(i18n.HooksAuditShort)
				localizeOutputFlags(child, translator)
				if flag := child.Flags().Lookup("client"); flag != nil {
					flag.Usage = translator.Text(i18n.HooksAuditClientFlag)
				}
				continue
			case "run":
				child.Short = translator.Text(i18n.HooksRunShort)
				if flag := child.Flags().Lookup("client"); flag != nil {
					flag.Usage = translator.Text(i18n.HooksRunClientFlag)
				}
				continue
			case "bundle":
				child.Short = translator.Text(i18n.HooksBundleShort)
				localizeHooksBundleCommands(child, translator)
				continue
			case "policy":
				child.Short = translator.Text(i18n.HooksPolicyShort)
				localizeHooksPolicyCommands(child, translator)
				continue
			}
			if flag := child.Flags().Lookup("scope"); flag != nil {
				flag.Usage = translator.Text(i18n.ResourceScopeFlag)
			}
		} else {
			switch command.Name() + "/" + child.Name() {
			case "mcp/list":
				child.Short = translator.Text(i18n.MCPListShort)
				if flag := child.Flags().Lookup("scope"); flag != nil {
					flag.Usage = translator.Text(i18n.MCPScopeFlag)
				}
			case "mcp/enable":
				child.Short = translator.Text(i18n.MCPEnableShort)
				if flag := child.Flags().Lookup("scope"); flag != nil {
					flag.Usage = translator.Text(i18n.MCPScopeFlag)
				}
			case "mcp/disable":
				child.Short = translator.Text(i18n.MCPDisableShort)
				if flag := child.Flags().Lookup("scope"); flag != nil {
					flag.Usage = translator.Text(i18n.MCPScopeFlag)
				}
			case "mcp/add":
				child.Short = translator.Text(i18n.MCPAddShort)
			case "mcp/import":
				child.Short = translator.Text(i18n.MCPImportShort)
				if flag := child.Flags().Lookup("file"); flag != nil {
					flag.Usage = translator.Text(i18n.MCPImportFileFlag)
				}
				if flag := child.Flags().Lookup("name"); flag != nil {
					flag.Usage = translator.Text(i18n.MCPImportNameFlag)
				}
			case "mcp/remove":
				child.Short = translator.Text(i18n.MCPRemoveShort)
			case "prompts/list":
				child.Short = translator.Text(i18n.PromptListShort)
			case "prompts/enable":
				child.Short = translator.Text(i18n.PromptEnableShort)
			case "prompts/disable":
				child.Short = translator.Text(i18n.PromptDisableShort)
			case "prompts/build":
				child.Short = translator.Text(i18n.PromptBuildShort)
			}
		}
		localizeOutputFlags(child, translator)
		if flag := child.Flags().Lookup("client"); flag != nil {
			flag.Usage = translator.Text(i18n.ClientFlag)
		}
	}
}

var userResourceCommandShortKeys = map[userresource.Kind]i18n.Key{
	userresource.KindCommand:     i18n.CommandsCommandShort,
	userresource.KindHook:        i18n.HooksCommandShort,
	userresource.KindAgent:       i18n.AgentsCommandShort,
	userresource.KindOutputStyle: i18n.OutputStylesCommandShort,
}

func userResourceDescriptorForCommand(name string) (userresource.Descriptor, bool) {
	for _, descriptor := range userresource.Descriptors() {
		if descriptor.Command == name {
			return descriptor, true
		}
	}
	return userresource.Descriptor{}, false
}

func localizedUsageTemplate(translator i18n.Translator) string {
	return translator.Text(i18n.UsageHeading) + `:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]{{end}}{{if gt (len .Aliases) 0}}

` + translator.Text(i18n.AliasesHeading) + `:
  {{.NameAndAliases}}{{end}}{{if .HasExample}}

` + translator.Text(i18n.ExamplesHeading) + `:
{{.Example}}{{end}}{{if .HasAvailableSubCommands}}{{$cmds := .Commands}}{{if eq (len .Groups) 0}}

` + translator.Text(i18n.AvailableCommandsHeading) + `:{{range $cmds}}{{if (or .IsAvailableCommand (eq .Name "help"))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{else}}{{range $group := .Groups}}

{{.Title}}{{range $cmds}}{{if (and (eq .GroupID $group.ID) (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{if not .AllChildCommandsHaveGroup}}

` + translator.Text(i18n.AdditionalCommandsHeading) + `:{{range $cmds}}{{if (and (eq .GroupID "") (or .IsAvailableCommand (eq .Name "help")))}}
  {{rpad .Name .NamePadding }} {{.Short}}{{end}}{{end}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}

` + translator.Text(i18n.FlagsHeading) + `:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}

` + translator.Text(i18n.GlobalFlagsHeading) + `:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasHelpSubCommands}}

` + translator.Text(i18n.AdditionalHelpHeading) + `:{{range .Commands}}{{if .IsAdditionalHelpTopicCommand}}
  {{rpad .CommandPath .CommandPathPadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableSubCommands}}

` + translator.Text(i18n.MoreInformationHint, "{{.CommandPath}}") + `{{end}}
`
}

func localizeOutputFlags(command *cobra.Command, translator i18n.Translator) {
	if flag := command.Flags().Lookup("archive"); flag != nil {
		flag.Usage = translator.Text(i18n.IncludeArchiveFlag)
	}
	if flag := command.Flags().Lookup("limit"); flag != nil {
		flag.Usage = translator.Text(i18n.LimitFlag)
	}
	if flag := command.Flags().Lookup("offset"); flag != nil {
		flag.Usage = translator.Text(i18n.OffsetFlag)
	}
}

func localizeSourceCommands(command *cobra.Command, translator i18n.Translator) {
	for _, child := range command.Commands() {
		switch child.Name() {
		case "list":
			child.Short = translator.Text(i18n.SourceListShort)
			localizeOutputFlags(child, translator)
		case "add":
			child.Short = translator.Text(i18n.SourceAddShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("name"); flag != nil {
				flag.Usage = translator.Text(i18n.NameFlag)
			}
			if flag := child.Flags().Lookup("branch"); flag != nil {
				flag.Usage = translator.Text(i18n.BranchFlag)
			}
			if flag := child.Flags().Lookup("client"); flag != nil {
				flag.Usage = translator.Text(i18n.SourceScopeFlag)
			}
			if flag := child.Flags().Lookup("skill-path"); flag != nil {
				flag.Usage = translator.Text(i18n.SkillPathFlag)
			}
			if flag := child.Flags().Lookup("sparse"); flag != nil {
				flag.Usage = translator.Text(i18n.SparseFlag)
			}
			if flag := child.Flags().Lookup("discovery-priority"); flag != nil {
				flag.Usage = translator.Text(i18n.DiscoveryPriorityFlag)
			}
		case "update":
			child.Short = translator.Text(i18n.UpdateShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("dry-run"); flag != nil {
				flag.Usage = translator.Text(i18n.DryRunFlag)
			}
		case "migrate":
			child.Short = translator.Text(i18n.MigrateShort)
			localizeOutputFlags(child, translator)
			if flag := child.Flags().Lookup("dry-run"); flag != nil {
				flag.Usage = translator.Text(i18n.MigrateDryRunFlag)
			}
		case "remove":
			child.Short = translator.Text(i18n.SourceRemoveShort)
			localizeOutputFlags(child, translator)
		}
	}
}

func localizeToggleFlags(command *cobra.Command, translator i18n.Translator) {
	if flag := command.Flags().Lookup("client"); flag != nil {
		flag.Usage = translator.Text(i18n.ClientFlag)
	}
	if flag := command.Flags().Lookup("source"); flag != nil {
		flag.Usage = translator.Text(i18n.SourceFlag)
	}
	if flag := command.Flags().Lookup("tag"); flag != nil {
		flag.Usage = translator.Text(i18n.TagToggleFlag)
	}
}

func selectedSkills(loaded catalog.Catalog, args []string, sourceID, tagName string, clients []catalog.Client, enabled bool, translator i18n.Translator) ([]catalog.Skill, error) {
	if tagName != "" {
		tag, ok := loaded.Tag(tagName)
		if !ok {
			return nil, notFoundError("%s", translator.Text(i18n.UnknownTag, tagName)).
				WithNextAction("rig skills tag list")
		}
		if len(tag.Resolved) == 0 {
			return nil, preconditionError("%s", translator.Text(i18n.TagNoResolvedSkills, tag.Name))
		}
		if enabled {
			for _, skill := range tag.Resolved {
				if src, ok := loaded.Source(skill.SourceID); ok && src.IsArchived() {
					return nil, preconditionError("%s", translator.Text(i18n.ArchivedCannotCLIEnable, src.ID))
				}
			}
		}
		return tag.Resolved, nil
	}
	if sourceID != "" {
		source, ok := loaded.Source(sourceID)
		if !ok {
			return nil, notFoundError("%s", translator.Text(i18n.UnknownSource, sourceID)).
				WithNextAction("rig sources list")
		}
		if enabled && source.IsArchived() {
			return nil, preconditionError("%s", translator.Text(i18n.ArchivedCannotCLIEnable, source.ID))
		}
		return source.Skills, nil
	}
	skill, ok := loaded.Skill(args[0])
	if !ok {
		return nil, notFoundError("%s", translator.Text(i18n.UnknownSkill, args[0])).
			WithNextAction("rig skills list")
	}
	if source, ok := loaded.Source(skill.SourceID); enabled && ok && source.IsArchived() {
		return nil, preconditionError("%s", translator.Text(i18n.ArchivedCannotCLIEnable, source.ID))
	}
	if enabled {
		for _, client := range clients {
			if !skill.Supports(client) {
				reason := skill.CompatibilityReason
				if reason == "" {
					reason = translator.Text(i18n.CatalogCompatibility)
				}
				return nil, preconditionError("%s", translator.Text(i18n.UnavailableForClient, skill.ID, client, reason))
			}
		}
	}
	return []catalog.Skill{skill}, nil
}

func compatibleSkills(skills []catalog.Skill, client catalog.Client) []catalog.Skill {
	compatible := make([]catalog.Skill, 0, len(skills))
	for _, skill := range skills {
		if skill.Supports(client) {
			compatible = append(compatible, skill)
		}
	}
	return compatible
}
