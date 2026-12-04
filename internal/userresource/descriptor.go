package userresource

import (
	"fmt"

	"github.com/est7/skills-switch-tui/internal/client"
)

// Scope names the projection target scope for a managed file resource.
type Scope string

const (
	ScopeProject Scope = "project"
	ScopeGlobal  Scope = "global"
)

// TargetScope is retained temporarily for existing CLI/TUI callers until
// Stage 3 migrates them to Scope, DefaultScope, and Scopes.
type TargetScope string

const (
	TargetProject TargetScope = "project"
	TargetUser    TargetScope = "user"
)

// ScopeTarget binds one supported projection scope to its client capability
// and target-directory resolver.
type ScopeTarget struct {
	Scope      Scope
	Capability client.Capability
	targetDir  func(client.Registry, string, client.ID) (string, error)
}

// Descriptor is the single source of truth for a managed file-resource kind.
// Presentation layers may add labels, but must not duplicate capability,
// storage directory, or target-scope decisions.
type Descriptor struct {
	Kind           Kind
	Directory      string
	Command        string
	CommandSummary string
	Capability     client.Capability
	DefaultScope   Scope
	Scopes         []ScopeTarget
	// TargetScope mirrors DefaultScope for existing callers until Stage 3 removes it.
	TargetScope    TargetScope
	BootstrapScope string
}

var descriptors = []Descriptor{
	{
		Kind:           KindCommand,
		Directory:      "commands",
		Command:        "commands",
		CommandSummary: "Manage project and user-global command files",
		Capability:     client.CapabilityCommands,
		DefaultScope:   ScopeProject,
		TargetScope:    TargetProject,
		BootstrapScope: "shared",
		Scopes: []ScopeTarget{
			{
				Scope:      ScopeProject,
				Capability: client.CapabilityProjectCommands,
				targetDir:  client.Registry.ProjectCommandsTargetDir,
			},
			{
				Scope:      ScopeGlobal,
				Capability: client.CapabilityGlobalCommands,
				targetDir:  client.Registry.UserCommandsTargetDir,
			},
		},
	},
	{
		Kind:           KindHook,
		Directory:      "hooks",
		Command:        "hooks",
		CommandSummary: "Manage project hook files, hook bundles, policy, and audit",
		Capability:     client.CapabilityHooks,
		DefaultScope:   ScopeProject,
		TargetScope:    TargetProject,
		BootstrapScope: "shared",
		Scopes: []ScopeTarget{
			{
				Scope:      ScopeProject,
				Capability: client.CapabilityHooks,
				targetDir:  client.Registry.ProjectHooksTargetDir,
			},
		},
	},
	{
		Kind:           KindAgent,
		Directory:      "agents",
		Command:        "agents",
		CommandSummary: "Manage user-global and project agent files",
		Capability:     client.CapabilityAgents,
		DefaultScope:   ScopeGlobal,
		TargetScope:    TargetUser,
		BootstrapScope: "shared",
		Scopes: []ScopeTarget{
			{
				Scope:      ScopeProject,
				Capability: client.CapabilityProjectAgents,
				targetDir:  client.Registry.ProjectAgentsTargetDir,
			},
			{
				Scope:      ScopeGlobal,
				Capability: client.CapabilityGlobalAgents,
				targetDir:  client.Registry.UserAgentsTargetDir,
			},
		},
	},
	{
		Kind:           KindOutputStyle,
		Directory:      "output-styles",
		Command:        "output-styles",
		CommandSummary: "Manage user-global output style files",
		Capability:     client.CapabilityOutputStyles,
		DefaultScope:   ScopeGlobal,
		TargetScope:    TargetUser,
		BootstrapScope: "claude-only",
		Scopes: []ScopeTarget{
			{
				Scope:      ScopeGlobal,
				Capability: client.CapabilityOutputStyles,
				targetDir:  client.Registry.UserOutputStylesTargetDir,
			},
		},
	},
}

func cloneDescriptor(descriptor Descriptor) Descriptor {
	descriptor.Scopes = append([]ScopeTarget(nil), descriptor.Scopes...)
	return descriptor
}

func Descriptors() []Descriptor {
	result := make([]Descriptor, len(descriptors))
	for index, descriptor := range descriptors {
		result[index] = cloneDescriptor(descriptor)
	}
	return result
}

func Describe(kind Kind) (Descriptor, error) {
	for _, descriptor := range descriptors {
		if descriptor.Kind == kind {
			return cloneDescriptor(descriptor), nil
		}
	}
	return Descriptor{}, fmt.Errorf("unknown user resource kind %q", kind)
}

func (d Descriptor) SupportsScope(scope Scope) bool {
	_, ok := d.scopeTarget(scope)
	return ok
}

func (d Descriptor) IsMultiScope() bool {
	return len(d.Scopes) > 1
}

func (d Descriptor) CapabilityFor(scope Scope) (client.Capability, error) {
	target, ok := d.scopeTarget(scope)
	if !ok {
		return "", fmt.Errorf("%s does not support %q scope", d.Kind, scope)
	}
	return target.Capability, nil
}

func (d Descriptor) TargetDirAt(registry client.Registry, base string, clientID client.ID, scope Scope) (string, error) {
	target, ok := d.scopeTarget(scope)
	if !ok {
		return "", fmt.Errorf("%s does not support %q scope", d.Kind, scope)
	}
	if target.targetDir == nil {
		return "", fmt.Errorf("user resource kind %q has no target directory resolver for %s scope", d.Kind, scope)
	}
	return target.targetDir(registry, base, clientID)
}

func (d Descriptor) TargetDir(registry client.Registry, base string, clientID client.ID) (string, error) {
	return d.TargetDirAt(registry, base, clientID, d.DefaultScope)
}

func (d Descriptor) scopeTarget(scope Scope) (ScopeTarget, bool) {
	for _, candidate := range d.Scopes {
		if candidate.Scope == scope {
			return candidate, true
		}
	}
	return ScopeTarget{}, false
}
