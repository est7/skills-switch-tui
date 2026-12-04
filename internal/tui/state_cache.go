package tui

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/plugin"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/systemprompt"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

type cachedState[T ~string] struct {
	value T
	err   error
}

type skillStateKey struct {
	scope  projection.Scope
	skill  string
	client client.ID
}

type skillClientKey struct {
	skill  string
	client client.ID
}

type mcpStateKey struct {
	scope  mcp.Scope
	server string
	client client.ID
}

type mcpServerClientKey struct {
	server string
	client client.ID
}

type userResourceStateKey struct {
	scope    userresource.Scope
	kind     userresource.Kind
	resource string
	client   client.ID
}

type userResourceClientKey struct {
	kind     userresource.Kind
	resource string
	client   client.ID
}

type hookBundleStateKey struct {
	bundle string
	client client.ID
}

type pluginStateKey struct {
	plugin string
	client client.ID
}

type cachedPluginState struct {
	summary plugin.ClientSummary
	err     error
}

type stateCache struct {
	skills       map[skillStateKey]cachedState[projection.State]
	skillsByName map[string][]catalog.Skill
	mcp          map[mcpStateKey]cachedState[mcp.State]
	userResource map[userResourceStateKey]cachedState[userresource.State]
	hookBundles  map[hookBundleStateKey]cachedState[hooks.BundleState]
	prompts      map[string]cachedState[systemprompt.State]
	plugins      map[pluginStateKey]cachedPluginState
}

var cachedSkillScopes = [...]struct {
	scope      projection.Scope
	capability client.Capability
}{
	{scope: projection.ScopeProject, capability: client.CapabilityProjectSkills},
	{scope: projection.ScopeGlobal, capability: client.CapabilityGlobalSkills},
}

var cachedMCPScopes = [...]struct {
	scope      mcp.Scope
	capability client.Capability
}{
	{scope: mcp.ScopeProject, capability: client.CapabilityProjectMCP},
	{scope: mcp.ScopeGlobal, capability: client.CapabilityGlobalMCP},
}

func (m *Model) rebuildStateCache() {
	m.stateCache = stateCache{
		skills:       make(map[skillStateKey]cachedState[projection.State]),
		skillsByName: make(map[string][]catalog.Skill),
		mcp:          make(map[mcpStateKey]cachedState[mcp.State]),
		userResource: make(map[userResourceStateKey]cachedState[userresource.State]),
		hookBundles:  make(map[hookBundleStateKey]cachedState[hooks.BundleState]),
		prompts:      make(map[string]cachedState[systemprompt.State]),
		plugins:      make(map[pluginStateKey]cachedPluginState),
	}

	skills := make([]catalog.Skill, 0)
	for _, source := range m.catalog.Sources {
		skills = append(skills, source.Skills...)
		for _, skill := range source.Skills {
			m.stateCache.skillsByName[skill.Name] = append(m.stateCache.skillsByName[skill.Name], skill)
		}
	}
	clients := m.catalog.Clients.IDs()
	m.refreshSkillStates(skills, clients)
	m.refreshMCPStates(m.mcpCatalog.Names(), clients)
	for _, set := range m.userResourceSets {
		m.refreshUserResourceStates(set.Catalog.Resources, clients)
	}
	m.refreshHookBundleStates(m.hookBundles)
	m.refreshSystemPromptStates(m.prompts.Groups)
	m.refreshPluginStates()
}

func (m *Model) refreshSkillStates(skills []catalog.Skill, clients []client.ID) {
	touched := make(map[skillClientKey]catalog.Skill, len(skills)*len(clients))
	for _, skill := range skills {
		for _, clientID := range clients {
			touched[skillClientKey{skill: skill.ID, client: clientID}] = skill
		}
	}
	m.refreshSkillClientStates(touched)
}

func (m *Model) refreshSkillOperationStates(operations []projection.Operation) {
	touched := make(map[skillClientKey]catalog.Skill)
	for _, operation := range operations {
		for _, skill := range operation.Skills {
			touched[skillClientKey{skill: skill.ID, client: operation.Client}] = skill
		}
	}
	m.refreshSkillClientStates(touched)
}

func (m *Model) refreshSkillClientStates(touched map[skillClientKey]catalog.Skill) {
	affected := make(map[skillClientKey]catalog.Skill, len(touched))
	for key, skill := range touched {
		peers := m.sharedSkillClients(key.client)
		for _, provider := range m.stateCache.skillsByName[skill.Name] {
			for _, peer := range peers {
				affected[skillClientKey{skill: provider.ID, client: peer}] = provider
			}
		}
	}
	for key, skill := range affected {
		for _, cachedScope := range cachedSkillScopes {
			if !m.catalog.Clients.Supports(key.client, cachedScope.capability) {
				continue
			}
			state, err := m.projection.StateAt(skill, key.client, cachedScope.scope)
			m.stateCache.skills[skillStateKey{scope: cachedScope.scope, skill: skill.ID, client: key.client}] = cachedState[projection.State]{value: state, err: err}
		}
	}
}

