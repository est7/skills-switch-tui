package userresource

import (
	"fmt"
	"path/filepath"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/linkprojection"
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

type Manager struct {
	projectRoot string
	userHome    string
	clients     client.Registry
}

// NewManager creates a Manager using targetBase for both project and global
// scopes. Retained for existing single-scope callers until Stage 3 migrates
// CLI/TUI to NewManagerWithBases.
func NewManager(targetBase string, clients client.Registry) Manager {
	return NewManagerWithBases(targetBase, targetBase, clients)
}

// NewManagerWithBases creates a Manager that projects project-scoped resources
// under projectRoot and global-scoped resources under userHome.
func NewManagerWithBases(projectRoot, userHome string, clients client.Registry) Manager {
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
	prepared, err := m.Prepare(operations)
	if err != nil {
		return err
	}
	return prepared.Apply()
}

func (m Manager) fileAt(resource Resource, clientID client.ID, rawScope Scope) (linkprojection.File, bool, error) {
	descriptor, err := Describe(resource.Kind)
	if err != nil {
		return linkprojection.File{}, false, err
	}
	scope := rawScope
	if scope == "" {
		scope = descriptor.DefaultScope
	}
	capability, err := descriptor.CapabilityFor(scope)
	if err != nil {
		return linkprojection.File{}, false, err
	}
	if !resource.Supports(clientID) || !m.clients.Supports(clientID, capability) {
		return linkprojection.File{}, false, nil
	}
	base, err := m.baseDir(scope)
	if err != nil {
		return linkprojection.File{}, false, err
	}
	target, err := descriptor.TargetDirAt(m.clients, base, clientID, scope)
	if err != nil {
		return linkprojection.File{}, false, err
	}
	return linkprojection.File{
		SourcePath: resource.SourcePath,
		TargetPath: filepath.Join(target, resource.RelativePath),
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
