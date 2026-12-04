package plugin

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

// ErrProjectRootRequired is returned when an operation targets a plugin that
// declares at least one project-scoped resource while no project root is set.
var ErrProjectRootRequired = errors.New("project root is required for project-scoped plugin resources")

// ClientState is the aggregated projection state of a plugin for one client.
type ClientState string

const (
	StateEnabled      ClientState = "enabled"
	StateDisabled     ClientState = "disabled"
	StatePartial      ClientState = "partial"
	StateConflict     ClientState = "conflict"
	StateBroken       ClientState = "broken"
	StateStale        ClientState = "stale"
	StateIncompatible ClientState = "incompatible"
)

// ClientSummary holds the aggregated state and member counts for one client.
type ClientSummary struct {
	State      ClientState `json:"state"`
	Applicable int         `json:"applicable"`
	Enabled    int         `json:"enabled"`
	Skipped    int         `json:"skipped"`
}

// ListItem summarizes one plugin across all registered clients.
type ListItem struct {
	Plugin          Plugin                      `json:"-"`
	ID              string                      `json:"id"`
	Description     string                      `json:"description,omitempty"`
	Path            string                      `json:"path"`
	ResourceCount   int                         `json:"resourceCount"`
	RequiresProject bool                        `json:"requiresProject,omitempty"`
	Clients         map[client.ID]ClientState   `json:"clients"`
	Summaries       map[client.ID]ClientSummary `json:"-"`
}

// MemberClientView describes one member's applicability and state on one client.
type MemberClientView struct {
	Applicable bool        `json:"applicable"`
	State      ClientState `json:"state"`
	Target     string      `json:"target,omitempty"`
	Reason     string      `json:"reason,omitempty"`
	duplicate  bool
}

// MemberInspection details one member's catalog presence and per-client status.
type MemberInspection struct {
	Kind    ResourceKind                   `json:"kind"`
	ID      string                         `json:"id"`
	Scope   Scope                          `json:"scope"`
	Exists  bool                           `json:"exists"`
	Clients map[client.ID]MemberClientView `json:"clients"`
}

// Inspection is the complete per-member × per-client view of one plugin.
type Inspection struct {
	Plugin      Plugin                      `json:"-"`
	ID          string                      `json:"id"`
	Description string                      `json:"description,omitempty"`
	Path        string                      `json:"path"`
	Clients     map[client.ID]ClientState   `json:"clients"`
	Summaries   map[client.ID]ClientSummary `json:"-"`
	Resources   []MemberInspection          `json:"resources"`
	SharedWith  map[string][]string         `json:"sharedWith,omitempty"`
}

// ValidationIssue records one manifest, SSOT, policy, or compatibility defect.
type ValidationIssue struct {
	Plugin   string       `json:"plugin"`
	Kind     ResourceKind `json:"kind,omitempty"`
	Resource string       `json:"resource,omitempty"`
	Message  string       `json:"message"`
}

// ValidationReport is the result of validating one or all plugins.
type ValidationReport struct {
	Valid  bool              `json:"valid"`
	Issues []ValidationIssue `json:"issues"`
}

// Config configures a composite plugin Manager over the existing SSOT catalogs.
type Config struct {
	ResourcesRoot  string
	PluginsRoot    string
	ProjectRoot    string
	UserHome       string
	Clients        client.Registry
	Skills         catalog.Catalog
	MCP            mcp.Catalog
	MCPCatalogErr  error
	HookBundles    []hooks.Bundle
	HookBundlesErr error
	// Policy overrides hooks.LoadPolicy(ResourcesRoot) when non-nil.
	Policy        *hooks.Policy
	UserResources map[userresource.Kind]userresource.Catalog
	// RunnerProgram resolves the absolute skills-switch path lazily when a
	// plugin includes hook bundles. Defaults to hooks.RunnerProgram.
	RunnerProgram func() (string, error)
}

// Manager orchestrates discovery, validation, inspection, and atomic
// cross-resource transactions for composite plugins.
type Manager struct {
	resourcesRoot   string
	pluginsRoot     string
	projectRoot     string
	userHome        string
	clients         client.Registry
	skills          catalog.Catalog
	mcp             mcp.Catalog
	mcpCatalogErr   error
	hookBundles     map[string]hooks.Bundle
	hookBundlesList []hooks.Bundle
	hookBundlesErr  error
	policy          *hooks.Policy
	userResources   map[userresource.Kind]userresource.Catalog
	projection      projection.Manager
	mcpManager      mcp.Manager
	userResourceMgr userresource.Manager
	runnerProgram   func() (string, error)

	// beforeStepApply is an internal test seam invoked right before each
	// transaction step's Apply call.
	beforeStepApply func(stepName string) error
}

