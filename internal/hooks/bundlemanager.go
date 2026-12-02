package hooks

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/client"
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
	manager := BundleManager{userHome: userHome, resourcesRoot: resourcesRoot, clients: clients, program: program}
	targets := make(map[client.ID]projectionTarget, len(clientIDs))
	for _, clientID := range clientIDs {
		target, err := manager.open(clientID)
		if err != nil {
			return nil, err
		}
		targets[clientID] = target
	}
	states := make(map[string]map[client.ID]BundleState, len(bundles))
	for _, bundle := range bundles {
		perClient := make(map[client.ID]BundleState, len(clientIDs))
		for _, clientID := range clientIDs {
			state, _, err := targets[clientID].inspect(projectionRequest{bundle: bundle, clientID: clientID, program: program})
			if err != nil {
				return nil, err
			}
			perClient[clientID] = state
		}
		states[bundle.ID] = perClient
	}
	return states, nil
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

// ApplyWithNotice plans operations once, verifies every changed target,
// invokes beforeCommit with the exact planned result (including Codex index
// shifts), and then commits that same plan. Returning an error from
// beforeCommit aborts before any target is written, and commit re-verifies
// every target so a concurrent edit during beforeCommit is refused rather
// than silently committing unannounced shifts.
func (m BundleManager) ApplyWithNotice(operations []BundleOperation, beforeCommit func(ApplyResult) error) (ApplyResult, error) {
	plan, result, err := m.plan(operations)
	if err != nil {
		return ApplyResult{}, err
	}
	if err := plan.verifyAll(); err != nil {
		return ApplyResult{}, err
	}
	if beforeCommit != nil {
		if err := beforeCommit(result); err != nil {
			return ApplyResult{}, err
		}
	}
	warnings, err := plan.commit()
	if err != nil {
		return ApplyResult{}, err
	}
	result.Warnings = warnings
	return result, nil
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

// commit rechecks every changed target, then writes them in order,
// rechecking each again right before its write, and rolls back the
// written ones on the first failure. Once every target has committed, it
// cleans up any retained backup state and returns non-fatal cleanup warnings
// rather than turning a committed transaction into a failure.
func (p *applyPlan) commit() ([]string, error) {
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
	return cleanupTargets(committed, p.manager.removeBackup), nil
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
