package userresource

import (
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

func TestDescriptorsAreCompleteAndUnique(t *testing.T) {
	want := map[Kind]struct{}{
		KindCommand: {}, KindHook: {}, KindAgent: {}, KindOutputStyle: {},
	}
	seenDirectories := make(map[string]Kind)
	seenCommands := make(map[string]Kind)
	for _, descriptor := range Descriptors() {
		if _, ok := want[descriptor.Kind]; !ok {
			t.Fatalf("unexpected or duplicate descriptor kind %q", descriptor.Kind)
		}
		delete(want, descriptor.Kind)
		if previous, exists := seenDirectories[descriptor.Directory]; exists {
			t.Fatalf("directory %q is shared by %s and %s", descriptor.Directory, previous, descriptor.Kind)
		}
		seenDirectories[descriptor.Directory] = descriptor.Kind
		if previous, exists := seenCommands[descriptor.Command]; exists {
			t.Fatalf("command %q is shared by %s and %s", descriptor.Command, previous, descriptor.Kind)
		}
		seenCommands[descriptor.Command] = descriptor.Kind
		if descriptor.Capability == "" || descriptor.DefaultScope == "" || descriptor.TargetScope == "" || descriptor.BootstrapScope == "" || len(descriptor.Scopes) == 0 {
			t.Fatalf("descriptor %s is incomplete: %+v", descriptor.Kind, descriptor)
		}
		if !descriptor.SupportsScope(descriptor.DefaultScope) {
			t.Fatalf("descriptor %s default scope %q is not in Scopes", descriptor.Kind, descriptor.DefaultScope)
		}
	}
	if len(want) != 0 {
		t.Fatalf("missing descriptors: %v", want)
	}
}

func TestDescriptorTargetScopeAndResolverAgree(t *testing.T) {
	registry := client.DefaultRegistry()
	base := t.TempDir()
	for _, descriptor := range Descriptors() {
		for _, scopeTarget := range descriptor.Scopes {
			clientIDs := registry.IDsFor(scopeTarget.Capability)
			if len(clientIDs) == 0 {
				t.Fatalf("descriptor %s scope %s capability %s has no clients", descriptor.Kind, scopeTarget.Scope, scopeTarget.Capability)
			}
			for _, clientID := range clientIDs {
				target, err := descriptor.TargetDirAt(registry, base, clientID, scopeTarget.Scope)
				if err != nil {
					t.Fatalf("resolve %s (%s) target for %s: %v", descriptor.Kind, scopeTarget.Scope, clientID, err)
				}
				if !filepath.IsAbs(target) || filepath.Clean(target) == filepath.Clean(base) {
					t.Fatalf("descriptor %s (%s) target = %q", descriptor.Kind, scopeTarget.Scope, target)
				}
			}
		}
		defaultCap, err := descriptor.CapabilityFor(descriptor.DefaultScope)
		if err != nil {
			t.Fatalf("CapabilityFor(%s default): %v", descriptor.Kind, err)
		}
		defaultClients := registry.IDsFor(defaultCap)
		target, err := descriptor.TargetDir(registry, base, defaultClients[0])
		if err != nil {
			t.Fatalf("resolve %s default target: %v", descriptor.Kind, err)
		}
		if !filepath.IsAbs(target) || filepath.Clean(target) == filepath.Clean(base) {
			t.Fatalf("descriptor %s default target = %q", descriptor.Kind, target)
		}
	}
}

func TestDescriptorScopeSymmetryAndDefaults(t *testing.T) {
	cases := []struct {
		kind         Kind
		defaultScope Scope
		multiScope   bool
		wantProject  bool
		wantGlobal   bool
	}{
		{KindCommand, ScopeProject, true, true, true},
		{KindHook, ScopeProject, false, true, false},
		{KindAgent, ScopeGlobal, true, true, true},
		{KindOutputStyle, ScopeGlobal, false, false, true},
	}
	for _, tc := range cases {
		descriptor, err := Describe(tc.kind)
		if err != nil {
			t.Fatalf("Describe(%s): %v", tc.kind, err)
		}
		if descriptor.DefaultScope != tc.defaultScope {
			t.Fatalf("%s DefaultScope = %q, want %q", tc.kind, descriptor.DefaultScope, tc.defaultScope)
		}
		if descriptor.IsMultiScope() != tc.multiScope {
			t.Fatalf("%s IsMultiScope() = %v, want %v", tc.kind, descriptor.IsMultiScope(), tc.multiScope)
		}
		if descriptor.SupportsScope(ScopeProject) != tc.wantProject {
			t.Fatalf("%s SupportsScope(project) = %v, want %v", tc.kind, descriptor.SupportsScope(ScopeProject), tc.wantProject)
		}
		if descriptor.SupportsScope(ScopeGlobal) != tc.wantGlobal {
			t.Fatalf("%s SupportsScope(global) = %v, want %v", tc.kind, descriptor.SupportsScope(ScopeGlobal), tc.wantGlobal)
		}
		if _, err := descriptor.CapabilityFor(Scope("invalid")); err == nil {
			t.Fatalf("%s accepted invalid scope", tc.kind)
		}
	}

	// Mutating a returned Descriptor's Scopes slice must not corrupt package state.
	cmd, err := Describe(KindCommand)
	if err != nil {
		t.Fatal(err)
	}
	cmd.Scopes[0].Scope = Scope("mutated")
	fresh, err := Describe(KindCommand)
	if err != nil {
		t.Fatal(err)
	}
	if !fresh.SupportsScope(ScopeProject) {
		t.Fatal("mutating Describe() result leaked into package descriptors")
	}
}