// NewManager builds a plugin Manager wired against all SSOT catalogs.
func NewManager(cfg Config) Manager {
	pluginsRoot := cfg.PluginsRoot
	if pluginsRoot == "" && cfg.ResourcesRoot != "" {
		pluginsRoot = filepath.Join(cfg.ResourcesRoot, "plugins")
	}
	runner := cfg.RunnerProgram
	if runner == nil {
		runner = hooks.RunnerProgram
	}
	bundleMap := make(map[string]hooks.Bundle, len(cfg.HookBundles))
	bundleList := make([]hooks.Bundle, 0, len(cfg.HookBundles))
	for _, bundle := range cfg.HookBundles {
		bundleMap[bundle.ID] = bundle
		bundleList = append(bundleList, bundle)
	}
	userRes := make(map[userresource.Kind]userresource.Catalog, len(cfg.UserResources))
	for kind, cat := range cfg.UserResources {
		userRes[kind] = cat
	}
	skillsCat := cfg.Skills
	if len(skillsCat.Clients.IDs()) == 0 {
		skillsCat.Clients = cfg.Clients
	}
	return Manager{
		resourcesRoot:   cfg.ResourcesRoot,
		pluginsRoot:     pluginsRoot,
		projectRoot:     cfg.ProjectRoot,
		userHome:        cfg.UserHome,
		clients:         cfg.Clients,
		skills:          skillsCat,
		mcp:             cfg.MCP,
		mcpCatalogErr:   cfg.MCPCatalogErr,
		hookBundles:     bundleMap,
		hookBundlesList: bundleList,
		hookBundlesErr:  cfg.HookBundlesErr,
		policy:          cfg.Policy,
		userResources:   userRes,
		projection:      projection.NewWithUserHome(cfg.ProjectRoot, cfg.UserHome, skillsCat),
		mcpManager:      mcp.NewManagerWithUserHome(cfg.ProjectRoot, cfg.UserHome, cfg.MCP, cfg.Clients),
		userResourceMgr: userresource.NewManager(cfg.ProjectRoot, cfg.UserHome, cfg.Clients),
		runnerProgram:   runner,
	}
}

// PluginsRoot returns the configured plugins manifest directory.
func (m Manager) PluginsRoot() string {
	return m.pluginsRoot
}

// LoadAll loads every plugin manifest from the manager's plugins directory.
func (m Manager) LoadAll() ([]Plugin, error) {
	return LoadAll(m.pluginsRoot)
}

// Load loads one plugin manifest by ID from the manager's plugins directory.
func (m Manager) Load(id string) (Plugin, error) {
	return Load(m.pluginsRoot, id)
}

// List loads all plugins and computes their per-client summary states. When
// ProjectRoot is empty, plugins declaring project-scoped resources are returned
// with RequiresProject=true instead of fabricating client states.
func (m Manager) List() ([]ListItem, error) {
	plugins, err := m.LoadAll()
	if err != nil {
		return nil, err
	}
	clientIDs := m.clients.IDs()
	var hookStates hookStateSnapshot
	if anyNeedsHookBundles(plugins) && m.userHome != "" {
		hookStates, err = m.inspectHookBundlesFor(plugins, clientIDs)
		if err != nil {
			return nil, err
		}
	}

	items := make([]ListItem, 0, len(plugins))
	for _, p := range plugins {
		if p.NeedsProjectRoot() && m.projectRoot == "" {
			items = append(items, ListItem{
				Plugin:          p,
				ID:              p.ID,
				Description:     p.Description,
				Path:            p.Path,
				ResourceCount:   p.ResourceCount(),
				RequiresProject: true,
				Clients:         map[client.ID]ClientState{},
				Summaries:       map[client.ID]ClientSummary{},
			})
			continue
		}
		if p.NeedsUserHome() && m.userHome == "" {
			return nil, fmt.Errorf("plugin %s: user home is required for global resources", p.ID)
		}
		inspection, err := m.inspectWithHookStates(p, clientIDs, hookStates, nil)
		if err != nil {
			return nil, err
		}
		items = append(items, ListItem{
			Plugin:        p,
			ID:            p.ID,
			Description:   p.Description,
			Path:          p.Path,
			ResourceCount: p.ResourceCount(),
			Clients:       inspection.Clients,
			Summaries:     inspection.Summaries,
		})
	}
	return items, nil
}

