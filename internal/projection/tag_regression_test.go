package projection

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
)

func TestPlanAllowsDisablingSameNamedSkillsAndDeduplicatesSharedDirConflicts(t *testing.T) {
	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	writeSkill := func(dir, name string) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		body := "---\nname: " + name + "\ndescription: " + name + "\n---\n# " + name + "\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	writeSkill(filepath.Join(skillsRoot, "local", "shared", "alpha", "apple-design"), "apple-design")
	writeSkill(filepath.Join(skillsRoot, "local", "shared", "beta", "apple-design"), "apple-design")

	loaded, err := catalog.Load(skillsRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	alpha, ok := loaded.Skill("local-shared/alpha/apple-design")
	if !ok {
		t.Fatal("missing alpha skill")
	}
	beta, ok := loaded.Skill("local-shared/beta/apple-design")
	if !ok {
		t.Fatal("missing beta skill")
	}
	manager := NewWithUserHome(projectRoot, userHome, loaded)

	// Enabling both same-named skills across codex + agy (shared .agents/skills)
	// fails with a single deduplicated Conflict for .agents/skills/apple-design.
	err = manager.Apply([]Operation{
		{Skills: []catalog.Skill{alpha, beta}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{alpha, beta}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
	})
	var conflictErr *ConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("Apply duplicate enable err = %v, want ConflictError", err)
	}
	if len(conflictErr.Conflicts) != 1 {
		t.Fatalf("expected 1 deduplicated conflict, got %d: %#v", len(conflictErr.Conflicts), conflictErr.Conflicts)
	}
	if !strings.Contains(conflictErr.Conflicts[0].Reason, "multiple selected skills use the same name") {
		t.Fatalf("unexpected conflict reason: %#v", conflictErr.Conflicts[0])
	}

	// Enable alpha globally and beta in project for codex; disabling both in
	// project scope (as a tag disable does) must succeed and preserve global alpha.
	if err := manager.SetEnabledAt([]catalog.Skill{alpha}, catalog.ClientCodex, true, ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetEnabledAt([]catalog.Skill{beta}, catalog.ClientCodex, true, ScopeProject); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetEnabledAt([]catalog.Skill{alpha, beta}, catalog.ClientCodex, false, ScopeProject); err != nil {
		t.Fatalf("disable same-named skills in project scope failed: %v", err)
	}
	if state, err := manager.StateAt(beta, catalog.ClientCodex, ScopeProject); err != nil || state != StateDisabled {
		t.Fatalf("beta project state = %q err=%v, want disabled", state, err)
	}
	if state, err := manager.StateAt(alpha, catalog.ClientCodex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("alpha global state = %q err=%v, want enabled", state, err)
	}
}

func TestPeerGloballyLockedOnlyMatchesEnabledGlobalState(t *testing.T) {
	_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "wiki")
	skill := loaded.Sources[0].Skills[0]
	codexGlobal := filepath.Join(userHome, ".agents", "skills", "wiki")
	if err := os.MkdirAll(filepath.Dir(codexGlobal), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Unmanaged directory at codex global path -> StateConflict, NOT globally locked.
	if err := os.MkdirAll(codexGlobal, 0o755); err != nil {
		t.Fatal(err)
	}
	locked, err := manager.PeerGloballyLocked(skill, catalog.ClientAgy)
	if err != nil {
		t.Fatalf("PeerGloballyLocked unmanaged dir: %v", err)
	}
	if locked {
		t.Fatal("PeerGloballyLocked returned true for unmanaged global directory (StateConflict)")
	}
	if err := os.RemoveAll(codexGlobal); err != nil {
		t.Fatal(err)
	}

	// 2. Broken symlink at codex global path -> StateBroken, NOT globally locked.
	if err := os.Symlink(filepath.Join(userHome, "does-not-exist"), codexGlobal); err != nil {
		t.Fatal(err)
	}
	locked, err = manager.PeerGloballyLocked(skill, catalog.ClientAgy)
	if err != nil {
		t.Fatalf("PeerGloballyLocked broken symlink: %v", err)
	}
	if locked {
		t.Fatal("PeerGloballyLocked returned true for broken global symlink (StateBroken)")
	}
	if err := os.Remove(codexGlobal); err != nil {
		t.Fatal(err)
	}

	// 3. Managed global symlink -> StateEnabled, IS globally locked.
	if err := manager.SetEnabledAt([]catalog.Skill{skill}, catalog.ClientCodex, true, ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	locked, err = manager.PeerGloballyLocked(skill, catalog.ClientAgy)
	if err != nil || !locked {
		t.Fatalf("PeerGloballyLocked global enabled = (%v, %v), want (true, nil)", locked, err)
	}

	// 4. Duplicate (both global and project symlinks for codex) -> still IS globally locked.
	projectLink := filepath.Join(projectRoot, ".agents", "skills", "wiki")
	if err := os.MkdirAll(filepath.Dir(projectLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skill.Path, projectLink); err != nil {
		t.Fatal(err)
	}
	if state, err := manager.StateAt(skill, catalog.ClientCodex, ScopeProject); err != nil || state != StateDuplicate {
		t.Fatalf("codex state = %q err=%v, want duplicate", state, err)
	}
	locked, err = manager.PeerGloballyLocked(skill, catalog.ClientAgy)
	if err != nil || !locked {
		t.Fatalf("PeerGloballyLocked duplicate = (%v, %v), want (true, nil)", locked, err)
	}
}
