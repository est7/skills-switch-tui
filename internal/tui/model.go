package tui

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/spinner"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	huh "charm.land/huh/v2"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/plugin"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/source"
	"github.com/est7/skills-switch-tui/internal/systemprompt"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

type resourceTab int

const (
	tabSkills resourceTab = iota
	tabMCP
	tabCommands
	tabHooks
	tabAgents
	tabOutputStyles
	tabSystemPrompts
	tabPlugins
)

type tabDescriptor struct {
	tab          resourceTab
	capability   client.Capability
	label        i18n.Key
	userResource bool
	resourceKind userresource.Kind
}

var tabDescriptors = []tabDescriptor{
	{tab: tabSkills, capability: client.CapabilityProjectSkills, label: i18n.TabSkills},
	{tab: tabMCP, capability: client.CapabilityProjectMCP, label: i18n.TabMCP},
	{tab: tabCommands, label: i18n.TabCommands, userResource: true, resourceKind: userresource.KindCommand},
	{tab: tabHooks, label: i18n.TabHooks, userResource: true, resourceKind: userresource.KindHook},
	{tab: tabAgents, label: i18n.TabAgents, userResource: true, resourceKind: userresource.KindAgent},
	{tab: tabOutputStyles, label: i18n.TabOutputStyles, userResource: true, resourceKind: userresource.KindOutputStyle},
	{tab: tabSystemPrompts, capability: client.CapabilitySystemPrompts, label: i18n.TabSystemPrompts},
	{tab: tabPlugins, label: i18n.TabPlugins},
}

func describeTab(tab resourceTab) tabDescriptor {
	for _, descriptor := range tabDescriptors {
		if descriptor.tab == tab {
			return descriptor
		}
	}
	return tabDescriptors[0]
}

func isUserResourceTab(tab resourceTab) bool {
	return describeTab(tab).userResource
}

func (m Model) showingHookBundles() bool {
	return m.tab == tabHooks && m.hookScope == projection.ScopeGlobal
}

func (m Model) userResourceScope(kind userresource.Kind) userresource.Scope {
	if scope, ok := m.userResourceScopes[kind]; ok && scope != "" {
		return scope
	}
	if descriptor, err := userresource.Describe(kind); err == nil {
		return descriptor.DefaultScope
	}
	return userresource.ScopeProject
}

func (m Model) tabUsesUserHome() bool {
	if m.tab == tabSystemPrompts ||
		(m.tab == tabSkills && m.skillScope == projection.ScopeGlobal) ||
		(m.tab == tabMCP && m.mcpScope == mcp.ScopeGlobal) ||
		m.showingHookBundles() {
		return true
	}
	descriptor := describeTab(m.tab)
	if !descriptor.userResource {
		return false
	}
	return m.userResourceScope(descriptor.resourceKind) == userresource.ScopeGlobal
}

type filterMode int

const (
	filterAll filterMode = iota
	filterEnabled
	filterIssues
	filterArchive
)

func (f filterMode) String() string {
	switch f {
	case filterAll:
		return "all"
	case filterEnabled:
		return "enabled"
	case filterIssues:
		return "issues"
	case filterArchive:
		return "archive"
	default:
		return "unknown"
	}
}

type rowKind int

const (
	sourceRow rowKind = iota
	skillRow
	tagRow
)

type skillGroupMode int

const (
	groupBySource skillGroupMode = iota
	groupByTag
)

type row struct {
	kind        rowKind
	sourceIndex int
	skillIndex  int
	tagName     string
	untagged    bool
}

type skillLocation struct {
	sourceIndex int
	skillIndex  int
	skill       catalog.Skill
}

type updateFinishedMsg struct {
	results []source.UpdateResult
	catalog catalog.Catalog
	pruned  []projection.Orphan
	err     error
}

type promptBuildFinishedMsg struct {
	group  systemprompt.Group
	result systemprompt.BuildResult
	err    error
}

type deletionKind int

const (
	deleteVendorSource deletionKind = iota
	deleteLocalSource
	deleteLocalSkill
	deleteMCPServer
)

// deletionPlan captures a delete request awaiting confirmation. skills lists
// the projections to clear before removal; path is the local directory to
// remove and is empty for vendor sources, which are removed as submodules.
// server names the MCP catalog entry to remove for deleteMCPServer.
type deletionPlan struct {
	kind   deletionKind
	source catalog.Source
	skills []catalog.Skill
	path   string
	server string
	label  string
}

type adoptionPlan struct {
	skill    projection.UnmanagedSkill
	targetID string
}

type deleteFinishedMsg struct {
	plan     deletionPlan
	warnings []string
	err      error
}

type Model struct {
	catalog             catalog.Catalog
	project             string
	userHome            string
	projection          projection.Manager
	mcpCatalog          mcp.Catalog
	mcpManager          mcp.Manager
	prompts             systemprompt.Catalog
	promptMgr           systemprompt.Manager
	userResourceSets    map[userresource.Kind]UserResourceSet
	hookBundlesRoot     string
	hookBundles         []hooks.Bundle
	hookBundlesErr      error
	hookRunnerProgram   string
	pluginResourcesRoot string
	pluginsRoot         string
	pluginRunnerProgram string
	plugins             []plugin.ListItem
	pluginsErr          error
	stateCache          stateCache
	updater             *source.Manager
	tab                 resourceTab
	skillScope          projection.Scope
	mcpScope            mcp.Scope
	hookScope           projection.Scope
	userResourceScopes  map[userresource.Kind]userresource.Scope
	clientIndex         int
	cursor              int
	offset              int
	width               int
	height              int
	expanded            map[string]bool
	filter              filterMode
	skillGroupMode      skillGroupMode
	searching           bool
	search              textinput.Model
	help                help.Model
	spinner             spinner.Model
	keys                keyMap
	showHelp            bool
	showErrorPanel      bool
	errorPanelOffset    int
	discovering         bool
	discoveries         []projection.UnmanagedSkill
	updating            bool
	deleting            bool
	pendingDelete       *deletionPlan
	pendingAdopt        *adoptionPlan
	active              *activeForm
	isDark              bool
	styles              styles
	translator          i18n.Translator
	status              string
	err                 error
	notices             []string
	context             context.Context
	cancel              context.CancelFunc
}

type Resources struct {
	MCPCatalog    mcp.Catalog
	MCPManager    mcp.Manager
	Prompts       systemprompt.Catalog
	PromptManager systemprompt.Manager
	UserResources map[userresource.Kind]UserResourceSet
	HookBundles   HookBundleSet
	Plugins       PluginSet
	UserHome      string
}

type PluginSet struct {
	ResourcesRoot string
	PluginsRoot   string
	// RunnerProgram overrides hooks.RunnerProgram() when non-empty.
	RunnerProgram string
}

type HookBundleSet struct {
	ResourcesRoot string
	Bundles       []hooks.Bundle
	LoadErr       error
	// RunnerProgram overrides hooks.RunnerProgram() when non-empty.
	RunnerProgram string
}

type UserResourceSet struct {
	Catalog userresource.Catalog
	Manager userresource.Manager
}

func NewModel(loaded catalog.Catalog, projectRoot string, manager projection.Manager, updater *source.Manager, translator i18n.Translator, resources ...Resources) Model {
	search := textinput.New()
	search.Prompt = "/ "
	search.Placeholder = translator.Text(i18n.SearchPlaceholder)
	search.CharLimit = 120
	search.SetWidth(36)
	search.SetVirtualCursor(true)
	helpModel := help.New()
	helpModel.ShowAll = false
	helpModel.SetWidth(96)
	theme := newStyles(true)
	applySearchStyles(&search, theme, true)
	applyHelpStyles(&helpModel, theme)
	operationContext, cancel := context.WithCancel(context.Background())
	userResourceScopes := make(map[userresource.Kind]userresource.Scope)
	for _, descriptor := range userresource.Descriptors() {
		userResourceScopes[descriptor.Kind] = descriptor.DefaultScope
	}
	model := Model{
		catalog:            loaded,
		project:            projectRoot,
		projection:         manager,
		skillScope:         projection.ScopeProject,
		mcpScope:           mcp.ScopeProject,
		hookScope:          projection.ScopeProject,
		userResourceScopes: userResourceScopes,
		updater:            updater,
		width:              100,
		height:             30,
		expanded:           make(map[string]bool),
		search:             search,
		help:               helpModel,
		spinner:            spinner.New(spinner.WithSpinner(spinner.MiniDot)),
		keys:               defaultKeyMap(translator),
		isDark:             true,
		styles:             theme,
		translator:         translator,
		status:             translator.Text(i18n.Ready),
		context:            operationContext,
		cancel:             cancel,
		userResourceSets:   make(map[userresource.Kind]UserResourceSet),
	}
	if len(resources) > 0 {
		model.mcpCatalog = resources[0].MCPCatalog
		model.mcpManager = resources[0].MCPManager
		model.prompts = resources[0].Prompts
		model.promptMgr = resources[0].PromptManager
		for kind, set := range resources[0].UserResources {
			model.userResourceSets[kind] = set
		}
		model.hookBundlesRoot = resources[0].HookBundles.ResourcesRoot
		model.hookBundles = resources[0].HookBundles.Bundles
		model.hookBundlesErr = resources[0].HookBundles.LoadErr
		model.hookRunnerProgram = resources[0].HookBundles.RunnerProgram
		if model.hookBundlesRoot != "" && model.hookBundles == nil && model.hookBundlesErr == nil {
			model.hookBundles, model.hookBundlesErr = hooks.LoadBundles(model.hookBundlesRoot)
		}
		model.pluginResourcesRoot = resources[0].Plugins.ResourcesRoot
		if model.pluginResourcesRoot == "" {
			model.pluginResourcesRoot = model.hookBundlesRoot
		}
		model.pluginsRoot = resources[0].Plugins.PluginsRoot
		if model.pluginsRoot == "" && resources[0].Plugins.ResourcesRoot != "" {
			model.pluginsRoot = filepath.Join(resources[0].Plugins.ResourcesRoot, "plugins")
		}
		model.pluginRunnerProgram = resources[0].Plugins.RunnerProgram
		model.userHome = resources[0].UserHome
	}
	model.rebuildStateCache()
	model.syncContextKeys()
	return model
}

func (m Model) Init() tea.Cmd {
	return tea.RequestBackgroundColor
}

