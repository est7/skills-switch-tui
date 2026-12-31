package userresource

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/filelock"
	"github.com/loaful/agentrig/internal/linkprojection"
	"github.com/loaful/agentrig/internal/linktransaction"
)

type State string

const (
	StateDisabled     State = "disabled"
	StateEnabled      State = "enabled"
	StateConflict     State = "conflict"
	StateBroken       State = "broken"
	StateIncompatible State = "incompatible"
)

type Operation struct {
	Resource Resource
	Client   client.ID
	Enabled  bool
	Scope    Scope
}

// IsConflictError reports whether err is a user-resource projection conflict.
func IsConflictError(err error) bool {
	var conflict *linkprojection.ConflictError
	return errors.As(err, &conflict)
}

type Manager struct {
	projectRoot string
	userHome    string
	clients     client.Registry
}

// NewManager creates a Manager that projects project-scoped resources under
// projectRoot and global-scoped resources under userHome.
func NewManager(projectRoot, userHome string, clients client.Registry) Manager {
	return Manager{projectRoot: projectRoot, userHome: userHome, clients: clients}
}

// PreparedApply is a preflighted, lock-free userresource transaction ready for
// cross-resource orchestration (TargetPaths -> Verify -> Apply -> Rollback).
type PreparedApply struct {
	prepared *linkprojection.Prepared
}

func (p *PreparedApply) TargetPaths() []string {
	if p == nil || p.prepared == nil {
		return nil
	}
	return p.prepared.TargetPaths()
}

// Changed reports whether Apply will mutate at least one user resource link.
func (p *PreparedApply) Changed() bool {
	return p != nil && p.prepared != nil && p.prepared.Changed()
}

func (p *PreparedApply) Verify() error {
	if p == nil || p.prepared == nil {
		return nil
	}
	return p.prepared.Verify()
}

func (p *PreparedApply) Apply() error {
	if p == nil || p.prepared == nil {
		return nil
	}
	return p.prepared.Apply()
}

func (p *PreparedApply) Rollback() error {
	if p == nil || p.prepared == nil {
		return nil
	}
	return p.prepared.Rollback()
}

// Finalize releases pinned root directory handles after the outer transaction
// commits. Finalize is idempotent.
func (p *PreparedApply) Finalize() error {
	if p == nil || p.prepared == nil {
		return nil
	}
	return p.prepared.Finalize()
}

// Close releases any pinned root directory handles held by this prepared
// transaction. Close is idempotent.
func (p *PreparedApply) Close() error {
	if p == nil || p.prepared == nil {
		return nil
	}
	return p.prepared.Close()
}

func (m Manager) State(resource Resource, clientID client.ID) (State, error) {
	descriptor, err := Describe(resource.Kind)
	if err != nil {
		return "", err
	}
	return m.StateAt(resource, clientID, descriptor.DefaultScope)
}

func (m Manager) StateAt(resource Resource, clientID client.ID, scope Scope) (State, error) {
	file, supported, err := m.fileAt(resource, clientID, scope)
	if err != nil {
		return "", err
	}
	if !supported {
		return StateIncompatible, nil
	}
	state, err := (linkprojection.Manager{Label: string(resource.Kind)}).State([]linkprojection.File{file})
	return State(state), err
}

func (m Manager) TargetPath(resource Resource, clientID client.ID) (string, error) {
	descriptor, err := Describe(resource.Kind)
	if err != nil {
		return "", err
	}
	return m.TargetPathAt(resource, clientID, descriptor.DefaultScope)
}

func (m Manager) TargetPathAt(resource Resource, clientID client.ID, scope Scope) (string, error) {
	file, supported, err := m.fileAt(resource, clientID, scope)
	if err != nil {
		return "", err
	}
	if !supported {
		return "", fmt.Errorf("%s %s is incompatible with client %s", resource.Kind, resource.ID, clientID)
	}
	return file.TargetPath, nil
}

// Prepare validates and plans every operation in one pass without acquiring
// locks or mutating disk, returning a reversible handle for Apply/Rollback.
func (m Manager) Prepare(operations []Operation) (*PreparedApply, error) {
	disableFiles := make([]linkprojection.File, 0)
	enableFiles := make([]linkprojection.File, 0)
	label := "user resource"
	for index, operation := range operations {
		if index == 0 {
			label = string(operation.Resource.Kind)
		} else if label != string(operation.Resource.Kind) {
			label = "user resource"
		}
		file, supported, err := m.fileAt(operation.Resource, operation.Client, operation.Scope)
		if err != nil {
			return nil, err
		}
		if !supported {
			return nil, fmt.Errorf("%s %s is incompatible with client %s", operation.Resource.Kind, operation.Resource.ID, operation.Client)
		}
		if operation.Enabled {
			enableFiles = append(enableFiles, file)
		} else {
			disableFiles = append(disableFiles, file)
		}
	}
	prepared, err := (linkprojection.Manager{Label: label}).PrepareChanges(disableFiles, enableFiles)
	if err != nil {
		return nil, err
	}
	return &PreparedApply{prepared: prepared}, nil
}