func cleanRegistryDir(dir string) string {
	if dir == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(dir)))
}

func canonicalDirOrClean(path string) string {
	if path == "" {
		return ""
	}
	if canon, err := atomicfile.CanonicalPath(path); err == nil {
		return canon
	}
	return filepath.Clean(path)
}

func (m Model) skillTargetKeys(clientID client.ID) (projectKey, globalKey string) {
	definition, ok := m.catalog.Clients.Definition(clientID)
	if !ok {
		return "", ""
	}
	if definition.ProjectSkillsDir != "" {
		if m.project != "" {
			if dir, err := m.catalog.Clients.TargetDir(m.project, clientID); err == nil {
				projectKey = canonicalDirOrClean(dir)
			}
		} else {
			projectKey = cleanRegistryDir(definition.ProjectSkillsDir)
		}
	}
	if definition.UserSkillsDir != "" {
		if m.userHome != "" {
			if dir, err := m.catalog.Clients.UserSkillsTargetDir(m.userHome, clientID); err == nil {
				globalKey = canonicalDirOrClean(dir)
			}
		} else {
			globalKey = cleanRegistryDir(definition.UserSkillsDir)
		}
	}
	return projectKey, globalKey
}

// sharedSkillClients returns clientID along with every other registered client
// that projects Skills into the same canonical project or user target
// directory (including symlinks and case-insensitive aliases), so a mutation
// through one client immediately refreshes shared-slot peers in the TUI cache.
func (m *Model) sharedSkillClients(clientID client.ID) []client.ID {
	projectKey, globalKey := m.skillTargetKeys(clientID)
	if projectKey == "" && globalKey == "" {
		return []client.ID{clientID}
	}
	peers := []client.ID{clientID}
	for _, other := range m.catalog.Clients.Definitions() {
		if other.ID == clientID {
			continue
		}
		otherProjectKey, otherGlobalKey := m.skillTargetKeys(other.ID)
		if (projectKey != "" && (projectKey == otherProjectKey || projectKey == otherGlobalKey)) ||
			(globalKey != "" && (globalKey == otherGlobalKey || globalKey == otherProjectKey)) {
			peers = append(peers, other.ID)
		}
	}
	return peers
}

func (m Model) mcpTargetKeys(clientID client.ID) []string {
	keys := make([]string, 0, 2)
	for _, scope := range []mcp.Scope{mcp.ScopeProject, mcp.ScopeGlobal} {
		if !m.mcpManager.SupportsScope(clientID, scope) {
			continue
		}
		if path, _, err := m.mcpManager.TargetFile(clientID, scope); err == nil && path != "" {
			keys = append(keys, canonicalDirOrClean(path))
		}
	}
	return keys
}

func (m *Model) sharedMCPClients(clientID client.ID) []client.ID {
	want := make(map[string]struct{}, 2)
	for _, key := range m.mcpTargetKeys(clientID) {
		want[key] = struct{}{}
	}
	if len(want) == 0 {
		return []client.ID{clientID}
	}
	peers := []client.ID{clientID}
	for _, otherID := range m.catalog.Clients.IDs() {
		if otherID == clientID {
			continue
		}
		for _, otherKey := range m.mcpTargetKeys(otherID) {
			if _, match := want[otherKey]; match {
				peers = append(peers, otherID)
				break
			}
		}
	}
	return peers
}

func (m *Model) refreshMCPStates(names []string, clients []client.ID) {
	touched := make(map[mcpServerClientKey]struct{}, len(names)*len(clients))
	for _, name := range names {
		for _, clientID := range clients {
			touched[mcpServerClientKey{server: name, client: clientID}] = struct{}{}
		}
	}
	m.refreshMCPKeys(touched)
}

func (m *Model) refreshMCPOperationStates(operations []mcp.Operation) {
	touched := make(map[mcpServerClientKey]struct{}, len(operations))
	for _, operation := range operations {
		for _, peer := range m.sharedMCPClients(operation.Client) {
			touched[mcpServerClientKey{server: operation.Server, client: peer}] = struct{}{}
		}
	}
	m.refreshMCPKeys(touched)
}

func (m *Model) refreshMCPKeys(touched map[mcpServerClientKey]struct{}) {
	for key := range touched {
		for _, cachedScope := range cachedMCPScopes {
			if !m.catalog.Clients.Supports(key.client, cachedScope.capability) {
				continue
			}
			state, err := m.mcpManager.StateAt(key.server, key.client, cachedScope.scope)
			m.stateCache.mcp[mcpStateKey{scope: cachedScope.scope, server: key.server, client: key.client}] = cachedState[mcp.State]{value: state, err: err}
		}
	}
}

