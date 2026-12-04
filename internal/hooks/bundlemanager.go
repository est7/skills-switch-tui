package hooks

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
)

// BundleState is a bundle's projection state on one client (spec §8).
type BundleState string

const (
	// BundleDisabled: no row of the client's native config runs the bundle.
	BundleDisabled BundleState = "disabled"
	// BundleEnabled: every handler occurrence of the bundle's fragment has
	// exactly its projected group, and the bundle has no other row.
	BundleEnabled BundleState = "enabled"
	// BundleConflict: rows run the bundle but are not exactly its
	// projection; neither enable nor disable touches them.
	BundleConflict BundleState = "conflict"
	// BundleIncompatible: the bundle declares no fragment for the client's
	// hook adapter, and nothing on disk projects it there.
	BundleIncompatible BundleState = "incompatible"
)

// BundleOperation enables or disables one bundle on one client.
type BundleOperation struct {
	Bundle  string
	Client  client.ID
	Enabled bool
}

// OperationResult is what one operation did.
type OperationResult struct {
	Bundle  string    `json:"bundle"`
	Client  client.ID `json:"client"`
	Enabled bool      `json:"enabled"`
	Changed bool      `json:"changed"`
}

// IndexShift is a Codex matcher group whose index a removal moved. Codex
// keys approvals by group index, so the hook at the new index needs review
// again (spec §5); skills-switch never rewrites config.toml for it.
type IndexShift struct {
	Path  string `json:"path"`
	Event string `json:"event"`
	From  int    `json:"from"`
	To    int    `json:"to"`
}

// String names the shift by its [hooks.state] key prefixes:
// <path>:<event_snake>:<from> -> <to>.
func (s IndexShift) String() string {
	return fmt.Sprintf("%s:%s:%d -> %d", s.Path, snakeCase(s.Event), s.From, s.To)
}

// ApplyResult is what Apply did: each operation, whether any target
// changed, the Codex group indices the writes shifted, and any non-fatal
// post-commit cleanup warnings (such as an undeletable backup directory
// retained after all native targets committed).
type ApplyResult struct {
	Changed    bool              `json:"changed"`
	Operations []OperationResult `json:"operations"`
	Shifts     []IndexShift      `json:"shifts"`
	Warnings   []string          `json:"warnings,omitempty"`
}

// Conflict is one row, or one missing row, that keeps a bundle from being
// exactly projected on a client. Position is nil for a missing row.
type Conflict struct {
	Client   client.ID `json:"client"`
	Bundle   string    `json:"bundle"`
	Path     string    `json:"path"`
	Event    string    `json:"event,omitempty"`
	Position *Position `json:"position,omitempty"`
	Reason   string    `json:"reason"`
}

// ConflictError refuses an Apply that would touch a conflicting bundle.
type ConflictError struct {
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	parts := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		where := conflict.Path
		if conflict.Event != "" {
			where += " " + conflict.Event
		}
		if conflict.Position != nil {
			where += fmt.Sprintf("[%d].hooks[%d]", conflict.Position.Group, conflict.Position.Handler)
		}
		parts = append(parts, fmt.Sprintf("%s on %s: %s: %s", conflict.Bundle, conflict.Client, where, conflict.Reason))
	}
	return "hook bundle conflicts: " + strings.Join(parts, "; ")
}

// projectionRequest is one bundle on one client, projected with program.
type projectionRequest struct {
	bundle   Bundle
	clientID client.ID
	program  string
}

// projectionTarget is one native target a client's user hooks live in. An
// Apply inspects and changes it in memory, then renders, verifies, writes,
// and on failure rolls back every target together. Each adapter supplies
// its own kind of target through targetOpeners.
type projectionTarget interface {
	// key identifies the target's real location, so clients that share it
	// share one plan.
	key() string
	adapter() client.UserHooksAdapter
	// isConfigFile reports whether this target edits a single native config
	// file (Claude/Codex JSON) rather than a directory (Agy plugins, Pi links).
	isConfigFile() bool
	// inspect reports the bundle's state in the target as planned so far,
	// with the conflicts when it is BundleConflict.
	inspect(request projectionRequest) (BundleState, []Conflict, error)
	// enable projects a disabled bundle; disable removes an enabled one.
	enable(request projectionRequest) error
	disable(request projectionRequest) error
	// render computes the planned content and reports whether it differs.
	render() (bool, error)
	// verify fails when the target changed since it was opened.
	verify() error
	commit(write writeFunc) error
	rollback() error
	// cleanup releases any retained backup state after every target in the
	// transaction committed cleanly, returning warnings for any retained
	// backup that could not be removed.
	cleanup(remove func(string) error) []string
	// shifts lists the Codex group indices the planned change moves.
	shifts() []IndexShift
}

