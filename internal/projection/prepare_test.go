package projection

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
)

func readDirTreeBytes(t *testing.T, root string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		files[filepath.ToSlash(rel)] = data
		return nil
	})
	if err != nil {
		t.Fatalf("read dir tree %s: %v", root, err)
	}
	return files
}

func assertHasStashEntry(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".skills-switch-stash-") {
			return
		}
	}
	t.Fatalf("expected retained .skills-switch-stash-* entry in %s before Finalize", dir)
}

func TestPreparedApplySymlinksAndManagedCopiesRollbackAndFinalize(t *testing.T) {
	_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "alpha")
	skill := loaded.Sources[0].Skills[0]

	// 1. Enable across Claude (symlink), Codex (symlink), and Agy (managed copy
	// sharing .agents/skills with Codex), then roll back cleanly.
	enableOps := []Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
	}
	prepared, err := manager.Plan(enableOps)
	if err != nil {
		t.Fatalf("Plan(enable): %v", err)
	}
	if !prepared.Changed() {
		t.Fatal("Plan(enable).Changed() = false, want true")
	}
	wantDirs := []string{
		canonicalPath(filepath.Join(projectRoot, ".agents", "skills")),
		canonicalPath(filepath.Join(projectRoot, ".claude", "skills")),
		canonicalPath(filepath.Join(userHome, ".agents", "skills")),
		canonicalPath(filepath.Join(userHome, ".claude", "skills")),
		canonicalPath(filepath.Join(userHome, ".gemini", "config", "skills")),
	}
	sort.Strings(wantDirs)
	if got := prepared.TargetPaths(); !reflect.DeepEqual(got, wantDirs) {
		t.Fatalf("TargetPaths() = %v, want %v", got, wantDirs)
	}
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(): %v", err)
	}

	claudeSlot := filepath.Join(projectRoot, ".claude", "skills", "alpha")
	agentsSlot := filepath.Join(projectRoot, ".agents", "skills", "alpha")
	assertMissing(t, claudeSlot)
	assertMissing(t, agentsSlot)

	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	assertLinkTarget(t, claudeSlot, skill.Path)
	if state, err := manager.State(skill, catalog.ClientAgy); err != nil || state != StateEnabled {
		t.Fatalf("agy state after Apply = %q, %v; want enabled", state, err)
	}

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	assertMissing(t, claudeSlot)
	assertMissing(t, agentsSlot)
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".agents", "skills"))
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".claude", "skills"))

	// 2. Materialize and finalize an enable, then disable via 2PC and verify
	// copy stashes are retained until Rollback restores them byte-for-byte.
	if err := manager.Apply(enableOps); err != nil {
		t.Fatalf("Apply(enableOps): %v", err)
	}
	originalCopy := readDirTreeBytes(t, agentsSlot)

	disableOps := []Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: false, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: false, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: false, Scope: ScopeProject},
	}
	preparedDisable, err := manager.Plan(disableOps)
	if err != nil {
		t.Fatalf("Plan(disable): %v", err)
	}
	if err := preparedDisable.Apply(); err != nil {
		t.Fatalf("Apply(disable): %v", err)
	}
	assertMissing(t, claudeSlot)
	assertMissing(t, agentsSlot)
	assertHasStashEntry(t, filepath.Join(projectRoot, ".agents", "skills"))

	if err := preparedDisable.Rollback(); err != nil {
		t.Fatalf("Rollback(disable): %v", err)
	}
	assertLinkTarget(t, claudeSlot, skill.Path)
	restoredCopy := readDirTreeBytes(t, agentsSlot)
	if !reflect.DeepEqual(restoredCopy, originalCopy) {
		t.Fatalf("restored managed copy differs from original:\ngot:  %v\nwant: %v", restoredCopy, originalCopy)
	}
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".agents", "skills"))

	// 3. Re-run disable with Finalize and confirm stashes are removed and
	// post-Finalize Rollback is rejected.
	preparedFinalize, err := manager.Plan(disableOps)
	if err != nil {
		t.Fatalf("Plan(disable finalize): %v", err)
	}
	if err := preparedFinalize.Apply(); err != nil {
		t.Fatalf("Apply(disable finalize): %v", err)
	}
	assertHasStashEntry(t, filepath.Join(projectRoot, ".agents", "skills"))
	if err := preparedFinalize.Finalize(); err != nil {
		t.Fatalf("Finalize(): %v", err)
	}
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".agents", "skills"))
	if err := preparedFinalize.Rollback(); err == nil {
		t.Fatal("Rollback() after Finalize() = nil, want error")
	}
}

func TestPreparedApplyGlobalAutoPromotionRollback(t *testing.T) {
	_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "promo")
	skill := loaded.Sources[0].Skills[0]

	// Start with project projections on Claude (symlink) and Codex+Agy (managed copy).
	if err := manager.Apply([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
	}); err != nil {
		t.Fatalf("setup project projections: %v", err)
	}

	claudeProject := filepath.Join(projectRoot, ".claude", "skills", "promo")
	agentsProject := filepath.Join(projectRoot, ".agents", "skills", "promo")
	claudeGlobal := filepath.Join(userHome, ".claude", "skills", "promo")
	codexGlobal := filepath.Join(userHome, ".agents", "skills", "promo")
	agyGlobal := filepath.Join(userHome, ".gemini", "config", "skills", "promo")
	originalCopy := readDirTreeBytes(t, agentsProject)

	prepared, err := manager.Plan([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeGlobal},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeGlobal},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeGlobal},
	})
	if err != nil {
		t.Fatalf("Plan(global promote): %v", err)
	}

	// TargetPaths must include BOTH project and global directories so outer
	// locking protects auto-promotion's project-side removal too.
	wantDirs := []string{
		canonicalPath(filepath.Join(projectRoot, ".agents", "skills")),
		canonicalPath(filepath.Join(projectRoot, ".claude", "skills")),
		canonicalPath(filepath.Join(userHome, ".agents", "skills")),
		canonicalPath(filepath.Join(userHome, ".claude", "skills")),
		canonicalPath(filepath.Join(userHome, ".gemini", "config", "skills")),
	}
	sort.Strings(wantDirs)
	if got := prepared.TargetPaths(); !reflect.DeepEqual(got, wantDirs) {
		t.Fatalf("TargetPaths() = %v, want %v", got, wantDirs)
	}

	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	assertMissing(t, claudeProject)
	assertMissing(t, agentsProject)
	assertLinkTarget(t, claudeGlobal, skill.Path)
	assertLinkTarget(t, codexGlobal, skill.Path)
	assertLinkTarget(t, agyGlobal, skill.Path)
	assertHasStashEntry(t, filepath.Join(projectRoot, ".agents", "skills"))

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	assertMissing(t, claudeGlobal)
	assertMissing(t, codexGlobal)
	assertMissing(t, agyGlobal)
	assertLinkTarget(t, claudeProject, skill.Path)
	restoredCopy := readDirTreeBytes(t, agentsProject)
	if !reflect.DeepEqual(restoredCopy, originalCopy) {
		t.Fatalf("restored promoted copy differs from original:\ngot:  %v\nwant: %v", restoredCopy, originalCopy)
	}
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".agents", "skills"))
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".claude", "skills"))
}

