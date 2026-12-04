package plugin

import (
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

// ApplyRequest describes one atomic composite plugin enable or disable request.
type ApplyRequest struct {
	PluginID string
	// Clients restricts the operation to specific registered clients. When
	// empty, every registered client with at least one applicable member is
	// targeted.
	Clients []client.ID
	Enabled bool
	// DryRun executes full preflight, conflict detection, and verification
	// without mutating disk.
	DryRun bool
	// BeforeCommit runs after preflight succeeds and before any step writes,
	// allowing callers (such as CLI) to print Codex index-shift notices.
	// Returning an error aborts before any disk mutation.
	BeforeCommit func(ApplyResult) error
}

// OperationResult records one planned or applied (member, client) action.
type OperationResult struct {
	Kind    ResourceKind `json:"kind"`
	ID      string       `json:"id"`
	Scope   Scope        `json:"scope"`
	Client  client.ID    `json:"client"`
	Enabled bool         `json:"enabled"`
	Changed bool         `json:"changed"`
}

// SkippedItem records a member that was skipped for a client because the client
// or resource does not support that combination.
type SkippedItem struct {
	Kind   ResourceKind `json:"kind"`
	ID     string       `json:"id"`
	Scope  Scope        `json:"scope"`
	Client client.ID    `json:"client"`
	Reason string       `json:"reason"`
}

// ApplyResult summarizes a DryRun or committed composite plugin transaction.
type ApplyResult struct {
	Action     string             `json:"action"`
	Plugin     string             `json:"plugin"`
	DryRun     bool               `json:"dryRun"`
	Changed    bool               `json:"changed"`
	Clients    []client.ID        `json:"clients"`
	Operations []OperationResult  `json:"operations"`
	Skipped    []SkippedItem      `json:"skipped,omitempty"`
	Shifts     []hooks.IndexShift `json:"shifts"`
	Warnings   []string           `json:"warnings,omitempty"`
}

type txStep interface {
	Name() string
	Changed() bool
	Verify() error
	Apply() error
	Rollback() error
	Finalize() []string
}

type mcpTxStep struct {
	prepared *mcp.PreparedApply
}

func (s mcpTxStep) Name() string       { return "mcp" }
func (s mcpTxStep) Changed() bool      { return s.prepared.Changed() }
func (s mcpTxStep) Verify() error      { return s.prepared.Verify() }
func (s mcpTxStep) Apply() error       { return s.prepared.Apply() }
func (s mcpTxStep) Rollback() error    { return s.prepared.Rollback() }
func (s mcpTxStep) Finalize() []string { return nil }

type hooksTxStep struct {
	prepared *hooks.PreparedApply
}

func (s hooksTxStep) Name() string       { return "hook-bundles" }
func (s hooksTxStep) Changed() bool      { return s.prepared.Changed() }
func (s hooksTxStep) Verify() error      { return s.prepared.Verify() }
func (s hooksTxStep) Apply() error       { return s.prepared.Apply() }
func (s hooksTxStep) Rollback() error    { return s.prepared.Rollback() }
func (s hooksTxStep) Finalize() []string { return s.prepared.Finalize() }

type skillsTxStep struct {
	prepared *projection.PreparedApply
}

func (s skillsTxStep) Name() string    { return "skills" }
func (s skillsTxStep) Changed() bool   { return s.prepared.Changed() }
func (s skillsTxStep) Verify() error   { return s.prepared.Verify() }
func (s skillsTxStep) Apply() error    { return s.prepared.Apply() }
func (s skillsTxStep) Rollback() error { return s.prepared.Rollback() }
func (s skillsTxStep) Finalize() []string {
	if err := s.prepared.Finalize(); err != nil {
		return []string{fmt.Sprintf("cleanup skill projection stashes: %v", err)}
	}
	return nil
}

type userResourceTxStep struct {
	name     string
	prepared *userresource.PreparedApply
}

func (s userResourceTxStep) Name() string    { return s.name }
func (s userResourceTxStep) Changed() bool   { return s.prepared.Changed() }
func (s userResourceTxStep) Verify() error   { return s.prepared.Verify() }
func (s userResourceTxStep) Apply() error    { return s.prepared.Apply() }
func (s userResourceTxStep) Rollback() error { return s.prepared.Rollback() }
func (s userResourceTxStep) Finalize() []string {
	if err := s.prepared.Finalize(); err != nil {
		return []string{fmt.Sprintf("cleanup %s root handles: %v", s.name, err)}
	}
	return nil
}

// Apply executes a composite plugin enable or disable across all applicable
// subsystems in one locked, preflighted, reversible two-phase transaction.
func (m Manager) Apply(req ApplyRequest) (ApplyResult, error) {
	p, err := m.Load(req.PluginID)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := m.requireRootsFor(p); err != nil {
		return ApplyResult{}, err
	}
	if req.Enabled {
		if err := m.verifySSOTReferences(p); err != nil {
			return ApplyResult{}, err
		}
	}
	candidateClients, explicitClients, err := m.resolveCandidateClients(req.Clients)
	if err != nil {
		return ApplyResult{}, err
	}
	if req.DryRun {
		return m.applyLocked(p, candidateClients, explicitClients, req)
	}

	lockPaths, err := m.collectLockTargets(p, candidateClients, req.Enabled)
	if err != nil {
		return ApplyResult{}, err
	}

	var result ApplyResult
	err = filelock.WithExclusiveSet(lockPaths, func() error {
		var txErr error
		result, txErr = m.applyLocked(p, candidateClients, explicitClients, req)
		return txErr
	})
	if err != nil {
		return ApplyResult{}, err
	}
	return result, nil
}

func (m Manager) verifySSOTReferences(p Plugin) error {
	var missing []error
	if p.HasHookBundles() && m.hookBundlesErr != nil {
		missing = append(missing, fmt.Errorf("load hook bundles catalog: %w", m.hookBundlesErr))
	}
	for _, member := range p.Members {
		switch member.Kind {
		case KindSkill:
			if _, ok := m.skills.Skill(member.ID); !ok {
				missing = append(missing, fmt.Errorf("unknown skill %q", member.ID))
			}
		case KindMCP:
			if _, ok := m.mcp.Server(member.ID); !ok {
				missing = append(missing, fmt.Errorf("unknown MCP server %q", member.ID))
			}
		case KindHookBundle:
			if _, ok := m.hookBundles[member.ID]; !ok {
				missing = append(missing, fmt.Errorf("unknown hook bundle %q", member.ID))
			}
		case KindHook, KindCommand, KindAgent, KindOutputStyle:
			urKind := toUserResourceKind(member.Kind)
			if _, ok := m.userResources[urKind].Resource(member.ID); !ok {
				missing = append(missing, fmt.Errorf("unknown %s %q", member.Kind, member.ID))
			}
		}
	}
	if err := errors.Join(missing...); err != nil {
		return fmt.Errorf("plugin %s has missing SSOT resources: %w", p.ID, err)
	}
	return nil
}

func (m Manager) resolveCandidateClients(requested []client.ID) ([]client.ID, bool, error) {
	if len(requested) == 0 {
		return m.clients.IDs(), false, nil
	}
	seen := make(map[client.ID]bool, len(requested))
	resolved := make([]client.ID, 0, len(requested))
	for _, cid := range requested {
		if !m.clients.Has(cid) {
			return nil, true, fmt.Errorf("unknown client %q", cid)
		}
		if seen[cid] {
			continue
		}
		seen[cid] = true
		resolved = append(resolved, cid)
	}
	return resolved, true, nil
}

// collectLockTargets gathers every native config file and target directory that
// any participating subsystem may inspect or mutate, including opposite-scope
// targets for global Skill/MCP auto-promotion and project mutual-exclusion checks.
func (m Manager) collectLockTargets(p Plugin, clientIDs []client.ID, enabled bool) ([]string, error) {
	paths := make([]string, 0)
	add := func(path string) {
		if path != "" {
			paths = append(paths, path)
		}
	}

	mcpOps := make([]mcp.Operation, 0)
	skillOps := make([]projection.Operation, 0)
	for _, member := range p.Members {
		if !enabled && !m.memberExists(member) {
			continue
		}
		switch member.Kind {
		case KindSkill:
			skill, ok := m.skills.Skill(member.ID)
			if !ok {
				continue
			}
			projScope := toProjectionScope(member.Scope)
			capNeeded := client.CapabilityProjectSkills
			if member.Scope == ScopeGlobal {
				capNeeded = client.CapabilityGlobalSkills
			}
			for _, cid := range clientIDs {
				if !m.clients.Supports(cid, capNeeded) || !m.projection.SupportsScope(cid, projScope) {
					continue
				}
				skillOps = append(skillOps, projection.Operation{
					Skills:  []catalog.Skill{skill},
					Client:  cid,
					Enabled: enabled,
					Scope:   projScope,
				})
			}

		case KindMCP:
			mcpScope := toMCPScope(member.Scope)
			capNeeded := client.CapabilityProjectMCP
			if member.Scope == ScopeGlobal {
				capNeeded = client.CapabilityGlobalMCP
			}
			for _, cid := range clientIDs {
				if !m.clients.Supports(cid, capNeeded) {
					continue
				}
				mcpOps = append(mcpOps, mcp.Operation{
					Server:  member.ID,
					Client:  cid,
					Enabled: enabled,
					Scope:   mcpScope,
				})
			}

		case KindHookBundle:
			if _, ok := m.hookBundles[member.ID]; !ok {
				continue
			}
			// Lock all CapabilityUserHooks targets (not only bundle-supported
			// adapters) so rogue-projection checks during inspectHookBundlesFor
			// serialize with concurrent hook bundle writes.
			for _, cid := range clientIDs {
				def, hasDef := m.clients.Definition(cid)
				if !hasDef || !def.Supports(client.CapabilityUserHooks) {
					continue
				}
				if target, _, err := m.clients.UserHooks(m.userHome, cid); err == nil {
					add(target)
				}
			}

		case KindHook, KindCommand, KindAgent, KindOutputStyle:
			urKind := toUserResourceKind(member.Kind)
			urScope := toUserResourceScope(member.Scope)
			desc, err := userresource.Describe(urKind)
			if err != nil {
				return nil, err
			}
			capNeeded, err := desc.CapabilityFor(urScope)
			if err != nil {
				return nil, err
			}
			base := m.projectRoot
			if urScope == userresource.ScopeGlobal {
				base = m.userHome
			}
			for _, cid := range clientIDs {
				if !m.clients.Supports(cid, capNeeded) {
					continue
				}
				if dir, err := desc.TargetDirAt(m.clients, base, cid, urScope); err == nil {
					add(dir)
				}
			}
		}
	}

	if len(skillOps) > 0 {
		skillPaths, err := m.projection.LockPathsForOps(skillOps)
		if err != nil {
			return nil, err
		}
		paths = append(paths, skillPaths...)
	}
	if len(mcpOps) > 0 {
		mcpPaths, err := m.mcpManager.TargetPathsForOps(mcpOps)
		if err != nil {
			return nil, err
		}
		paths = append(paths, mcpPaths...)
	}
	return paths, nil
}

func (m Manager) memberExists(member Member) bool {
	switch member.Kind {
	case KindSkill:
		_, ok := m.skills.Skill(member.ID)
		return ok
	case KindMCP:
		_, ok := m.mcp.Server(member.ID)
		return ok
	case KindHookBundle:
		_, ok := m.hookBundles[member.ID]
		return ok
	case KindHook, KindCommand, KindAgent, KindOutputStyle:
		_, ok := m.userResources[toUserResourceKind(member.Kind)].Resource(member.ID)
		return ok
	default:
		return false
	}
}

type plannedBatches struct {
	activeClients  []client.ID
	operations     []OperationResult
	skipped        []SkippedItem
	warnings       []string
	mcpOps         []mcp.Operation
	hookBundleOps  []hooks.BundleOperation
	skillOps       []projection.Operation
	projectHookOps []userresource.Operation
	commandOps     []userresource.Operation
	agentOps       []userresource.Operation
	outputStyleOps []userresource.Operation
}

func (m Manager) applyLocked(p Plugin, candidateClients []client.ID, explicitClients bool, req ApplyRequest) (ApplyResult, error) {
	var hookStates hookStateSnapshot
	if p.HasHookBundles() {
		var err error
		hookStates, err = m.inspectHookBundlesFor([]Plugin{p}, candidateClients)
		if err != nil {
			return ApplyResult{}, err
		}
	}
	inspection, err := m.inspectWithHookStates(p, candidateClients, hookStates, nil)
	if err != nil {
		return ApplyResult{}, err
	}

	batches, err := m.buildPlannedBatches(p, candidateClients, explicitClients, req.Enabled, inspection)
	if err != nil {
		return ApplyResult{}, err
	}

	// Phase 1: Prepare all active steps, collecting all conflicts/errors across
	// every subsystem before refusing.
	var prepareErrs []error
	var mcpPrepared *mcp.PreparedApply
	var hooksPrepared *hooks.PreparedApply
	var hooksResult hooks.ApplyResult
	var skillsPrepared *projection.PreparedApply
	var projectHooksPrepared *userresource.PreparedApply
	var commandsPrepared *userresource.PreparedApply
	var agentsPrepared *userresource.PreparedApply
	var outputStylesPrepared *userresource.PreparedApply
	defer func() {
		for _, prepared := range []*userresource.PreparedApply{projectHooksPrepared, commandsPrepared, agentsPrepared, outputStylesPrepared} {
			if prepared != nil {
				_ = prepared.Close()
			}
		}
	}()

	if len(batches.mcpOps) > 0 {
		var prepErr error
		mcpPrepared, prepErr = m.mcpManager.Prepare(batches.mcpOps)
		if prepErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("mcp: %w", prepErr))
		}
	}

	if len(batches.hookBundleOps) > 0 {
		program, progErr := m.runnerProgram()
		if progErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("hook-bundles: %w", progErr))
		} else {
			bundleMgr, mgrErr := hooks.NewBundleManager(m.userHome, m.resourcesRoot, m.clients, program)
			if mgrErr != nil {
				prepareErrs = append(prepareErrs, fmt.Errorf("hook-bundles: %w", mgrErr))
			} else {
				var prepErr error
				hooksPrepared, hooksResult, prepErr = bundleMgr.Prepare(batches.hookBundleOps)
				if prepErr != nil {
					prepareErrs = append(prepareErrs, fmt.Errorf("hook-bundles: %w", prepErr))
				}
			}
		}
	}

	if len(batches.skillOps) > 0 {
		var prepErr error
		skillsPrepared, prepErr = m.projection.Plan(batches.skillOps)
		if prepErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("skills: %w", prepErr))
		}
	}

	if len(batches.projectHookOps) > 0 {
		var prepErr error
		projectHooksPrepared, prepErr = m.userResourceMgr.Prepare(batches.projectHookOps)
		if prepErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("project-hooks: %w", prepErr))
		}
	}

	if len(batches.commandOps) > 0 {
		var prepErr error
		commandsPrepared, prepErr = m.userResourceMgr.Prepare(batches.commandOps)
		if prepErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("commands: %w", prepErr))
		}
	}

	if len(batches.agentOps) > 0 {
		var prepErr error
		agentsPrepared, prepErr = m.userResourceMgr.Prepare(batches.agentOps)
		if prepErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("agents: %w", prepErr))
		}
	}

	if len(batches.outputStyleOps) > 0 {
		var prepErr error
		outputStylesPrepared, prepErr = m.userResourceMgr.Prepare(batches.outputStyleOps)
		if prepErr != nil {
			prepareErrs = append(prepareErrs, fmt.Errorf("output-styles: %w", prepErr))
		}
	}

	if err := errors.Join(prepareErrs...); err != nil {
		return ApplyResult{}, err
	}

	var overlapErrs []error
	if err := checkCrossStepConfigFileOverlap(mcpPrepared, hooksPrepared); err != nil {
		overlapErrs = append(overlapErrs, err)
	}
	if err := m.checkCrossStepUserResourceOverlap(batches); err != nil {
		overlapErrs = append(overlapErrs, err)
	}
	if err := errors.Join(overlapErrs...); err != nil {
		return ApplyResult{}, err
	}

	steps := assembleSteps(
		mcpPrepared,
		hooksPrepared,
		skillsPrepared,
		projectHooksPrepared,
		commandsPrepared,
		agentsPrepared,
		outputStylesPrepared,
	)

	var verifyErrs []error
	for _, step := range steps {
		if err := step.Verify(); err != nil {
			verifyErrs = append(verifyErrs, fmt.Errorf("%s: %w", step.Name(), err))
		}
	}
	if err := errors.Join(verifyErrs...); err != nil {
		return ApplyResult{}, err
	}

	// Reconcile per-op changed flags with exact subsystem plans.
	applyHookChangedFlags(batches.operations, hooksResult)
	m.applySkillChangedFlags(batches.operations, skillsPrepared, inspection)
	changed := computeChanged(steps)

	shifts := hooksResult.Shifts
	if shifts == nil {
		shifts = []hooks.IndexShift{}
	}

	warnings := append([]string(nil), batches.warnings...)
	if !req.Enabled {
		warnings = append(warnings, m.sharedDisableWarnings(p, batches.operations, hookStates)...)
	}

	action := "enable"
	if !req.Enabled {
		action = "disable"
	}
	result := ApplyResult{
		Action:     action,
		Plugin:     p.ID,
		DryRun:     req.DryRun,
		Changed:    changed,
		Clients:    batches.activeClients,
		Operations: batches.operations,
		Skipped:    batches.skipped,
		Shifts:     shifts,
		Warnings:   warnings,
	}

	if req.DryRun {
		return result, nil
	}

	if req.BeforeCommit != nil {
		if err := req.BeforeCommit(result); err != nil {
			return ApplyResult{}, err
		}
	}

	// Phase 2: Re-verify every step immediately before the first disk write,
	// then apply in deterministic order and roll back strictly in reverse on
	// any error.
	for _, step := range steps {
		if err := step.Verify(); err != nil {
			return ApplyResult{}, fmt.Errorf("verify %s before apply: %w", step.Name(), err)
		}
	}

	appliedSteps := make([]txStep, 0, len(steps))
	for _, step := range steps {
		var applyErr error
		if m.beforeStepApply != nil {
			applyErr = m.beforeStepApply(step.Name())
		}
		if applyErr == nil {
			applyErr = step.Apply()
		}
		if applyErr != nil {
			stepErr := fmt.Errorf("apply %s: %w", step.Name(), applyErr)
			if rollbackErr := rollbackSteps(appliedSteps); rollbackErr != nil {
				return ApplyResult{}, errors.Join(stepErr, rollbackErr)
			}
			return ApplyResult{}, stepErr
		}
		appliedSteps = append(appliedSteps, step)
	}

	// Phase 3: Finalize only after every step has committed cleanly. Cleanup
	// failures are reported as non-fatal warnings.
	for _, step := range appliedSteps {
		result.Warnings = append(result.Warnings, step.Finalize()...)
	}
	return result, nil
}