// Inspect returns the full per-member × per-client inspection for pluginID,
// including cross-references to sibling plugins sharing any member.
func (m Manager) Inspect(pluginID string) (Inspection, error) {
	p, err := m.Load(pluginID)
	if err != nil {
		return Inspection{}, err
	}
	return m.InspectPlugin(p)
}

// InspectPlugin returns the full per-member × per-client inspection for p.
func (m Manager) InspectPlugin(p Plugin) (Inspection, error) {
	if err := m.requireRootsFor(p); err != nil {
		return Inspection{}, err
	}
	clientIDs := m.clients.IDs()
	var hookStates hookStateSnapshot
	if p.HasHookBundles() {
		var err error
		hookStates, err = m.inspectHookBundlesFor([]Plugin{p}, clientIDs)
		if err != nil {
			return Inspection{}, err
		}
	}
	siblings := m.loadValidSiblings(p.ID)
	return m.inspectWithHookStates(p, clientIDs, hookStates, siblings)
}

func (m Manager) requireRootsFor(p Plugin) error {
	if p.NeedsProjectRoot() && m.projectRoot == "" {
		return fmt.Errorf("plugin %s: %w", p.ID, ErrProjectRootRequired)
	}
	if p.NeedsUserHome() && m.userHome == "" {
		return fmt.Errorf("plugin %s: user home is required for global resources", p.ID)
	}
	return nil
}

// Validate checks one plugin manifest for schema validity, SSOT referential
// integrity, hook policy compatibility, and client applicability.
func (m Manager) Validate(pluginID string) (ValidationReport, error) {
	p, err := m.Load(pluginID)
	if err != nil {
		return ValidationReport{
			Valid:  false,
			Issues: []ValidationIssue{{Plugin: pluginID, Message: err.Error()}},
		}, nil
	}
	issues := m.validatePlugin(p)
	return ValidationReport{Valid: len(issues) == 0, Issues: issues}, nil
}

// ValidateAll checks every entry under PluginsRoot for schema validity, SSOT
// referential integrity, hook policy compatibility, and client applicability.
func (m Manager) ValidateAll() (ValidationReport, error) {
	canonicalRoot, exists, err := resolvePluginsRoot(m.pluginsRoot)
	if err != nil {
		return ValidationReport{}, err
	}
	if !exists {
		return ValidationReport{Valid: true, Issues: []ValidationIssue{}}, nil
	}
	entries, err := os.ReadDir(canonicalRoot)
	if err != nil {
		return ValidationReport{}, fmt.Errorf("read plugins directory %s: %w", m.pluginsRoot, err)
	}
	issues := make([]ValidationIssue, 0)
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if !strings.HasSuffix(name, ManifestExt) {
			issues = append(issues, ValidationIssue{
				Plugin:  name,
				Message: fmt.Sprintf("plugin entry %q must be a %s file", name, ManifestExt),
			})
			continue
		}
		id := strings.TrimSuffix(name, ManifestExt)
		p, loadErr := loadPluginFile(canonicalRoot, id, name)
		if loadErr != nil {
			issues = append(issues, ValidationIssue{Plugin: id, Message: loadErr.Error()})
			continue
		}
		issues = append(issues, m.validatePlugin(p)...)
	}
	return ValidationReport{Valid: len(issues) == 0, Issues: issues}, nil
}