func TestPreparedApplyVerifyDetectsPostPlanConflicts(t *testing.T) {
	t.Run("external unmanaged entry created at planned slot", func(t *testing.T) {
		_, projectRoot, _, loaded, manager := setupCopyTestCatalog(t, "alpha")
		skill := loaded.Sources[0].Skills[0]

		prepared, err := manager.Plan([]Operation{
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeProject},
		})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		conflictSlot := filepath.Join(projectRoot, ".claude", "skills", "alpha")
		if err := os.MkdirAll(conflictSlot, 0o755); err != nil {
			t.Fatal(err)
		}

		err = prepared.Verify()
		var conflict *ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("Verify() error = %v, want *ConflictError", err)
		}
		if err := prepared.Apply(); !errors.As(err, &conflict) {
			t.Fatalf("Apply() error = %v, want *ConflictError", err)
		}
		assertMissing(t, filepath.Join(projectRoot, ".agents", "skills", "alpha"))
	})

	t.Run("global projection created between Plan and Verify", func(t *testing.T) {
		_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "alpha")
		skill := loaded.Sources[0].Skills[0]

		prepared, err := manager.Plan([]Operation{
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		globalDir := filepath.Join(userHome, ".claude", "skills")
		if err := os.MkdirAll(globalDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skill.Path, filepath.Join(globalDir, "alpha")); err != nil {
			t.Fatal(err)
		}

		err = prepared.Verify()
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Verify() error = %v, want ConflictError mentioning globally configured", err)
		}
		if err := prepared.Apply(); !errors.As(err, &conflict) {
			t.Fatalf("Apply() error = %v, want *ConflictError", err)
		}
		assertMissing(t, filepath.Join(projectRoot, ".claude", "skills", "alpha"))
	})
}

func TestPreparedApplyRollbackPreservesConcurrentExternalEdit(t *testing.T) {
	_, projectRoot, _, loaded, manager := setupCopyTestCatalog(t, "alpha")
	skill := loaded.Sources[0].Skills[0]

	prepared, err := manager.Plan([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeProject},
	})
	if err != nil {
		t.Fatalf("Plan(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}

	// External actor replaces Claude's symlink with a user-owned directory.
	claudeSlot := filepath.Join(projectRoot, ".claude", "skills", "alpha")
	if err := os.Remove(claudeSlot); err != nil {
		t.Fatal(err)
	}
	customFile := filepath.Join(claudeSlot, "custom.txt")
	if err := os.MkdirAll(claudeSlot, 0o755); err != nil {
		t.Fatal(err)
	}
	wantCustom := []byte("user content")
	if err := os.WriteFile(customFile, wantCustom, 0o644); err != nil {
		t.Fatal(err)
	}

	err = prepared.Rollback()
	if err == nil || !strings.Contains(err.Error(), "preserve concurrently changed target") {
		t.Fatalf("Rollback() error = %v, want concurrent-change refusal", err)
	}
	// External directory is untouched while Codex's symlink is rolled back.
	gotCustom, readErr := os.ReadFile(customFile)
	if readErr != nil || !bytes.Equal(gotCustom, wantCustom) {
		t.Fatalf("external file = %q, %v; want %q", gotCustom, readErr, wantCustom)
	}
	assertMissing(t, filepath.Join(projectRoot, ".agents", "skills", "alpha"))
}

func TestPreparedApplyStateMachineGuardsAndEmptyPlan(t *testing.T) {
	_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "alpha")
	skill := loaded.Sources[0].Skills[0]

	empty, err := manager.Plan(nil)
	if err != nil {
		t.Fatalf("Plan(nil): %v", err)
	}
	if empty.Changed() {
		t.Fatal("Plan(nil).Changed() = true, want false")
	}
	if got := empty.TargetPaths(); len(got) != 0 {
		t.Fatalf("Plan(nil).TargetPaths() = %v, want empty", got)
	}
	if err := empty.Verify(); err != nil {
		t.Fatalf("empty.Verify(): %v", err)
	}
	if err := empty.Apply(); err != nil {
		t.Fatalf("empty.Apply(): %v", err)
	}
	if err := empty.Apply(); err == nil {
		t.Fatal("second Apply() = nil, want error")
	}
	if err := empty.Verify(); err == nil {
		t.Fatal("Verify() after Apply() = nil, want error")
	}
	if err := empty.Finalize(); err != nil {
		t.Fatalf("empty.Finalize(): %v", err)
	}
	if err := empty.Finalize(); err != nil {
		t.Fatalf("idempotent empty.Finalize(): %v", err)
	}

	// Global-only manager without projectRoot must succeed for ScopeGlobal without
	// touching any relative project path, and refuse ScopeProject explicitly.
	globalOnly := NewWithUserHome("", userHome, loaded)
	if _, err := globalOnly.Plan([]Operation{{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject}}); err == nil {
		t.Fatal("ScopeProject with empty projectRoot = nil, want error")
	}
	globalPlan, err := globalOnly.Plan([]Operation{{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeGlobal}})
	if err != nil {
		t.Fatalf("ScopeGlobal with empty projectRoot: %v", err)
	}
	if err := globalPlan.Apply(); err != nil {
		t.Fatalf("globalPlan.Apply(): %v", err)
	}
	if err := globalPlan.Rollback(); err != nil {
		t.Fatalf("globalPlan.Rollback(): %v", err)
	}
	if err := globalPlan.Rollback(); err != nil {
		t.Fatalf("idempotent globalPlan.Rollback(): %v", err)
	}
	if globalOnly.SupportsScope(client.Claude, ScopeProject) {
		t.Fatal("SupportsScope(Claude, ScopeProject) = true with empty projectRoot, want false")
	}
}