func (m Model) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	switch message := message.(type) {
	case tea.BackgroundColorMsg:
		m.isDark = message.IsDark()
		m.styles = newStyles(m.isDark)
		applyHelpStyles(&m.help, m.styles)
		applySearchStyles(&m.search, m.styles, m.isDark)
		return m, nil
	case tea.WindowSizeMsg:
		m.width = max(message.Width, 48)
		m.height = max(message.Height, 16)
		m.search.SetWidth(min(48, m.contentWidth()-8))
		m.help.SetWidth(m.contentWidth())
		if m.active != nil {
			if model, _ := m.active.form.Update(message); model != nil {
				if form, ok := model.(*huh.Form); ok {
					m.active.form = form
				}
			}
		}
		m.clampCursor()
		if m.showErrorPanel {
			m.scrollErrorPanel(0)
		}
		return m, nil
	case updateFinishedMsg:
		m.updating = false
		reloaded := message.catalog
		var reloadErr error
		if reloaded.Root == "" {
			reloaded, reloadErr = catalog.Load(m.catalog.Root, m.catalog.Clients)
		}
		if reloadErr == nil {
			m.catalog = reloaded
			m.projection = projection.NewWithUserHome(m.project, m.userHome, reloaded)
		}
		m.rebuildStateCache()
		if reloadErr == nil {
			if clients := m.clientsForTab(); m.clientIndex >= len(clients) {
				m.clientIndex = max(0, len(clients)-1)
			}
			m.clampCursor()
		}
		if message.err != nil {
			m.err = message.err
			if reloadErr != nil {
				m.err = errors.Join(m.err, fmt.Errorf("reload catalog after failed update: %w", reloadErr))
			}
			m.status = m.translator.Text(i18n.UpdateFailed)
			if len(message.results) > 0 {
				m.status = m.translator.Text(i18n.UpdatePartial, len(message.results))
			}
			return m, nil
		}
		if reloadErr != nil {
			m.err = fmt.Errorf("reload catalog after update: %w", reloadErr)
			m.status = m.translator.Text(i18n.UpdateReloadFailed)
			return m, nil
		}
		changed := 0
		for _, result := range message.results {
			if result.Changed {
				changed++
			}
		}
		m.err = nil
		m.status = m.translator.Text(i18n.UpdatedSources, len(message.results), changed)
		return m, nil
	case promptBuildFinishedMsg:
		m.updating = false
		m.refreshSystemPromptStates([]systemprompt.Group{message.group})
		if message.err != nil {
			m.err = message.err
			m.status = m.translator.Text(i18n.PromptBuildFailed)
			return m, nil
		}
		m.err = nil
		m.status = m.translator.Text(i18n.BuiltPrompt, message.result.GroupID, message.result.Path, message.result.Bytes, message.result.Changed)
		return m, nil
	case deleteFinishedMsg:
		m.deleting = false
		m.notices = nil
		reloadErr := m.reloadCatalog()
		if len(message.warnings) > 0 {
			for _, warning := range message.warnings {
				m.notices = append(m.notices, m.translator.Text(i18n.PluginWarning, warning))
			}
		}
		if message.err != nil {
			m.err = message.err
			if reloadErr != nil {
				m.err = errors.Join(m.err, reloadErr)
			}
			m.status = m.translator.Text(i18n.DeleteFailed)
			return m, nil
		}
		if reloadErr != nil {
			m.err = reloadErr
			m.status = m.translator.Text(i18n.UpdateReloadFailed)
			return m, nil
		}
		resultKey := i18n.DeletedSource
		switch message.plan.kind {
		case deleteLocalSkill:
			resultKey = i18n.DeletedSkill
		case deleteMCPServer:
			resultKey = i18n.DeletedMCPServer
		}
		baseStatus := m.translator.Text(resultKey, message.plan.label)
		if len(message.warnings) > 0 {
			m.status = strings.Join([]string{baseStatus, m.translator.Text(i18n.HooksBundleWarningsNotice, len(message.warnings))}, " · ")
			return m, nil
		}
		m.status = baseStatus
		return m, nil
	case addFinishedMsg:
		m.updating = false
		reloadErr := m.reloadCatalog()
		if message.err != nil {
			m.err = message.err
			if reloadErr != nil {
				m.err = errors.Join(m.err, reloadErr)
			}
			m.status = m.translator.Text(i18n.AddFailed)
			return m, nil
		}
		if reloadErr != nil {
			m.err = reloadErr
			m.status = m.translator.Text(i18n.UpdateReloadFailed)
			return m, nil
		}
		m.err = nil
		m.status = m.translator.Text(i18n.SourceAddedStatus, message.label)
		return m, nil
	case spinner.TickMsg:
		if !m.operationInFlight() {
			return m, nil
		}
		var command tea.Cmd
		m.spinner, command = m.spinner.Update(message)
		return m, command
	}

	if key, isKey := message.(tea.KeyPressMsg); isKey && key.String() == "ctrl+c" {
		m.cancel()
		return m, tea.Quit
	}
	// An open huh dialog consumes every message (keys, paste, ticks) until it
	// completes or is aborted.
	if m.active != nil {
		return m.updateForm(message)
	}
	key, ok := message.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	if m.searching {
		return m.updateSearch(key)
	}
	if m.pendingDelete != nil {
		return m.updateConfirm(key)
	}
	if m.pendingAdopt != nil {
		return m.updateAdoptConfirm(key)
	}
	if m.showErrorPanel {
		switch key.String() {
		case "e", "esc":
			m.showErrorPanel = false
			m.errorPanelOffset = 0
		case "up", "k":
			m.scrollErrorPanel(-1)
		case "down", "j":
			m.scrollErrorPanel(1)
		case "pgup":
			m.scrollErrorPanel(-m.errorPanelBodyCapacity())
		case "pgdown":
			m.scrollErrorPanel(m.errorPanelBodyCapacity())
		case "home", "g":
			m.errorPanelOffset = 0
		case "end", "G":
			m.scrollErrorPanel(len(m.errorPanelBodyLines()))
		}
		return m, nil
	}
	if key.String() == "e" {
		if m.err != nil || len(m.notices) > 0 {
			m.showErrorPanel = true
			m.errorPanelOffset = 0
		}
		return m, nil
	}
	if m.discovering {
		return m.updateDiscover(key)
	}
	m.err = nil
	m.notices = nil

	switch key.String() {
	case "q":
		m.cancel()
		return m, tea.Quit
	case "?":
		m.showHelp = !m.showHelp
		m.help.ShowAll = m.showHelp
	case "/":
		m.searching = true
		return m, m.search.Focus()
	case "tab":
		m.cycleResource(1)
	case "shift+tab":
		m.cycleResource(-1)
	case "f":
		m.cycleFilter(1)
	case "g":
		m.toggleSkillGroupMode()
	case "t":
		return m.startEditTags()
	case "s":
		m.toggleScope()
	case "up", "k":
		m.moveCursor(-1)
	case "down", "j":
		m.moveCursor(1)
	case "left", "h":
		m.moveClient(-1)
	case "right", "l":
		m.moveClient(1)
	case "enter":
		m.toggleExpanded()
	case "space":
		m.toggleSelection()
	case "a":
		m.toggleAllClients()
	case "u":
		return m.startUpdate(false)
	case "U":
		return m.startUpdate(true)
	case "b":
		return m.startPromptBuild()
	case "d":
		m.requestDelete()
	case "n":
		return m.startAdd()
	case "o":
		m.openDiscover()
	case "L":
		m.toggleLanguage()
	}
	return m, nil
}

func (m Model) operationInFlight() bool {
	return m.updating || m.deleting
}

func (m Model) withSpinner(command tea.Cmd) tea.Cmd {
	return tea.Batch(command, m.spinner.Tick)
}

func (m *Model) openDiscover() {
	if m.tab != tabSkills || m.operationInFlight() {
		return
	}
	m.discovering = true
	m.cursor = 0
	m.offset = 0
	m.err = nil
	if err := m.refreshDiscoveries(); err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.DiscoverFailed)
		return
	}
	m.status = m.translator.Text(i18n.DiscoverFound, len(m.discoveries))
}

func (m *Model) refreshDiscoveries() error {
	discovered, err := m.projection.DiscoverUnmanagedSkills()
	if err != nil {
		m.discoveries = nil
		m.clampCursor()
		return err
	}
	m.discoveries = discovered
	m.clampCursor()
	return nil
}

func (m Model) updateDiscover(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "esc", "o":
		m.discovering = false
		m.discoveries = nil
		m.cursor = 0
		m.offset = 0
		m.status = m.translator.Text(i18n.Ready)
	case "up", "k":
		m.moveCursor(-1)
	case "down", "j":
		m.moveCursor(1)
	case "enter", "space":
		m.requestAdopt()
	case "e":
		if m.err != nil {
			m.showErrorPanel = true
			m.errorPanelOffset = 0
		}
	}
	return m, nil
}

func (m *Model) requestAdopt() {
	if len(m.discoveries) == 0 || m.cursor < 0 || m.cursor >= len(m.discoveries) {
		m.status = m.translator.Text(i18n.NothingUnmanaged)
		return
	}
	selected := m.discoveries[m.cursor]
	target, err := catalog.ResolveLocalSkillTarget(m.catalog.Root, "shared", "", selected.Name)
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.AdoptFailedStatus, selected.Name, err)
		return
	}
	m.pendingAdopt = &adoptionPlan{skill: selected, targetID: target.ID}
}

func (m Model) updateAdoptConfirm(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if key.String() == "y" || key.String() == "Y" {
		return m.executeAdopt()
	}
	m.pendingAdopt = nil
	return m, nil
}

func (m Model) executeAdopt() (tea.Model, tea.Cmd) {
	if m.pendingAdopt == nil {
		return m, nil
	}
	plan := *m.pendingAdopt
	m.pendingAdopt = nil
	results, adoptErr := m.projection.AdoptSkills([]string{plan.skill.Path}, "shared", "")
	reloadErr := m.reloadCatalog()
	discoverErr := m.refreshDiscoveries()
	m.err = errors.Join(adoptErr, reloadErr, discoverErr)

	result := projection.Adoption{
		Path:    plan.skill.Path,
		SkillID: plan.targetID,
		Status:  projection.AdoptionFailed,
	}
	if len(results) > 0 {
		result = results[0]
	}
	if result.SkillID == "" {
		result.SkillID = plan.targetID
	}
	m.status = m.adoptionStatus(result)
	return m, nil
}