func (m Manager) buildPlannedBatches(p Plugin, candidateClients []client.ID, explicitClients bool, enabled bool, inspection Inspection) (plannedBatches, error) {
	batches := plannedBatches{
		activeClients: make([]client.ID, 0, len(candidateClients)),
		operations:    make([]OperationResult, 0),
	}

	type skillBatchKey struct {
		scope  projection.Scope
		client client.ID
	}
	skillGroups := make(map[skillBatchKey][]catalog.Skill)
	skillGroupOrder := make([]skillBatchKey, 0)

	var rogueConflicts []error
	var incompatibleClients []client.ID
	var missingWarnings []string
	seenMissing := make(map[string]struct{})
	for _, cid := range candidateClients {
		applicableCount := 0
		missingApplicableCount := 0
		clientSkipped := make([]SkippedItem, 0)

		for _, mi := range inspection.Resources {
			if !mi.Exists {
				// Reachable on disable when a referenced SSOT resource was removed
				// after the plugin was enabled; skip it with a warning so remaining
				// members still disable cleanly.
				if mi.Clients[cid].Applicable {
					missingApplicableCount++
				}
				missingKey := fmt.Sprintf("%s:%s", mi.Kind, mi.ID)
				if _, seen := seenMissing[missingKey]; !seen {
					seenMissing[missingKey] = struct{}{}
					missingWarnings = append(missingWarnings, fmt.Sprintf("skipped missing %s %q (no longer in SSOT catalog)", mi.Kind, mi.ID))
				}
				clientSkipped = append(clientSkipped, SkippedItem{
					Kind:   mi.Kind,
					ID:     mi.ID,
					Scope:  mi.Scope,
					Client: cid,
					Reason: fmt.Sprintf("missing %s %q in SSOT catalog", mi.Kind, mi.ID),
				})
				continue
			}

			view := mi.Clients[cid]
			if !view.Applicable {
				if view.State == StateConflict {
					rogueConflicts = append(rogueConflicts, fmt.Errorf("%s %s on %s: %s", mi.Kind, mi.ID, cid, view.Reason))
					continue
				}
				clientSkipped = append(clientSkipped, SkippedItem{
					Kind:   mi.Kind,
					ID:     mi.ID,
					Scope:  mi.Scope,
					Client: cid,
					Reason: view.Reason,
				})
				continue
			}

			applicableCount++
			opChanged := m.memberOperationWillChange(mi, cid, view, enabled)
			batches.operations = append(batches.operations, OperationResult{
				Kind:    mi.Kind,
				ID:      mi.ID,
				Scope:   mi.Scope,
				Client:  cid,
				Enabled: enabled,
				Changed: opChanged,
			})

			switch mi.Kind {
			case KindSkill:
				skill, _ := m.skills.Skill(mi.ID)
				key := skillBatchKey{scope: toProjectionScope(mi.Scope), client: cid}
				if _, seen := skillGroups[key]; !seen {
					skillGroupOrder = append(skillGroupOrder, key)
				}
				skillGroups[key] = append(skillGroups[key], skill)

			case KindMCP:
				batches.mcpOps = append(batches.mcpOps, mcp.Operation{
					Server:  mi.ID,
					Client:  cid,
					Enabled: enabled,
					Scope:   toMCPScope(mi.Scope),
				})

			case KindHookBundle:
				batches.hookBundleOps = append(batches.hookBundleOps, hooks.BundleOperation{
					Bundle:  mi.ID,
					Client:  cid,
					Enabled: enabled,
				})

			case KindHook:
				res, _ := m.userResources[userresource.KindHook].Resource(mi.ID)
				batches.projectHookOps = append(batches.projectHookOps, userresource.Operation{
					Resource: res,
					Client:   cid,
					Enabled:  enabled,
					Scope:    userresource.ScopeProject,
				})

			case KindCommand:
				res, _ := m.userResources[userresource.KindCommand].Resource(mi.ID)
				batches.commandOps = append(batches.commandOps, userresource.Operation{
					Resource: res,
					Client:   cid,
					Enabled:  enabled,
					Scope:    toUserResourceScope(mi.Scope),
				})

			case KindAgent:
				res, _ := m.userResources[userresource.KindAgent].Resource(mi.ID)
				batches.agentOps = append(batches.agentOps, userresource.Operation{
					Resource: res,
					Client:   cid,
					Enabled:  enabled,
					Scope:    toUserResourceScope(mi.Scope),
				})

			case KindOutputStyle:
				res, _ := m.userResources[userresource.KindOutputStyle].Resource(mi.ID)
				batches.outputStyleOps = append(batches.outputStyleOps, userresource.Operation{
					Resource: res,
					Client:   cid,
					Enabled:  enabled,
					Scope:    userresource.ScopeGlobal,
				})
			}
		}

		if applicableCount == 0 {
			if explicitClients && missingApplicableCount == 0 {
				incompatibleClients = append(incompatibleClients, cid)
			}
			batches.skipped = append(batches.skipped, clientSkipped...)
			continue
		}
		batches.activeClients = append(batches.activeClients, cid)
		batches.skipped = append(batches.skipped, clientSkipped...)
	}

	if err := errors.Join(rogueConflicts...); err != nil {
		return plannedBatches{}, fmt.Errorf("plugin %s conflicts on incompatible targets: %w", p.ID, err)
	}
	if len(incompatibleClients) > 0 {
		return plannedBatches{}, fmt.Errorf("plugin %s has no resources compatible with client %s", p.ID, incompatibleClients[0])
	}
	if len(batches.activeClients) == 0 {
		if len(missingWarnings) > 0 {
			return plannedBatches{}, fmt.Errorf("plugin %s has no disableable resources remaining (%s)", p.ID, strings.Join(missingWarnings, "; "))
		}
		return plannedBatches{}, fmt.Errorf("plugin %s has no compatible clients", p.ID)
	}
	batches.warnings = missingWarnings

	for _, key := range skillGroupOrder {
		batches.skillOps = append(batches.skillOps, projection.Operation{
			Skills:  skillGroups[key],
			Client:  key.client,
			Enabled: enabled,
			Scope:   key.scope,
		})
	}
	return batches, nil
}