func TestConcurrentStandaloneApplySerializesWithoutClobber(t *testing.T) {
	_, _, _, loaded, manager := setupCopyTestCatalog(t, "s1", "s2", "s3", "s4", "s5", "s6")
	var skills []catalog.Skill
	for _, src := range loaded.Sources {
		skills = append(skills, src.Skills...)
	}
	if len(skills) != 6 {
		t.Fatalf("expected 6 skills, got %d", len(skills))
	}

	// Launch concurrent goroutines enabling distinct skills into both symlink-mode
	// (Claude) and copy-mode (Agy) project directories simultaneously, plus global
	// auto-promotion on one skill to exercise cross-scope lock sets.
	start := make(chan struct{})
	errCh := make(chan error, len(skills)*2)
	var wg sync.WaitGroup
	for _, skill := range skills {
		wg.Add(2)
		go func(s catalog.Skill) {
			defer wg.Done()
			<-start
			errCh <- manager.Apply([]Operation{{
				Skills:  []catalog.Skill{s},
				Client:  catalog.ClientClaude,
				Enabled: true,
				Scope:   ScopeProject,
			}})
		}(skill)
		go func(s catalog.Skill) {
			defer wg.Done()
			<-start
			errCh <- manager.Apply([]Operation{{
				Skills:  []catalog.Skill{s},
				Client:  catalog.ClientAgy,
				Enabled: true,
				Scope:   ScopeProject,
			}})
		}(skill)
	}
	close(start)
	wg.Wait()
	close(errCh)

	for applyErr := range errCh {
		if applyErr != nil {
			t.Fatalf("concurrent Apply() error = %v", applyErr)
		}
	}

	for _, skill := range skills {
		if state, err := manager.StateAt(skill, catalog.ClientClaude, ScopeProject); err != nil || state != StateEnabled {
			t.Fatalf("Claude state(%s) = %q, %v; want enabled", skill.Name, state, err)
		}
		if state, err := manager.StateAt(skill, catalog.ClientAgy, ScopeProject); err != nil || state != StateEnabled {
			t.Fatalf("Agy state(%s) = %q, %v; want enabled", skill.Name, state, err)
		}
	}

	// Verify Plan/Verify/Apply/Rollback/Finalize stay lock-free when composed
	// under an outer filelock.WithExclusiveSet (matching plugin.Manager.Apply).
	lockDirs, err := manager.LockPathsForOps([]Operation{{
		Skills:  []catalog.Skill{skills[0]},
		Client:  catalog.ClientClaude,
		Enabled: true,
		Scope:   ScopeGlobal,
	}})
	if err != nil {
		t.Fatalf("lockPaths(): %v", err)
	}
	if err := filelock.WithExclusiveSet(lockDirs, func() error {
		prepared, planErr := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skills[0]},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if planErr != nil {
			return planErr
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

func TestRetireAndRemoveRollbackOnFailure(t *testing.T) {
	_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "alpha")
	skill := loaded.Sources[0].Skills[0]

	if err := manager.Apply([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientPi, Enabled: true, Scope: ScopeGlobal},
	}); err != nil {
		t.Fatalf("setup Apply(): %v", err)
	}

	claudeSlot := filepath.Join(projectRoot, ".claude", "skills", "alpha")
	agentsSlot := filepath.Join(projectRoot, ".agents", "skills", "alpha")
	piGlobal := filepath.Join(userHome, ".pi", "agent", "skills", "alpha")
	originalCopy := readDirTreeBytes(t, agentsSlot)

	sentinelErr := errors.New("simulated ssot remove failure")
	warnings, err := manager.RetireAndRemove(manager.DisableEverywhere([]catalog.Skill{skill}), skill.Path, func() (func() error, error) {
		return nil, sentinelErr
	})
	if len(warnings) != 0 {
		t.Fatalf("RetireAndRemove() warnings = %v, want empty", warnings)
	}
	if !errors.Is(err, sentinelErr) {
		t.Fatalf("RetireAndRemove() error = %v, want %v", err, sentinelErr)
	}

	// All retired projections must be restored cleanly inside the lock.
	assertLinkTarget(t, claudeSlot, skill.Path)
	assertLinkTarget(t, piGlobal, skill.Path)
	restoredCopy := readDirTreeBytes(t, agentsSlot)
	if !reflect.DeepEqual(restoredCopy, originalCopy) {
		t.Fatalf("restored managed copy differs after failed remove:\ngot:  %v\nwant: %v", restoredCopy, originalCopy)
	}
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".agents", "skills"))
	if _, statErr := os.Stat(filepath.Join(skill.Path, "SKILL.md")); statErr != nil {
		t.Fatalf("SSOT SKILL.md unexpectedly missing: %v", statErr)
	}
}

