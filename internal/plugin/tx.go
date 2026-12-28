package plugin

import (
	"errors"
	"fmt"
	"os"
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
	name          string
	prepared      *userresource.PreparedApply
	verifyTargets func() error
}

func (s userResourceTxStep) Name() string  { return s.name }
func (s userResourceTxStep) Changed() bool { return s.prepared.Changed() }
func (s userResourceTxStep) Verify() error {
	if err := s.prepared.Verify(); err != nil {
		return err
	}
	if s.verifyTargets != nil {
		return s.verifyTargets()
	}
	return nil
}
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
	if len(p.MCP) > 0 && m.mcpCatalogErr != nil {
		missing = append(missing, fmt.Errorf("load MCP catalog: %w", m.mcpCatalogErr))
	}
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
			if m.mcpCatalogErr != nil {
				continue
			}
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

	verifyPreflightInvariants := func(baseline []configChainSnapshot) error {
		if err := m.verifyConfigChainBaseline(baseline); err != nil {
			return err
		}
		var errs []error
		if err := checkCrossStepConfigFileOverlap(mcpPrepared, hooksPrepared); err != nil {
			errs = append(errs, err)
		}
		if err := m.checkCrossStepSlotOverlap(batches, mcpPrepared, hooksPrepared, skillsPrepared); err != nil {
			errs = append(errs, err)
		}
		return errors.Join(errs...)
	}

	configBaseline, baselineErr := m.captureConfigChainBaseline(batches, mcpPrepared, hooksPrepared)
	if err := errors.Join(baselineErr, verifyPreflightInvariants(configBaseline)); err != nil {
		return ApplyResult{}, err
	}

	steps := m.assembleSteps(
		batches,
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

	// Phase 2: Re-verify traversed config symlink hops, SSOT/slot overlap, and
	// every step immediately before the first disk write, then apply in
	// deterministic order and roll back strictly in reverse on any error.
	if err := verifyPreflightInvariants(configBaseline); err != nil {
		return ApplyResult{}, err
	}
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
			applyErr = verifyPreflightInvariants(configBaseline)
		}
		if applyErr == nil {
			applyErr = step.Verify()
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

type slotCategory string

const (
	slotSkill          slotCategory = "skill"
	slotHookExtension  slotCategory = "hook-extension"
	slotHookPluginDir  slotCategory = "hook-plugin-dir"
	slotHookConfigFile slotCategory = "hook-config"
	slotMCPConfigFile  slotCategory = "mcp-config"
	slotConfigDirHop   slotCategory = "config-dir-hop"
	slotUserResource   slotCategory = "user-resource"
)

type txSlotEntry struct {
	canonPath     string
	rawPath       string
	lstatInfo     os.FileInfo
	ancestorInfos []os.FileInfo
	category      slotCategory
	kind          ResourceKind
	id            string
	client        client.ID
}

func (e txSlotEntry) describe() string {
	switch {
	case e.client != "" && e.id != "":
		return fmt.Sprintf("%s %s (%s)", e.kind, e.id, e.client)
	case e.client != "":
		return fmt.Sprintf("%s (%s)", e.kind, e.client)
	case e.id != "":
		return fmt.Sprintf("%s %s", e.kind, e.id)
	default:
		return string(e.kind)
	}
}

func toPluginKind(kind userresource.Kind) ResourceKind {
	switch kind {
	case userresource.KindHook:
		return KindHook
	case userresource.KindCommand:
		return KindCommand
	case userresource.KindAgent:
		return KindAgent
	case userresource.KindOutputStyle:
		return KindOutputStyle
	default:
		return ResourceKind(kind)
	}
}

func (m Manager) collectTransactionSlots(
	batches plannedBatches,
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
	skillsPrepared *projection.PreparedApply,
) ([]txSlotEntry, error) {
	var slots []txSlotEntry
	var resolveErrs []error
	explicitSkillCanons := make(map[string]struct{})

	var canonResourcesRoot string
	var resourcesRootInfo os.FileInfo
	if m.resourcesRoot != "" {
		var err error
		canonResourcesRoot, err = atomicfile.CanonicalPath(m.resourcesRoot)
		if err != nil {
			resolveErrs = append(resolveErrs, fmt.Errorf("resolve SSOT resources root %s: %w", m.resourcesRoot, err))
		}
		info, statErr := os.Stat(m.resourcesRoot)
		if statErr == nil {
			resourcesRootInfo = info
		} else if !errors.Is(statErr, os.ErrNotExist) {
			resolveErrs = append(resolveErrs, fmt.Errorf("stat SSOT resources root %s: %w", m.resourcesRoot, statErr))
		}
	}
	ssotTargets := m.ssotGuardTargets(batches)

	appendSlot := func(rawPath, canonPath string, category slotCategory, kind ResourceKind, id string, cid client.ID) {
		var lstatInfo os.FileInfo
		if info, lstatErr := os.Lstat(rawPath); lstatErr == nil {
			lstatInfo = info
		}
		if category == slotMCPConfigFile || category == slotHookConfigFile {
			for _, existing := range slots {
				if existing.category != category || existing.canonPath != canonPath {
					continue
				}
				if (existing.lstatInfo == nil && lstatInfo == nil) ||
					(existing.lstatInfo != nil && lstatInfo != nil && os.SameFile(existing.lstatInfo, lstatInfo)) {
					return
				}
			}
		}
		if category == slotSkill && !strings.HasPrefix(id, "auto-promoted:") {
			explicitSkillCanons[canonPath] = struct{}{}
		}
		slots = append(slots, txSlotEntry{
			canonPath:     canonPath,
			rawPath:       rawPath,
			lstatInfo:     lstatInfo,
			ancestorInfos: collectSlotAncestors(rawPath, canonPath),
			category:      category,
			kind:          kind,
			id:            id,
			client:        cid,
		})
	}

	addSlot := func(rawPath string, category slotCategory, kind ResourceKind, id string, cid client.ID) {
		canonPath, err := canonicalSlotPath(rawPath)
		if err != nil {
			resolveErrs = append(resolveErrs, fmt.Errorf("resolve %s target path %s: %w", kind, rawPath, err))
			return
		}
		appendSlot(rawPath, canonPath, category, kind, id, cid)
	}

	checkConfigRootSSOT := func(candidate configCandidate, kind ResourceKind) bool {
		insideSSOT, err := candidate.inside(resourcesRootInfo, canonResourcesRoot)
		if err != nil {
			resolveErrs = append(resolveErrs, fmt.Errorf("check %s target path %s against SSOT root %s: %w", kind, candidate.rawPath, m.resourcesRoot, err))
			return true
		}
		if insideSSOT {
			displayRoot := canonResourcesRoot
			if displayRoot == "" {
				displayRoot = m.resourcesRoot
			}
			resolveErrs = append(resolveErrs, fmt.Errorf(
				"cross-resource target slot conflict: %s config target %s resolves inside SSOT root %s",
				kind, candidate.rawPath, displayRoot,
			))
			return true
		}
		return false
	}

	checkConfigTargetSSOT := func(candidate configCandidate, kind ResourceKind) bool {
		for _, ssot := range ssotTargets {
			insideTarget, err := candidate.inside(ssot.info, ssot.canonPath)
			if err != nil {
				resolveErrs = append(resolveErrs, fmt.Errorf("check %s target path %s against SSOT %s: %w", kind, candidate.rawPath, ssot.rawPath, err))
				return true
			}
			if insideTarget {
				resolveErrs = append(resolveErrs, fmt.Errorf(
					"cross-resource target slot conflict: %s config target %s resolves inside SSOT %s",
					kind, candidate.rawPath, ssot.rawPath,
				))
				return true
			}
		}
		return false
	}

	addConfigTargets := func(rawPath string, category slotCategory, kind ResourceKind, cid client.ID, includeAlias bool) {
		if includeAlias {
			addSlot(rawPath, category, kind, "", cid)
		}
		trace, err := atomicfile.ResolveTrace(rawPath)
		if err != nil {
			resolveErrs = append(resolveErrs, fmt.Errorf("resolve %s target path %s: %w", kind, rawPath, err))
			return
		}
		hops := make([]configCandidate, 0, len(trace.Hops))
		seenDirHops := make(map[string]struct{}, len(trace.Hops)+len(trace.TraversedDirs))
		for _, hop := range trace.Hops {
			canonHop, hopErr := canonicalSlotPath(hop)
			if hopErr != nil {
				resolveErrs = append(resolveErrs, fmt.Errorf("canonicalize %s symlink hop %s: %w", kind, hop, hopErr))
				return
			}
			candidate := newConfigCandidate(hop, canonHop)
			if checkConfigRootSSOT(candidate, kind) {
				return
			}
			hops = append(hops, candidate)
		}
		traversed := make([]configCandidate, 0, len(trace.TraversedDirs))
		for _, dir := range trace.TraversedDirs {
			canonDir, dirErr := canonicalSlotPath(dir)
			if dirErr != nil {
				resolveErrs = append(resolveErrs, fmt.Errorf("canonicalize %s traversed directory %s: %w", kind, dir, dirErr))
				return
			}
			candidate := newConfigCandidate(dir, canonDir)
			if checkConfigRootSSOT(candidate, kind) {
				return
			}
			traversed = append(traversed, candidate)
		}
		canonResolved, err := atomicfile.CanonicalPath(trace.Resolved)
		if err != nil {
			resolveErrs = append(resolveErrs, fmt.Errorf("canonicalize %s target path %s: %w", kind, trace.Resolved, err))
			return
		}
		resolved := newConfigCandidate(trace.Resolved, canonResolved)
		if checkConfigRootSSOT(resolved, kind) {
			return
		}
		for _, h := range hops {
			if checkConfigTargetSSOT(h, kind) {
				return
			}
			if statInfo, statErr := os.Stat(h.rawPath); statErr == nil && statInfo.IsDir() {
				// Directory symlink hops (for example macOS /var -> /private/var or
				// a skill-dir symlink inside the workspace) are checked against
				// SSOT roots above and as slotConfigDirHop below so OS parent links
				// like /var are never treated as ancestors of unrelated project slots.
				if _, seen := seenDirHops[h.canonPath]; !seen {
					seenDirHops[h.canonPath] = struct{}{}
					appendSlot(h.rawPath, h.canonPath, slotConfigDirHop, kind, "", cid)
				}
				continue
			}
			appendSlot(h.rawPath, h.canonPath, category, kind, "", cid)
		}
		for _, d := range traversed {
			if _, seen := seenDirHops[d.canonPath]; seen {
				continue
			}
			if checkConfigTargetSSOT(d, kind) {
				return
			}
			seenDirHops[d.canonPath] = struct{}{}
			appendSlot(d.rawPath, d.canonPath, slotConfigDirHop, kind, "", cid)
		}
		if checkConfigTargetSSOT(resolved, kind) {
			return
		}
		appendSlot(trace.Resolved, canonResolved, category, kind, "", cid)
	}

	for _, op := range batches.skillOps {
		for _, skill := range op.Skills {
			targetPath, err := m.projection.TargetPathAt(skill, op.Client, op.Scope)
			if err != nil {
				resolveErrs = append(resolveErrs, fmt.Errorf("resolve skill %s target path on %s: %w", skill.ID, op.Client, err))
				continue
			}
			addSlot(targetPath, slotSkill, KindSkill, skill.ID, op.Client)
		}
	}

	if skillsPrepared != nil {
		for _, slotPath := range skillsPrepared.ChangedSlots() {
			canonSlot, err := canonicalSlotPath(slotPath)
			if err == nil {
				if _, seen := explicitSkillCanons[canonSlot]; seen {
					continue
				}
			}
			addSlot(slotPath, slotSkill, KindSkill, "auto-promoted:"+filepath.Base(slotPath), "")
		}
	}

	configSpecs, specErrs := m.configTargetSpecs(batches, mcpPrepared, hooksPrepared)
	resolveErrs = append(resolveErrs, specErrs...)
	for _, spec := range configSpecs {
		addConfigTargets(spec.rawPath, spec.category, spec.kind, spec.client, spec.includeAlias)
	}

	for _, op := range batches.hookBundleOps {
		targetRoot, adapter, err := m.clients.UserHooks(m.userHome, op.Client)
		if err != nil {
			resolveErrs = append(resolveErrs, fmt.Errorf("resolve hook bundle %s target on %s: %w", op.Bundle, op.Client, err))
			continue
		}
		switch adapter {
		case client.UserHooksPiExtension:
			addSlot(filepath.Join(targetRoot, "skills-switch-"+op.Bundle+".ts"), slotHookExtension, KindHookBundle, op.Bundle, op.Client)
		case client.UserHooksAgyPluginDir:
			addSlot(filepath.Join(targetRoot, "skills-switch-"+op.Bundle), slotHookPluginDir, KindHookBundle, op.Bundle, op.Client)
		}
	}

	allUserResourceBatches := [][]userresource.Operation{
		batches.projectHookOps,
		batches.commandOps,
		batches.agentOps,
		batches.outputStyleOps,
	}
	for _, ops := range allUserResourceBatches {
		for _, op := range ops {
			targetPath, err := m.userResourceMgr.TargetPathAt(op.Resource, op.Client, op.Scope)
			if err != nil {
				resolveErrs = append(resolveErrs, fmt.Errorf("resolve %s %s target path on %s: %w", op.Resource.Kind, op.Resource.ID, op.Client, err))
				continue
			}
			addSlot(targetPath, slotUserResource, toPluginKind(op.Resource.Kind), op.Resource.ID, op.Client)
		}
	}

	if err := errors.Join(resolveErrs...); err != nil {
		return nil, err
	}
	return slots, nil
}

func collectSlotAncestors(rawPath, canonPath string) []os.FileInfo {
	var infos []os.FileInfo
	addInfo := func(path string) {
		info, err := os.Lstat(path)
		if err != nil {
			return
		}
		for _, existing := range infos {
			if os.SameFile(existing, info) {
				return
			}
		}
		infos = append(infos, info)
	}
	walkCleanAncestors := func(parent string) {
		for cur := filepath.Clean(parent); cur != ""; {
			addInfo(cur)
			next := filepath.Dir(cur)
			if next == cur {
				break
			}
			cur = next
		}
	}
	walkRawPrefixes := func(rawParent string) {
		vol := filepath.VolumeName(rawParent)
		rest := rawParent[len(vol):]
		var prefix string
		idx := 0
		if vol != "" {
			prefix = vol
			if idx < len(rest) && os.IsPathSeparator(rest[idx]) {
				prefix += string(rest[idx])
				idx++
			}
		} else if len(rest) > 0 && os.IsPathSeparator(rest[0]) {
			prefix = string(rest[0])
			idx++
		}
		if prefix != "" {
			addInfo(prefix)
		}
		for idx < len(rest) {
			for idx < len(rest) && os.IsPathSeparator(rest[idx]) {
				idx++
			}
			start := idx
			for idx < len(rest) && !os.IsPathSeparator(rest[idx]) {
				idx++
			}
			if idx == start {
				break
			}
			seg := rest[start:idx]
			if prefix == "" {
				prefix = seg
			} else if os.IsPathSeparator(prefix[len(prefix)-1]) {
				prefix += seg
			} else {
				prefix += string(filepath.Separator) + seg
			}
			if seg != "." {
				addInfo(prefix)
			}
		}
	}

	if rawParent, _, ok := splitRawParentAndBase(rawPath); ok {
		walkRawPrefixes(rawParent)
		walkCleanAncestors(rawParent)
	}
	if canonParent, _, ok := splitRawParentAndBase(canonPath); ok {
		walkCleanAncestors(canonParent)
	}
	return infos
}

func (m Manager) checkCrossStepSlotOverlap(
	batches plannedBatches,
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
	skillsPrepared *projection.PreparedApply,
) error {
	slots, err := m.collectTransactionSlots(batches, mcpPrepared, hooksPrepared, skillsPrepared)
	if err != nil {
		return err
	}
	return checkSlotListOverlap(slots)
}

func checkSlotListOverlap(slots []txSlotEntry) error {
	sort.Slice(slots, func(i, j int) bool {
		if slots[i].canonPath != slots[j].canonPath {
			return slots[i].canonPath < slots[j].canonPath
		}
		if slots[i].category != slots[j].category {
			return slots[i].category < slots[j].category
		}
		if slots[i].kind != slots[j].kind {
			return slots[i].kind < slots[j].kind
		}
		if slots[i].id != slots[j].id {
			return slots[i].id < slots[j].id
		}
		return slots[i].client < slots[j].client
	})

	var conflicts []error
	for i := 0; i < len(slots); i++ {
		a := slots[i]
		for j := i + 1; j < len(slots); j++ {
			b := slots[j]
			sameSlot := a.canonPath == b.canonPath ||
				(a.lstatInfo != nil && b.lstatInfo != nil && os.SameFile(a.lstatInfo, b.lstatInfo))
			if sameSlot {
				if slotsCoalesce(a, b) {
					continue
				}
				conflicts = append(conflicts, fmt.Errorf(
					"cross-resource target slot conflict: %s is targeted by both %s and %s",
					a.canonPath, a.describe(), b.describe(),
				))
				continue
			}
			if isStrictAncestorSlot(a, b) {
				conflicts = append(conflicts, fmt.Errorf(
					"cross-resource target slot conflict: %s (%s) is an ancestor of %s (%s)",
					a.canonPath, a.describe(), b.canonPath, b.describe(),
				))
				continue
			}
			if isStrictAncestorSlot(b, a) {
				conflicts = append(conflicts, fmt.Errorf(
					"cross-resource target slot conflict: %s (%s) is an ancestor of %s (%s)",
					b.canonPath, b.describe(), a.canonPath, a.describe(),
				))
			}
		}
	}
	return errors.Join(conflicts...)
}

func isStrictAncestorSlot(ancestor, descendant txSlotEntry) bool {
	if ancestor.category == slotConfigDirHop {
		return false
	}
	if isStrictAncestorPath(ancestor.canonPath, descendant.canonPath) {
		return true
	}
	if ancestor.lstatInfo == nil {
		return false
	}
	for _, ancInfo := range descendant.ancestorInfos {
		if os.SameFile(ancestor.lstatInfo, ancInfo) {
			return true
		}
	}
	return false
}

func slotsCoalesce(a, b txSlotEntry) bool {
	if isConfigSlotCategory(a.category) && isConfigSlotCategory(b.category) {
		return true
	}
	// Multiple clients sharing a directory for the exact same resource are
	// coalesced by the underlying projection subsystem.
	return a.category == b.category && a.kind == b.kind && a.id != "" && a.id == b.id
}

func isConfigSlotCategory(category slotCategory) bool {
	return category == slotMCPConfigFile || category == slotHookConfigFile || category == slotConfigDirHop
}

func isStrictAncestorPath(ancestor, descendant string) bool {
	if ancestor == "" || descendant == "" || ancestor == descendant {
		return false
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(ancestor, sep) {
		return strings.HasPrefix(descendant, ancestor)
	}
	return strings.HasPrefix(descendant, ancestor+sep)
}

func isSameOrAncestorPath(root, path string) bool {
	return path == root || isStrictAncestorPath(root, path)
}

// configCandidate is a path that a config write goes through or ends at,
// with the identity of every folder on its way up. One preflight compares it
// with each SSOT path there is, hundreds in a real catalog, so its folders
// are looked up once per preflight and not once per comparison. It must not
// outlive that preflight: the next one has to see the disk anew.
type configCandidate struct {
	rawPath   string
	canonPath string
	// chain is the path itself and its parents, nearest first, as far as
	// they exist. chainErr is what stopped the walk before the top.
	chain    []os.FileInfo
	chainErr error
}

func newConfigCandidate(rawPath, canonPath string) configCandidate {
	candidate := configCandidate{rawPath: rawPath, canonPath: canonPath}
	cur, err := filepath.Abs(rawPath)
	if err != nil {
		candidate.chainErr = err
		return candidate
	}
	for {
		info, err := os.Stat(cur)
		if err == nil {
			candidate.chain = append(candidate.chain, info)
		} else if !errors.Is(err, os.ErrNotExist) {
			candidate.chainErr = err
			return candidate
		}
		next := filepath.Dir(cur)
		if next == cur {
			return candidate
		}
		cur = next
	}
}

// inside reports whether the candidate is an SSOT path or lies below it, by
// the identity of the folders above it (rootInfo, nil when the SSOT path does
// not exist) or by canonical path.
func (c configCandidate) inside(rootInfo os.FileInfo, canonRoot string) (bool, error) {
	if rootInfo != nil {
		for _, info := range c.chain {
			if os.SameFile(rootInfo, info) {
				return true, nil
			}
		}
		if c.chainErr != nil {
			return false, c.chainErr
		}
	}
	return canonRoot != "" && isSameOrAncestorPath(canonRoot, c.canonPath), nil
}

// canonicalSlotPath canonicalizes a projection slot by resolving only its parent
// directory (and folding the leaf name's case only when that parent is
// case-insensitive), so existing leaf symlinks are never dereferenced into
// shared SSOT targets during disable or collision checks.
func canonicalSlotPath(rawPath string) (string, error) {
	if rawPath == "" {
		return "", errors.New("path must not be empty")
	}
	parent, base, ok := splitRawParentAndBase(rawPath)
	if !ok {
		return atomicfile.CanonicalPath(rawPath)
	}
	canonParent, err := atomicfile.CanonicalPath(parent)
	if err != nil {
		return "", err
	}
	caseInsensitive, err := probeDirCaseInsensitive(canonParent)
	if err != nil {
		return "", err
	}
	if caseInsensitive {
		base = strings.ToLower(base)
	}
	return filepath.Join(canonParent, base), nil
}

func splitRawParentAndBase(rawPath string) (string, string, bool) {
	vol := filepath.VolumeName(rawPath)
	rest := rawPath[len(vol):]
	if rest == "" || os.IsPathSeparator(rest[len(rest)-1]) {
		return "", "", false
	}
	lastSep := -1
	for i := len(rest) - 1; i >= 0; i-- {
		if os.IsPathSeparator(rest[i]) {
			lastSep = i
			break
		}
	}
	var parent, base string
	switch {
	case lastSep < 0:
		if vol == "" {
			parent = "."
		} else {
			parent = vol + "."
		}
		base = rest
	case lastSep == 0:
		parent = rawPath[:len(vol)+1]
		base = rest[1:]
	default:
		parent = rawPath[:len(vol)+lastSep]
		base = rest[lastSep+1:]
	}
	if base == "" || base == "." || base == ".." {
		return "", "", false
	}
	return parent, base, true
}

func probeDirCaseInsensitive(canonDir string) (bool, error) {
	for idx := range 16 {
		probe := fmt.Sprintf(".skills-switch-case-probe-%d-A", idx)
		candidate := filepath.Join(canonDir, probe)
		if _, err := os.Lstat(candidate); err == nil {
			continue
		} else if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
		canonProbe, err := atomicfile.CanonicalPath(candidate)
		if err != nil {
			return false, err
		}
		return filepath.Base(canonProbe) != probe, nil
	}
	return false, fmt.Errorf("exhausted case-sensitivity probes under %s", canonDir)
}

type ssotGuardTarget struct {
	rawPath   string
	canonPath string
	info      os.FileInfo
}

func (m Manager) ssotGuardTargets(batches plannedBatches) []ssotGuardTarget {
	seen := make(map[string]struct{})
	var targets []ssotGuardTarget
	addRawTarget := func(path string) {
		if path == "" {
			return
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			return
		}
		seen[clean] = struct{}{}
		var canon string
		if c, err := atomicfile.CanonicalPath(path); err == nil {
			canon = c
		} else if c, err := canonicalSlotPath(path); err == nil {
			canon = c
		}
		var info os.FileInfo
		if st, err := os.Lstat(path); err == nil {
			info = st
		}
		targets = append(targets, ssotGuardTarget{
			rawPath:   path,
			canonPath: canon,
			info:      info,
		})
	}
	addTargetChain := func(path string) {
		if path == "" {
			return
		}
		addRawTarget(path)
		if resolved, err := atomicfile.EvalPath(path); err == nil {
			addRawTarget(resolved)
		}
		// Follow leaf/intermediate symlink hops starting at path itself so
		// externally symlinked SSOT files/roots are protected without adding
		// unrelated OS parent directory symlinks such as /var -> /private/var.
		cur := filepath.Clean(path)
		for range 64 {
			info, err := os.Lstat(cur)
			if err != nil || info.Mode()&os.ModeSymlink == 0 {
				break
			}
			linkTarget, err := os.Readlink(cur)
			if err != nil || linkTarget == "" {
				break
			}
			var next string
			if filepath.IsAbs(linkTarget) || (os.PathSeparator == '\\' && len(linkTarget) > 0 && os.IsPathSeparator(linkTarget[0])) {
				next = filepath.Clean(linkTarget)
			} else {
				parentDir := filepath.Dir(cur)
				if evalParent, evalErr := atomicfile.EvalPath(parentDir); evalErr == nil {
					parentDir = evalParent
				}
				next = filepath.Clean(filepath.Join(parentDir, linkTarget))
			}
			addRawTarget(next)
			cur = next
		}
	}

	addTargetChain(m.resourcesRoot)
	addTargetChain(m.pluginsRoot)
	addTargetChain(m.mcp.Path)
	if m.resourcesRoot != "" {
		addTargetChain(filepath.Join(m.resourcesRoot, "mcp", "mcp.json"))
		addTargetChain(hooks.BundlesRoot(m.resourcesRoot))
		addTargetChain(hooks.PolicyPath(m.resourcesRoot))
		addTargetChain(filepath.Join(m.resourcesRoot, "skills"))
		for _, desc := range userresource.Descriptors() {
			addTargetChain(filepath.Join(m.resourcesRoot, desc.Directory))
		}
	}
	for _, bundle := range m.hookBundlesList {
		addTargetChain(bundle.Dir)
		if bundle.Dir != "" {
			addTargetChain(filepath.Join(bundle.Dir, hooks.BundleFile))
		}
		for _, fragPath := range bundle.Fragments {
			addTargetChain(fragPath)
		}
		for _, handler := range bundle.Handlers {
			if len(handler.Argv) == 0 || handler.Argv[0] == "" {
				continue
			}
			exe := handler.Argv[0]
			if filepath.IsAbs(exe) {
				addTargetChain(exe)
			} else if bundle.Dir != "" && strings.ContainsAny(exe, `/\`) {
				addTargetChain(filepath.Join(bundle.Dir, exe))
			}
		}
	}
	for _, source := range m.skills.Sources {
		addTargetChain(source.Path)
		for _, skill := range source.Skills {
			addTargetChain(skill.Path)
		}
	}
	for _, cat := range m.userResources {
		addTargetChain(cat.Root)
		for _, res := range cat.Resources {
			addTargetChain(res.SourcePath)
		}
	}
	for _, ops := range [][]userresource.Operation{
		batches.projectHookOps,
		batches.commandOps,
		batches.agentOps,
		batches.outputStyleOps,
	} {
		for _, op := range ops {
			addTargetChain(op.Resource.SourcePath)
		}
	}
	return targets
}

func (m Manager) canonicalSSOTRoots() []string {
	seen := make(map[string]struct{})
	var roots []string
	addRoot := func(path string) {
		if path == "" {
			return
		}
		canon, err := atomicfile.CanonicalPath(path)
		if err != nil {
			return
		}
		if _, exists := seen[canon]; exists {
			return
		}
		seen[canon] = struct{}{}
		roots = append(roots, canon)
	}

	addRoot(m.resourcesRoot)
	addRoot(m.pluginsRoot)
	addRoot(m.mcp.Path)
	if m.resourcesRoot != "" {
		addRoot(filepath.Join(m.resourcesRoot, "skills"))
		addRoot(hooks.BundlesRoot(m.resourcesRoot))
		addRoot(filepath.Join(m.resourcesRoot, "mcp"))
		for _, desc := range userresource.Descriptors() {
			addRoot(filepath.Join(m.resourcesRoot, desc.Directory))
		}
	}
	for _, source := range m.skills.Sources {
		addRoot(source.Path)
		for _, skill := range source.Skills {
			addRoot(skill.Path)
		}
	}
	for _, cat := range m.userResources {
		addRoot(cat.Root)
	}
	return roots
}

type configTargetSpec struct {
	rawPath      string
	category     slotCategory
	kind         ResourceKind
	client       client.ID
	includeAlias bool
}

func (m Manager) configTargetSpecs(
	batches plannedBatches,
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
) ([]configTargetSpec, []error) {
	var specs []configTargetSpec
	var errs []error

	for _, op := range batches.hookBundleOps {
		targetRoot, adapter, err := m.clients.UserHooks(m.userHome, op.Client)
		if err != nil {
			continue
		}
		if adapter == client.UserHooksClaudeJSON || adapter == client.UserHooksCodexJSON {
			specs = append(specs, configTargetSpec{
				rawPath:      targetRoot,
				category:     slotHookConfigFile,
				kind:         KindHookBundle,
				client:       op.Client,
				includeAlias: true,
			})
		}
	}
	if hooksPrepared != nil {
		for _, path := range hooksPrepared.TargetFiles() {
			specs = append(specs, configTargetSpec{
				rawPath:  path,
				category: slotHookConfigFile,
				kind:     KindHookBundle,
			})
		}
	}

	for _, op := range batches.mcpOps {
		reqPath, _, err := m.mcpManager.TargetFile(op.Client, op.Scope)
		if err != nil {
			errs = append(errs, fmt.Errorf("resolve mcp target path on %s (%s): %w", op.Client, op.Scope, err))
			continue
		}
		specs = append(specs, configTargetSpec{
			rawPath:      reqPath,
			category:     slotMCPConfigFile,
			kind:         KindMCP,
			client:       op.Client,
			includeAlias: true,
		})
		if op.Enabled && op.Scope == mcp.ScopeGlobal && m.mcpManager.SupportsScope(op.Client, mcp.ScopeProject) {
			if projPath, _, projErr := m.mcpManager.TargetFile(op.Client, mcp.ScopeProject); projErr == nil {
				specs = append(specs, configTargetSpec{
					rawPath:      projPath,
					category:     slotMCPConfigFile,
					kind:         KindMCP,
					client:       op.Client,
					includeAlias: true,
				})
			}
		}
	}
	if mcpPrepared != nil {
		for _, path := range mcpPrepared.TargetPaths() {
			specs = append(specs, configTargetSpec{
				rawPath:  path,
				category: slotMCPConfigFile,
				kind:     KindMCP,
			})
		}
		for _, path := range mcpPrepared.ReadOnlyTargetPaths() {
			specs = append(specs, configTargetSpec{
				rawPath:  path,
				category: slotMCPConfigFile,
				kind:     KindMCP,
			})
		}
	}
	return specs, errs
}

type configChainSnapshot struct {
	rawPath       string
	canonResolved string
	hops          []string
	hopTargets    []string
}

func (m Manager) captureConfigChainBaseline(
	batches plannedBatches,
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
) ([]configChainSnapshot, error) {
	specs, specErrs := m.configTargetSpecs(batches, mcpPrepared, hooksPrepared)
	if err := errors.Join(specErrs...); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(specs))
	snapshots := make([]configChainSnapshot, 0, len(specs))
	var errs []error
	for _, spec := range specs {
		clean := filepath.Clean(spec.rawPath)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		snap, err := snapshotConfigChain(spec.rawPath)
		if err != nil {
			errs = append(errs, fmt.Errorf("resolve %s target path %s: %w", spec.kind, spec.rawPath, err))
			continue
		}
		snapshots = append(snapshots, snap)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return snapshots, nil
}

func snapshotConfigChain(rawPath string) (configChainSnapshot, error) {
	trace, err := atomicfile.ResolveTrace(rawPath)
	if err != nil {
		return configChainSnapshot{}, err
	}
	canonResolved, err := atomicfile.CanonicalPath(trace.Resolved)
	if err != nil {
		return configChainSnapshot{}, err
	}
	hopTargets := make([]string, len(trace.Hops))
	for i, hop := range trace.Hops {
		target, readErr := os.Readlink(hop)
		if readErr != nil {
			return configChainSnapshot{}, fmt.Errorf("read symlink %s: %w", hop, readErr)
		}
		hopTargets[i] = target
	}
	return configChainSnapshot{
		rawPath:       rawPath,
		canonResolved: canonResolved,
		hops:          trace.Hops,
		hopTargets:    hopTargets,
	}, nil
}

func (m Manager) verifyConfigChainBaseline(baseline []configChainSnapshot) error {
	for _, expected := range baseline {
		current, err := snapshotConfigChain(expected.rawPath)
		if err != nil {
			return fmt.Errorf("config symlink chain changed during transaction for %s: %w", expected.rawPath, err)
		}
		if current.canonResolved != expected.canonResolved {
			return fmt.Errorf("config target %s drifted after preflight: was %s, now %s", expected.rawPath, expected.canonResolved, current.canonResolved)
		}
		if len(current.hops) != len(expected.hops) {
			return fmt.Errorf("config symlink hops drifted after preflight for %s: was %v, now %v", expected.rawPath, expected.hops, current.hops)
		}
		for i := range expected.hops {
			if current.hops[i] != expected.hops[i] {
				return fmt.Errorf("config symlink hops drifted after preflight for %s: was %v, now %v", expected.rawPath, expected.hops, current.hops)
			}
			if current.hopTargets[i] != expected.hopTargets[i] {
				return fmt.Errorf("config symlink target drifted after preflight at %s (for %s): was %q, now %q", expected.hops[i], expected.rawPath, expected.hopTargets[i], current.hopTargets[i])
			}
		}
	}
	return nil
}

type protectedSlotSet struct {
	paths    map[string]struct{}
	rawPaths []string
}

func (m Manager) plannedSkillAndHookSlots(
	batches plannedBatches,
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
	skillsPrepared *projection.PreparedApply,
) protectedSlotSet {
	slots := protectedSlotSet{
		paths: make(map[string]struct{}),
	}
	seenRaw := make(map[string]struct{})
	addPath := func(path string) {
		if path == "" {
			return
		}
		clean := filepath.Clean(path)
		slots.paths[clean] = struct{}{}
		if slotCanon, err := canonicalSlotPath(path); err == nil {
			slots.paths[slotCanon] = struct{}{}
		}
		if canon, err := atomicfile.CanonicalPath(path); err == nil {
			slots.paths[canon] = struct{}{}
		}
		if _, seen := seenRaw[clean]; !seen {
			seenRaw[clean] = struct{}{}
			slots.rawPaths = append(slots.rawPaths, path)
		}
	}
	addConfigSlotPaths := func(rawPath string) {
		addPath(rawPath)
		trace, resErr := atomicfile.ResolveTrace(rawPath)
		if resErr != nil {
			return
		}
		for _, hop := range trace.Hops {
			if statInfo, statErr := os.Stat(hop); statErr == nil && statInfo.IsDir() {
				// Exclude slotConfigDirHop directory hops (e.g. ~/.claude -> ~/dotfiles/claude)
				// so pre-existing client root symlinks can host sibling user resources.
				continue
			}
			addPath(hop)
		}
		addPath(trace.Resolved)
	}
	for _, op := range batches.skillOps {
		for _, skill := range op.Skills {
			if targetPath, err := m.projection.TargetPathAt(skill, op.Client, op.Scope); err == nil {
				addPath(targetPath)
			}
		}
	}
	if skillsPrepared != nil {
		for _, slotPath := range skillsPrepared.ChangedSlots() {
			addPath(slotPath)
		}
	}
	for _, op := range batches.hookBundleOps {
		targetRoot, adapter, err := m.clients.UserHooks(m.userHome, op.Client)
		if err != nil {
			continue
		}
		switch adapter {
		case client.UserHooksPiExtension:
			addPath(filepath.Join(targetRoot, "skills-switch-"+op.Bundle+".ts"))
		case client.UserHooksAgyPluginDir:
			addPath(filepath.Join(targetRoot, "skills-switch-"+op.Bundle))
		}
	}
	configSpecs, _ := m.configTargetSpecs(batches, mcpPrepared, hooksPrepared)
	for _, spec := range configSpecs {
		addConfigSlotPaths(spec.rawPath)
	}
	return slots
}

type userResourceTargetCheck struct {
	targetPath string
	baseRoot   string
}

func (m Manager) newUserResourceAncestorVerifier(ops []userresource.Operation, ssotRoots []string, protectedSlots protectedSlotSet) func() error {
	if len(ops) == 0 {
		return nil
	}
	targets := make([]userResourceTargetCheck, 0, len(ops))
	initialSymlinks := make(map[string]struct{})
	for _, op := range ops {
		targetPath, err := m.userResourceMgr.TargetPathAt(op.Resource, op.Client, op.Scope)
		if err != nil {
			continue
		}
		baseRoot := m.projectRoot
		if op.Scope == userresource.ScopeGlobal {
			baseRoot = m.userHome
		}
		targets = append(targets, userResourceTargetCheck{targetPath: targetPath, baseRoot: baseRoot})
		cleanBase := filepath.Clean(baseRoot)
		for cur := filepath.Dir(filepath.Clean(targetPath)); cur != "" && cur != cleanBase && isStrictAncestorPath(cleanBase, cur); cur = filepath.Dir(cur) {
			info, lstatErr := os.Lstat(cur)
			if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
				initialSymlinks[cur] = struct{}{}
			}
		}
	}
	return func() error {
		slotInfos := make([]os.FileInfo, 0, len(protectedSlots.rawPaths))
		for _, slotPath := range protectedSlots.rawPaths {
			if info, err := os.Lstat(slotPath); err == nil {
				slotInfos = append(slotInfos, info)
			}
		}
		matchProtected := func(cur string, info os.FileInfo) (string, bool) {
			if _, protected := protectedSlots.paths[cur]; protected {
				return cur, true
			}
			if slotCanon, err := canonicalSlotPath(cur); err == nil {
				if _, protected := protectedSlots.paths[slotCanon]; protected {
					return slotCanon, true
				}
			}
			if canonCur, err := atomicfile.CanonicalPath(cur); err == nil {
				if _, protected := protectedSlots.paths[canonCur]; protected {
					return canonCur, true
				}
			}
			for _, slotInfo := range slotInfos {
				if os.SameFile(info, slotInfo) {
					return cur, true
				}
			}
			return "", false
		}

		for _, target := range targets {
			cleanBase := filepath.Clean(target.baseRoot)
			for cur := filepath.Dir(filepath.Clean(target.targetPath)); cur != "" && cur != cleanBase && isStrictAncestorPath(cleanBase, cur); cur = filepath.Dir(cur) {
				info, err := os.Lstat(cur)
				if errors.Is(err, os.ErrNotExist) {
					continue
				}
				if err != nil {
					return fmt.Errorf("inspect ancestor directory %s for %s: %w", cur, target.targetPath, err)
				}
				isSymlink := info.Mode()&os.ModeSymlink != 0
				if matched, protected := matchProtected(cur, info); protected {
					if isSymlink {
						if matched != cur {
							return fmt.Errorf("refusing to traverse managed symlink ancestor %s (%s) for target %s", cur, matched, target.targetPath)
						}
						return fmt.Errorf("refusing to traverse managed symlink ancestor %s for target %s", cur, target.targetPath)
					}
					return fmt.Errorf("refusing to traverse managed slot ancestor %s for target %s", cur, target.targetPath)
				}
				if !isSymlink {
					continue
				}
				canonCur, canonErr := atomicfile.CanonicalPath(cur)
				if canonErr != nil {
					return fmt.Errorf("resolve symlink ancestor %s for %s: %w", cur, target.targetPath, canonErr)
				}
				for _, root := range ssotRoots {
					if isSameOrAncestorPath(root, canonCur) {
						return fmt.Errorf("refusing to traverse symlink ancestor %s pointing into SSOT %s for target %s", cur, canonCur, target.targetPath)
					}
				}
				if _, preExisting := initialSymlinks[cur]; !preExisting {
					return fmt.Errorf("ancestor directory %s became a symlink (%s) after preflight for target %s", cur, canonCur, target.targetPath)
				}
			}
		}
		return nil
	}
}

func (m Manager) assembleSteps(
	batches plannedBatches,
	mcpPrepared *mcp.PreparedApply,
	hooksPrepared *hooks.PreparedApply,
	skillsPrepared *projection.PreparedApply,
	projectHooksPrepared *userresource.PreparedApply,
	commandsPrepared *userresource.PreparedApply,
	agentsPrepared *userresource.PreparedApply,
	outputStylesPrepared *userresource.PreparedApply,
) []txStep {
	ssotRoots := m.canonicalSSOTRoots()
	protectedSlots := m.plannedSkillAndHookSlots(batches, mcpPrepared, hooksPrepared, skillsPrepared)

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
		steps = append(steps, userResourceTxStep{
			name:          "project-hooks",
			prepared:      projectHooksPrepared,
			verifyTargets: m.newUserResourceAncestorVerifier(batches.projectHookOps, ssotRoots, protectedSlots),
		})
	}
	if commandsPrepared != nil {
		steps = append(steps, userResourceTxStep{
			name:          "commands",
			prepared:      commandsPrepared,
			verifyTargets: m.newUserResourceAncestorVerifier(batches.commandOps, ssotRoots, protectedSlots),
		})
	}
	if agentsPrepared != nil {
		steps = append(steps, userResourceTxStep{
			name:          "agents",
			prepared:      agentsPrepared,
			verifyTargets: m.newUserResourceAncestorVerifier(batches.agentOps, ssotRoots, protectedSlots),
		})
	}
	if outputStylesPrepared != nil {
		steps = append(steps, userResourceTxStep{
			name:          "output-styles",
			prepared:      outputStylesPrepared,
			verifyTargets: m.newUserResourceAncestorVerifier(batches.outputStyleOps, ssotRoots, protectedSlots),
		})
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
