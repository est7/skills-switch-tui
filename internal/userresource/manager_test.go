package userresource

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
	"github.com/est7/skills-switch-tui/internal/linkprojection"
)

func TestDiscoverScopedCommandsAndProjectSharedAndClientOnlyFiles(t *testing.T) {
	root := t.TempDir()
	userHome := t.TempDir()
	writeResource(t, filepath.Join(root, "shared", "remember.md"))
	writeResource(t, filepath.Join(root, "claude-only", "android", "generate.md"))

	catalog, err := Discover(root, KindCommand, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	shared, ok := catalog.Resource("shared/remember.md")
	if !ok {
		t.Fatal("shared command was not discovered")
	}
	claudeOnly, ok := catalog.Resource("claude-only/android/generate.md")
	if !ok {
		t.Fatal("Claude-only command was not discovered")
	}
	manager := NewManager(userHome, userHome, client.DefaultRegistry())
	if err := manager.Apply([]Operation{
		{Resource: shared, Client: client.Claude, Enabled: true},
		{Resource: shared, Client: client.Codex, Enabled: true},
		{Resource: claudeOnly, Client: client.Claude, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{
		filepath.Join(userHome, ".claude", "commands", "remember.md"),
		filepath.Join(userHome, ".codex", "prompts", "remember.md"),
		filepath.Join(userHome, ".claude", "commands", "android", "generate.md"),
	} {
		if _, err := os.Readlink(path); err != nil {
			t.Fatalf("missing command projection %s: %v", path, err)
		}
	}
	if state, err := manager.State(claudeOnly, client.Codex); err != nil || state != StateIncompatible {
		t.Fatalf("Claude-only command state for Codex = %q, %v", state, err)
	}
}

func TestDualScopeCommandsIndependentCoexistenceAcrossClients(t *testing.T) {
	root := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeResource(t, filepath.Join(root, "shared", "remember.md"))
	writeResource(t, filepath.Join(root, "pi-only", "quick.md"))

	registry := client.DefaultRegistry()
	catalog, err := Discover(root, KindCommand, registry)
	if err != nil {
		t.Fatal(err)
	}
	shared, ok := catalog.Resource("shared/remember.md")
	if !ok {
		t.Fatal("shared/remember.md not discovered")
	}
	piOnly, ok := catalog.Resource("pi-only/quick.md")
	if !ok {
		t.Fatal("pi-only/quick.md not discovered")
	}

	manager := NewManager(projectRoot, userHome, registry)

	// Enable in BOTH project and global scopes across claude, codex, and pi.
	if err := manager.Apply([]Operation{
		{Resource: shared, Client: client.Claude, Scope: ScopeProject, Enabled: true},
		{Resource: shared, Client: client.Codex, Scope: ScopeProject, Enabled: true},
		{Resource: shared, Client: client.Pi, Scope: ScopeProject, Enabled: true},
		{Resource: shared, Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		{Resource: shared, Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		{Resource: shared, Client: client.Pi, Scope: ScopeGlobal, Enabled: true},
		{Resource: piOnly, Client: client.Pi, Scope: ScopeGlobal, Enabled: true},
	}); err != nil {
		t.Fatalf("Apply dual-scope commands: %v", err)
	}

	wantLinks := []string{
		filepath.Join(projectRoot, ".claude", "commands", "remember.md"),
		filepath.Join(projectRoot, ".codex", "prompts", "remember.md"),
		filepath.Join(projectRoot, ".pi", "prompts", "remember.md"),
		filepath.Join(userHome, ".claude", "commands", "remember.md"),
		filepath.Join(userHome, ".codex", "prompts", "remember.md"),
		filepath.Join(userHome, ".pi", "agent", "prompts", "remember.md"),
		filepath.Join(userHome, ".pi", "agent", "prompts", "quick.md"),
	}
	for _, link := range wantLinks {
		if _, err := os.Readlink(link); err != nil {
			t.Fatalf("expected symlink %s: %v", link, err)
		}
	}

	// Agy does not support commands in either scope.
	for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
		if state, err := manager.StateAt(shared, client.Agy, scope); err != nil || state != StateIncompatible {
			t.Fatalf("Agy command state (%s) = %q, %v; want incompatible", scope, state, err)
		}
	}

	// Disabling project scope leaves global symlinks intact.
	if err := manager.Apply([]Operation{
		{Resource: shared, Client: client.Claude, Scope: ScopeProject, Enabled: false},
		{Resource: shared, Client: client.Pi, Scope: ScopeProject, Enabled: false},
	}); err != nil {
		t.Fatalf("disable project commands: %v", err)
	}
	for _, clientID := range []client.ID{client.Claude, client.Pi} {
		if state, err := manager.StateAt(shared, clientID, ScopeProject); err != nil || state != StateDisabled {
			t.Fatalf("%s project state = %q, %v; want disabled", clientID, state, err)
		}
		if state, err := manager.StateAt(shared, clientID, ScopeGlobal); err != nil || state != StateEnabled {
			t.Fatalf("%s global state = %q, %v; want enabled", clientID, state, err)
		}
	}
	// Default State() for commands inspects project scope.
	if state, err := manager.State(shared, client.Claude); err != nil || state != StateDisabled {
		t.Fatalf("default command State(claude) = %q, %v; want disabled (project)", state, err)
	}
}

func TestDualScopeAgentsCoexistenceAndSingleScopeClientDiscovery(t *testing.T) {
	root := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeResource(t, filepath.Join(root, "shared", "reviewer.md"))
	writeResource(t, filepath.Join(root, "agy-only", "inspector.md"))

	registry := client.DefaultRegistry()
	catalog, err := Discover(root, KindAgent, registry)
	if err != nil {
		t.Fatalf("Discover agents with agy-only: %v", err)
	}
	shared, ok := catalog.Resource("shared/reviewer.md")
	if !ok {
		t.Fatal("shared/reviewer.md not discovered")
	}
	agyOnly, ok := catalog.Resource("agy-only/inspector.md")
	if !ok {
		t.Fatal("agy-only/inspector.md not discovered")
	}

	manager := NewManager(projectRoot, userHome, registry)

	// Default empty Scope on agent Operation resolves to global.
	if err := manager.Apply([]Operation{
		{Resource: shared, Client: client.Claude, Enabled: true},
		{Resource: shared, Client: client.Codex, Enabled: true},
		{Resource: agyOnly, Client: client.Agy, Enabled: true},
		{Resource: shared, Client: client.Claude, Scope: ScopeProject, Enabled: true},
		{Resource: shared, Client: client.Codex, Scope: ScopeProject, Enabled: true},
	}); err != nil {
		t.Fatalf("Apply dual-scope agents: %v", err)
	}

	for _, link := range []string{
		filepath.Join(userHome, ".claude", "agents", "reviewer.md"),
		filepath.Join(userHome, ".codex", "agents", "reviewer.md"),
		filepath.Join(userHome, ".gemini", "config", "agents", "inspector.md"),
		filepath.Join(projectRoot, ".claude", "agents", "reviewer.md"),
		filepath.Join(projectRoot, ".codex", "agents", "reviewer.md"),
	} {
		if _, err := os.Readlink(link); err != nil {
			t.Fatalf("expected agent symlink %s: %v", link, err)
		}
	}

	// Agy supports global agents only; project scope is incompatible.
	if state, err := manager.StateAt(agyOnly, client.Agy, ScopeProject); err != nil || state != StateIncompatible {
		t.Fatalf("agy-only project state = %q, %v; want incompatible", state, err)
	}
	if state, err := manager.StateAt(agyOnly, client.Agy, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("agy-only global state = %q, %v; want enabled", state, err)
	}
	// Pi has no native agents in either scope.
	for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
		if state, err := manager.StateAt(shared, client.Pi, scope); err != nil || state != StateIncompatible {
			t.Fatalf("Pi agent state (%s) = %q, %v; want incompatible", scope, state, err)
		}
	}

	// Disabling global agent leaves project agent intact.
	if err := manager.Apply([]Operation{
		{Resource: shared, Client: client.Claude, Scope: ScopeGlobal, Enabled: false},
	}); err != nil {
		t.Fatal(err)
	}
	if state, err := manager.State(shared, client.Claude); err != nil || state != StateDisabled {
		t.Fatalf("default agent State(claude) = %q, %v; want disabled (global)", state, err)
	}
	if state, err := manager.StateAt(shared, client.Claude, ScopeProject); err != nil || state != StateEnabled {
		t.Fatalf("project agent StateAt(claude) = %q, %v; want enabled", state, err)
	}
}

func TestDiscoverAllowsSingleScopeCustomClientAndRejectsUnsupportedClient(t *testing.T) {
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"proj-agent": {ProjectAgentsDir: ".pa/agents"},
	})
	if err != nil {
		t.Fatal(err)
	}

	agentRoot := t.TempDir()
	writeResource(t, filepath.Join(agentRoot, "proj-agent-only", "bot.md"))
	if _, err := Discover(agentRoot, KindAgent, registry); err != nil {
		t.Fatalf("Discover rejected project-only agent client: %v", err)
	}

	piAgentRoot := t.TempDir()
	writeResource(t, filepath.Join(piAgentRoot, "pi-only", "bot.md"))
	if _, err := Discover(piAgentRoot, KindAgent, registry); err == nil {
		t.Fatal("Discover accepted pi-only under agents")
	}

	agyCommandRoot := t.TempDir()
	writeResource(t, filepath.Join(agyCommandRoot, "agy-only", "run.md"))
	if _, err := Discover(agyCommandRoot, KindCommand, registry); err == nil {
		t.Fatal("Discover accepted agy-only under commands")
	}
}

func TestManagerRequiresBaseDirectoryOnlyForTargetedScope(t *testing.T) {
	root := t.TempDir()
	userHome := t.TempDir()
	writeResource(t, filepath.Join(root, "shared", "remember.md"))

	catalog, err := Discover(root, KindCommand, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := catalog.Resource("shared/remember.md")

	// Global operations succeed with empty projectRoot (outside any Git repo).
	globalOnly := NewManager("", userHome, client.DefaultRegistry())
	if err := globalOnly.Apply([]Operation{{Resource: cmd, Client: client.Pi, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("global apply with empty projectRoot: %v", err)
	}
	// Project operations fail clearly when projectRoot is empty.
	if err := globalOnly.Apply([]Operation{{Resource: cmd, Client: client.Pi, Scope: ScopeProject, Enabled: true}}); err == nil || !strings.Contains(err.Error(), "project root is required") {
		t.Fatalf("project apply with empty projectRoot = %v, want project root required error", err)
	}

	// Unsupported scope on single-scope kind fails clearly.
	hookRoot := t.TempDir()
	writeResource(t, filepath.Join(hookRoot, "shared", "check.sh"))
	hooks, err := Discover(hookRoot, KindHook, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	hook, _ := hooks.Resource("shared/check.sh")
	if _, err := globalOnly.StateAt(hook, client.Claude, ScopeGlobal); err == nil || !strings.Contains(err.Error(), "does not support") {
		t.Fatalf("hook global StateAt = %v, want unsupported scope error", err)
	}
}

func TestPrepareVerifyApplyAndRollbackMixedScopes(t *testing.T) {
	cmdRoot := t.TempDir()
	agentRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeResource(t, filepath.Join(cmdRoot, "shared", "deploy.md"))
	writeResource(t, filepath.Join(agentRoot, "shared", "architect.md"))

	registry := client.DefaultRegistry()
	cmds, err := Discover(cmdRoot, KindCommand, registry)
	if err != nil {
		t.Fatal(err)
	}
	agents, err := Discover(agentRoot, KindAgent, registry)
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := cmds.Resource("shared/deploy.md")
	agent, _ := agents.Resource("shared/architect.md")

	manager := NewManager(projectRoot, userHome, registry)
	// Pre-enable global agent so disabling it in the batch is also verified on rollback.
	if err := manager.Apply([]Operation{
		{Resource: agent, Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}

	prepared, err := manager.Prepare([]Operation{
		{Resource: cmd, Client: client.Claude, Scope: ScopeProject, Enabled: true},
		{Resource: cmd, Client: client.Pi, Scope: ScopeGlobal, Enabled: true},
		{Resource: agent, Client: client.Claude, Scope: ScopeProject, Enabled: true},
		{Resource: agent, Client: client.Claude, Scope: ScopeGlobal, Enabled: false},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(prepared.TargetPaths()) != 4 {
		t.Fatalf("TargetPaths() = %v, want 4 paths", prepared.TargetPaths())
	}
	if !prepared.Changed() {
		t.Fatal("prepared.Changed() = false, want true")
	}
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply: %v", err)
	}

	if state, _ := manager.StateAt(cmd, client.Claude, ScopeProject); state != StateEnabled {
		t.Fatalf("cmd claude project = %q, want enabled", state)
	}
	if state, _ := manager.StateAt(cmd, client.Pi, ScopeGlobal); state != StateEnabled {
		t.Fatalf("cmd pi global = %q, want enabled", state)
	}
	if state, _ := manager.StateAt(agent, client.Claude, ScopeProject); state != StateEnabled {
		t.Fatalf("agent claude project = %q, want enabled", state)
	}
	if state, _ := manager.StateAt(agent, client.Claude, ScopeGlobal); state != StateDisabled {
		t.Fatalf("agent claude global = %q, want disabled", state)
	}

	// Rollback restores EVERY change across both scopes.
	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	if state, _ := manager.StateAt(cmd, client.Claude, ScopeProject); state != StateDisabled {
		t.Fatalf("after rollback cmd claude project = %q, want disabled", state)
	}
	if state, _ := manager.StateAt(cmd, client.Pi, ScopeGlobal); state != StateDisabled {
		t.Fatalf("after rollback cmd pi global = %q, want disabled", state)
	}
	if state, _ := manager.StateAt(agent, client.Claude, ScopeProject); state != StateDisabled {
		t.Fatalf("after rollback agent claude project = %q, want disabled", state)
	}
	if state, _ := manager.StateAt(agent, client.Claude, ScopeGlobal); state != StateEnabled {
		t.Fatalf("after rollback agent claude global = %q, want enabled", state)
	}

	// No-op Prepare (disabling an already-disabled resource) reports Changed() == false.
	noop, err := manager.Prepare([]Operation{
		{Resource: cmd, Client: client.Claude, Scope: ScopeProject, Enabled: false},
	})
	if err != nil {
		t.Fatalf("Prepare(no-op): %v", err)
	}
	if noop.Changed() {
		t.Fatal("noop.Changed() = true, want false")
	}
	var nilPrepared *PreparedApply
	if nilPrepared.Changed() {
		t.Fatal("nil PreparedApply.Changed() = true, want false")
	}

	// Post-preflight drift is caught by Verify before Apply.
	prepared2, err := manager.Prepare([]Operation{
		{Resource: cmd, Client: client.Pi, Scope: ScopeGlobal, Enabled: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	target, err := manager.TargetPathAt(cmd, client.Pi, ScopeGlobal)
	if err != nil {
		t.Fatal(err)
	}
	writeResource(t, target)
	var conflictErr *linkprojection.ConflictError
	if err := prepared2.Verify(); !errors.As(err, &conflictErr) {
		t.Fatalf("Verify() after external drift = %v, want *linkprojection.ConflictError", err)
	}
}

func TestHookConflictPreventsPartialProjection(t *testing.T) {
	root := t.TempDir()
	userHome := t.TempDir()
	writeResource(t, filepath.Join(root, "shared", "first.sh"))
	writeResource(t, filepath.Join(root, "shared", "second.sh"))
	catalog, err := Discover(root, KindHook, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	conflict := filepath.Join(userHome, ".claude", "hooks", "second.sh")
	writeResource(t, conflict)
	operations := make([]Operation, 0, len(catalog.Resources))
	for _, resource := range catalog.Resources {
		operations = append(operations, Operation{Resource: resource, Client: client.Claude, Enabled: true})
	}

	err = NewManager(userHome, userHome, client.DefaultRegistry()).Apply(operations)
	if err == nil {
		t.Fatal("hook conflict unexpectedly succeeded")
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".claude", "hooks", "first.sh")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("hook conflict left a partial projection: %v", err)
	}
}

func TestDiscoverRejectsUnknownClientScope(t *testing.T) {
	root := t.TempDir()
	writeResource(t, filepath.Join(root, "unknown-only", "hook.sh"))
	if _, err := Discover(root, KindHook, client.DefaultRegistry()); err == nil {
		t.Fatal("unknown hook scope was accepted")
	}
}

func TestDiscoverRejectsBareClientScope(t *testing.T) {
	root := t.TempDir()
	writeResource(t, filepath.Join(root, "claude", "hook.sh"))
	if _, err := Discover(root, KindHook, client.DefaultRegistry()); err == nil {
		t.Fatal("bare client scope was accepted")
	}
}

func TestProjectScopeRejectsParentSymlinkEscapesOutsideProjectRoot(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	registry := client.DefaultRegistry()

	agentRoot := t.TempDir()
	cmdRoot := t.TempDir()
	hookRoot := t.TempDir()
	writeResource(t, filepath.Join(agentRoot, "shared", "reviewer.md"))
	writeResource(t, filepath.Join(cmdRoot, "shared", "deploy.md"))
	writeResource(t, filepath.Join(hookRoot, "shared", "check.sh"))

	agents, err := Discover(agentRoot, KindAgent, registry)
	if err != nil {
		t.Fatal(err)
	}
	cmds, err := Discover(cmdRoot, KindCommand, registry)
	if err != nil {
		t.Fatal(err)
	}
	hooksCat, err := Discover(hookRoot, KindHook, registry)
	if err != nil {
		t.Fatal(err)
	}
	agentRes, _ := agents.Resource("shared/reviewer.md")
	cmdRes, _ := cmds.Resource("shared/deploy.md")
	hookRes, _ := hooksCat.Resource("shared/check.sh")

	cases := []struct {
		name     string
		resource Resource
		subDir   string
		fileName string
	}{
		{name: "agent", resource: agentRes, subDir: "agents", fileName: "reviewer.md"},
		{name: "command", resource: cmdRes, subDir: "commands", fileName: "deploy.md"},
		{name: "hook", resource: hookRes, subDir: "hooks", fileName: "check.sh"},
	}

	for _, tc := range cases {
		t.Run(tc.name+" .claude -> outside", func(t *testing.T) {
			projectRoot := t.TempDir()
			userHome := t.TempDir()
			outside := t.TempDir()
			if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
				t.Fatal(err)
			}

			manager := NewManager(projectRoot, userHome, registry)
			if _, err := manager.StateAt(tc.resource, client.Claude, ScopeProject); err == nil || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("StateAt() = %v, want root escape error", err)
			}
			op := []Operation{{Resource: tc.resource, Client: client.Claude, Scope: ScopeProject, Enabled: true}}
			if _, err := manager.Prepare(op); err == nil || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("Prepare() = %v, want root escape error", err)
			}
			if err := manager.Apply(op); err == nil || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("Apply() = %v, want root escape error", err)
			}
			if _, err := os.Lstat(filepath.Join(outside, tc.subDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("escape wrote outside projectRoot: %v", err)
			}
		})

		t.Run(tc.name+" .claude/"+tc.subDir+" -> outside", func(t *testing.T) {
			projectRoot := t.TempDir()
			userHome := t.TempDir()
			outside := t.TempDir()
			if err := os.MkdirAll(filepath.Join(projectRoot, ".claude"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude", tc.subDir)); err != nil {
				t.Fatal(err)
			}

			manager := NewManager(projectRoot, userHome, registry)
			op := []Operation{{Resource: tc.resource, Client: client.Claude, Scope: ScopeProject, Enabled: true}}
			if err := manager.Apply(op); err == nil || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("Apply() = %v, want root escape error", err)
			}
			if _, err := os.Lstat(filepath.Join(outside, tc.fileName)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("escape wrote outside projectRoot: %v", err)
			}
		})

		t.Run(tc.name+" post-prepare symlink swap before Verify/Apply", func(t *testing.T) {
			projectRoot := t.TempDir()
			userHome := t.TempDir()
			outside := t.TempDir()
			manager := NewManager(projectRoot, userHome, registry)
			op := []Operation{{Resource: tc.resource, Client: client.Claude, Scope: ScopeProject, Enabled: true}}

			prepared, err := manager.Prepare(op)
			if err != nil {
				t.Fatalf("Prepare(): %v", err)
			}
			defer func() { _ = prepared.Close() }()
			if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
				t.Fatal(err)
			}

			var conflictErr *linkprojection.ConflictError
			if err := prepared.Verify(); !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("Verify() after swap = %v, want root escape *ConflictError", err)
			}
			if err := prepared.Apply(); !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("Apply() after swap = %v, want root escape *ConflictError", err)
			}
			if _, err := os.Lstat(filepath.Join(outside, tc.subDir)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("swap wrote outside projectRoot: %v", err)
			}
		})

		t.Run(tc.name+" post-prepare projectRoot swap cannot redirect Verify Apply Rollback or cleanup", func(t *testing.T) {
			base := t.TempDir()
			projectRoot := filepath.Join(base, "project")
			movedRoot := filepath.Join(base, "project-moved")
			outside := filepath.Join(base, "outside")
			userHome := t.TempDir()
			if err := os.MkdirAll(projectRoot, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(outside, 0o755); err != nil {
				t.Fatal(err)
			}

			// Plant matching target in outside to ensure neither Apply nor Rollback/cleanup touches outside.
			outsideTargetDir := filepath.Join(outside, ".claude", tc.subDir)
			if err := os.MkdirAll(outsideTargetDir, 0o755); err != nil {
				t.Fatal(err)
			}
			outsideSentinel := filepath.Join(outsideTargetDir, tc.fileName)
			if err := os.WriteFile(outsideSentinel, []byte("outside-sentinel\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			manager := NewManager(projectRoot, userHome, registry)
			op := []Operation{{Resource: tc.resource, Client: client.Claude, Scope: ScopeProject, Enabled: true}}
			prepared, err := manager.Prepare(op)
			if err != nil {
				t.Fatalf("Prepare(): %v", err)
			}
			defer func() { _ = prepared.Close() }()

			if err := os.Rename(projectRoot, movedRoot); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, projectRoot); err != nil {
				t.Fatal(err)
			}

			if err := prepared.Verify(); err != nil {
				t.Fatalf("Verify() after projectRoot swap: %v", err)
			}
			if err := prepared.Apply(); err != nil {
				t.Fatalf("Apply() after projectRoot swap: %v", err)
			}
			pinnedTarget := filepath.Join(movedRoot, ".claude", tc.subDir, tc.fileName)
			if got, linkErr := os.Readlink(pinnedTarget); linkErr != nil || filepath.Clean(got) != filepath.Clean(tc.resource.SourcePath) {
				t.Fatalf("pinned target symlink = (%q, %v), want %q", got, linkErr, tc.resource.SourcePath)
			}
			data, readErr := os.ReadFile(outsideSentinel)
			if readErr != nil || string(data) != "outside-sentinel\n" {
				t.Fatalf("outside sentinel modified by Apply: %q, %v", data, readErr)
			}

			if err := prepared.Rollback(); err != nil {
				t.Fatalf("Rollback() after projectRoot swap: %v", err)
			}
			if _, statErr := os.Lstat(pinnedTarget); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("pinned target survived Rollback: %v", statErr)
			}
			if _, statErr := os.Lstat(filepath.Join(movedRoot, ".claude")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("pinned created dirs survived Rollback cleanup: %v", statErr)
			}
			data, readErr = os.ReadFile(outsideSentinel)
			if readErr != nil || string(data) != "outside-sentinel\n" {
				t.Fatalf("outside sentinel damaged by Rollback: %q, %v", data, readErr)
			}
		})
	}
}

func TestGlobalScopeAllowsDotfileParentSymlinks(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	registry := client.DefaultRegistry()
	cmdRoot := t.TempDir()
	writeResource(t, filepath.Join(cmdRoot, "shared", "remember.md"))
	cmds, err := Discover(cmdRoot, KindCommand, registry)
	if err != nil {
		t.Fatal(err)
	}
	cmd, _ := cmds.Resource("shared/remember.md")

	projectRoot := t.TempDir()
	userHome := t.TempDir()
	dotfilesCommands := filepath.Join(t.TempDir(), "dotfiles", "claude", "commands")
	if err := os.MkdirAll(dotfilesCommands, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(userHome, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dotfilesCommands, filepath.Join(userHome, ".claude", "commands")); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(projectRoot, userHome, registry)
	if err := manager.Apply([]Operation{{Resource: cmd, Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("global Apply through dotfile symlink: %v", err)
	}
	if state, err := manager.StateAt(cmd, client.Claude, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("global StateAt through dotfile symlink = %q, %v; want enabled", state, err)
	}
	if _, err := os.Readlink(filepath.Join(dotfilesCommands, "remember.md")); err != nil {
		t.Fatalf("expected symlink inside dotfiles target dir: %v", err)
	}
	if err := manager.Apply([]Operation{{Resource: cmd, Client: client.Claude, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("global disable through dotfile symlink: %v", err)
	}
	if state, err := manager.StateAt(cmd, client.Claude, ScopeGlobal); err != nil || state != StateDisabled {
		t.Fatalf("global StateAt after disable = %q, %v; want disabled", state, err)
	}
}

func TestConcurrentStandaloneApplySerializesWithoutClobber(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	registry := client.DefaultRegistry()
	cmdRoot := t.TempDir()
	const count = 8
	for i := range count {
		writeResource(t, filepath.Join(cmdRoot, "shared", fmt.Sprintf("cmd-%02d.md", i)))
	}
	cmds, err := Discover(cmdRoot, KindCommand, registry)
	if err != nil {
		t.Fatal(err)
	}

	projectRoot := t.TempDir()
	userHome := t.TempDir()
	manager := NewManager(projectRoot, userHome, registry)

	// Concurrently enable distinct commands targeting the same project and global directories.
	start := make(chan struct{})
	errCh := make(chan error, count*2)
	var wg sync.WaitGroup
	for i := range count {
		res, ok := cmds.Resource(fmt.Sprintf("shared/cmd-%02d.md", i))
		if !ok {
			t.Fatalf("missing resource cmd-%02d", i)
		}
		for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
			wg.Add(1)
			go func(r Resource, s Scope) {
				defer wg.Done()
				<-start
				errCh <- manager.Apply([]Operation{{Resource: r, Client: client.Claude, Scope: s, Enabled: true}})
			}(res, scope)
		}
	}
	close(start)
	wg.Wait()
	close(errCh)

	for applyErr := range errCh {
		if applyErr != nil {
			t.Fatalf("concurrent Apply() error = %v", applyErr)
		}
	}
	for i := range count {
		res, _ := cmds.Resource(fmt.Sprintf("shared/cmd-%02d.md", i))
		for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
			if state, stateErr := manager.StateAt(res, client.Claude, scope); stateErr != nil || state != StateEnabled {
				t.Fatalf("state(%s, %s) = %q, %v; want enabled", res.ID, scope, state, stateErr)
			}
		}
	}

	// Verify PreparedApply stays lock-free when composed under an outer filelock
	// (matching plugin.Manager.Apply's lock invariant without self-deadlock).
	firstRes, _ := cmds.Resource("shared/cmd-00.md")
	lockDir := filepath.Join(projectRoot, ".claude", "commands")
	if err := filelock.WithExclusiveSet([]string{lockDir}, func() error {
		prepared, prepErr := manager.Prepare([]Operation{{Resource: firstRes, Client: client.Claude, Scope: ScopeProject, Enabled: false}})
		if prepErr != nil {
			return prepErr
		}
		if err := prepared.Verify(); err != nil {
			return err
		}
		if err := prepared.Apply(); err != nil {
			return err
		}
		return prepared.Rollback()
	}); err != nil {
		t.Fatalf("lock-free PreparedApply under outer filelock failed: %v", err)
	}
}

func TestScopeGlobalRollbackRetainsParentDirWhenSymlinkSwaps(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	root := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()
	writeResource(t, filepath.Join(root, "shared", "deploy.md"))

	catalog, err := Discover(root, KindCommand, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	cmd, ok := catalog.Resource("shared/deploy.md")
	if !ok {
		t.Fatal("shared/deploy.md not discovered")
	}

	claudeDir := filepath.Join(userHome, ".claude")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	commandsLink := filepath.Join(claudeDir, "commands")
	if err := os.Symlink(dirA, commandsLink); err != nil {
		t.Fatal(err)
	}

	manager := NewManager(projectRoot, userHome, client.DefaultRegistry())
	if err := manager.Apply([]Operation{{Resource: cmd, Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("initial global Apply(): %v", err)
	}
	linkA := filepath.Join(dirA, "deploy.md")
	if _, err := os.Readlink(linkA); err != nil {
		t.Fatalf("expected symlink in dirA %s: %v", linkA, err)
	}

	prepared, err := manager.Prepare([]Operation{{Resource: cmd, Client: client.Claude, Scope: ScopeGlobal, Enabled: false}})
	if err != nil {
		t.Fatalf("Prepare(disable global): %v", err)
	}
	defer func() { _ = prepared.Close() }()
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	if _, err := os.Lstat(linkA); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("linkA survived disable: %v", err)
	}

	// Redirect global commands symlink from dirA to dirB before Rollback.
	if err := os.Remove(commandsLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dirB, commandsLink); err != nil {
		t.Fatal(err)
	}

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	gotTarget, err := os.Readlink(linkA)
	if err != nil {
		t.Fatalf("expected restored link in dirA %s: %v", linkA, err)
	}
	if gotTarget != cmd.SourcePath {
		t.Fatalf("restored linkA target = %q, want %q", gotTarget, cmd.SourcePath)
	}
	if _, err := os.Lstat(filepath.Join(dirB, "deploy.md")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dirB should remain untouched on rollback, got lstat=%v", err)
	}
}

func writeResource(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("test\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}