func TestConcurrentRetireAndRemoveAndEnableLeavesNoOrphanedProjections(t *testing.T) {
	runCase := func(t *testing.T, groupDelete bool) {
		t.Helper()
		for iter := range 10 {
			skillsRoot := t.TempDir()
			projectRoot := t.TempDir()
			userHome := t.TempDir()

			groupDir := filepath.Join(skillsRoot, "local", "shared", "bundle")
			skillDir := filepath.Join(groupDir, "alpha")
			if !groupDelete {
				skillDir = filepath.Join(skillsRoot, "local", "shared", "alpha")
			}
			if err := os.MkdirAll(skillDir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: alpha\ndescription: Test alpha\n---\n# alpha\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			loaded, err := catalog.Load(skillsRoot, client.DefaultRegistry())
			if err != nil {
				t.Fatalf("iter %d catalog.Load: %v", iter, err)
			}
			manager := NewWithUserHome(projectRoot, userHome, loaded)
			skill := loaded.Sources[0].Skills[0]
			ssotPath := skill.Path
			if groupDelete {
				ssotPath = loaded.Sources[0].Path
			}

			// Alternate initial state: half start enabled, half start disabled.
			if iter%2 == 0 {
				if err := manager.Apply([]Operation{
					{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
				}); err != nil {
					t.Fatalf("iter %d pre-enable: %v", iter, err)
				}
			}

			start := make(chan struct{})
			var wg sync.WaitGroup
			var retireErr, enableErr error

			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				_, retireErr = manager.RetireAndRemove(
					manager.DisableEverywhere(loaded.Sources[0].Skills),
					ssotPath,
					func() (func() error, error) { return catalog.StageRemoveLocalResource(loaded.Root, ssotPath) },
				)
			}()
			go func() {
				defer wg.Done()
				<-start
				enableErr = manager.Apply([]Operation{
					{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
					{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
				})
			}()
			close(start)
			wg.Wait()

			if retireErr != nil {
				t.Fatalf("iter %d RetireAndRemove() failed: %v (enableErr=%v)", iter, retireErr, enableErr)
			}
			if _, statErr := os.Lstat(ssotPath); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("iter %d SSOT %s survived deletion: %v", iter, ssotPath, statErr)
			}
			assertMissing(t, filepath.Join(projectRoot, ".claude", "skills", "alpha"))
			assertMissing(t, filepath.Join(projectRoot, ".agents", "skills", "alpha"))
			assertMissing(t, filepath.Join(userHome, ".claude", "skills", "alpha"))
			assertMissing(t, filepath.Join(userHome, ".agents", "skills", "alpha"))
			assertMissing(t, filepath.Join(userHome, ".gemini", "config", "skills", "alpha"))
			_ = enableErr // enableErr may be nil (if enable ran before delete) or ConflictError (if delete ran first).
		}
	}

	t.Run("single skill delete", func(t *testing.T) {
		runCase(t, false)
	})
	t.Run("group delete", func(t *testing.T) {
		runCase(t, true)
	})
}

func TestPreparedApplyVerifyFailsOnDeletedSSOT(t *testing.T) {
	_, _, _, loaded, manager := setupCopyTestCatalog(t, "alpha")
	skill := loaded.Sources[0].Skills[0]

	// Pre-enable on Claude so a re-enable produces zero slotChanges, yet Verify
	// must still reject concurrent SSOT deletion.
	enableOp := []Operation{{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject}}
	if err := manager.Apply(enableOp); err != nil {
		t.Fatalf("pre-enable: %v", err)
	}

	prepared, err := manager.Plan(enableOp)
	if err != nil {
		t.Fatalf("Plan(): %v", err)
	}
	if err := os.Remove(filepath.Join(skill.Path, "SKILL.md")); err != nil {
		t.Fatal(err)
	}

	err = prepared.Verify()
	var conflict *ConflictError
	if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "source SKILL.md") {
		t.Fatalf("Verify() after SSOT deletion = %v, want *ConflictError mentioning source SKILL.md", err)
	}
}

func TestPreparedApplyMutatesPath(t *testing.T) {
	var nilPrepared *PreparedApply
	if nilPrepared.MutatesPath("/tmp/anything") {
		t.Fatal("nil PreparedApply.MutatesPath() = true, want false")
	}

	_, projectRoot, _, loaded, manager := setupCopyTestCatalog(t, "alpha")
	skill := loaded.Sources[0].Skills[0]

	// Enable ONLY Claude (not Codex/Agy), then check MutatesPath does not
	// false-positive on a sibling client slot whose symlink points to the same SSOT.
	claudePlan, err := manager.Plan([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
	})
	if err != nil {
		t.Fatalf("Plan(claude enable): %v", err)
	}
	if claudePlan.MutatesPath("") {
		t.Fatal("MutatesPath(\"\") = true, want false")
	}
	claudeTarget := filepath.Join(projectRoot, ".claude", "skills", "alpha")
	agentsTarget := filepath.Join(projectRoot, ".agents", "skills", "alpha")
	if !claudePlan.MutatesPath(claudeTarget) {
		t.Fatalf("MutatesPath(%s) = false, want true", claudeTarget)
	}
	if claudePlan.MutatesPath(agentsTarget) {
		t.Fatalf("MutatesPath(%s) = true, want false", agentsTarget)
	}
	if err := claudePlan.Apply(); err != nil {
		t.Fatalf("Apply(claude): %v", err)
	}
	_ = claudePlan.Finalize()

	// Create an identical symlink in .agents/skills pointing to the same SSOT
	// skill and verify MutatesPath for a Claude-only disable does NOT match .agents.
	if err := os.MkdirAll(filepath.Dir(agentsTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skill.Path, agentsTarget); err != nil {
		t.Fatal(err)
	}
	claudeDisablePlan, err := manager.Plan([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: false, Scope: ScopeProject},
	})
	if err != nil {
		t.Fatalf("Plan(claude disable): %v", err)
	}
	if !claudeDisablePlan.MutatesPath(claudeTarget) {
		t.Fatalf("MutatesPath(%s) on disable = false, want true", claudeTarget)
	}
	if claudeDisablePlan.MutatesPath(agentsTarget) {
		t.Fatalf("MutatesPath(%s) matched sibling symlink sharing same SSOT target", agentsTarget)
	}

	// Clean up agentsTarget symlink and test broken managed copy disable (R2-S5 seam).
	if err := os.Remove(agentsTarget); err != nil {
		t.Fatal(err)
	}
	if err := manager.Apply([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
	}); err != nil {
		t.Fatalf("Apply(agy enable): %v", err)
	}
	// Break the source via a dangling internal symlink so Health/State reports StateBroken,
	// while the managed copy itself remains intact and removable.
	if err := os.Symlink("missing-target", filepath.Join(skill.Path, "broken-link")); err != nil {
		t.Fatal(err)
	}
	if state, err := manager.StateAt(skill, catalog.ClientAgy, ScopeProject); err != nil || state != StateBroken {
		t.Fatalf("Agy state with broken source = %q, %v; want broken", state, err)
	}
	agyDisablePlan, err := manager.Plan([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: false, Scope: ScopeProject},
	})
	if err != nil {
		t.Fatalf("Plan(agy disable broken): %v", err)
	}
	if !agyDisablePlan.Changed() {
		t.Fatal("agyDisablePlan.Changed() = false, want true")
	}
	if !agyDisablePlan.MutatesPath(agentsTarget) {
		t.Fatalf("MutatesPath(%s) for broken copy disable = false, want true", agentsTarget)
	}

	// Parent symlink alias also matches.
	aliasRoot := filepath.Join(t.TempDir(), "proj-alias")
	if err := os.Symlink(projectRoot, aliasRoot); err != nil {
		t.Fatal(err)
	}
	aliasTarget := filepath.Join(aliasRoot, ".agents", "skills", "alpha")
	if !agyDisablePlan.MutatesPath(aliasTarget) {
		t.Fatalf("MutatesPath(%s) via parent symlink alias = false, want true", aliasTarget)
	}
}

func TestRetireAndRemovePreservesSSOTSkillMDWhenParentDirIsReadOnly(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 parent enforcement requires non-root POSIX")
	}

	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	groupDir := filepath.Join(skillsRoot, "local", "shared", "core")
	skillDir := filepath.Join(groupDir, "alpha")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillMD := filepath.Join(skillDir, "SKILL.md")
	wantContent := "---\nname: alpha\ndescription: Must survive failed remove\n---\n# alpha\n"
	if err := os.WriteFile(skillMD, []byte(wantContent), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := catalog.Load(skillsRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("catalog.Load(): %v", err)
	}
	manager := NewWithUserHome(projectRoot, userHome, loaded)
	skill := loaded.Sources[0].Skills[0]

	if err := manager.Apply([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientPi, Enabled: true, Scope: ScopeGlobal},
	}); err != nil {
		t.Fatalf("setup Apply(): %v", err)
	}

	claudeSlot := filepath.Join(projectRoot, ".claude", "skills", "alpha")
	agentsSlot := filepath.Join(projectRoot, ".agents", "skills", "alpha")
	piGlobal := filepath.Join(userHome, ".pi", "agent", "skills", "alpha")
	originalCopy := readDirTreeBytes(t, agentsSlot)

	if err := os.Chmod(groupDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(groupDir, 0o755) })

	warnings, err := manager.RetireAndRemove(manager.DisableEverywhere([]catalog.Skill{skill}), skill.Path, func() (func() error, error) {
		return catalog.StageRemoveLocalResource(loaded.Root, skill.Path)
	})
	if err == nil {
		t.Fatal("RetireAndRemove() succeeded despite read-only SSOT parent directory")
	}
	if len(warnings) != 0 {
		t.Fatalf("RetireAndRemove() warnings = %v, want empty on stage failure", warnings)
	}

	assertLinkTarget(t, claudeSlot, skill.Path)
	assertLinkTarget(t, piGlobal, skill.Path)
	if gotCopy := readDirTreeBytes(t, agentsSlot); !reflect.DeepEqual(gotCopy, originalCopy) {
		t.Fatalf("rolled back copy differs after failed remove")
	}

	gotSkillMD, readErr := os.ReadFile(skillMD)
	if readErr != nil {
		t.Fatalf("SSOT SKILL.md destroyed during failed RetireAndRemove: %v", readErr)
	}
	if string(gotSkillMD) != wantContent {
		t.Fatalf("SSOT SKILL.md = %q, want %q", gotSkillMD, wantContent)
	}
	assertNoStagingEntries(t, groupDir)
}