func (m Manager) memberOperationWillChange(mi MemberInspection, cid client.ID, view MemberClientView, enabled bool) bool {
	if enabled {
		if view.State != StateEnabled {
			return true
		}
		// Global enable on an already globally-enabled MCP server or Skill still
		// mutates disk when auto-promotion retires a duplicate project copy.
		if mi.Kind == KindMCP && mi.Scope == ScopeGlobal && m.mcpManager.SupportsScope(cid, mcp.ScopeProject) {
			if state, err := m.mcpManager.StateAt(mi.ID, cid, mcp.ScopeProject); err == nil && state == mcp.StateDuplicate {
				return true
			}
		}
		if mi.Kind == KindSkill && mi.Scope == ScopeGlobal && m.projection.SupportsScope(cid, projection.ScopeProject) {
			if skill, ok := m.skills.Skill(mi.ID); ok {
				if state, err := m.projection.StateAt(skill, cid, projection.ScopeProject); err == nil && state == projection.StateDuplicate {
					return true
				}
			}
		}
		return false
	}
	return view.State == StateEnabled || view.State == StateStale || view.duplicate
}

func checkCrossStepConfigFileOverlap(mcpPrepared *mcp.PreparedApply, hooksPrepared *hooks.PreparedApply) error {
	if mcpPrepared == nil || hooksPrepared == nil {
		return nil
	}
	mcpFiles := make(map[string]struct{})
	for _, path := range mcpPrepared.TargetPaths() {
		key, err := atomicfile.CanonicalPath(path)
		if err != nil {
			return fmt.Errorf("resolve MCP target path %s: %w", path, err)
		}
		mcpFiles[key] = struct{}{}
	}
	var overlaps []error
	for _, path := range hooksPrepared.TargetFiles() {
		key, err := atomicfile.CanonicalPath(path)
		if err != nil {
			return fmt.Errorf("resolve hook target path %s: %w", path, err)
		}
		if _, collision := mcpFiles[key]; collision {
			overlaps = append(overlaps, fmt.Errorf("cross-resource config file conflict: %s is targeted by both MCP and hook bundles", key))
		}
	}
	return errors.Join(overlaps...)
}