func (m Manager) validatePlugin(p Plugin) []ValidationIssue {
	issues := make([]ValidationIssue, 0)
	clientIDs := m.clients.IDs()
	clientHasApplicable := make(map[client.ID]bool, len(clientIDs))
	skippedMCP := false

	var loadedPolicy *hooks.Policy
	var policyErr error
	policyLoaded := false
	getPolicy := func() (*hooks.Policy, error) {
		if m.policy != nil {
			return m.policy, nil
		}
		if !policyLoaded {
			policyLoaded = true
			if m.resourcesRoot == "" {
				var empty hooks.Policy
				loadedPolicy = &empty
			} else {
				loaded, err := hooks.LoadPolicy(m.resourcesRoot)
				if err != nil {
					policyErr = fmt.Errorf("%s: %w", hooks.PolicyPath(m.resourcesRoot), err)
				} else {
					loadedPolicy = &loaded
				}
			}
		}
		return loadedPolicy, policyErr
	}

	if p.HasHookBundles() && m.hookBundlesErr != nil {
		issues = append(issues, ValidationIssue{
			Plugin:  p.ID,
			Kind:    KindHookBundle,
			Message: fmt.Sprintf("load hook bundles catalog: %v", m.hookBundlesErr),
		})
	}

	for _, member := range p.Members {
		switch member.Kind {
		case KindSkill:
			skill, ok := m.skills.Skill(member.ID)
			if !ok {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     KindSkill,
					Resource: member.ID,
					Message:  fmt.Sprintf("unknown skill %q", member.ID),
				})
				continue
			}
			capNeeded := client.CapabilityProjectSkills
			if member.Scope == ScopeGlobal {
				capNeeded = client.CapabilityGlobalSkills
			}
			for _, cid := range clientIDs {
				if m.clients.Supports(cid, capNeeded) && skill.Supports(cid) {
					clientHasApplicable[cid] = true
				}
			}

		case KindMCP:
			if m.mcpCatalogErr != nil {
				skippedMCP = true
				continue
			}
			if _, ok := m.mcp.Server(member.ID); !ok {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     KindMCP,
					Resource: member.ID,
					Message:  fmt.Sprintf("unknown MCP server %q", member.ID),
				})
				continue
			}
			capNeeded := client.CapabilityProjectMCP
			if member.Scope == ScopeGlobal {
				capNeeded = client.CapabilityGlobalMCP
			}
			mcpScope := toMCPScope(member.Scope)
			for _, cid := range clientIDs {
				if !m.clients.Supports(cid, capNeeded) {
					continue
				}
				if m.mcpManager.SupportsScope(cid, mcpScope) {
					state, err := m.mcpManager.StateAt(member.ID, cid, mcpScope)
					if err == nil && state == mcp.StateIncompatible {
						continue
					}
				}
				clientHasApplicable[cid] = true
			}

		case KindHookBundle:
			bundle, ok := m.hookBundles[member.ID]
			if !ok {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     KindHookBundle,
					Resource: member.ID,
					Message:  fmt.Sprintf("unknown hook bundle %q", member.ID),
				})
				continue
			}
			policy, pErr := getPolicy()
			if pErr != nil {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     KindHookBundle,
					Resource: member.ID,
					Message:  pErr.Error(),
				})
			}
			checkedAdapters := make(map[client.UserHooksAdapter]bool)
			for _, cid := range clientIDs {
				def, hasDef := m.clients.Definition(cid)
				if !hasDef || !def.Supports(client.CapabilityUserHooks) || !bundle.Supports(def.UserHooksAdapter) {
					continue
				}
				clientHasApplicable[cid] = true
				if policy != nil && !checkedAdapters[def.UserHooksAdapter] {
					checkedAdapters[def.UserHooksAdapter] = true
					for _, binding := range bundle.Bindings {
						if binding.Adapter != def.UserHooksAdapter {
							continue
						}
						pair := binding.Pair()
						if err := policy.Resolve(bundle.ID, binding.Handler, pair).Check(pair); err != nil {
							issues = append(issues, ValidationIssue{
								Plugin:   p.ID,
								Kind:     KindHookBundle,
								Resource: member.ID,
								Message:  fmt.Sprintf("%s/%s on %s %s: %v", bundle.ID, binding.Handler, def.UserHooksAdapter, binding.Event, err),
							})
						}
					}
				}
			}

		case KindHook, KindCommand, KindAgent, KindOutputStyle:
			urKind := toUserResourceKind(member.Kind)
			urScope := toUserResourceScope(member.Scope)
			cat := m.userResources[urKind]
			res, ok := cat.Resource(member.ID)
			if !ok {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     member.Kind,
					Resource: member.ID,
					Message:  fmt.Sprintf("unknown %s %q", member.Kind, member.ID),
				})
				continue
			}
			desc, descErr := userresource.Describe(urKind)
			if descErr != nil {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     member.Kind,
					Resource: member.ID,
					Message:  descErr.Error(),
				})
				continue
			}
			capNeeded, capErr := desc.CapabilityFor(urScope)
			if capErr != nil {
				issues = append(issues, ValidationIssue{
					Plugin:   p.ID,
					Kind:     member.Kind,
					Resource: member.ID,
					Message:  capErr.Error(),
				})
				continue
			}
			for _, cid := range clientIDs {
				if m.clients.Supports(cid, capNeeded) && res.Supports(cid) {
					clientHasApplicable[cid] = true
				}
			}
		}
	}

	if len(clientHasApplicable) == 0 && !skippedMCP {
		issues = append(issues, ValidationIssue{
			Plugin:  p.ID,
			Message: "plugin has no compatible clients in the current registry",
		})
	}
	return issues
}

type hookStateSnapshot map[string]map[client.ID]hooks.BundleState