func TestRetireAndRemoveCommitsStageAndWarnsWhenCleanupFailsWithoutDanglingSibling(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 enforcement requires non-root POSIX")
	}

	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	scopeRoot := filepath.Join(skillsRoot, "local", "shared")
	groupDir := filepath.Join(scopeRoot, "core")
	alphaDir := filepath.Join(groupDir, "alpha")
	betaDir := filepath.Join(groupDir, "beta")
	for _, entry := range []struct {
		dir  string
		name string
	}{
		{alphaDir, "alpha"},
		{betaDir, "beta"},
	} {
		if err := os.MkdirAll(entry.dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(entry.dir, "SKILL.md"), []byte("---\nname: "+entry.name+"\ndescription: Test.\n---\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	t.Cleanup(func() {
		_ = filepath.WalkDir(scopeRoot, func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})

	loaded, err := catalog.Load(skillsRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("catalog.Load(): %v", err)
	}
	manager := NewWithUserHome(projectRoot, userHome, loaded)
	skills := loaded.Sources[0].Skills
	if len(skills) != 2 {
		t.Fatalf("loaded skills = %d, want 2", len(skills))
	}

	if err := manager.Apply([]Operation{
		{Skills: skills, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeProject},
		{Skills: skills, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
		{Skills: skills, Client: catalog.ClientPi, Enabled: true, Scope: ScopeGlobal},
	}); err != nil {
		t.Fatalf("setup Apply(): %v", err)
	}

	if err := os.Chmod(alphaDir, 0o555); err != nil {
		t.Fatal(err)
	}

	warnings, err := manager.RetireAndRemove(manager.DisableEverywhere(skills), groupDir, func() (func() error, error) {
		return catalog.StageRemoveLocalResource(loaded.Root, groupDir)
	})
	if err != nil {
		t.Fatalf("RetireAndRemove() error = %v, want nil with warning", err)
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], ".skills-switch-rm-") {
		t.Fatalf("RetireAndRemove() warnings = %v, want warning naming staging dir", warnings)
	}

	if _, statErr := os.Lstat(groupDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("groupDir survived or was restored after staged remove: %v", statErr)
	}
	for _, name := range []string{"alpha", "beta"} {
		assertMissing(t, filepath.Join(projectRoot, ".claude", "skills", name))
		assertMissing(t, filepath.Join(projectRoot, ".agents", "skills", name))
		assertMissing(t, filepath.Join(userHome, ".pi", "agent", "skills", name))
	}
	assertNoStagingEntries(t, filepath.Join(projectRoot, ".agents", "skills"))
}

func TestRetireAndRemoveWarnsWhenFinalizeStashCleanupFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 enforcement requires non-root POSIX")
	}

	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	skillDir := filepath.Join(skillsRoot, "local", "shared", "alpha")
	subDir := filepath.Join(skillDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: alpha\ndescription: Test.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(subDir, "data.txt"), []byte("payload\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	loaded, err := catalog.Load(skillsRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatalf("catalog.Load(): %v", err)
	}
	manager := NewWithUserHome(projectRoot, userHome, loaded)
	skill := loaded.Sources[0].Skills[0]

	if err := manager.Apply([]Operation{
		{Skills: []catalog.Skill{skill}, Client: catalog.ClientAgy, Enabled: true, Scope: ScopeProject},
	}); err != nil {
		t.Fatalf("setup Apply(): %v", err)
	}

	copyDir := filepath.Join(projectRoot, ".agents", "skills", "alpha")
	copySub := filepath.Join(copyDir, "sub")
	t.Cleanup(func() {
		_ = filepath.WalkDir(filepath.Join(projectRoot, ".agents"), func(path string, d os.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})
	if err := os.Chmod(copySub, 0o555); err != nil {
		t.Fatal(err)
	}

	warnings, err := manager.RetireAndRemove(manager.DisableEverywhere([]catalog.Skill{skill}), skill.Path, func() (func() error, error) {
		return catalog.StageRemoveLocalResource(loaded.Root, skill.Path)
	})
	if err != nil {
		t.Fatalf("RetireAndRemove() error = %v, want nil with stash warning", err)
	}
	if len(warnings) == 0 || !strings.Contains(strings.Join(warnings, "\n"), "stashes") {
		t.Fatalf("RetireAndRemove() warnings = %v, want stash cleanup warning", warnings)
	}
	if _, statErr := os.Lstat(skill.Path); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("SSOT skill dir survived RetireAndRemove: %v", statErr)
	}
	assertMissing(t, copyDir)
}

func TestPreparedApplyChangedSlotsIncludesAutoPromotionRetirements(t *testing.T) {
	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	skillDir := filepath.Join(skillsRoot, "local", "shared", "tool")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: tool\ndescription: Test.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		client.Codex: {
			ProjectSkillsDir:  ".custom/skills",
			ProjectSkillsMode: client.SkillModeCopy,
			UserSkillsDir:     ".global/skills",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := catalog.Load(skillsRoot, registry)
	if err != nil {
		t.Fatalf("catalog.Load(): %v", err)
	}
	manager := NewWithUserHome(projectRoot, userHome, loaded)
	skill := loaded.Sources[0].Skills[0]

	if err := manager.Apply([]Operation{
		{Skills: []catalog.Skill{skill}, Client: client.Codex, Enabled: true, Scope: ScopeProject},
	}); err != nil {
		t.Fatalf("setup project Apply(): %v", err)
	}

	prepared, err := manager.Plan([]Operation{
		{Skills: []catalog.Skill{skill}, Client: client.Codex, Enabled: true, Scope: ScopeGlobal},
	})
	if err != nil {
		t.Fatalf("Prepare(global enable): %v", err)
	}

	gotSlots := prepared.ChangedSlots()
	wantProject := slotPathKey(filepath.Join(projectRoot, ".custom", "skills", "tool"))
	wantGlobal := slotPathKey(filepath.Join(userHome, ".global", "skills", "tool"))
	if len(gotSlots) != 2 || !containsString(gotSlots, wantProject) || !containsString(gotSlots, wantGlobal) {
		t.Fatalf("ChangedSlots() = %v, want [%s, %s]", gotSlots, wantProject, wantGlobal)
	}
	var nilPrepared *PreparedApply
	if nilPrepared.ChangedSlots() != nil {
		t.Fatalf("nil PreparedApply.ChangedSlots() = %v, want nil", nilPrepared.ChangedSlots())
	}
}

func containsString(items []string, want string) bool {
	for _, item := range items {
		if item == want {
			return true
		}
	}
	return false
}

// R11-S2: Plan must capture the slot parent's resolved chain and deepest
// existing ancestor identity, and Verify/Apply must reject parent directory
// symlink swaps or ancestor inode replacement with *ConflictError.
func TestPlanDetectsParentSymlinkSwapBeforeVerifyAndApplyR11S2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("unswapped parent symlink with absent skills dir creates slot cleanly", func(t *testing.T) {
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		dirA := filepath.Join(t.TempDir(), "dirA")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		claudeRoot := filepath.Join(userHome, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}
		if err := prepared.Verify(); err != nil {
			t.Fatalf("Verify(): %v", err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}
		_ = prepared.Finalize()

		assertLinkTarget(t, filepath.Join(dirA, "skills", "rtk"), skill.Path)
	})

	t.Run("swapped parent symlink from dirA to dirB fails Verify and Apply with zero writes in dirB", func(t *testing.T) {
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "dirA")
		dirB := filepath.Join(base, "dirB")
		for _, dir := range []string{dirA, dirB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		claudeRoot := filepath.Join(userHome, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		if err := os.Remove(claudeRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, claudeRoot); err != nil {
			t.Fatal(err)
		}

		verifyErr := prepared.Verify()
		var verifyConflict *ConflictError
		if !errors.As(verifyErr, &verifyConflict) {
			t.Fatalf("Verify() after parent symlink swap = %v, want *ConflictError", verifyErr)
		}

		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after parent symlink swap = %v, want *ConflictError", applyErr)
		}

		entries, err := os.ReadDir(dirB)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != 0 {
			t.Fatalf("dirB was mutated despite parent symlink swap: entries=%v", entries)
		}
	})

	t.Run("swapped parent symlink between Verify and Apply fails Apply with zero writes in dirB", func(t *testing.T) {
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "dirA")
		dirB := filepath.Join(base, "dirB")
		for _, dir := range []string{filepath.Join(dirA, "skills"), filepath.Join(dirB, "skills")} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		claudeRoot := filepath.Join(userHome, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}
		if err := prepared.Verify(); err != nil {
			t.Fatalf("Verify() before swap: %v", err)
		}

		prepared.beforeApply = func(slotChange) error {
			if err := os.Remove(claudeRoot); err != nil {
				return err
			}
			return os.Symlink(dirB, claudeRoot)
		}

		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after late parent symlink swap = %v, want *ConflictError", applyErr)
		}
		assertMissing(t, filepath.Join(dirB, "skills", "rtk"))
		assertMissing(t, filepath.Join(dirA, "skills", "rtk"))
	})

	t.Run("replaced parent directory inode at same path fails Verify and Apply with ConflictError", func(t *testing.T) {
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		if err := manager.Apply([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}}); err != nil {
			t.Fatalf("setup Apply(): %v", err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: false,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(disable): %v", err)
		}

		claudeRoot := filepath.Join(userHome, ".claude")
		oldRoot := filepath.Join(userHome, ".claude-old")
		if err := os.Rename(claudeRoot, oldRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(claudeRoot, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		replacementSlot := filepath.Join(claudeRoot, "skills", "rtk")
		if err := os.Symlink(skill.Path, replacementSlot); err != nil {
			t.Fatal(err)
		}

		verifyErr := prepared.Verify()
		var verifyConflict *ConflictError
		if !errors.As(verifyErr, &verifyConflict) {
			t.Fatalf("Verify() after parent inode replacement = %v, want *ConflictError", verifyErr)
		}
		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after parent inode replacement = %v, want *ConflictError", applyErr)
		}
		assertLinkTarget(t, replacementSlot, skill.Path)
	})
}

// R12-B1: Rollback must verify each slot's parentBaseline (and each created
// directory's parent identity) before inspecting or mutating slots or created
// directories, refusing with *ConflictError if the parent symlink swapped.
func TestPreparedApplyRollbackRejectsParentSymlinkSwapR12B1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("swapped ~/.claude from A to B preserves pre-existing B/skills/rtk and refuses rollback", func(t *testing.T) {
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "A")
		dirB := filepath.Join(base, "B")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		preExistingB := filepath.Join(dirB, "skills", "rtk")
		if err := os.Symlink(skill.Path, preExistingB); err != nil {
			t.Fatal(err)
		}

		claudeRoot := filepath.Join(userHome, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}
		slotA := filepath.Join(dirA, "skills", "rtk")
		assertLinkTarget(t, slotA, skill.Path)

		// Swap ~/.claude -> B before Rollback().
		if err := os.Remove(claudeRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, claudeRoot); err != nil {
			t.Fatal(err)
		}

		rbErr := prepared.Rollback()
		var conflict *ConflictError
		if !errors.As(rbErr, &conflict) {
			t.Fatalf("Rollback() after parent symlink swap = %v, want *ConflictError", rbErr)
		}
		assertLinkTarget(t, preExistingB, skill.Path)
		assertLinkTarget(t, slotA, skill.Path)
	})

	t.Run("swapped ~/.claude from A to empty B/skills does not delete B/skills during cleanupCreatedDirs", func(t *testing.T) {
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "A")
		dirB := filepath.Join(base, "B")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		dirBSkills := filepath.Join(dirB, "skills")
		if err := os.MkdirAll(dirBSkills, 0o755); err != nil {
			t.Fatal(err)
		}

		claudeRoot := filepath.Join(userHome, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}

		if err := os.Remove(claudeRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, claudeRoot); err != nil {
			t.Fatal(err)
		}

		rbErr := prepared.Rollback()
		var conflict *ConflictError
		if !errors.As(rbErr, &conflict) {
			t.Fatalf("Rollback() after parent symlink swap = %v, want *ConflictError", rbErr)
		}
		info, statErr := os.Lstat(dirBSkills)
		if statErr != nil || !info.IsDir() {
			t.Fatalf("empty B/skills was unexpectedly removed or altered: info=%v, err=%v", info, statErr)
		}
	})

	t.Run("swapped project parent during copy-disable rollback preserves stash and refuses", func(t *testing.T) {
		_, projectRoot, _, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "A")
		dirB := filepath.Join(base, "B")
		for _, dir := range []string{filepath.Join(dirA, "skills"), filepath.Join(dirB, "skills")} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		agentsRoot := filepath.Join(projectRoot, ".agents")
		if err := os.Symlink(dirA, agentsRoot); err != nil {
			t.Fatal(err)
		}

		if err := manager.Apply([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientAgy,
			Enabled: true,
			Scope:   ScopeProject,
		}}); err != nil {
			t.Fatalf("setup Apply(): %v", err)
		}

		preparedDisable, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientAgy,
			Enabled: false,
			Scope:   ScopeProject,
		}})
		if err != nil {
			t.Fatalf("Plan(disable): %v", err)
		}
		if err := preparedDisable.Apply(); err != nil {
			t.Fatalf("Apply(disable): %v", err)
		}
		assertHasStashEntry(t, filepath.Join(dirA, "skills"))

		if err := os.Remove(agentsRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, agentsRoot); err != nil {
			t.Fatal(err)
		}

		rbErr := preparedDisable.Rollback()
		var conflict *ConflictError
		if !errors.As(rbErr, &conflict) {
			t.Fatalf("Rollback(disable) after parent symlink swap = %v, want *ConflictError", rbErr)
		}
		assertHasStashEntry(t, filepath.Join(dirA, "skills"))
		assertMissing(t, filepath.Join(dirB, "skills", "rtk"))
	})
}