func (m Model) adoptionStatus(result projection.Adoption) string {
	reason := strings.TrimSpace(result.Reason)
	switch result.Status {
	case projection.AdoptionAdopted:
		return m.translator.Text(i18n.AdoptedStatus, result.SkillID)
	case projection.AdoptionRefused:
		return m.translator.Text(i18n.AdoptRefusedStatus, result.SkillID, reason)
	case projection.AdoptionStranded:
		return m.translator.Text(i18n.AdoptStrandedStatus, result.SkillID, reason)
	default:
		if reason == "" && m.err != nil {
			reason = m.err.Error()
		}
		return m.translator.Text(i18n.AdoptFailedStatus, result.SkillID, reason)
	}
}

func (m Model) updateConfirm(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "y", "Y":
		return m.executeDelete()
	default:
		m.pendingDelete = nil
		m.status = m.translator.Text(i18n.Ready)
		return m, nil
	}
}

// requestDelete resolves the selected row into a pending deletion awaiting
// confirmation. Vendor sources are removable whole (read-only skills are not);
// local groups, their skills, and standalone local skills are all removable.
func (m *Model) requestDelete() {
	if m.deleting || m.updating {
		return
	}
	if m.tab == tabMCP {
		m.requestMCPDelete()
		return
	}
	if m.tab != tabSkills {
		m.status = m.translator.Text(i18n.DeleteUnavailable)
		return
	}
	selected, ok := m.selectedRow()
	if !ok {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	if selected.kind == tagRow {
		m.status = m.translator.Text(i18n.DeleteUnavailable)
		return
	}
	source := m.catalog.Sources[selected.sourceIndex]
	if source.IsArchived() {
		m.status = m.translator.Text(i18n.DeleteArchivedUnsupported)
		return
	}
	if source.IsVendor() {
		if selected.kind == skillRow {
			m.status = m.translator.Text(i18n.DeleteReadOnlySkill)
			return
		}
		if m.updater == nil {
			m.status = m.translator.Text(i18n.DeleteUnavailable)
			return
		}
		m.pendingDelete = &deletionPlan{
			kind:   deleteVendorSource,
			source: source,
			skills: source.Skills,
			label:  source.ID,
		}
		return
	}
	if selected.kind == sourceRow {
		m.pendingDelete = &deletionPlan{
			kind:   deleteLocalSource,
			source: source,
			skills: source.Skills,
			path:   source.Path,
			label:  source.ID,
		}
		return
	}
	skill := source.Skills[selected.skillIndex]
	m.pendingDelete = &deletionPlan{
		kind:   deleteLocalSkill,
		source: source,
		skills: []catalog.Skill{skill},
		path:   skill.Path,
		label:  skill.ID,
	}
}

func (m Model) executeDelete() (tea.Model, tea.Cmd) {
	if m.pendingDelete == nil {
		return m, nil
	}
	plan := *m.pendingDelete
	m.pendingDelete = nil
	m.deleting = true
	m.err = nil
	m.notices = nil
	m.status = m.translator.Text(i18n.Deleting, plan.label)

	if plan.kind == deleteMCPServer {
		mcpManager := m.mcpManager
		catalogPath := m.mcpCatalog.Path
		mcpClients := m.catalog.Clients.IDsFor(client.CapabilityMCP)
		command := func() tea.Msg {
			return deleteFinishedMsg{plan: plan, err: mcp.RemoveWithProjections(mcpManager, catalogPath, plan.server, mcpClients)}
		}
		return m, m.withSpinner(command)
	}

	proj := m.projection
	root := m.catalog.Root
	ctx := m.context
	updater := m.updater
	projectRoot := m.project
	userHome := m.userHome
	registry := m.catalog.Clients
	command := func() tea.Msg {
		if plan.kind == deleteVendorSource {
			manager := *updater
			manager.Clients = registry
			err := (source.Lifecycle{Manager: manager, ProjectRoot: projectRoot, UserHome: userHome}).Remove(ctx, plan.source)
			return deleteFinishedMsg{plan: plan, err: err}
		}
		warnings, err := proj.RetireAndRemove(proj.DisableEverywhere(plan.skills), plan.path, func() (func() error, error) {
			return catalog.StageRemoveLocalResource(root, plan.path)
		})
		if err == nil {
			var prunedSources, prunedSkills []string
			if plan.kind == deleteLocalSource {
				prunedSources = []string{plan.source.ID}
			} else if plan.kind == deleteLocalSkill && len(plan.skills) == 1 {
				prunedSkills = []string{plan.skills[0].ID}
				if len(plan.source.Skills) <= 1 || filepath.Clean(plan.path) == filepath.Clean(plan.source.Path) {
					prunedSources = []string{plan.source.ID}
				}
			}
			if tagErr := catalog.CleanupTagReferences(root, prunedSources, prunedSkills); tagErr != nil {
				warnings = append(warnings, fmt.Sprintf("cleanup tag references: %v", tagErr))
			}
		}
		return deleteFinishedMsg{plan: plan, warnings: warnings, err: err}
	}
	return m, m.withSpinner(command)
}

func (m *Model) reloadCatalog() error {
	reloaded, err := catalog.Load(m.catalog.Root, m.catalog.Clients)
	if err != nil {
		m.rebuildStateCache()
		return err
	}
	m.catalog = reloaded
	m.projection = projection.NewWithUserHome(m.project, m.userHome, reloaded)
	if m.mcpCatalog.Path != "" {
		mcpReloaded, err := mcp.LoadCatalog(m.mcpCatalog.Path)
		if err != nil {
			m.rebuildStateCache()
			return err
		}
		m.mcpCatalog = mcpReloaded
		m.mcpManager = mcp.NewManagerWithUserHome(m.project, m.userHome, mcpReloaded, reloaded.Clients)
	}
	if m.hookBundlesRoot != "" {
		m.hookBundles, m.hookBundlesErr = hooks.LoadBundles(m.hookBundlesRoot)
	}
	m.rebuildStateCache()
	if clients := m.clientsForTab(); m.clientIndex >= len(clients) {
		m.clientIndex = max(0, len(clients)-1)
	}
	m.clampCursor()
	return nil
}

// requestMCPDelete resolves the selected MCP server into a pending deletion.
func (m *Model) requestMCPDelete() {
	names := m.mcpNames()
	if len(names) == 0 || m.cursor >= len(names) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	name := names[m.cursor]
	m.pendingDelete = &deletionPlan{kind: deleteMCPServer, server: name, label: name}
}

func (m *Model) toggleLanguage() {
	language := i18n.Chinese
	if m.translator.Language() == i18n.Chinese {
		language = i18n.English
	}
	m.translator = i18n.New(language)
	m.keys = defaultKeyMap(m.translator)
	m.syncContextKeys()
	m.search.Placeholder = m.translator.Text(i18n.SearchPlaceholder)
	m.status = m.translator.Text(i18n.Ready)
	m.err = nil
	m.notices = nil
}

func (m Model) updateSearch(key tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "esc":
		m.searching = false
		m.search.Blur()
		m.search.Reset()
		m.cursor = 0
		m.offset = 0
		return m, nil
	case "enter":
		m.searching = false
		m.search.Blur()
		m.cursor = 0
		m.offset = 0
		return m, nil
	}
	var command tea.Cmd
	m.search, command = m.search.Update(key)
	m.cursor = 0
	m.offset = 0
	return m, command
}

func (m *Model) cycleFilter(delta int) {
	count := int(filterIssues) + 1
	if m.tab == tabSkills {
		count = int(filterArchive) + 1
	}
	next := (int(m.filter) + delta + count) % count
	m.filter = filterMode(next)
	m.cursor = 0
	m.offset = 0
	m.status = m.translator.Text(i18n.FilterSelected, m.filterLabel(m.filter))
}

func (m *Model) cycleResource(delta int) {
	var previous client.ID
	if clients := m.clientsForTab(); len(clients) > 0 && m.clientIndex < len(clients) {
		previous = clients[m.clientIndex]
	}
	current := 0
	for index, descriptor := range tabDescriptors {
		if descriptor.tab == m.tab {
			current = index
			break
		}
	}
	next := (current + delta + len(tabDescriptors)) % len(tabDescriptors)
	m.tab = tabDescriptors[next].tab
	m.clientIndex = indexClient(m.clientsForTab(), previous)
	if m.tab != tabSkills && m.filter == filterArchive {
		m.filter = filterAll
	}
	m.cursor = 0
	m.offset = 0
	m.status = m.translator.Text(i18n.Ready)
	m.syncContextKeys()
}

func (m *Model) syncContextKeys() {
	m.keys.Build.SetEnabled(m.tab == tabSystemPrompts)
	scopeEnabled := m.tab == tabSkills || m.tab == tabMCP || m.tab == tabHooks
	if tab := describeTab(m.tab); tab.userResource && !scopeEnabled {
		if descriptor, err := userresource.Describe(tab.resourceKind); err == nil && descriptor.IsMultiScope() {
			scopeEnabled = true
		}
	}
	m.keys.Scope.SetEnabled(scopeEnabled)
	m.keys.Discover.SetEnabled(m.tab == tabSkills)
	m.keys.GroupMode.SetEnabled(m.tab == tabSkills)
	m.keys.EditTags.SetEnabled(m.tab == tabSkills)
}

func (m Model) showingTagGroups() bool {
	return m.tab == tabSkills && m.skillGroupMode == groupByTag && m.filter != filterArchive
}

func (m *Model) toggleSkillGroupMode() {
	if m.tab != tabSkills {
		return
	}
	if !m.showingTagGroups() {
		m.skillGroupMode = groupByTag
		if m.filter == filterArchive {
			m.filter = filterAll
		}
		m.status = m.translator.Text(i18n.GroupModeSelected, m.translator.Text(i18n.GroupByTagLabel))
	} else {
		m.skillGroupMode = groupBySource
		m.status = m.translator.Text(i18n.GroupModeSelected, m.translator.Text(i18n.GroupBySourceLabel))
	}
	m.cursor = 0
	m.offset = 0
}

func tagExpandKey(item row) string {
	if item.untagged {
		return "tag:__untagged__"
	}
	return "tag:" + item.tagName
}

func (m Model) tagGroupSkills(item row) []catalog.Skill {
	if item.untagged {
		skills := make([]catalog.Skill, 0)
		for _, source := range m.catalog.Sources {
			if source.IsArchived() {
				continue
			}
			for _, skill := range source.Skills {
				if len(skill.Tags) == 0 {
					skills = append(skills, skill)
				}
			}
		}
		return skills
	}
	tag, ok := m.catalog.Tag(item.tagName)
	if !ok {
		return nil
	}
	skills := make([]catalog.Skill, 0, len(tag.Resolved))
	for _, skill := range tag.Resolved {
		if src, ok := m.catalog.Source(skill.SourceID); ok && src.IsArchived() {
			continue
		}
		skills = append(skills, skill)
	}
	return skills
}