type writeFunc func(string, []byte, os.FileMode) error

// targetOpeners opens each adapter's target at the registry path.
var targetOpeners = map[client.UserHooksAdapter]func(path string, adapter client.UserHooksAdapter) (projectionTarget, error){
	client.UserHooksClaudeJSON:   openJSONHooksTarget,
	client.UserHooksCodexJSON:    openJSONHooksTarget,
	client.UserHooksAgyPluginDir: openAgyPluginTarget,
	client.UserHooksPiExtension:  openPiExtensionTarget,
}

// BundleManager enables and disables hook bundles in clients' user-global
// native hook config, dispatching on each client's registry adapter.
type BundleManager struct {
	userHome      string
	resourcesRoot string
	clients       client.Registry
	program       string
	beforeWrite   func(string)
	beforeCommit  func(string) error
	writeFile     writeFunc
	removeBackup  func(string) error
}

// NewBundleManager returns a manager that writes program, the absolute
// skills-switch RunnerProgram resolves, into every runner command.
func NewBundleManager(userHome, resourcesRoot string, clients client.Registry, program string) (BundleManager, error) {
	if err := CheckRunnerProgram(program); err != nil {
		return BundleManager{}, err
	}
	return BundleManager{userHome: userHome, resourcesRoot: resourcesRoot, clients: clients, program: program, writeFile: atomicfile.Write}, nil
}

// State reports bundle's projection state on clientID.
func (m BundleManager) State(bundleID string, clientID client.ID) (BundleState, error) {
	bundle, err := LoadBundle(m.resourcesRoot, bundleID)
	if err != nil {
		return "", err
	}
	target, err := m.open(clientID)
	if err != nil {
		return "", err
	}
	state, _, err := target.inspect(projectionRequest{bundle: bundle, clientID: clientID, program: m.program})
	return state, err
}

// InspectStates reports each bundle's projection state across clientIDs,
// opening each client target once. When program is non-empty it must pass
// CheckRunnerProgram and is used to detect runner binary path drift; when
// program is empty, any valid runner program is accepted for read-only
// inspection (as Audit does when skills-switch is not on PATH).
func InspectStates(userHome, resourcesRoot string, clients client.Registry, program string, bundles []Bundle, clientIDs []client.ID) (map[string]map[client.ID]BundleState, error) {
	if program != "" {
		if err := CheckRunnerProgram(program); err != nil {
			return nil, err
		}
	}
	targets := make(map[client.ID]projectionTarget, len(clientIDs))
	checked := make(map[client.ID]bool, len(clientIDs))
	for _, clientID := range clientIDs {
		if checked[clientID] {
			continue
		}
		checked[clientID] = true
		path, adapter, err := clients.UserHooks(userHome, clientID)
		if err != nil {
			return nil, err
		}
		open, ok := targetOpeners[adapter]
		if !ok {
			return nil, fmt.Errorf("client %s: hook bundles cannot be projected through the %s adapter yet", clientID, adapter)
		}
		target, err := open(path, adapter)
		if err != nil {
			// When none of the requested bundles target this client's adapter,
			// an unreadable or unparseable hook config must not abort inspection
			// of compatible resources on the same client. When the target opens
			// cleanly, we still inspect it so rogue on-disk projections for an
			// incompatible bundle surface as BundleConflict.
			if !anyBundleSupports(bundles, adapter) {
				continue
			}
			return nil, err
		}
		targets[clientID] = target
	}
	states := make(map[string]map[client.ID]BundleState, len(bundles))
	for _, bundle := range bundles {
		perClient := make(map[client.ID]BundleState, len(clientIDs))
		for _, clientID := range clientIDs {
			target, ok := targets[clientID]
			if !ok {
				perClient[clientID] = BundleIncompatible
				continue
			}
			state, _, err := target.inspect(projectionRequest{bundle: bundle, clientID: clientID, program: program})
			if err != nil {
				return nil, err
			}
			perClient[clientID] = state
		}
		states[bundle.ID] = perClient
	}
	return states, nil
}