// R12-S1: Global Skill enable relies on absent project slots remaining absent
// under their preflight parentBaseline through Verify and Apply.
func TestGlobalAutoPromotionVerifiesAbsentProjectSlotParentR12S1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("swapped <proj>/.claude from dirA to dirB with existing link fails Verify and Apply", func(t *testing.T) {
		_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "dirA")
		dirB := filepath.Join(base, "dirB")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skill.Path, filepath.Join(dirB, "skills", "rtk")); err != nil {
			t.Fatal(err)
		}
		projClaude := filepath.Join(projectRoot, ".claude")
		if err := os.Symlink(dirA, projClaude); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		if err := os.Remove(projClaude); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, projClaude); err != nil {
			t.Fatal(err)
		}

		verifyErr := prepared.Verify()
		var verifyConflict *ConflictError
		if !errors.As(verifyErr, &verifyConflict) {
			t.Fatalf("Verify() after project parent swap = %v, want *ConflictError", verifyErr)
		}

		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after project parent swap = %v, want *ConflictError", applyErr)
		}
		assertMissing(t, filepath.Join(userHome, ".claude", "skills", "rtk"))
	})

	t.Run("swapped <proj>/.claude between Verify and Apply fails Apply with zero global writes", func(t *testing.T) {
		_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "dirA")
		dirB := filepath.Join(base, "dirB")
		if err := os.MkdirAll(filepath.Join(dirA, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skill.Path, filepath.Join(dirB, "skills", "rtk")); err != nil {
			t.Fatal(err)
		}
		projClaude := filepath.Join(projectRoot, ".claude")
		if err := os.Symlink(dirA, projClaude); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}
		if err := prepared.Verify(); err != nil {
			t.Fatalf("Verify() before swap: %v", err)
		}

		prepared.beforeApply = func(slotChange) error {
			if err := os.Remove(projClaude); err != nil {
				return err
			}
			return os.Symlink(dirB, projClaude)
		}

		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after late project parent swap = %v, want *ConflictError", applyErr)
		}
		assertMissing(t, filepath.Join(userHome, ".claude", "skills", "rtk"))
	})

	t.Run("project slot populated between Plan and Verify fails with ConflictError", func(t *testing.T) {
		_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		projSkills := filepath.Join(projectRoot, ".claude", "skills")
		if err := os.MkdirAll(projSkills, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skill.Path, filepath.Join(projSkills, "rtk")); err != nil {
			t.Fatal(err)
		}

		verifyErr := prepared.Verify()
		var verifyConflict *ConflictError
		if !errors.As(verifyErr, &verifyConflict) {
			t.Fatalf("Verify() after project slot materialized = %v, want *ConflictError", verifyErr)
		}
		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after project slot materialized = %v, want *ConflictError", applyErr)
		}
		assertMissing(t, filepath.Join(userHome, ".claude", "skills", "rtk"))
	})
}