type userResourceSlotKey struct {
	dir  string
	base string
}

type userResourceSlotOwner struct {
	kind   userresource.Kind
	id     string
	client client.ID
}

func (m Manager) checkCrossStepUserResourceOverlap(batches plannedBatches) error {
	allBatches := [][]userresource.Operation{
		batches.projectHookOps,
		batches.commandOps,
		batches.agentOps,
		batches.outputStyleOps,
	}
	owners := make(map[userResourceSlotKey]userResourceSlotOwner)
	var conflicts []error
	for _, ops := range allBatches {
		for _, op := range ops {
			targetPath, err := m.userResourceMgr.TargetPathAt(op.Resource, op.Client, op.Scope)
			if err != nil {
				conflicts = append(conflicts, fmt.Errorf("resolve %s %s target path on %s: %w", op.Resource.Kind, op.Resource.ID, op.Client, err))
				continue
			}
			canonDir, err := atomicfile.CanonicalPath(filepath.Dir(targetPath))
			if err != nil {
				conflicts = append(conflicts, fmt.Errorf("resolve %s target directory %s: %w", op.Resource.Kind, filepath.Dir(targetPath), err))
				continue
			}
			slot := userResourceSlotKey{
				dir:  canonDir,
				base: strings.ToLower(filepath.Base(targetPath)),
			}
			owner := userResourceSlotOwner{
				kind:   op.Resource.Kind,
				id:     op.Resource.ID,
				client: op.Client,
			}
			prev, exists := owners[slot]
			if !exists {
				owners[slot] = owner
				continue
			}
			// Two clients sharing a target directory for the same resource are
			// coalesced by linkprojection; distinct resources colliding on the
			// same slot cannot both occupy it.
			if prev.kind != owner.kind || prev.id != owner.id {
				conflicts = append(conflicts, fmt.Errorf(
					"cross-resource target slot conflict: %s is targeted by both %s %s (%s) and %s %s (%s)",
					filepath.Join(canonDir, filepath.Base(targetPath)),
					prev.kind, prev.id, prev.client,
					owner.kind, owner.id, owner.client,
				))
			}
		}
	}
	return errors.Join(conflicts...)
}