func anyBundleSupports(bundles []Bundle, adapter client.UserHooksAdapter) bool {
	for _, bundle := range bundles {
		if bundle.Supports(adapter) {
			return true
		}
	}
	return false
}

// Apply plans every operation against every target before it writes
// anything: an enabled bundle is enabled again as a no-op, a disabled one
// disabled again likewise, and any conflict refuses the whole Apply with a
// *ConflictError. It then writes each changed target, rechecking it first,
// and on any failure restores every target it already wrote, unless that
// target changed again meanwhile.
func (m BundleManager) Apply(operations []BundleOperation) (ApplyResult, error) {
	return m.ApplyWithNotice(operations, nil)
}

// PreparedApply is a validated, lock-free two-phase hook bundle transaction.
// Callers own any inter-process locking over TargetLockPaths; Apply writes all
// changed native targets while retaining rollback backups (such as quarantined
// Antigravity plugin directories) until Finalize is called.
type PreparedApply struct {
	plan       *applyPlan
	committed  []projectionTarget
	applied    bool
	rolledBack bool
	finalized  bool
}

// Prepare plans every operation against every target, renders planned content,
// and verifies every changed target without writing anything to disk.
func (m BundleManager) Prepare(operations []BundleOperation) (*PreparedApply, ApplyResult, error) {
	plan, result, err := m.plan(operations)
	if err != nil {
		return nil, ApplyResult{}, err
	}
	if err := plan.verifyAll(); err != nil {
		return nil, ApplyResult{}, err
	}
	return &PreparedApply{plan: plan}, result, nil
}