// R13-B2: ensureProjectionDirectory must pin and verify parentBaseline via
// *os.Root and record only directories actually created by its own Mkdir,
// never deleting pre-existing directories in a swapped target on rollback.
func TestEnsureProjectionDirectorySwappedParentPreservesPreExistingDirR13B2(t *testing.T) {
	t.Run("swapped .claude -> B with pre-existing empty B/skills before Apply preserves B/skills", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require privileges on Windows")
		}
		_, _, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill := loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "A")
		dirB := filepath.Join(base, "B")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		dirBSkills := filepath.Join(dirB, "skills")
		if err := os.MkdirAll(dirBSkills, 0o755); err != nil {
			t.Fatal(err)
		}

		claudeRoot := filepath.Join(userHome, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}

		prepared, err := manager.Plan([]Operation{{
			Skills:  []catalog.Skill{skill},
			Client:  catalog.ClientClaude,
			Enabled: true,
			Scope:   ScopeGlobal,
		}})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		prepared.beforeApply = func(slotChange) error {
			if err := os.Remove(claudeRoot); err != nil {
				return err
			}
			return os.Symlink(dirB, claudeRoot)
		}

		applyErr := prepared.Apply()
		var conflict *ConflictError
		if !errors.As(applyErr, &conflict) {
			t.Fatalf("Apply() after parent symlink swap = %v, want *ConflictError", applyErr)
		}
		info, statErr := os.Lstat(dirBSkills)
		if statErr != nil || !info.IsDir() {
			t.Fatalf("pre-existing B/skills was unexpectedly deleted or altered: info=%v, err=%v", info, statErr)
		}
	})

	t.Run("direct ensureProjectionDirectory rejects swapped parentBaseline and skips pre-existing ErrExist dirs", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require privileges on Windows")
		}
		base := t.TempDir()
		dirA := filepath.Join(base, "A")
		dirB := filepath.Join(base, "B")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		dirBSkills := filepath.Join(dirB, "skills")
		if err := os.MkdirAll(dirBSkills, 0o755); err != nil {
			t.Fatal(err)
		}

		claudeRoot := filepath.Join(base, ".claude")
		if err := os.Symlink(dirA, claudeRoot); err != nil {
			t.Fatal(err)
		}
		slotPath := filepath.Join(claudeRoot, "skills", "rtk")
		baseline, err := captureSlotParentBaseline(slotPath)
		if err != nil {
			t.Fatalf("captureSlotParentBaseline(): %v", err)
		}

		// Swap .claude -> B (with pre-existing empty B/skills) right before ensureProjectionDirectory.
		if err := os.Remove(claudeRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, claudeRoot); err != nil {
			t.Fatal(err)
		}

		created, ensureErr := ensureProjectionDirectory(slotPath, baseline)
		var conflict *ConflictError
		if !errors.As(ensureErr, &conflict) {
			t.Fatalf("ensureProjectionDirectory() after swap = %v, want *ConflictError", ensureErr)
		}
		if len(created) != 0 {
			t.Fatalf("ensureProjectionDirectory() recorded %d dirs after swap, want 0", len(created))
		}
		if cleanupErr := cleanupCreatedDirs(created); cleanupErr != nil {
			t.Fatalf("cleanupCreatedDirs(): %v", cleanupErr)
		}
		info, statErr := os.Lstat(dirBSkills)
		if statErr != nil || !info.IsDir() {
			t.Fatalf("pre-existing B/skills deleted after swap: info=%v, err=%v", info, statErr)
		}

		// Even without a baseline, an already-existing segment (ErrExist) must not be
		// recorded in createdDirs or deleted on cleanup.
		subSlot := filepath.Join(claudeRoot, "skills", "nested", "rtk")
		createdSub, err := ensureProjectionDirectory(subSlot, nil)
		if err != nil {
			t.Fatalf("ensureProjectionDirectory(nested): %v", err)
		}
		if len(createdSub) != 1 || createdSub[0].leaf != "nested" {
			t.Fatalf("createdSub = %+v, want only newly created 'nested'", createdSub)
		}
		if cleanupErr := cleanupCreatedDirs(createdSub); cleanupErr != nil {
			t.Fatalf("cleanupCreatedDirs(createdSub): %v", cleanupErr)
		}
		if _, statErr := os.Lstat(dirBSkills); statErr != nil {
			t.Fatalf("pre-existing B/skills deleted during nested cleanup: %v", statErr)
		}
		assertMissing(t, filepath.Join(dirBSkills, "nested"))
	})

	t.Run("multi-level creation records all created dirs deepest-first and cleans them up", func(t *testing.T) {
		base := t.TempDir()
		newParent := filepath.Join(base, "fresh")
		slotPath := filepath.Join(newParent, "skills", "rtk")

		created, err := ensureProjectionDirectory(slotPath, nil)
		if err != nil {
			t.Fatalf("ensureProjectionDirectory(multi-level): %v", err)
		}
		if len(created) != 2 {
			t.Fatalf("len(created) = %d, want 2", len(created))
		}
		if created[0].leaf != "skills" || created[1].leaf != "fresh" {
			t.Fatalf("created order = [%s, %s], want deepest-first [skills, fresh]", created[0].leaf, created[1].leaf)
		}
		if cleanupErr := cleanupCreatedDirs(created); cleanupErr != nil {
			t.Fatalf("cleanupCreatedDirs(): %v", cleanupErr)
		}
		assertMissing(t, newParent)
	})
}