func (m *Model) toggleScope() {
	switch m.tab {
	case tabSkills:
		previous := m.currentClient()
		if m.skillScope == projection.ScopeGlobal {
			m.skillScope = projection.ScopeProject
		} else {
			m.skillScope = projection.ScopeGlobal
		}
		m.clientIndex = indexClient(m.clientsForTab(), previous)
		m.cursor = 0
		m.offset = 0
		m.status = m.translator.Text(i18n.ScopeSelected, m.skillScope)
	case tabMCP:
		previous := m.currentClient()
		if m.mcpScope == mcp.ScopeGlobal {
			m.mcpScope = mcp.ScopeProject
		} else {
			m.mcpScope = mcp.ScopeGlobal
		}
		m.clientIndex = indexClient(m.clientsForTab(), previous)
		m.cursor = 0
		m.offset = 0
		m.status = m.translator.Text(i18n.MCPScopeSelected, m.mcpScope)
	case tabHooks:
		previous := m.currentClient()
		if m.hookScope == projection.ScopeGlobal {
			m.hookScope = projection.ScopeProject
		} else {
			m.hookScope = projection.ScopeGlobal
		}
		m.clientIndex = indexClient(m.clientsForTab(), previous)
		m.cursor = 0
		m.offset = 0
		if m.showingHookBundles() && m.hookBundlesErr != nil {
			m.err = m.hookBundlesErr
			m.status = m.translator.Text(i18n.HookBundlesLoadFailed)
			return
		}
		m.status = m.translator.Text(i18n.HookScopeSelected, m.hookScope)
	default:
		tab := describeTab(m.tab)
		if !tab.userResource {
			return
		}
		descriptor, err := userresource.Describe(tab.resourceKind)
		if err != nil || !descriptor.IsMultiScope() {
			return
		}
		previous := m.currentClient()
		next := userresource.ScopeGlobal
		if m.userResourceScope(tab.resourceKind) == userresource.ScopeGlobal {
			next = userresource.ScopeProject
		}
		if m.userResourceScopes == nil {
			m.userResourceScopes = make(map[userresource.Kind]userresource.Scope)
		}
		m.userResourceScopes[tab.resourceKind] = next
		m.clientIndex = indexClient(m.clientsForTab(), previous)
		m.cursor = 0
		m.offset = 0
		m.status = m.translator.Text(i18n.ResourceScopeSelected, m.tabLabel(m.tab), next)
	}
}

func indexClient(clients []client.ID, target client.ID) int {
	for index, clientID := range clients {
		if clientID == target {
			return index
		}
	}
	return 0
}

func (m *Model) moveCursor(delta int) {
	rowCount := m.activeRowCount()
	if rowCount == 0 {
		m.cursor = 0
		return
	}
	m.cursor = (m.cursor + delta + rowCount) % rowCount
	m.ensureCursorVisible(rowCount)
}

func (m *Model) moveClient(delta int) {
	clients := m.clientsForTab()
	if len(clients) == 0 {
		m.clientIndex = 0
		return
	}
	m.clientIndex = (m.clientIndex + delta + len(clients)) % len(clients)
	m.status = m.translator.Text(i18n.TargetSelected, m.currentClient())
}

func (m *Model) toggleExpanded() {
	if m.tab != tabSkills {
		return
	}
	selected, ok := m.selectedRow()
	if !ok {
		return
	}
	switch selected.kind {
	case sourceRow:
		source := m.catalog.Sources[selected.sourceIndex]
		m.expanded[source.ID] = !m.expanded[source.ID]
	case tagRow:
		key := tagExpandKey(selected)
		m.expanded[key] = !m.expanded[key]
	default:
		return
	}
	m.clampCursor()
}

func (m *Model) toggleSelection() {
	if m.showingHookBundles() {
		m.toggleHookBundleSelection()
		return
	}
	if isUserResourceTab(m.tab) {
		m.toggleUserResourceSelection()
		return
	}
	switch m.tab {
	case tabMCP:
		m.toggleMCPSelection()
		return
	case tabSystemPrompts:
		m.togglePromptSelection()
		return
	case tabPlugins:
		m.togglePluginSelection()
		return
	}
	m.toggleSkillSelection()
}

func (m *Model) toggleSkillSelection() {
	selected, ok := m.selectedRow()
	if !ok {
		m.status = m.translator.Text(i18n.NoMatchingSkills)
		return
	}
	clientID := m.currentClient()
	var skills []catalog.Skill
	enable := false
	archivedSourceID := ""
	if selected.kind == sourceRow || selected.kind == tagRow {
		var groupSkills []catalog.Skill
		if selected.kind == sourceRow {
			source := m.catalog.Sources[selected.sourceIndex]
			if source.IsArchived() {
				archivedSourceID = source.ID
			}
			groupSkills = source.Skills
		} else {
			groupSkills = m.tagGroupSkills(selected)
		}
		compatible := compatibleSkills(groupSkills, clientID)
		staleIncompatibleLink := false
		for _, skill := range groupSkills {
			state, err := m.skillState(skill, clientID)
			if err != nil {
				m.err = err
				m.status = m.translator.Text(i18n.InspectProjectFailed)
				return
			}
			if state == projection.StateIncompatibleEnabled {
				staleIncompatibleLink = true
			}
		}
		if staleIncompatibleLink {
			skills = groupSkills
		} else {
			if len(compatible) == 0 {
				m.status = m.translator.Text(i18n.NoCompatibleSkills, clientID)
				return
			}
			enableCandidates := make([]catalog.Skill, 0, len(compatible))
			hasGlobal := false
			hasProjected := false
			for _, skill := range compatible {
				state, err := m.skillState(skill, clientID)
				if err != nil {
					m.err = err
					m.status = m.translator.Text(i18n.InspectProjectFailed)
					return
				}
				if projectedInScope(state) {
					hasProjected = true
				}
				locked := m.skillScope == projection.ScopeProject && (state == projection.StateGlobal || state == projection.StateDuplicate || m.peerGloballyLocked(clientID, func(peer client.ID) projection.State {
					peerState, _ := m.skillState(skill, peer)
					return peerState
				}))
				if locked {
					hasGlobal = true
					continue
				}
				enableCandidates = append(enableCandidates, skill)
				if !projectedInScope(state) {
					enable = true
				}
			}
			if enable {
				skills = enableCandidates
			} else if !hasProjected && hasGlobal {
				// All compatible skills in this group are already active globally.
				enable = true
				skills = compatible
			} else {
				skills = groupSkills
			}
		}
	} else {
		source := m.catalog.Sources[selected.sourceIndex]
		if source.IsArchived() {
			archivedSourceID = source.ID
		}
		skill := source.Skills[selected.skillIndex]
		state, err := m.skillState(skill, clientID)
		if err != nil {
			m.err = err
			m.status = m.translator.Text(i18n.InspectProjectFailed)
			return
		}
		if !skill.Supports(clientID) && state != projection.StateIncompatibleEnabled {
			reason := skill.CompatibilityReason
			if reason == "" {
				reason = m.translator.Text(i18n.CatalogCompatibility)
			}
			m.err = errors.New(m.translator.Text(i18n.UnavailableForClient, skill.ID, clientID, reason))
			m.status = m.translator.Text(i18n.IncompatibleSkill)
			return
		}
		skills = []catalog.Skill{skill}
		enable = !projectedInScope(state) && state != projection.StateIncompatibleEnabled
	}
	if archivedSourceID != "" && enable {
		m.err = errors.New(m.translator.Text(i18n.ArchiveReferenceError, archivedSourceID))
		m.status = m.translator.Text(i18n.ArchiveCannotEnable)
		return
	}
	statusCount := len(skills)
	if !enable {
		statusCount = 0
		for _, skill := range skills {
			state, stateErr := m.skillState(skill, clientID)
			if stateErr == nil && (projectedInScope(state) || state == projection.StateStale || state == projection.StateIncompatibleEnabled) {
				statusCount++
			}
		}
	}
	err := m.projection.SetEnabledAt(skills, clientID, enable, m.skillScope)
	m.refreshSkillStates(skills, []catalog.Client{clientID})
	m.refreshPluginStates()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	m.err = nil
	resultKey := i18n.DisabledSkills
	if enable {
		resultKey = i18n.EnabledSkills
	}
	m.status = m.translator.Text(resultKey, statusCount, clientID)
}

// projectedInScope reports whether state is a compatible projection in the
// active scope that a toggle turns off. A duplicate is a project projection
// shadowed by the same Skill's global one — typically left behind when the
// Skill was promoted from another project — so toggling it removes the project
// copy and keeps the global one, instead of re-enabling into a conflict.
func projectedInScope(state projection.State) bool {
	return state == projection.StateEnabled || state == projection.StateDuplicate
}

// peerGloballyLocked reports whether enabling copy-mode clientID in project
// scope would conflict with a shared-directory peer already configured globally.
func (m Model) peerGloballyLocked(clientID client.ID, peerState func(client.ID) projection.State) bool {
	if m.skillScope != projection.ScopeProject {
		return false
	}
	mode, err := m.catalog.Clients.ProjectSkillsMode(clientID)
	if err != nil || mode != client.SkillModeCopy {
		return false
	}
	definition, ok := m.catalog.Clients.Definition(clientID)
	if !ok || definition.ProjectSkillsDir == "" {
		return false
	}
	targetDir, _ := m.skillTargetKeys(clientID)
	if targetDir == "" {
		return false
	}
	for _, other := range m.catalog.Clients.Definitions() {
		otherProjectKey, _ := m.skillTargetKeys(other.ID)
		if other.ID == clientID || otherProjectKey != targetDir {
			continue
		}
		if state := peerState(other.ID); state == projection.StateGlobal || state == projection.StateDuplicate {
			return true
		}
	}
	return false
}