func assembleSteps(
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
	skillsPrepared *projection.PreparedApply,
	projectHooksPrepared *userresource.PreparedApply,
	commandsPrepared *userresource.PreparedApply,
	agentsPrepared *userresource.PreparedApply,
	outputStylesPrepared *userresource.PreparedApply,
) []txStep {
	steps := make([]txStep, 0, 7)
	if mcpPrepared != nil {
		steps = append(steps, mcpTxStep{prepared: mcpPrepared})
	}
	if hooksPrepared != nil {
		steps = append(steps, hooksTxStep{prepared: hooksPrepared})
	}
	if skillsPrepared != nil {
		steps = append(steps, skillsTxStep{prepared: skillsPrepared})
	}
	if projectHooksPrepared != nil {
		steps = append(steps, userResourceTxStep{name: "project-hooks", prepared: projectHooksPrepared})
	}
	if commandsPrepared != nil {
		steps = append(steps, userResourceTxStep{name: "commands", prepared: commandsPrepared})
	}
	if agentsPrepared != nil {
		steps = append(steps, userResourceTxStep{name: "agents", prepared: agentsPrepared})
	}
	if outputStylesPrepared != nil {
		steps = append(steps, userResourceTxStep{name: "output-styles", prepared: outputStylesPrepared})
	}
	return steps
}