func anyNeedsHookBundles(plugins []Plugin) bool {
	for _, p := range plugins {
		if p.HasHookBundles() {
			return true
		}
	}
	return false
}

func (m Manager) inspectHookBundlesFor(plugins []Plugin, clientIDs []client.ID) (hookStateSnapshot, error) {
	if m.hookBundlesErr != nil {
		return nil, fmt.Errorf("load hook bundles: %w", m.hookBundlesErr)
	}
	neededIDs := make(map[string]struct{})
	bundles := make([]hooks.Bundle, 0)
	for _, p := range plugins {
		for _, id := range p.HookBundles {
			if _, seen := neededIDs[id]; seen {
				continue
			}
			neededIDs[id] = struct{}{}
			if bundle, ok := m.hookBundles[id]; ok {
				bundles = append(bundles, bundle)
			}
		}
	}
	if len(bundles) == 0 {
		return nil, nil
	}
	hookClients := make([]client.ID, 0, len(clientIDs))
	for _, cid := range clientIDs {
		def, ok := m.clients.Definition(cid)
		if !ok || !def.Supports(client.CapabilityUserHooks) {
			continue
		}
		hookClients = append(hookClients, cid)
	}
	if len(hookClients) == 0 {
		return nil, nil
	}
	program, err := m.runnerProgram()
	if err != nil {
		// Read-only inspection matches `hooks bundle list` / `hooks audit`:
		// inspect projections without flagging runner path drift when
		// skills-switch is not on PATH.
		program = ""
	}
	states, err := hooks.InspectStates(m.userHome, m.resourcesRoot, m.clients, program, bundles, hookClients)
	if err != nil {
		return nil, err
	}
	return hookStateSnapshot(states), nil
}

func (m Manager) inspectWithHookStates(p Plugin, clientIDs []client.ID, hookStates hookStateSnapshot, siblings []Plugin) (Inspection, error) {
	resources := make([]MemberInspection, 0, len(p.Members))
	for _, member := range p.Members {
		mi, err := m.inspectMember(member, clientIDs, hookStates)
		if err != nil {
			return Inspection{}, err
		}
		resources = append(resources, mi)
	}

	clients := make(map[client.ID]ClientState, len(clientIDs))
	summaries := make(map[client.ID]ClientSummary, len(clientIDs))
	for _, cid := range clientIDs {
		summary := aggregateClientState(resources, cid)
		clients[cid] = summary.State
		summaries[cid] = summary
	}

	var sharedWith map[string][]string
	if len(siblings) > 0 {
		sharedWith = computeSharedWith(p, siblings)
	}
	return Inspection{
		Plugin:      p,
		ID:          p.ID,
		Description: p.Description,
		Path:        p.Path,
		Clients:     clients,
		Summaries:   summaries,
		Resources:   resources,
		SharedWith:  sharedWith,
	}, nil
}