func (m *Model) refreshUserResourceStates(resources []userresource.Resource, clients []client.ID) {
	touched := make(map[userResourceClientKey]userresource.Resource, len(resources)*len(clients))
	for _, resource := range resources {
		for _, clientID := range clients {
			key := userResourceClientKey{kind: resource.Kind, resource: resource.ID, client: clientID}
			touched[key] = resource
		}
	}
	m.refreshUserResourceKeys(touched)
}

type userResourceSlotKey struct {
	dir  string
	base string
}

func (m Model) userResourceSlot(descriptor userresource.Descriptor, res userresource.Resource, clientID client.ID, scope userresource.Scope) (userResourceSlotKey, bool) {
	if !m.catalog.Clients.Supports(clientID, mustUserResourceCap(descriptor, scope)) {
		return userResourceSlotKey{}, false
	}
	baseDir := m.project
	if scope == userresource.ScopeGlobal {
		baseDir = m.userHome
	}
	if baseDir == "" {
		return userResourceSlotKey{}, false
	}
	targetDir, err := descriptor.TargetDirAt(m.catalog.Clients, baseDir, clientID, scope)
	if err != nil {
		return userResourceSlotKey{}, false
	}
	targetPath := filepath.Join(targetDir, res.RelativePath)
	return userResourceSlotKey{
		dir:  canonicalDirOrClean(filepath.Dir(targetPath)),
		base: strings.ToLower(filepath.Base(targetPath)),
	}, true
}

func mustUserResourceCap(descriptor userresource.Descriptor, scope userresource.Scope) client.Capability {
	capNeeded, err := descriptor.CapabilityFor(scope)
	if err != nil {
		return ""
	}
	return capNeeded
}

func (m *Model) refreshUserResourceOperationStates(operations []userresource.Operation) {
	touched := make(map[userResourceClientKey]userresource.Resource, len(operations))
	slotsByKind := make(map[userresource.Kind]map[userResourceSlotKey]struct{})

	for _, operation := range operations {
		kind := operation.Resource.Kind
		descriptor, err := userresource.Describe(kind)
		if err != nil {
			key := userResourceClientKey{kind: kind, resource: operation.Resource.ID, client: operation.Client}
			touched[key] = operation.Resource
			continue
		}
		scope := operation.Scope
		if scope == "" {
			scope = descriptor.DefaultScope
		}
		if slot, ok := m.userResourceSlot(descriptor, operation.Resource, operation.Client, scope); ok {
			if slotsByKind[kind] == nil {
				slotsByKind[kind] = make(map[userResourceSlotKey]struct{})
			}
			slotsByKind[kind][slot] = struct{}{}
		}
		// Always refresh the toggled resource across all supporting clients.
		for _, scopeTarget := range descriptor.Scopes {
			for _, clientID := range m.catalog.Clients.IDsFor(scopeTarget.Capability) {
				key := userResourceClientKey{kind: kind, resource: operation.Resource.ID, client: clientID}
				touched[key] = operation.Resource
			}
		}
	}

	// Refresh every resource (e.g. shared/foo.md vs claude-only/foo.md) whose
	// target slot resolves to the same canonical parent directory + filename.
	for kind, wantedSlots := range slotsByKind {
		descriptor, err := userresource.Describe(kind)
		if err != nil {
			continue
		}
		set := m.userResourceSets[kind]
		for _, res := range set.Catalog.Resources {
			for _, scopeTarget := range descriptor.Scopes {
				for _, clientID := range m.catalog.Clients.IDsFor(scopeTarget.Capability) {
					slot, ok := m.userResourceSlot(descriptor, res, clientID, scopeTarget.Scope)
					if !ok {
						continue
					}
					if _, match := wantedSlots[slot]; match {
						key := userResourceClientKey{kind: kind, resource: res.ID, client: clientID}
						touched[key] = res
					}
				}
			}
		}
	}
	m.refreshUserResourceKeys(touched)
}

func (m *Model) refreshUserResourceKeys(touched map[userResourceClientKey]userresource.Resource) {
	for key, resource := range touched {
		descriptor, err := userresource.Describe(resource.Kind)
		if err != nil {
			continue
		}
		manager := m.userResourceSets[resource.Kind].Manager
		for _, scopeTarget := range descriptor.Scopes {
			if !m.catalog.Clients.Supports(key.client, scopeTarget.Capability) {
				continue
			}
			state, stateErr := manager.StateAt(resource, key.client, scopeTarget.Scope)
			m.stateCache.userResource[userResourceStateKey{
				scope:    scopeTarget.Scope,
				kind:     key.kind,
				resource: key.resource,
				client:   key.client,
			}] = cachedState[userresource.State]{value: state, err: stateErr}
		}
	}
}