func rollbackSteps(applied []txStep) error {
	var rollbackErrs []error
	for index := len(applied) - 1; index >= 0; index-- {
		step := applied[index]
		if err := step.Rollback(); err != nil {
			rollbackErrs = append(rollbackErrs, fmt.Errorf("rollback %s: %w", step.Name(), err))
		}
	}
	return errors.Join(rollbackErrs...)
}

func applyHookChangedFlags(ops []OperationResult, hooksResult hooks.ApplyResult) {
	if len(hooksResult.Operations) == 0 {
		return
	}
	type key struct {
		bundle string
		client client.ID
	}
	changedByKey := make(map[key]bool, len(hooksResult.Operations))
	for _, op := range hooksResult.Operations {
		changedByKey[key{bundle: op.Bundle, client: op.Client}] = op.Changed
	}
	for index := range ops {
		if ops[index].Kind != KindHookBundle {
			continue
		}
		if changed, ok := changedByKey[key{bundle: ops[index].ID, client: ops[index].Client}]; ok {
			ops[index].Changed = changed
		}
	}
}

func (m Manager) applySkillChangedFlags(ops []OperationResult, skillsPrepared *projection.PreparedApply, inspection Inspection) {
	if skillsPrepared == nil {
		return
	}
	type memberClientKey struct {
		id     string
		scope  Scope
		client client.ID
	}
	views := make(map[memberClientKey]MemberClientView)
	for _, mi := range inspection.Resources {
		if mi.Kind != KindSkill {
			continue
		}
		for cid, view := range mi.Clients {
			views[memberClientKey{id: mi.ID, scope: mi.Scope, client: cid}] = view
		}
	}
	for index := range ops {
		op := ops[index]
		if op.Kind != KindSkill {
			continue
		}
		skill, ok := m.skills.Skill(op.ID)
		if !ok {
			continue
		}
		scope := toProjectionScope(op.Scope)
		targetPath, err := m.projection.TargetPathAt(skill, op.Client, scope)
		if err != nil {
			continue
		}
		if op.Enabled {
			mutated := skillsPrepared.MutatesPath(targetPath)
			if !mutated && op.Scope == ScopeGlobal && m.projection.SupportsScope(op.Client, projection.ScopeProject) {
				if projectPath, projErr := m.projection.TargetPathAt(skill, op.Client, projection.ScopeProject); projErr == nil {
					mutated = skillsPrepared.MutatesPath(projectPath)
				}
			}
			ops[index].Changed = mutated
			continue
		}
		view := views[memberClientKey{id: op.ID, scope: op.Scope, client: op.Client}]
		if view.State == StateDisabled && !view.duplicate {
			ops[index].Changed = false
			continue
		}
		ops[index].Changed = skillsPrepared.MutatesPath(targetPath)
	}
}