func (m Manager) inspectMember(member Member, clientIDs []client.ID, hookStates hookStateSnapshot) (MemberInspection, error) {
	result := MemberInspection{
		Kind:    member.Kind,
		ID:      member.ID,
		Scope:   member.Scope,
		Clients: make(map[client.ID]MemberClientView, len(clientIDs)),
	}

	switch member.Kind {
	case KindSkill:
		skill, ok := m.skills.Skill(member.ID)
		result.Exists = ok
		projScope := toProjectionScope(member.Scope)
		capNeeded := client.CapabilityProjectSkills
		if member.Scope == ScopeGlobal {
			capNeeded = client.CapabilityGlobalSkills
		}
		for _, cid := range clientIDs {
			if !ok {
				result.Clients[cid] = MemberClientView{
					Applicable: m.clients.Supports(cid, capNeeded),
					State:      StateBroken,
					Reason:     fmt.Sprintf("unknown skill %q", member.ID),
				}
				continue
			}
			view, err := m.inspectSkillForClient(skill, cid, projScope, capNeeded)
			if err != nil {
				return MemberInspection{}, err
			}
			result.Clients[cid] = view
		}

	case KindMCP:
		_, ok := m.mcp.Server(member.ID)
		result.Exists = ok
		mcpScope := toMCPScope(member.Scope)
		capNeeded := client.CapabilityProjectMCP
		if member.Scope == ScopeGlobal {
			capNeeded = client.CapabilityGlobalMCP
		}
		for _, cid := range clientIDs {
			if !ok {
				reason := fmt.Sprintf("unknown MCP server %q", member.ID)
				if m.mcpCatalogErr != nil {
					reason = fmt.Sprintf("MCP catalog failed to load: %v", m.mcpCatalogErr)
				}
				result.Clients[cid] = MemberClientView{
					Applicable: m.clients.Supports(cid, capNeeded),
					State:      StateBroken,
					Reason:     reason,
				}
				continue
			}
			view, err := m.inspectMCPForClient(member.ID, cid, mcpScope, capNeeded)
			if err != nil {
				return MemberInspection{}, err
			}
			result.Clients[cid] = view
		}

	case KindHookBundle:
		bundle, ok := m.hookBundles[member.ID]
		result.Exists = ok
		for _, cid := range clientIDs {
			if !ok {
				result.Clients[cid] = MemberClientView{
					Applicable: m.clients.Supports(cid, client.CapabilityUserHooks),
					State:      StateBroken,
					Reason:     fmt.Sprintf("unknown hook bundle %q", member.ID),
				}
				continue
			}
			result.Clients[cid] = m.inspectHookBundleForClient(bundle, cid, hookStates)
		}

	case KindHook, KindCommand, KindAgent, KindOutputStyle:
		urKind := toUserResourceKind(member.Kind)
		urScope := toUserResourceScope(member.Scope)
		res, ok := m.userResources[urKind].Resource(member.ID)
		result.Exists = ok
		desc, err := userresource.Describe(urKind)
		if err != nil {
			return MemberInspection{}, err
		}
		capNeeded, err := desc.CapabilityFor(urScope)
		if err != nil {
			return MemberInspection{}, err
		}
		for _, cid := range clientIDs {
			if !ok {
				result.Clients[cid] = MemberClientView{
					Applicable: m.clients.Supports(cid, capNeeded),
					State:      StateBroken,
					Reason:     fmt.Sprintf("unknown %s %q", member.Kind, member.ID),
				}
				continue
			}
			view, err := m.inspectUserResourceForClient(res, cid, urScope, capNeeded)
			if err != nil {
				return MemberInspection{}, err
			}
			result.Clients[cid] = view
		}
	}

	return result, nil
}

func (m Manager) inspectSkillForClient(skill catalog.Skill, cid client.ID, scope projection.Scope, capNeeded client.Capability) (MemberClientView, error) {
	if !m.clients.Supports(cid, capNeeded) {
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Reason:     fmt.Sprintf("client %s does not support %s", cid, capNeeded),
		}, nil
	}
	target, err := m.projection.TargetPathAt(skill, cid, scope)
	if err != nil {
		return MemberClientView{}, err
	}
	if !skill.Supports(cid) {
		health, err := m.projection.HealthAt(skill, cid, scope)
		if err != nil {
			return MemberClientView{}, err
		}
		if health.State != projection.StateIncompatible && health.State != projection.StateDisabled {
			reason := fmt.Sprintf("incompatible skill %q has on-disk state %s", skill.ID, health.State)
			if health.Cause != nil {
				reason = health.Cause.Error()
			}
			return MemberClientView{
				Applicable: false,
				State:      StateConflict,
				Target:     target,
				Reason:     reason,
			}, nil
		}
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Target:     target,
			Reason:     fmt.Sprintf("skill %s does not support client %s", skill.ID, cid),
		}, nil
	}

	state, err := m.projection.StateAt(skill, cid, scope)
	if err != nil {
		return MemberClientView{}, err
	}
	view := MemberClientView{Applicable: true, Target: target}
	switch state {
	case projection.StateEnabled:
		view.State = StateEnabled
	case projection.StateDisabled:
		view.State = StateDisabled
	case projection.StateStale:
		view.State = StateStale
		view.Reason = "managed skill copy is out of date with source"
	case projection.StateBroken:
		view.State = StateBroken
		view.Reason = "skill projection is broken"
	case projection.StateGlobal:
		// Project enable is refused by projection.Manager when the skill is
		// already globally configured; report conflict so list/show agrees with enable.
		view.State = StateConflict
		view.Reason = "skill is globally configured; plugin targets project scope"
	case projection.StateDuplicate:
		view.State = StateConflict
		view.Reason = "skill is configured in both global and project scope"
		view.duplicate = true
	case projection.StateConflict, projection.StateIncompatibleEnabled:
		view.State = StateConflict
		if health, hErr := m.projection.HealthAt(skill, cid, scope); hErr == nil && health.Cause != nil {
			view.Reason = health.Cause.Error()
		} else {
			view.Reason = string(state)
		}
	case projection.StateIncompatible:
		view.Applicable = false
		view.State = StateIncompatible
		view.Reason = fmt.Sprintf("skill %s is incompatible with client %s", skill.ID, cid)
	default:
		view.State = StateConflict
		view.Reason = fmt.Sprintf("unexpected skill state %q", state)
	}
	return view, nil
}