func (m Manager) Apply(operations []Operation) error {
	_, err := m.ApplyWithResult(operations)
	return err
}

// ApplyWithResult executes operations atomically and reports whether at least
// one managed link changed.
func (m Manager) ApplyWithResult(operations []Operation) (bool, error) {
	lockPaths, err := m.lockPaths(operations)
	if err != nil {
		return false, err
	}
	changed := false
	err = filelock.WithExclusiveSet(lockPaths, func() error {
		prepared, prepErr := m.Prepare(operations)
		if prepErr != nil {
			return prepErr
		}
		defer func() { _ = prepared.Close() }()
		if verifyErr := prepared.Verify(); verifyErr != nil {
			return verifyErr
		}
		changed = prepared.Changed()
		if applyErr := prepared.Apply(); applyErr != nil {
			return applyErr
		}
		return prepared.Finalize()
	})
	return changed, err
}

type resolvedTarget struct {
	dir  string
	file linkprojection.File
}

// lockPaths returns the conservative target directories for operations,
// matching plugin.Manager's lock granularity so standalone userresource
// mutations serialize cleanly with composite plugin transactions.
func (m Manager) lockPaths(operations []Operation) ([]string, error) {
	paths := make([]string, 0, len(operations))
	label := "user resource"
	for index, operation := range operations {
		if index == 0 {
			label = string(operation.Resource.Kind)
		} else if label != string(operation.Resource.Kind) {
			label = "user resource"
		}
		resolved, supported, err := m.resolveTarget(operation.Resource, operation.Client, operation.Scope)
		if err != nil {
			return nil, err
		}
		if !supported {
			return nil, fmt.Errorf("%s %s is incompatible with client %s", operation.Resource.Kind, operation.Resource.ID, operation.Client)
		}
		if err := linktransaction.CheckPathWithinRoot(resolved.file.Root, resolved.file.TargetPath); err != nil {
			return nil, &linkprojection.ConflictError{
				Label:     label,
				Conflicts: []linkprojection.Conflict{{Path: resolved.file.TargetPath, Reason: err.Error()}},
			}
		}
		paths = append(paths, resolved.dir)
	}
	return paths, nil
}

func (m Manager) fileAt(resource Resource, clientID client.ID, rawScope Scope) (linkprojection.File, bool, error) {
	resolved, supported, err := m.resolveTarget(resource, clientID, rawScope)
	if err != nil || !supported {
		return linkprojection.File{}, supported, err
	}
	return resolved.file, true, nil
}

func (m Manager) resolveTarget(resource Resource, clientID client.ID, rawScope Scope) (resolvedTarget, bool, error) {
	descriptor, err := Describe(resource.Kind)
	if err != nil {
		return resolvedTarget{}, false, err
	}
	scope := rawScope
	if scope == "" {
		scope = descriptor.DefaultScope
	}
	capability, err := descriptor.CapabilityFor(scope)
	if err != nil {
		return resolvedTarget{}, false, err
	}
	if !resource.Supports(clientID) || !m.clients.Supports(clientID, capability) {
		return resolvedTarget{}, false, nil
	}
	base, err := m.baseDir(scope)
	if err != nil {
		return resolvedTarget{}, false, err
	}
	target, err := descriptor.TargetDirAt(m.clients, base, clientID, scope)
	if err != nil {
		return resolvedTarget{}, false, err
	}
	var confineRoot string
	if scope == ScopeProject {
		confineRoot = base
	}
	return resolvedTarget{
		dir: target,
		file: linkprojection.File{
			SourcePath: resource.SourcePath,
			TargetPath: filepath.Join(target, resource.RelativePath),
			Root:       confineRoot,
		},
	}, true, nil
}

func (m Manager) baseDir(scope Scope) (string, error) {
	switch scope {
	case ScopeProject:
		if m.projectRoot == "" {
			return "", fmt.Errorf("project root is required for %s scope", scope)
		}
		return m.projectRoot, nil
	case ScopeGlobal:
		if m.userHome == "" {
			return "", fmt.Errorf("user home is required for %s scope", scope)
		}
		return m.userHome, nil
	default:
		return "", fmt.Errorf("unknown user resource scope %q", scope)
	}
}