// TargetFiles returns the sorted, deduplicated canonical paths of native hook
// config files (such as ~/.claude/settings.json and ~/.codex/hooks.json)
// planned by this transaction, excluding directory-backed adapters.
func (p *PreparedApply) TargetFiles() []string {
	if p == nil || p.plan == nil {
		return nil
	}
	seen := make(map[string]struct{}, len(p.plan.order))
	files := make([]string, 0, len(p.plan.order))
	for _, key := range p.plan.order {
		target := p.plan.targets[key]
		if !target.isConfigFile() {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		files = append(files, key)
	}
	sort.Strings(files)
	return files
}

// TargetLockPaths returns the sorted, deduplicated canonical paths of all
// targets (both config files and target directories) planned by this
// transaction, suitable for filelock.WithExclusiveSet.
func (p *PreparedApply) TargetLockPaths() []string {
	if p == nil || p.plan == nil || len(p.plan.order) == 0 {
		return nil
	}
	paths := append([]string(nil), p.plan.order...)
	sort.Strings(paths)
	return paths
}

// Changed reports whether Apply will modify at least one native hook target.
func (p *PreparedApply) Changed() bool {
	return p != nil && p.plan != nil && len(p.plan.changed) > 0
}

// Verify re-checks every changed target against its opened snapshot without
// writing to disk.
func (p *PreparedApply) Verify() error {
	if p == nil || p.plan == nil {
		return nil
	}
	if p.applied || p.rolledBack || p.finalized {
		return errors.New("prepared hook bundle transaction can only be verified before Apply")
	}
	return p.plan.verifyAll()
}

// Apply re-verifies and writes every changed native target without cleaning up
// retained rollback backups (such as quarantined Antigravity plugin
// directories). If any target fails mid-apply, earlier targets in this plan
// are rolled back before returning.
func (p *PreparedApply) Apply() error {
	if p == nil || p.plan == nil {
		return nil
	}
	if p.applied {
		return errors.New("prepared hook bundle transaction was already applied")
	}
	if p.rolledBack {
		return errors.New("prepared hook bundle transaction was already rolled back")
	}
	if p.finalized {
		return errors.New("prepared hook bundle transaction was already finalized")
	}
	committed, err := p.plan.applyTargets()
	if err != nil {
		return err
	}
	p.committed = committed
	p.applied = true
	return nil
}

// Rollback restores every target written by Apply in reverse order without
// overwriting concurrent external modifications. Rollback is idempotent and a
// no-op if Apply has not succeeded.
func (p *PreparedApply) Rollback() error {
	if p == nil || !p.applied || p.rolledBack {
		return nil
	}
	if p.finalized {
		return errors.New("cannot roll back finalized hook bundle transaction")
	}
	p.rolledBack = true
	return rollbackTargets(p.committed)
}

// Finalize deletes any retained rollback backups after the outer transaction
// commits, returning non-fatal cleanup warnings. Finalize is idempotent and a
// no-op if Apply has not succeeded or Rollback has already run.
func (p *PreparedApply) Finalize() []string {
	if p == nil || !p.applied || p.rolledBack || p.finalized {
		return nil
	}
	p.finalized = true
	return cleanupTargets(p.committed, p.plan.manager.removeBackup)
}

// ApplyWithNotice acquires exclusive locks over every target implied by
// operations (matching PreparedApply.TargetLockPaths and plugin.Manager's lock
// set), plans operations once, verifies every changed target, invokes
// beforeCommit with the exact planned result (including Codex index shifts),
// and then re-verifies, commits, and finalizes that same plan under the lock.
// Returning an error from beforeCommit aborts before any target is written, and
// commit re-verifies every target so a concurrent external edit during
// beforeCommit is refused rather than silently committing unannounced shifts.
//
// Contract for beforeCommit: beforeCommit executes synchronously while
// filelock.WithExclusiveSet holds the exclusive advisory locks for every
// target in operations. Because OS advisory locks (flock / LockFileEx) are
// non-reentrant across distinct file descriptions, beforeCommit MUST NOT
// invoke mutating operations (or acquire file locks) on overlapping targets;
// doing so will self-deadlock.
func (m BundleManager) ApplyWithNotice(operations []BundleOperation, beforeCommit func(ApplyResult) error) (ApplyResult, error) {
	lockPaths, err := m.lockPaths(operations)
	if err != nil {
		return ApplyResult{}, err
	}
	var result ApplyResult
	err = filelock.WithExclusiveSet(lockPaths, func() error {
		prepared, planned, prepErr := m.Prepare(operations)
		if prepErr != nil {
			return prepErr
		}
		if beforeCommit != nil {
			if noticeErr := beforeCommit(planned); noticeErr != nil {
				return noticeErr
			}
		}
		if verifyErr := prepared.Verify(); verifyErr != nil {
			return verifyErr
		}
		if applyErr := prepared.Apply(); applyErr != nil {
			return applyErr
		}
		planned.Warnings = prepared.Finalize()
		result = planned
		return nil
	})
	if err != nil {
		return ApplyResult{}, err
	}
	return result, nil
}

// lockPaths computes the conservative native hook target paths for operations
// without opening or mutating any files, matching PreparedApply.TargetLockPaths
// and plugin.Manager's lock set.
func (m BundleManager) lockPaths(operations []BundleOperation) ([]string, error) {
	ordered, err := orderOperations(operations)
	if err != nil {
		return nil, err
	}
	seenClients := make(map[client.ID]bool, len(ordered))
	paths := make([]string, 0, len(ordered))
	for _, operation := range ordered {
		if seenClients[operation.Client] {
			continue
		}
		seenClients[operation.Client] = true
		path, _, pathErr := m.clients.UserHooks(m.userHome, operation.Client)
		if pathErr != nil {
			// Defer client/adapter error reporting to Prepare so error ordering
			// (such as missing bundle vs unsupported client) stays identical.
			continue
		}
		paths = append(paths, path)
	}
	return paths, nil
}

// Preview plans operations exactly as Apply does and returns the result
// Apply would, the Codex index shifts included, without writing: a caller
// shows the approvals a disable will invalidate before it applies.
func (m BundleManager) Preview(operations []BundleOperation) (ApplyResult, error) {
	_, result, err := m.plan(operations)
	return result, err
}

// plan stages every operation and renders every target.
func (m BundleManager) plan(operations []BundleOperation) (*applyPlan, ApplyResult, error) {
	ordered, err := orderOperations(operations)
	if err != nil {
		return nil, ApplyResult{}, err
	}
	plan := &applyPlan{manager: m, targets: map[string]projectionTarget{}, bundles: map[string]Bundle{}}
	result := ApplyResult{Operations: []OperationResult{}, Shifts: []IndexShift{}}
	var conflicts []Conflict
	for _, operation := range ordered {
		changed, found, err := plan.stage(operation)
		if err != nil {
			return nil, ApplyResult{}, err
		}
		conflicts = append(conflicts, found...)
		result.Operations = append(result.Operations, OperationResult{Bundle: operation.Bundle, Client: operation.Client, Enabled: operation.Enabled, Changed: changed})
	}
	if len(conflicts) > 0 {
		return nil, ApplyResult{}, &ConflictError{Conflicts: conflicts}
	}
	if err := plan.render(); err != nil {
		return nil, ApplyResult{}, err
	}
	for _, target := range plan.changed {
		result.Changed = true
		result.Shifts = append(result.Shifts, target.shifts()...)
	}
	return plan, result, nil
}

// orderOperations drops repeated operations, refuses contradictory ones,
// and sorts the rest by client, then bundle.
func orderOperations(operations []BundleOperation) ([]BundleOperation, error) {
	unique := map[BundleOperation]bool{}
	var conflicts []Conflict
	for _, operation := range operations {
		opposite := operation
		opposite.Enabled = !operation.Enabled
		if unique[opposite] {
			conflicts = append(conflicts, Conflict{Client: operation.Client, Bundle: operation.Bundle, Reason: "operation requests both enabled and disabled"})
			continue
		}
		unique[operation] = true
	}
	if len(conflicts) > 0 {
		return nil, &ConflictError{Conflicts: conflicts}
	}
	ordered := make([]BundleOperation, 0, len(unique))
	for operation := range unique {
		ordered = append(ordered, operation)
	}
	sort.Slice(ordered, func(i, j int) bool {
		if ordered[i].Client != ordered[j].Client {
			return ordered[i].Client < ordered[j].Client
		}
		return ordered[i].Bundle < ordered[j].Bundle
	})
	return ordered, nil
}

func (m BundleManager) open(clientID client.ID) (projectionTarget, error) {
	path, adapter, err := m.clients.UserHooks(m.userHome, clientID)
	if err != nil {
		return nil, err
	}
	open, ok := targetOpeners[adapter]
	if !ok {
		return nil, fmt.Errorf("client %s: hook bundles cannot be projected through the %s adapter yet", clientID, adapter)
	}
	return open(path, adapter)
}

// applyPlan is one Apply's targets, opened once each, and the bundles and
// policy it loaded.
type applyPlan struct {
	manager    BundleManager
	targets    map[string]projectionTarget
	order      []string
	bundles    map[string]Bundle
	policy     *Policy
	policyRead bool
	// changed is every rendered target whose content changes, in order.
	changed []projectionTarget
}

// stage plans one operation and reports whether it changes anything, or
// the conflicts that refuse it.
func (p *applyPlan) stage(operation BundleOperation) (bool, []Conflict, error) {
	bundle, err := p.bundle(operation.Bundle)
	if err != nil {
		return false, nil, err
	}
	target, err := p.target(operation.Client)
	if err != nil {
		return false, nil, err
	}
	request := projectionRequest{bundle: bundle, clientID: operation.Client, program: p.manager.program}
	state, conflicts, err := target.inspect(request)
	if err != nil {
		return false, nil, err
	}
	switch {
	case state == BundleConflict:
		return false, conflicts, nil
	case state == BundleIncompatible:
		return false, nil, fmt.Errorf("hook bundle %s is incompatible with client %s (no %s fragment)", bundle.ID, operation.Client, target.adapter())
	case operation.Enabled && state == BundleDisabled:
		if err := p.checkPolicy(bundle, target.adapter()); err != nil {
			return false, nil, err
		}
		return true, nil, target.enable(request)
	case !operation.Enabled && state == BundleEnabled:
		return true, nil, target.disable(request)
	}
	return false, nil, nil
}

func (p *applyPlan) bundle(id string) (Bundle, error) {
	if bundle, ok := p.bundles[id]; ok {
		return bundle, nil
	}
	bundle, err := LoadBundle(p.manager.resourcesRoot, id)
	if err != nil {
		return Bundle{}, err
	}
	p.bundles[id] = bundle
	return bundle, nil
}

func (p *applyPlan) target(clientID client.ID) (projectionTarget, error) {
	opened, err := p.manager.open(clientID)
	if err != nil {
		return nil, err
	}
	existing, ok := p.targets[opened.key()]
	if !ok {
		p.targets[opened.key()] = opened
		p.order = append(p.order, opened.key())
		return opened, nil
	}
	if existing.adapter() != opened.adapter() {
		return nil, fmt.Errorf("hook config %s is registered with both the %s and %s adapters", opened.key(), existing.adapter(), opened.adapter())
	}
	return existing, nil
}

// checkPolicy is the plan-time policy check (spec §3.3): the effective
// policy must fit every pair the bundle binds on adapter.
func (p *applyPlan) checkPolicy(bundle Bundle, adapter client.UserHooksAdapter) error {
	if !p.policyRead {
		policy, err := LoadPolicy(p.manager.resourcesRoot)
		if err != nil {
			return fmt.Errorf("%s: %w", PolicyPath(p.manager.resourcesRoot), err)
		}
		p.policy, p.policyRead = &policy, true
	}
	var problems []error
	for _, binding := range bundle.Bindings {
		if binding.Adapter != adapter {
			continue
		}
		pair := binding.Pair()
		if err := p.policy.Resolve(bundle.ID, binding.Handler, pair).Check(pair); err != nil {
			problems = append(problems, fmt.Errorf("%s/%s on %s %s: %w", bundle.ID, binding.Handler, adapter, binding.Event, err))
		}
	}
	return errors.Join(problems...)
}

// render renders every target and keeps the ones whose content changes.
func (p *applyPlan) render() error {
	for _, key := range p.order {
		target := p.targets[key]
		differs, err := target.render()
		if err != nil {
			return err
		}
		if differs {
			p.changed = append(p.changed, target)
		}
	}
	return nil
}

func (p *applyPlan) verifyAll() error {
	for _, target := range p.changed {
		if err := target.verify(); err != nil {
			return err
		}
	}
	return nil
}

// applyTargets rechecks every changed target, then writes them in order,
// rechecking each again right before its write, and rolls back the written
// ones on the first failure. Retained backup state is left intact until
// cleanupTargets runs in Finalize.
func (p *applyPlan) applyTargets() ([]projectionTarget, error) {
	if err := p.verifyAll(); err != nil {
		return nil, err
	}
	write := p.manager.writeFile
	if write == nil {
		write = atomicfile.Write
	}
	var committed []projectionTarget
	for _, target := range p.changed {
		if p.manager.beforeWrite != nil {
			p.manager.beforeWrite(target.key())
		}
		err := target.verify()
		if err == nil && p.manager.beforeCommit != nil {
			err = p.manager.beforeCommit(target.key())
		}
		if err == nil {
			err = target.commit(write)
		}
		if err != nil {
			return nil, errors.Join(err, rollbackTargets(committed))
		}
		committed = append(committed, target)
	}
	return committed, nil
}

// rollbackTargets restores written targets, the last written first.
func rollbackTargets(targets []projectionTarget) error {
	var problems []error
	for index := len(targets) - 1; index >= 0; index-- {
		problems = append(problems, targets[index].rollback())
	}
	return errors.Join(problems...)
}

func cleanupTargets(targets []projectionTarget, remove func(string) error) []string {
	var warnings []string
	for _, target := range targets {
		warnings = append(warnings, target.cleanup(remove)...)
	}
	return warnings
}