func (m Manager) inspectMCPForClient(serverName string, cid client.ID, scope mcp.Scope, capNeeded client.Capability) (MemberClientView, error) {
	if !m.clients.Supports(cid, capNeeded) {
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Reason:     fmt.Sprintf("client %s does not support %s", cid, capNeeded),
		}, nil
	}
	target, _, err := m.mcpManager.TargetFile(cid, scope)
	if err != nil {
		return MemberClientView{}, err
	}
	state, err := m.mcpManager.StateAt(serverName, cid, scope)
	if err != nil {
		return MemberClientView{}, err
	}
	view := MemberClientView{Applicable: true, Target: target}
	switch state {
	case mcp.StateEnabled:
		view.State = StateEnabled
	case mcp.StateDisabled:
		view.State = StateDisabled
	case mcp.StateIncompatible:
		view.Applicable = false
		view.State = StateIncompatible
		view.Reason = fmt.Sprintf("MCP server %s is incompatible with client %s", serverName, cid)
	case mcp.StateGlobal:
		// Project enable is refused by mcp.Manager when the server is already
		// globally configured; report conflict so list/show agrees with enable.
		view.State = StateConflict
		view.Reason = "MCP server is globally configured; plugin targets project scope"
	case mcp.StateDuplicate:
		view.State = StateConflict
		view.Reason = "MCP server is configured in both global and project scope"
		view.duplicate = true
	case mcp.StateConflict:
		view.State = StateConflict
		view.Reason = "MCP server has a conflicting user-owned definition"
	default:
		view.State = StateConflict
		view.Reason = fmt.Sprintf("unexpected MCP state %q", state)
	}
	return view, nil
}

func (m Manager) inspectHookBundleForClient(bundle hooks.Bundle, cid client.ID, hookStates hookStateSnapshot) MemberClientView {
	def, ok := m.clients.Definition(cid)
	if !ok || !def.Supports(client.CapabilityUserHooks) {
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Reason:     fmt.Sprintf("client %s does not support %s", cid, client.CapabilityUserHooks),
		}
	}
	target, _, _ := m.clients.UserHooks(m.userHome, cid)
	supported := bundle.Supports(def.UserHooksAdapter)
	rawState := hooks.BundleIncompatible
	if perClient, exists := hookStates[bundle.ID]; exists {
		if st, hasClient := perClient[cid]; hasClient {
			rawState = st
		}
	}
	switch rawState {
	case hooks.BundleEnabled:
		return MemberClientView{Applicable: true, State: StateEnabled, Target: target}
	case hooks.BundleDisabled:
		return MemberClientView{Applicable: true, State: StateDisabled, Target: target}
	case hooks.BundleConflict:
		reason := "hook bundle projection conflicts with on-disk state"
		if !supported {
			reason = fmt.Sprintf("incompatible hook bundle %s has conflicting on-disk projection on %s", bundle.ID, cid)
		}
		return MemberClientView{Applicable: supported, State: StateConflict, Target: target, Reason: reason}
	case hooks.BundleIncompatible:
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Target:     target,
			Reason:     fmt.Sprintf("hook bundle %s has no %s fragment", bundle.ID, def.UserHooksAdapter),
		}
	default:
		return MemberClientView{
			Applicable: supported,
			State:      StateConflict,
			Target:     target,
			Reason:     fmt.Sprintf("unexpected hook bundle state %q", rawState),
		}
	}
}

func (m Manager) inspectUserResourceForClient(res userresource.Resource, cid client.ID, scope userresource.Scope, capNeeded client.Capability) (MemberClientView, error) {
	if !m.clients.Supports(cid, capNeeded) {
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Reason:     fmt.Sprintf("client %s does not support %s", cid, capNeeded),
		}, nil
	}
	if !res.Supports(cid) {
		return MemberClientView{
			Applicable: false,
			State:      StateIncompatible,
			Reason:     fmt.Sprintf("%s %s does not support client %s", res.Kind, res.ID, cid),
		}, nil
	}
	target, err := m.userResourceMgr.TargetPathAt(res, cid, scope)
	if err != nil {
		return MemberClientView{}, err
	}
	state, err := m.userResourceMgr.StateAt(res, cid, scope)
	if err != nil {
		return MemberClientView{}, err
	}
	view := MemberClientView{Applicable: true, Target: target}
	switch state {
	case userresource.StateEnabled:
		view.State = StateEnabled
	case userresource.StateDisabled:
		view.State = StateDisabled
	case userresource.StateBroken:
		view.State = StateBroken
		view.Reason = fmt.Sprintf("%s projection is broken", res.Kind)
	case userresource.StateConflict:
		view.State = StateConflict
		view.Reason = fmt.Sprintf("%s target conflicts with an unmanaged entry", res.Kind)
	case userresource.StateIncompatible:
		view.Applicable = false
		view.State = StateIncompatible
		view.Reason = fmt.Sprintf("%s %s is incompatible with client %s", res.Kind, res.ID, cid)
	default:
		view.State = StateConflict
		view.Reason = fmt.Sprintf("unexpected %s state %q", res.Kind, state)
	}
	return view, nil
}