func (m *Model) toggleAllClients() {
	if m.showingHookBundles() {
		m.toggleAllClientsHookBundle()
		return
	}
	if isUserResourceTab(m.tab) {
		m.toggleAllClientsUserResource()
		return
	}
	switch m.tab {
	case tabMCP:
		m.toggleAllClientsMCP()
		return
	case tabSystemPrompts:
		m.status = m.translator.Text(i18n.AllClientsNotForPrompts)
		return
	case tabPlugins:
		m.toggleAllClientsPlugin()
		return
	}
	selected, ok := m.selectedRow()
	if !ok {
		m.status = m.translator.Text(i18n.SelectSkillForAllClients)
		return
	}

	var skills []catalog.Skill
	var groupLabel string
	archivedSourceID := ""
	switch selected.kind {
	case sourceRow:
		source := m.catalog.Sources[selected.sourceIndex]
		skills = source.Skills
		groupLabel = source.ID
		if source.IsArchived() {
			archivedSourceID = source.ID
		}
	case tagRow:
		skills = m.tagGroupSkills(selected)
		groupLabel = selected.tagName
		if selected.untagged {
			groupLabel = m.translator.Text(i18n.UntaggedGroupLabel)
		}
	default:
		source := m.catalog.Sources[selected.sourceIndex]
		skills = []catalog.Skill{source.Skills[selected.skillIndex]}
		groupLabel = source.ID
		if source.IsArchived() {
			archivedSourceID = source.ID
		}
	}
	clients := m.clientsForTab()
	type stateKey struct {
		skill  int
		client catalog.Client
	}
	states := make(map[stateKey]projection.State, len(skills)*len(clients))
	for skillIndex, skill := range skills {
		for _, clientID := range clients {
			state, err := m.skillState(skill, clientID)
			if err != nil {
				m.err = err
				m.status = m.translator.Text(i18n.InspectProjectFailed)
				return
			}
			states[stateKey{skill: skillIndex, client: clientID}] = state
		}
	}
	enable := false
	hasEnableTarget := false
	hasDuplicate := false
	hasGlobal := false
	compatibleCount := 0
	hasManagedProjection := false
	for skillIndex, skill := range skills {
		peerLocked := func(clientID catalog.Client) bool {
			return m.peerGloballyLocked(clientID, func(peer client.ID) projection.State {
				return states[stateKey{skill: skillIndex, client: peer}]
			})
		}
		for _, clientID := range clients {
			state := states[stateKey{skill: skillIndex, client: clientID}]
			if state == projection.StateDuplicate {
				hasDuplicate = true
			}
			if projectedInScope(state) || state == projection.StateStale || state == projection.StateIncompatibleEnabled {
				hasManagedProjection = true
			}
			if !skill.Supports(clientID) {
				continue
			}
			compatibleCount++
			if m.skillScope == projection.ScopeProject && (state == projection.StateGlobal || state == projection.StateDuplicate || peerLocked(clientID)) {
				hasGlobal = true
				continue
			}
			if !projectedInScope(state) {
				enable = true
				hasEnableTarget = true
			}
		}
	}
	if hasDuplicate {
		enable = false
	} else if !enable && !hasManagedProjection && hasGlobal {
		enable = true
	}
	if compatibleCount == 0 && !hasManagedProjection {
		m.status = m.translator.Text(i18n.NoCompatibleClients, groupLabel)
		return
	}
	if archivedSourceID != "" && enable {
		m.err = errors.New(m.translator.Text(i18n.ArchiveReferenceError, archivedSourceID))
		m.status = m.translator.Text(i18n.ArchiveCannotEnable)
		return
	}

	operations := make([]projection.Operation, 0, len(clients)*2)
	for _, clientID := range clients {
		toEnable := make([]catalog.Skill, 0, len(skills))
		toDisable := make([]catalog.Skill, 0, len(skills))
		for skillIndex, skill := range skills {
			state := states[stateKey{skill: skillIndex, client: clientID}]
			if enable {
				if skill.Supports(clientID) {
					locked := m.skillScope == projection.ScopeProject && (state == projection.StateGlobal || state == projection.StateDuplicate || m.peerGloballyLocked(clientID, func(peer client.ID) projection.State {
						return states[stateKey{skill: skillIndex, client: peer}]
					}))
					if !hasEnableTarget || !locked {
						toEnable = append(toEnable, skill)
					}
				} else if state == projection.StateIncompatibleEnabled {
					toDisable = append(toDisable, skill)
				}
				continue
			}
			if projectedInScope(state) || state == projection.StateStale || state == projection.StateIncompatibleEnabled {
				toDisable = append(toDisable, skill)
			}
		}
		if len(toEnable) > 0 {
			operations = append(operations, projection.Operation{Skills: toEnable, Client: clientID, Enabled: true, Scope: m.skillScope})
		}
		if len(toDisable) > 0 {
			operations = append(operations, projection.Operation{Skills: toDisable, Client: clientID, Enabled: false, Scope: m.skillScope})
		}
	}
	err := m.projection.Apply(operations)
	m.refreshSkillOperationStates(operations)
	m.refreshPluginStates()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	toggledCount := 0
	for _, operation := range operations {
		if operation.Enabled == enable {
			toggledCount += len(operation.Skills)
		}
	}
	m.err = nil
	switch selected.kind {
	case sourceRow:
		resultKey := i18n.DisabledSourceAllClients
		if enable {
			resultKey = i18n.EnabledSourceAllClients
		}
		m.status = m.translator.Text(resultKey, groupLabel, toggledCount)
		return
	case tagRow:
		resultKey := i18n.DisabledTagAllClients
		if enable {
			resultKey = i18n.EnabledTagAllClients
		}
		m.status = m.translator.Text(resultKey, groupLabel, toggledCount)
		return
	}
	skill := skills[0]
	resultKey := i18n.DisabledSkillAllClients
	if enable {
		resultKey = i18n.EnabledSkillAllClients
	}
	m.status = m.translator.Text(resultKey, skill.Name, toggledCount)
}

func mcpProjectedInScope(state mcp.State) bool {
	return state == mcp.StateEnabled || state == mcp.StateDuplicate
}

func (m *Model) toggleMCPSelection() {
	names := m.mcpNames()
	if len(names) == 0 || m.cursor >= len(names) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	name := names[m.cursor]
	clientID := m.currentClient()
	state, err := m.mcpState(name, clientID)
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.InspectProjectFailed)
		return
	}
	if state == mcp.StateIncompatible {
		m.err = errors.New(m.translator.Text(i18n.ResourceIncompatible, name, clientID))
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	enable := !mcpProjectedInScope(state)
	operations := []mcp.Operation{{Server: name, Client: clientID, Enabled: enable, Scope: m.mcpScope}}
	err = m.mcpManager.Apply(operations)
	m.refreshMCPOperationStates(operations)
	m.refreshPluginStates()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	m.err = nil
	key := i18n.DisabledResource
	if enable {
		key = i18n.EnabledResource
	}
	m.status = m.translator.Text(key, name, clientID)
}

// toggleAllClientsMCP enables or disables the selected MCP server across every
// registered client in the active scope at once. Direction mirrors the skill
// all-client toggle: if any compatible non-global client is not enabled it
// enables them (skipping clients already active globally in project scope);
// duplicates disable redundant project entries; otherwise it disables all.
func (m *Model) toggleAllClientsMCP() {
	names := m.mcpNames()
	if len(names) == 0 || m.cursor >= len(names) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	name := names[m.cursor]
	clients := m.clientsForTab()
	states := make(map[catalog.Client]mcp.State, len(clients))
	compatibleCount := 0
	enable := false
	hasEnableTarget := false
	hasGlobal := false
	hasDuplicate := false
	hasManagedProjection := false
	for _, clientID := range clients {
		state, err := m.mcpState(name, clientID)
		if err != nil {
			m.err = err
			m.status = m.translator.Text(i18n.InspectProjectFailed)
			return
		}
		states[clientID] = state
		if state == mcp.StateIncompatible {
			continue
		}
		compatibleCount++
		if state == mcp.StateDuplicate {
			hasDuplicate = true
		}
		if mcpProjectedInScope(state) {
			hasManagedProjection = true
		}
		if m.mcpScope == mcp.ScopeProject && state == mcp.StateGlobal {
			hasGlobal = true
			continue
		}
		if !mcpProjectedInScope(state) {
			enable = true
			hasEnableTarget = true
		}
	}
	if hasDuplicate {
		enable = false
	} else if !enable && !hasManagedProjection && hasGlobal {
		enable = true
	}
	if compatibleCount == 0 {
		m.status = m.translator.Text(i18n.NoCompatibleClients, name)
		return
	}
	operations := make([]mcp.Operation, 0, len(clients))
	for _, clientID := range clients {
		state := states[clientID]
		if state == mcp.StateIncompatible {
			continue
		}
		if enable {
			locked := m.mcpScope == mcp.ScopeProject && state == mcp.StateGlobal
			if !mcpProjectedInScope(state) && (!hasEnableTarget || !locked) {
				operations = append(operations, mcp.Operation{Server: name, Client: clientID, Enabled: true, Scope: m.mcpScope})
			}
		} else if mcpProjectedInScope(state) {
			operations = append(operations, mcp.Operation{Server: name, Client: clientID, Enabled: false, Scope: m.mcpScope})
		}
	}
	if len(operations) > 0 {
		err := m.mcpManager.Apply(operations)
		m.refreshMCPOperationStates(operations)
		m.refreshPluginStates()
		if err != nil {
			m.err = err
			m.status = m.translator.Text(i18n.NoChangesApplied)
			return
		}
	}
	m.err = nil
	key := i18n.DisabledMCPAllClients
	if enable {
		key = i18n.EnabledMCPAllClients
	}
	m.status = m.translator.Text(key, name, compatibleCount)
}

func (m *Model) toggleUserResourceSelection() {
	resources := m.userResources()
	if len(resources) == 0 || m.cursor >= len(resources) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	resource := resources[m.cursor]
	manager := m.userResourceManager()
	clientID := m.currentClient()
	state, err := m.userResourceState(resource, clientID)
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.InspectProjectFailed)
		return
	}
	if state == userresource.StateIncompatible {
		m.err = errors.New(m.translator.Text(i18n.ResourceIncompatible, resource.ID, clientID))
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	enable := state != userresource.StateEnabled
	scope := m.userResourceScope(resource.Kind)
	operations := []userresource.Operation{{Resource: resource, Client: clientID, Enabled: enable, Scope: scope}}
	err = manager.Apply(operations)
	m.refreshUserResourceOperationStates(operations)
	m.refreshPluginStates()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	m.err = nil
	key := i18n.DisabledResource
	if enable {
		key = i18n.EnabledResource
	}
	m.status = m.translator.Text(key, resource.ID, clientID)
}