func computeChanged(steps []txStep) bool {
	for _, step := range steps {
		if step.Changed() {
			return true
		}
	}
	return false
}

func (m Manager) sharedDisableWarnings(target Plugin, ops []OperationResult, existingHookStates hookStateSnapshot) []string {
	type opKey struct {
		kind   ResourceKind
		id     string
		scope  Scope
		client client.ID
	}
	disabling := make(map[opKey]OperationResult)
	clientsAffected := make(map[client.ID]bool)
	for _, op := range ops {
		if !op.Changed {
			continue
		}
		disabling[opKey{kind: op.Kind, id: op.ID, scope: op.Scope, client: op.Client}] = op
		clientsAffected[op.Client] = true
	}
	if len(disabling) == 0 {
		return nil
	}

	siblings := m.loadValidSiblings(target.ID)
	if len(siblings) == 0 {
		return nil
	}

	// Only inspect sibling plugins that actually overlap with at least one
	// member being disabled.
	overlapping := make([]Plugin, 0)
	for _, sibling := range siblings {
		overlaps := false
		for _, member := range sibling.Members {
			for cid := range clientsAffected {
				if _, ok := disabling[opKey{kind: member.Kind, id: member.ID, scope: member.Scope, client: cid}]; ok {
					overlaps = true
					break
				}
			}
			if overlaps {
				break
			}
		}
		if overlaps {
			overlapping = append(overlapping, sibling)
		}
	}
	if len(overlapping) == 0 {
		return nil
	}

	affectedList := make([]client.ID, 0, len(clientsAffected))
	for cid := range clientsAffected {
		affectedList = append(affectedList, cid)
	}
	sort.Slice(affectedList, func(i, j int) bool { return affectedList[i] < affectedList[j] })

	hookStates := existingHookStates
	if anyNeedsHookBundles(overlapping) && m.userHome != "" {
		if loaded, err := m.inspectHookBundlesFor(overlapping, affectedList); err == nil {
			merged := make(hookStateSnapshot, len(existingHookStates)+len(loaded))
			for bundleID, perClient := range existingHookStates {
				merged[bundleID] = perClient
			}
			for bundleID, perClient := range loaded {
				merged[bundleID] = perClient
			}
			hookStates = merged
		}
	}

	var warnings []string
	for _, sibling := range overlapping {
		canInspectSibling := (!sibling.NeedsProjectRoot() || m.projectRoot != "") && (!sibling.NeedsUserHome() || m.userHome != "")
		var siblingInspection Inspection
		var inspected bool
		if canInspectSibling {
			if insp, err := m.inspectWithHookStates(sibling, affectedList, hookStates, nil); err == nil {
				siblingInspection = insp
				inspected = true
			}
		}

		for idx, member := range sibling.Members {
			for _, cid := range affectedList {
				if _, ok := disabling[opKey{kind: member.Kind, id: member.ID, scope: member.Scope, client: cid}]; !ok {
					continue
				}
				if inspected {
					state := siblingInspection.Clients[cid]
					var memberView MemberClientView
					if idx < len(siblingInspection.Resources) {
						memberView = siblingInspection.Resources[idx].Clients[cid]
					}
					switch state {
					case StateEnabled:
						warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects enabled plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
					case StatePartial:
						warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects partially enabled plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
					case StateStale, StateBroken:
						if siblingInspection.Summaries[cid].Enabled > 0 {
							warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects partially enabled plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
						} else {
							warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects %s plugin %s", member.Kind, member.ID, member.Scope, cid, state, sibling.ID))
						}
					case StateConflict:
						switch {
						case siblingInspection.Summaries[cid].Enabled > 0:
							warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects partially enabled plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
						case memberView.duplicate:
							warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects duplicate plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
						case memberView.State == StateStale || memberView.State == StateBroken:
							warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects %s plugin %s", member.Kind, member.ID, member.Scope, cid, memberView.State, sibling.ID))
						}
					default:
						if siblingInspection.Summaries[cid].Enabled > 0 {
							warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s affects partially enabled plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
						}
					}
					continue
				}
				warnings = append(warnings, fmt.Sprintf("disabling %s %s (%s) on %s also referenced by plugin %s", member.Kind, member.ID, member.Scope, cid, sibling.ID))
			}
		}
	}
	sort.Strings(warnings)
	return warnings
}