func aggregateClientState(resources []MemberInspection, cid client.ID) ClientSummary {
	var hasConflict, hasBroken, hasStale bool
	var applicable, enabled, disabled, skipped int
	for _, res := range resources {
		view := res.Clients[cid]
		if !res.Exists {
			hasBroken = true
			if view.Applicable {
				applicable++
			} else {
				skipped++
			}
			continue
		}
		if !view.Applicable {
			if view.State == StateConflict {
				hasConflict = true
			}
			skipped++
			continue
		}
		applicable++
		switch view.State {
		case StateConflict:
			hasConflict = true
		case StateBroken:
			hasBroken = true
		case StateStale:
			hasStale = true
		case StateEnabled:
			enabled++
		case StateDisabled:
			disabled++
		default:
			hasConflict = true
		}
	}

	var state ClientState
	switch {
	case hasConflict:
		state = StateConflict
	case hasBroken:
		state = StateBroken
	case hasStale:
		state = StateStale
	case applicable == 0:
		state = StateIncompatible
	case enabled == applicable:
		state = StateEnabled
	case disabled == applicable:
		state = StateDisabled
	default:
		state = StatePartial
	}
	return ClientSummary{
		State:      state,
		Applicable: applicable,
		Enabled:    enabled,
		Skipped:    skipped,
	}
}

func computeSharedWith(target Plugin, siblings []Plugin) map[string][]string {
	memberKeys := make(map[string]struct{}, len(target.Members))
	for _, member := range target.Members {
		memberKeys[member.Key()] = struct{}{}
	}
	shared := make(map[string][]string)
	for _, sibling := range siblings {
		if sibling.ID == target.ID {
			continue
		}
		for _, member := range sibling.Members {
			key := member.Key()
			if _, ok := memberKeys[key]; ok {
				shared[key] = append(shared[key], sibling.ID)
			}
		}
	}
	if len(shared) == 0 {
		return nil
	}
	for key := range shared {
		sort.Strings(shared[key])
	}
	return shared
}

// loadValidSiblings scans sibling plugin manifests best-effort so an unrelated
// broken manifest never blocks inspecting or disabling a valid plugin.
func (m Manager) loadValidSiblings(excludeID string) []Plugin {
	canonicalRoot, exists, err := resolvePluginsRoot(m.pluginsRoot)
	if err != nil || !exists {
		return nil
	}
	entries, err := os.ReadDir(canonicalRoot)
	if err != nil {
		return nil
	}
	siblings := make([]Plugin, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(name, ManifestExt) {
			continue
		}
		id := strings.TrimSuffix(name, ManifestExt)
		if id == excludeID {
			continue
		}
		loaded, loadErr := loadPluginFile(canonicalRoot, id, name)
		if loadErr != nil {
			continue
		}
		siblings = append(siblings, loaded)
	}
	sort.Slice(siblings, func(i, j int) bool { return siblings[i].ID < siblings[j].ID })
	return siblings
}

func toProjectionScope(scope Scope) projection.Scope {
	if scope == ScopeGlobal {
		return projection.ScopeGlobal
	}
	return projection.ScopeProject
}

func toMCPScope(scope Scope) mcp.Scope {
	if scope == ScopeGlobal {
		return mcp.ScopeGlobal
	}
	return mcp.ScopeProject
}

func toUserResourceScope(scope Scope) userresource.Scope {
	if scope == ScopeGlobal {
		return userresource.ScopeGlobal
	}
	return userresource.ScopeProject
}

func toUserResourceKind(kind ResourceKind) userresource.Kind {
	switch kind {
	case KindHook:
		return userresource.KindHook
	case KindCommand:
		return userresource.KindCommand
	case KindAgent:
		return userresource.KindAgent
	case KindOutputStyle:
		return userresource.KindOutputStyle
	default:
		return userresource.Kind(kind)
	}
}