func (m *Model) toggleAllClientsUserResource() {
	resources := m.userResources()
	if len(resources) == 0 || m.cursor >= len(resources) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	resource := resources[m.cursor]
	manager := m.userResourceManager()
	clients := m.clientsForTab()
	states := make(map[catalog.Client]userresource.State, len(clients))
	compatibleCount := 0
	enable := false
	for _, clientID := range clients {
		state, err := m.userResourceState(resource, clientID)
		if err != nil {
			m.err = err
			m.status = m.translator.Text(i18n.InspectProjectFailed)
			return
		}
		states[clientID] = state
		if state == userresource.StateIncompatible {
			continue
		}
		compatibleCount++
		if state != userresource.StateEnabled {
			enable = true
		}
	}
	if compatibleCount == 0 {
		m.status = m.translator.Text(i18n.NoCompatibleClients, resource.ID)
		return
	}
	scope := m.userResourceScope(resource.Kind)
	operations := make([]userresource.Operation, 0, compatibleCount)
	for _, clientID := range clients {
		state := states[clientID]
		if state == userresource.StateIncompatible {
			continue
		}
		if (enable && state != userresource.StateEnabled) || (!enable && state == userresource.StateEnabled) {
			operations = append(operations, userresource.Operation{Resource: resource, Client: clientID, Enabled: enable, Scope: scope})
		}
	}
	err := manager.Apply(operations)
	m.refreshUserResourceOperationStates(operations)
	m.refreshPluginStates()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	m.err = nil
	key := i18n.DisabledMCPAllClients
	if enable {
		key = i18n.EnabledMCPAllClients
	}
	m.status = m.translator.Text(key, resource.ID, compatibleCount)
}

func (m *Model) scrollErrorPanel(delta int) {
	total := len(m.errorPanelBodyLines())
	maxOffset := max(0, total-m.errorPanelBodyCapacity())
	m.errorPanelOffset = max(0, min(m.errorPanelOffset+delta, maxOffset))
}

func (m Model) bundleSupportsClient(bundle hooks.Bundle, clientID client.ID) bool {
	def, ok := m.catalog.Clients.Definition(clientID)
	return ok && bundle.Supports(def.UserHooksAdapter)
}

func (m *Model) toggleHookBundleSelection() {
	if m.hookBundlesErr != nil {
		m.err = m.hookBundlesErr
		m.status = m.translator.Text(i18n.HookBundlesLoadFailed)
		return
	}
	bundles := m.filteredHookBundles()
	if len(bundles) == 0 || m.cursor < 0 || m.cursor >= len(bundles) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	clients := m.clientsForTab()
	if len(clients) == 0 || m.clientIndex < 0 || m.clientIndex >= len(clients) {
		m.status = m.translator.Text(i18n.NoCompatibleClients, bundles[m.cursor].ID)
		return
	}
	bundle := bundles[m.cursor]
	clientID := clients[m.clientIndex]
	state, err := m.hookBundleState(bundle.ID, clientID)
	if !m.bundleSupportsClient(bundle, clientID) && (err != nil || state == hooks.BundleIncompatible) {
		m.err = errors.New(m.translator.Text(i18n.ResourceIncompatible, bundle.ID, clientID))
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.InspectProjectFailed)
		return
	}
	if state == hooks.BundleIncompatible {
		m.err = errors.New(m.translator.Text(i18n.ResourceIncompatible, bundle.ID, clientID))
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	manager, err := m.newHookBundleManager()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	enable := state != hooks.BundleEnabled
	operations := []hooks.BundleOperation{{Bundle: bundle.ID, Client: clientID, Enabled: enable}}
	result, err := manager.Apply(operations)
	m.refreshHookBundleStates([]hooks.Bundle{bundle})
	m.refreshPluginStates()
	m.clampCursor()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	var key i18n.Key
	switch {
	case enable && result.Changed:
		key = i18n.EnabledResource
	case enable:
		key = i18n.HooksBundleAlreadyEnabled
	case result.Changed:
		key = i18n.DisabledResource
	default:
		key = i18n.HooksBundleAlreadyDisabled
	}
	m.applyHookBundleResultNotices(m.translator.Text(key, bundle.ID, clientID), result)
}

func (m *Model) toggleAllClientsHookBundle() {
	if m.hookBundlesErr != nil {
		m.err = m.hookBundlesErr
		m.status = m.translator.Text(i18n.HookBundlesLoadFailed)
		return
	}
	bundles := m.filteredHookBundles()
	if len(bundles) == 0 || m.cursor < 0 || m.cursor >= len(bundles) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	bundle := bundles[m.cursor]
	clients := m.clientsForTab()
	compatible := make([]client.ID, 0, len(clients))
	enable := false
	for _, clientID := range clients {
		if !m.bundleSupportsClient(bundle, clientID) {
			continue
		}
		state, err := m.hookBundleState(bundle.ID, clientID)
		if err != nil {
			m.err = err
			m.status = m.translator.Text(i18n.InspectProjectFailed)
			return
		}
		if state == hooks.BundleIncompatible {
			continue
		}
		compatible = append(compatible, clientID)
		if state != hooks.BundleEnabled {
			enable = true
		}
	}
	if len(compatible) == 0 {
		m.status = m.translator.Text(i18n.NoCompatibleClients, bundle.ID)
		return
	}
	// Submit every compatible client (including cached-enabled ones) so
	// BundleManager.Apply preflights every target fresh from disk and refuses
	// the transaction if any peer drifted into conflict since cache build.
	operations := make([]hooks.BundleOperation, 0, len(compatible))
	for _, clientID := range compatible {
		operations = append(operations, hooks.BundleOperation{Bundle: bundle.ID, Client: clientID, Enabled: enable})
	}
	manager, err := m.newHookBundleManager()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	result, err := manager.Apply(operations)
	m.refreshHookBundleStates([]hooks.Bundle{bundle})
	m.refreshPluginStates()
	m.clampCursor()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	key := i18n.DisabledHookBundleAllClients
	if enable {
		key = i18n.EnabledHookBundleAllClients
	}
	m.applyHookBundleResultNotices(m.translator.Text(key, bundle.ID, len(compatible)), result)
}

func (m *Model) applyHookBundleResultNotices(baseStatus string, result hooks.ApplyResult) {
	m.err = nil
	m.notices = nil
	parts := []string{baseStatus}
	if len(result.Shifts) > 0 {
		parts = append(parts, m.translator.Text(i18n.HooksBundleShiftsNotice, len(result.Shifts)))
		for _, shift := range result.Shifts {
			m.notices = append(m.notices, m.translator.Text(i18n.HooksBundleShiftDetail, shift.String()))
		}
	}
	if len(result.Warnings) > 0 {
		parts = append(parts, m.translator.Text(i18n.HooksBundleWarningsNotice, len(result.Warnings)))
		for _, warning := range result.Warnings {
			m.notices = append(m.notices, m.translator.Text(i18n.HooksBundleWarning, warning))
		}
	}
	m.status = strings.Join(parts, " · ")
}

func (m Model) resolveHookRunnerProgram() (string, error) {
	if m.hookRunnerProgram != "" {
		return m.hookRunnerProgram, nil
	}
	return hooks.RunnerProgram()
}

func (m Model) inspectHookRunnerProgram() string {
	if m.hookRunnerProgram != "" {
		return m.hookRunnerProgram
	}
	program, err := hooks.RunnerProgram()
	if err != nil {
		return ""
	}
	return program
}

func (m Model) newHookBundleManager() (hooks.BundleManager, error) {
	program, err := m.resolveHookRunnerProgram()
	if err != nil {
		return hooks.BundleManager{}, err
	}
	return hooks.NewBundleManager(m.userHome, m.hookBundlesRoot, m.catalog.Clients, program)
}

func (m Model) pluginManager() (plugin.Manager, bool) {
	if m.pluginsRoot == "" {
		return plugin.Manager{}, false
	}
	resourcesRoot := m.pluginResourcesRoot
	if resourcesRoot == "" {
		resourcesRoot = filepath.Dir(m.pluginsRoot)
	}
	userResCatalogs := make(map[userresource.Kind]userresource.Catalog, len(m.userResourceSets))
	for kind, set := range m.userResourceSets {
		userResCatalogs[kind] = set.Catalog
	}
	runner := m.resolveHookRunnerProgram
	if m.pluginRunnerProgram != "" {
		override := m.pluginRunnerProgram
		runner = func() (string, error) { return override, nil }
	}
	return plugin.NewManager(plugin.Config{
		ResourcesRoot:  resourcesRoot,
		PluginsRoot:    m.pluginsRoot,
		ProjectRoot:    m.project,
		UserHome:       m.userHome,
		Clients:        m.catalog.Clients,
		Skills:         m.catalog,
		MCP:            m.mcpCatalog,
		HookBundles:    m.hookBundles,
		HookBundlesErr: m.hookBundlesErr,
		UserResources:  userResCatalogs,
		RunnerProgram:  runner,
	}), true
}

func (m Model) filteredPlugins() []plugin.ListItem {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	result := make([]plugin.ListItem, 0, len(m.plugins))
	for _, item := range m.plugins {
		if query != "" && !pluginMatchesQuery(item, query) {
			continue
		}
		if !m.pluginMatchesFilter(item) {
			continue
		}
		result = append(result, item)
	}
	return result
}

func pluginMatchesQuery(item plugin.ListItem, query string) bool {
	if containsFold(item.ID, query) || containsFold(item.Description, query) {
		return true
	}
	for _, member := range item.Plugin.Members {
		if containsFold(member.ID, query) || containsFold(string(member.Kind), query) {
			return true
		}
	}
	return false
}

func (m Model) pluginMatchesFilter(item plugin.ListItem) bool {
	if m.filter == filterAll {
		return true
	}
	for _, cid := range m.clientsForTab() {
		summary, err := m.pluginSummary(item.ID, cid)
		if err != nil {
			return m.filter == filterIssues
		}
		if m.filter == filterEnabled && summary.State == plugin.StateEnabled {
			return true
		}
		if m.filter == filterIssues && isPluginIssueState(summary.State) {
			return true
		}
	}
	return false
}

func isPluginIssueState(state plugin.ClientState) bool {
	switch state {
	case plugin.StatePartial, plugin.StateConflict, plugin.StateBroken, plugin.StateStale:
		return true
	default:
		return false
	}
}