func (m *Model) refreshSystemPromptStates(groups []systemprompt.Group) {
	for _, group := range groups {
		state, err := m.promptMgr.State(group)
		m.stateCache.prompts[group.ID] = cachedState[systemprompt.State]{value: state, err: err}
	}
}

func (m *Model) refreshHookBundleStates(bundles []hooks.Bundle) {
	if len(bundles) == 0 || m.userHome == "" {
		return
	}
	clients := m.catalog.Clients.IDsFor(client.CapabilityUserHooks)
	if len(clients) == 0 {
		return
	}
	program := m.inspectHookRunnerProgram()
	// Inspect one client at a time so an unreadable config for one client
	// isolates the error to its column while other clients stay accurate.
	for _, clientID := range clients {
		states, err := hooks.InspectStates(m.userHome, m.hookBundlesRoot, m.catalog.Clients, program, bundles, []client.ID{clientID})
		for _, bundle := range bundles {
			key := hookBundleStateKey{bundle: bundle.ID, client: clientID}
			if err != nil {
				m.stateCache.hookBundles[key] = cachedState[hooks.BundleState]{err: err}
				continue
			}
			m.stateCache.hookBundles[key] = cachedState[hooks.BundleState]{value: states[bundle.ID][clientID]}
		}
	}
}

func (m Model) skillState(skill catalog.Skill, clientID catalog.Client) (projection.State, error) {
	state, ok := m.stateCache.skills[skillStateKey{scope: m.skillScope, skill: skill.ID, client: clientID}]
	if !ok {
		return "", fmt.Errorf("projection state cache missing skill %s for client %s at %s scope", skill.ID, clientID, m.skillScope)
	}
	return state.value, state.err
}

func (m Model) mcpState(name string, clientID catalog.Client) (mcp.State, error) {
	state, ok := m.stateCache.mcp[mcpStateKey{scope: m.mcpScope, server: name, client: clientID}]
	if !ok {
		return "", fmt.Errorf("MCP state cache missing server %s for client %s at %s scope", name, clientID, m.mcpScope)
	}
	return state.value, state.err
}

func (m Model) userResourceState(resource userresource.Resource, clientID catalog.Client) (userresource.State, error) {
	scope := m.userResourceScope(resource.Kind)
	state, ok := m.stateCache.userResource[userResourceStateKey{scope: scope, kind: resource.Kind, resource: resource.ID, client: clientID}]
	if !ok {
		return "", fmt.Errorf("user resource state cache missing %s %s for client %s at %s scope", resource.Kind, resource.ID, clientID, scope)
	}
	return state.value, state.err
}

func (m Model) systemPromptState(group systemprompt.Group) (systemprompt.State, error) {
	state, ok := m.stateCache.prompts[group.ID]
	if !ok {
		return "", fmt.Errorf("system prompt state cache missing group %s", group.ID)
	}
	return state.value, state.err
}

func (m Model) hookBundleState(bundleID string, clientID client.ID) (hooks.BundleState, error) {
	state, ok := m.stateCache.hookBundles[hookBundleStateKey{bundle: bundleID, client: clientID}]
	if !ok {
		return "", fmt.Errorf("hook bundle state cache missing %s for client %s", bundleID, clientID)
	}
	return state.value, state.err
}

func (m *Model) refreshPluginStates() {
	m.stateCache.plugins = make(map[pluginStateKey]cachedPluginState)
	manager, ok := m.pluginManager()
	if !ok {
		m.plugins = nil
		m.pluginsErr = nil
		return
	}
	items, err := manager.List()
	if err != nil {
		m.plugins = nil
		m.pluginsErr = err
		return
	}
	m.plugins = items
	m.pluginsErr = nil
	for _, item := range items {
		for _, cid := range m.catalog.Clients.IDs() {
			summary, exists := item.Summaries[cid]
			if !exists {
				summary = plugin.ClientSummary{State: item.Clients[cid]}
			}
			m.stateCache.plugins[pluginStateKey{plugin: item.ID, client: cid}] = cachedPluginState{summary: summary}
		}
	}
}

func (m Model) pluginSummary(pluginID string, clientID client.ID) (plugin.ClientSummary, error) {
	cached, ok := m.stateCache.plugins[pluginStateKey{plugin: pluginID, client: clientID}]
	if !ok {
		return plugin.ClientSummary{}, fmt.Errorf("plugin state cache missing %s for client %s", pluginID, clientID)
	}
	return cached.summary, cached.err
}