// R13-S1: Global auto-promotion must record absentSlotCheck for every distinct
// raw projectPath touched by retireForPromo, even when multiple clients share
// the same canonical project directory at Plan time.
func TestGlobalAutoPromotionDetectsSwappedPeerCanonicalSymlinkR13S1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	setupSharedPeerTest := func(t *testing.T) (projectRoot, userHome string, skill catalog.Skill, manager Manager, agentsSkills, dirB string) {
		t.Helper()
		_, projectRoot, userHome, loaded, manager := setupCopyTestCatalog(t, "rtk")
		skill = loaded.Sources[0].Skills[0]

		base := t.TempDir()
		dirA := filepath.Join(base, "A")
		dirB = filepath.Join(base, "B")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dirB, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skill.Path, filepath.Join(dirB, "rtk")); err != nil {
			t.Fatal(err)
		}

		for _, parent := range []string{filepath.Join(projectRoot, ".claude"), filepath.Join(projectRoot, ".agents")} {
			if err := os.MkdirAll(parent, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		claudeSkills := filepath.Join(projectRoot, ".claude", "skills")
		agentsSkills = filepath.Join(projectRoot, ".agents", "skills")
		if err := os.Symlink(dirA, claudeSkills); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirA, agentsSkills); err != nil {
			t.Fatal(err)
		}
		return projectRoot, userHome, skill, manager, agentsSkills, dirB
	}

	t.Run("swap .agents/skills -> B after Plan fails Verify and Apply with ConflictError", func(t *testing.T) {
		_, userHome, skill, manager, agentsSkills, dirB := setupSharedPeerTest(t)

		prepared, err := manager.Plan([]Operation{
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeGlobal},
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeGlobal},
		})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}

		if err := os.Remove(agentsSkills); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, agentsSkills); err != nil {
			t.Fatal(err)
		}

		verifyErr := prepared.Verify()
		var verifyConflict *ConflictError
		if !errors.As(verifyErr, &verifyConflict) {
			t.Fatalf("Verify() after peer symlink swap = %v, want *ConflictError", verifyErr)
		}

		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after peer symlink swap = %v, want *ConflictError", applyErr)
		}
		assertMissing(t, filepath.Join(userHome, ".claude", "skills", "rtk"))
		assertMissing(t, filepath.Join(userHome, ".agents", "skills", "rtk"))
	})

	t.Run("swap .agents/skills -> B between Verify and Apply fails Apply with zero global writes", func(t *testing.T) {
		_, userHome, skill, manager, agentsSkills, dirB := setupSharedPeerTest(t)

		prepared, err := manager.Plan([]Operation{
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientClaude, Enabled: true, Scope: ScopeGlobal},
			{Skills: []catalog.Skill{skill}, Client: catalog.ClientCodex, Enabled: true, Scope: ScopeGlobal},
		})
		if err != nil {
			t.Fatalf("Plan(): %v", err)
		}
		if err := prepared.Verify(); err != nil {
			t.Fatalf("Verify(): %v", err)
		}

		prepared.beforeApply = func(slotChange) error {
			if err := os.Remove(agentsSkills); err != nil {
				return err
			}
			return os.Symlink(dirB, agentsSkills)
		}

		applyErr := prepared.Apply()
		var applyConflict *ConflictError
		if !errors.As(applyErr, &applyConflict) {
			t.Fatalf("Apply() after late peer symlink swap = %v, want *ConflictError", applyErr)
		}
		assertMissing(t, filepath.Join(userHome, ".claude", "skills", "rtk"))
		assertMissing(t, filepath.Join(userHome, ".agents", "skills", "rtk"))
	})
}