func (m *Model) togglePluginSelection() {
	if m.pluginsErr != nil {
		m.err = m.pluginsErr
		m.status = m.translator.Text(i18n.PluginLoadFailed)
		return
	}
	items := m.filteredPlugins()
	if len(items) == 0 || m.cursor < 0 || m.cursor >= len(items) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	item := items[m.cursor]
	clientID := m.currentClient()
	if clientID == "" {
		m.status = m.translator.Text(i18n.NoCompatibleClients, item.ID)
		return
	}
	summary, err := m.pluginSummary(item.ID, clientID)
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.InspectProjectFailed)
		return
	}
	if summary.State == plugin.StateIncompatible {
		m.err = errors.New(m.translator.Text(i18n.ResourceIncompatible, item.ID, clientID))
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	manager, ok := m.pluginManager()
	if !ok {
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	enable := summary.State != plugin.StateEnabled
	result, err := manager.Apply(plugin.ApplyRequest{
		PluginID: item.ID,
		Clients:  []client.ID{clientID},
		Enabled:  enable,
	})
	m.rebuildStateCache()
	m.clampCursor()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	var key i18n.Key
	switch {
	case enable && result.Changed:
		key = i18n.EnabledResource
	case enable:
		key = i18n.PluginAlreadyEnabled
	case result.Changed:
		key = i18n.DisabledResource
	default:
		key = i18n.PluginAlreadyDisabled
	}
	m.applyPluginResultNotices(m.translator.Text(key, item.ID, clientID), result)
}

func (m *Model) toggleAllClientsPlugin() {
	if m.pluginsErr != nil {
		m.err = m.pluginsErr
		m.status = m.translator.Text(i18n.PluginLoadFailed)
		return
	}
	items := m.filteredPlugins()
	if len(items) == 0 || m.cursor < 0 || m.cursor >= len(items) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	item := items[m.cursor]
	clients := m.clientsForTab()
	compatible := make([]client.ID, 0, len(clients))
	enable := false
	for _, cid := range clients {
		summary, err := m.pluginSummary(item.ID, cid)
		if err != nil {
			m.err = err
			m.status = m.translator.Text(i18n.InspectProjectFailed)
			return
		}
		if summary.State == plugin.StateIncompatible {
			continue
		}
		compatible = append(compatible, cid)
		if summary.State != plugin.StateEnabled {
			enable = true
		}
	}
	if len(compatible) == 0 {
		m.status = m.translator.Text(i18n.NoCompatibleClients, item.ID)
		return
	}
	manager, ok := m.pluginManager()
	if !ok {
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	result, err := manager.Apply(plugin.ApplyRequest{
		PluginID: item.ID,
		Clients:  compatible,
		Enabled:  enable,
	})
	m.rebuildStateCache()
	m.clampCursor()
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	key := i18n.DisabledPluginAllClients
	if enable {
		key = i18n.EnabledPluginAllClients
	}
	m.applyPluginResultNotices(m.translator.Text(key, item.ID, len(compatible)), result)
}

func (m *Model) applyPluginResultNotices(baseStatus string, result plugin.ApplyResult) {
	m.err = nil
	m.notices = nil
	parts := []string{baseStatus}
	if len(result.Shifts) > 0 {
		parts = append(parts, m.translator.Text(i18n.HooksBundleShiftsNotice, len(result.Shifts)))
		for _, shift := range result.Shifts {
			m.notices = append(m.notices, m.translator.Text(i18n.HooksBundleShiftDetail, shift.String()))
		}
	}
	if len(result.Warnings) > 0 {
		parts = append(parts, m.translator.Text(i18n.HooksBundleWarningsNotice, len(result.Warnings)))
		for _, warning := range result.Warnings {
			m.notices = append(m.notices, m.translator.Text(i18n.PluginWarning, warning))
		}
	}
	m.status = strings.Join(parts, " · ")
}

func (m *Model) togglePromptSelection() {
	groups := m.promptGroups()
	if len(groups) == 0 || m.cursor >= len(groups) {
		m.status = m.translator.Text(i18n.NoSelection)
		return
	}
	group := groups[m.cursor]
	clientID := m.currentClient()
	if group.Client != clientID {
		m.err = errors.New(m.translator.Text(i18n.ResourceIncompatible, group.ID, clientID))
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	state, err := m.systemPromptState(group)
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.InspectProjectFailed)
		return
	}
	enable := state != systemprompt.StateEnabled
	err = m.promptMgr.SetEnabled([]systemprompt.Group{group}, enable)
	m.refreshSystemPromptStates([]systemprompt.Group{group})
	if err != nil {
		m.err = err
		m.status = m.translator.Text(i18n.NoChangesApplied)
		return
	}
	m.err = nil
	key := i18n.DisabledResource
	if enable {
		key = i18n.EnabledResource
	}
	m.status = m.translator.Text(key, group.ID, clientID)
}

func (m Model) startUpdate(all bool) (tea.Model, tea.Cmd) {
	if m.tab != tabSkills {
		m.status = m.translator.Text(i18n.UpdatesUnavailable)
		return m, nil
	}
	if m.updating {
		return m, nil
	}
	if m.updater == nil {
		m.status = m.translator.Text(i18n.UpdatesUnavailable)
		return m, nil
	}
	selectedSources := make([]catalog.Source, 0, len(m.catalog.Sources))
	if all {
		for _, candidate := range m.catalog.Sources {
			if candidate.IsVendor() && !candidate.IsArchived() {
				selectedSources = append(selectedSources, candidate)
			}
		}
		if len(selectedSources) == 0 {
			m.status = m.translator.Text(i18n.NoVendorSources)
			return m, nil
		}
	} else {
		selected, ok := m.selectedRow()
		if !ok || selected.kind == tagRow {
			m.status = m.translator.Text(i18n.NoSourceSelected)
			return m, nil
		}
		selectedSource := m.catalog.Sources[selected.sourceIndex]
		if selectedSource.IsArchived() || !selectedSource.IsVendor() {
			m.status = m.translator.Text(i18n.VendorOnlyUpdate)
			return m, nil
		}
		selectedSources = append(selectedSources, selectedSource)
	}
	m.updating = true
	m.err = nil
	if all {
		m.status = m.translator.Text(i18n.UpdatingAllSources, len(selectedSources))
	} else {
		m.status = m.translator.Text(i18n.UpdatingSource, selectedSources[0].ID)
	}
	updater := *m.updater
	updater.Clients = m.catalog.Clients
	lifecycle := source.Lifecycle{Manager: updater, ProjectRoot: m.project, UserHome: m.userHome}
	command := func() tea.Msg {
		outcome, err := lifecycle.Update(m.context, selectedSources, false)
		return updateFinishedMsg{results: outcome.Results, catalog: outcome.Catalog, pruned: outcome.Pruned, err: err}
	}
	return m, m.withSpinner(command)
}

func (m Model) startPromptBuild() (tea.Model, tea.Cmd) {
	if m.tab != tabSystemPrompts || m.updating {
		return m, nil
	}
	groups := m.promptGroups()
	if len(groups) == 0 || m.cursor >= len(groups) {
		m.status = m.translator.Text(i18n.NoSelection)
		return m, nil
	}
	group := groups[m.cursor]
	if group.Mode != client.PromptConcat {
		m.status = m.translator.Text(i18n.PromptBuildUnavailable, group.ID)
		return m, nil
	}
	m.updating = true
	m.err = nil
	m.status = m.translator.Text(i18n.BuildingPrompt, group.ID)
	manager := m.promptMgr
	command := func() tea.Msg {
		result, err := manager.Build(group)
		return promptBuildFinishedMsg{group: group, result: result, err: err}
	}
	return m, m.withSpinner(command)
}

func (m Model) currentClient() catalog.Client {
	clients := m.clientsForTab()
	if len(clients) == 0 {
		return ""
	}
	if m.clientIndex < 0 || m.clientIndex >= len(clients) {
		return clients[0]
	}
	return clients[m.clientIndex]
}

func (m Model) clientsForTab() []client.ID {
	if m.showingHookBundles() {
		return m.catalog.Clients.IDsFor(client.CapabilityUserHooks)
	}
	if m.tab == tabPlugins {
		return m.catalog.Clients.IDs()
	}
	tab := describeTab(m.tab)
	capability := tab.capability
	if tab.userResource {
		if descriptor, err := userresource.Describe(tab.resourceKind); err == nil {
			if scopedCap, capErr := descriptor.CapabilityFor(m.userResourceScope(tab.resourceKind)); capErr == nil {
				capability = scopedCap
			} else {
				capability = descriptor.Capability
			}
		}
	}
	if m.tab == tabSkills && m.skillScope == projection.ScopeGlobal {
		capability = client.CapabilityGlobalSkills
	}
	if m.tab == tabMCP && m.mcpScope == mcp.ScopeGlobal {
		capability = client.CapabilityGlobalMCP
	}
	return m.catalog.Clients.IDsFor(capability)
}

func (m Model) selectedRow() (row, bool) {
	rows := m.rows()
	if len(rows) == 0 || m.cursor < 0 || m.cursor >= len(rows) {
		return row{}, false
	}
	return rows[m.cursor], true
}

func (m *Model) clampCursor() {
	rowCount := m.activeRowCount()
	if rowCount == 0 {
		m.cursor = 0
		m.offset = 0
		return
	}
	if m.cursor >= rowCount {
		m.cursor = rowCount - 1
	}
	m.ensureCursorVisible(rowCount)
}

func (m Model) activeRowCount() int {
	if m.discovering {
		return len(m.discoveries)
	}
	if m.showingHookBundles() {
		return len(m.filteredHookBundles())
	}
	if describeTab(m.tab).userResource {
		return len(m.userResourcesForTab())
	}
	switch m.tab {
	case tabMCP:
		return len(m.mcpNames())
	case tabSystemPrompts:
		return len(m.promptGroups())
	case tabPlugins:
		return len(m.filteredPlugins())
	default:
		return len(m.rows())
	}
}

func (m Model) userResources() []userresource.Resource {
	set := m.userResourceSet()
	catalog := set.Catalog
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	result := make([]userresource.Resource, 0, len(catalog.Resources))
	for _, resource := range catalog.Resources {
		if query != "" && !containsFold(resource.ID, query) {
			continue
		}
		if m.filter != filterAll {
			matches := false
			for _, clientID := range m.clientsForTab() {
				state, err := m.userResourceState(resource, clientID)
				if err != nil {
					matches = m.filter == filterIssues
					break
				}
				if m.filter == filterEnabled && state == userresource.StateEnabled {
					matches = true
					break
				}
				if m.filter == filterIssues && (state == userresource.StateConflict || state == userresource.StateBroken) {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}
		}
		result = append(result, resource)
	}
	return result
}

func (m Model) userResourceManager() userresource.Manager {
	return m.userResourceSet().Manager
}

func (m Model) userResourceSet() UserResourceSet {
	descriptor := describeTab(m.tab)
	return m.userResourceSets[descriptor.resourceKind]
}

func (m Model) userResourcesForTab() []userresource.Resource {
	return m.userResourceSet().Catalog.Resources
}

func (m Model) filteredHookBundles() []hooks.Bundle {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	result := make([]hooks.Bundle, 0, len(m.hookBundles))
	for _, bundle := range m.hookBundles {
		if query != "" && !containsFold(bundle.ID+" "+bundle.Description, query) {
			continue
		}
		if m.filter != filterAll && !m.hookBundleMatchesFilter(bundle) {
			continue
		}
		result = append(result, bundle)
	}
	return result
}

func (m Model) hookBundleMatchesFilter(bundle hooks.Bundle) bool {
	hasEnabled := false
	hasIssue := false
	for _, clientID := range m.clientsForTab() {
		state, err := m.hookBundleState(bundle.ID, clientID)
		if err != nil {
			hasIssue = true
			continue
		}
		switch state {
		case hooks.BundleEnabled:
			hasEnabled = true
		case hooks.BundleConflict:
			hasIssue = true
		}
	}
	switch m.filter {
	case filterEnabled:
		return hasEnabled
	case filterIssues:
		return hasIssue
	default:
		return true
	}
}

func (m Model) mcpNames() []string {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	result := make([]string, 0, len(m.mcpCatalog.Servers))
	for _, name := range m.mcpCatalog.Names() {
		if query != "" && !containsFold(name, query) {
			continue
		}
		if !m.mcpMatchesFilter(name) {
			continue
		}
		result = append(result, name)
	}
	return result
}

func (m Model) mcpMatchesFilter(name string) bool {
	if m.filter == filterAll {
		return true
	}
	for _, clientID := range m.clientsForTab() {
		state, err := m.mcpState(name, clientID)
		if err != nil {
			return m.filter == filterIssues
		}
		if m.filter == filterEnabled && (state == mcp.StateEnabled || state == mcp.StateGlobal) {
			return true
		}
		if m.filter == filterIssues && (state == mcp.StateConflict || state == mcp.StateDuplicate) {
			return true
		}
	}
	return false
}

func (m Model) promptGroups() []systemprompt.Group {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	result := make([]systemprompt.Group, 0, len(m.prompts.Groups))
	for _, group := range m.prompts.Groups {
		if query != "" && !containsFold(group.ID+" "+string(group.Client), query) {
			continue
		}
		state, err := m.systemPromptState(group)
		if m.filter == filterEnabled && (err != nil || state != systemprompt.StateEnabled) {
			continue
		}
		if m.filter == filterIssues && err == nil && state != systemprompt.StateConflict && state != systemprompt.StateBroken && state != systemprompt.StatePartial && state != systemprompt.StateStale {
			continue
		}
		result = append(result, group)
	}
	return result
}

func (m *Model) ensureCursorVisible(rowCount int) {
	visible := m.visibleRowCount()
	if m.cursor < m.offset {
		m.offset = m.cursor
	}
	if m.cursor >= m.offset+visible {
		m.offset = m.cursor - visible + 1
	}
	maximumOffset := max(0, rowCount-visible)
	if m.offset > maximumOffset {
		m.offset = maximumOffset
	}
}

func (m Model) visibleRowCount() int {
	// The normal four-line header accounts for four of the reserved rows. A
	// wrapped search field consumes one more line, so derive that part from the
	// rendered component rather than letting the table disappear under the
	// pinned footer on narrow terminals.
	reserved := 10 + strings.Count(m.renderHeader(), "\n")
	if m.showHelp {
		reserved += 4
	}
	return max(3, m.height-reserved)
}

func (m Model) rows() []row {
	if m.showingTagGroups() {
		return m.tagRows()
	}
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	rows := make([]row, 0)
	for sourceIndex, source := range m.catalog.Sources {
		if m.filter == filterArchive {
			if !source.IsArchived() {
				continue
			}
		} else if source.IsArchived() {
			continue
		}

		matchingSkills := make([]int, 0, len(source.Skills))
		for skillIndex, skill := range source.Skills {
			if !m.skillMatchesFilter(skill) {
				continue
			}
			if query != "" && !skillMatchesQuery(skill, query) {
				continue
			}
			matchingSkills = append(matchingSkills, skillIndex)
		}
		sourceMatchesQuery := query == "" || sourceMatchesQueryText(source, query)
		if !sourceMatchesQuery && len(matchingSkills) == 0 {
			continue
		}
		if query == "" && !m.sourceMatchesFilter(source) {
			continue
		}

		rows = append(rows, row{kind: sourceRow, sourceIndex: sourceIndex, skillIndex: -1})
		if m.expanded[source.ID] || query != "" {
			if sourceMatchesQuery && query != "" && len(matchingSkills) == 0 {
				for skillIndex, skill := range source.Skills {
					if m.skillMatchesFilter(skill) {
						matchingSkills = append(matchingSkills, skillIndex)
					}
				}
			}
			for _, skillIndex := range matchingSkills {
				rows = append(rows, row{kind: skillRow, sourceIndex: sourceIndex, skillIndex: skillIndex})
			}
		}
	}
	return rows
}

func (m Model) tagRows() []row {
	query := strings.ToLower(strings.TrimSpace(m.search.Value()))
	byID := make(map[string]skillLocation)
	untagged := make([]skillLocation, 0)
	for sourceIndex, source := range m.catalog.Sources {
		if source.IsArchived() {
			continue
		}
		for skillIndex, skill := range source.Skills {
			loc := skillLocation{sourceIndex: sourceIndex, skillIndex: skillIndex, skill: skill}
			byID[skill.ID] = loc
			if len(skill.Tags) == 0 {
				untagged = append(untagged, loc)
			}
		}
	}

	rows := make([]row, 0)
	for _, tag := range m.catalog.Tags {
		filterMatched := make([]skillLocation, 0, len(tag.Resolved))
		matching := make([]skillLocation, 0, len(tag.Resolved))
		for _, skill := range tag.Resolved {
			loc, ok := byID[skill.ID]
			if !ok {
				continue
			}
			if !m.skillMatchesFilter(loc.skill) {
				continue
			}
			filterMatched = append(filterMatched, loc)
			if query != "" && !skillMatchesQuery(loc.skill, query) {
				continue
			}
			matching = append(matching, loc)
		}
		if m.filter != filterAll && len(filterMatched) == 0 {
			continue
		}
		tagMatchesQuery := query == "" || containsFold("#"+tag.Name+" "+tag.Name+" "+tag.Description, query)
		if !tagMatchesQuery && len(matching) == 0 {
			continue
		}
		header := row{kind: tagRow, sourceIndex: -1, skillIndex: -1, tagName: tag.Name}
		rows = append(rows, header)
		if m.expanded[tagExpandKey(header)] || query != "" {
			visible := matching
			if tagMatchesQuery && query != "" && len(visible) == 0 {
				visible = filterMatched
			}
			for _, loc := range visible {
				rows = append(rows, row{kind: skillRow, sourceIndex: loc.sourceIndex, skillIndex: loc.skillIndex, tagName: tag.Name})
			}
		}
	}

	matchingUntagged := make([]skillLocation, 0, len(untagged))
	for _, loc := range untagged {
		if !m.skillMatchesFilter(loc.skill) {
			continue
		}
		if query != "" && !skillMatchesQuery(loc.skill, query) {
			continue
		}
		matchingUntagged = append(matchingUntagged, loc)
	}
	untaggedLabel := m.translator.Text(i18n.UntaggedGroupLabel)
	untaggedHeaderMatches := query == "" || containsFold(untaggedLabel+" untagged", query)
	if (len(matchingUntagged) > 0) || (untaggedHeaderMatches && len(untagged) > 0 && m.filter == filterAll) {
		header := row{kind: tagRow, sourceIndex: -1, skillIndex: -1, untagged: true}
		rows = append(rows, header)
		if m.expanded[tagExpandKey(header)] || query != "" {
			visible := matchingUntagged
			if untaggedHeaderMatches && query != "" && len(visible) == 0 {
				for _, loc := range untagged {
					if m.skillMatchesFilter(loc.skill) {
						visible = append(visible, loc)
					}
				}
			}
			for _, loc := range visible {
				rows = append(rows, row{kind: skillRow, sourceIndex: loc.sourceIndex, skillIndex: loc.skillIndex, untagged: true})
			}
		}
	}
	return rows
}

func skillMatchesQuery(skill catalog.Skill, lowerQuery string) bool {
	if containsFold(skill.ID+" "+skill.Name+" "+skill.Description, lowerQuery) {
		return true
	}
	for _, tag := range skill.Tags {
		if containsFold("#"+tag+" "+tag, lowerQuery) {
			return true
		}
	}
	return false
}

func sourceMatchesQueryText(source catalog.Source, lowerQuery string) bool {
	if containsFold(source.ID, lowerQuery) {
		return true
	}
	for _, tag := range source.Tags {
		if containsFold("#"+tag+" "+tag, lowerQuery) {
			return true
		}
	}
	return false
}

func (m Model) sourceMatchesFilter(source catalog.Source) bool {
	if m.filter == filterAll || m.filter == filterArchive {
		return true
	}
	if m.filter == filterIssues && (source.IsCheckoutMissing() || source.IsDiscoveryFailed()) {
		return true
	}
	for _, skill := range source.Skills {
		if m.skillMatchesFilter(skill) {
			return true
		}
	}
	return false
}

func (m Model) skillMatchesFilter(skill catalog.Skill) bool {
	if m.filter == filterAll || m.filter == filterArchive {
		return true
	}
	for _, client := range m.clientsForTab() {
		state, err := m.skillState(skill, client)
		if err != nil {
			return m.filter == filterIssues
		}
		if m.filter == filterEnabled && (state == projection.StateEnabled || state == projection.StateGlobal) {
			return true
		}
		if m.filter == filterIssues && (state == projection.StateConflict || state == projection.StateBroken || state == projection.StateStale || state == projection.StateIncompatibleEnabled || state == projection.StateDuplicate) {
			return true
		}
	}
	return false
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

func containsFold(value, lowerQuery string) bool {
	return strings.Contains(strings.ToLower(value), lowerQuery)
}
