package linkprojection

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func TestPrepareApplyAndRollbackLifecycle(t *testing.T) {
	root := t.TempDir()
	srcA := filepath.Join(root, "src", "a.md")
	srcB := filepath.Join(root, "src", "b.md")
	writeRegular(t, srcA, "a\n")
	writeRegular(t, srcB, "b\n")

	targetA := filepath.Join(root, "out", "sub", "a.md")
	targetB := filepath.Join(root, "out", "b.md")

	manager := Manager{Label: "command"}
	prepared, err := manager.Prepare([]File{
		{SourcePath: srcA, TargetPath: targetA},
		{SourcePath: srcB, TargetPath: targetB},
	}, true)
	if err != nil {
		t.Fatalf("Prepare(enable): %v", err)
	}
	wantTargets := []string{targetA, targetB}
	if got := prepared.TargetPaths(); !reflect.DeepEqual(got, wantTargets) {
		t.Fatalf("TargetPaths() = %v, want %v", got, wantTargets)
	}
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify() before apply: %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	// Double-apply must fail cleanly.
	if err := prepared.Apply(); err == nil {
		t.Fatal("second Apply() unexpectedly succeeded")
	}

	assertSymlinkTarget(t, targetA, srcA)
	assertSymlinkTarget(t, targetB, srcB)

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	// Second rollback is an idempotent no-op.
	if err := prepared.Rollback(); err != nil {
		t.Fatalf("second Rollback(): %v", err)
	}
	assertAbsent(t, targetA)
	assertAbsent(t, targetB)
	assertAbsent(t, filepath.Dir(targetA))
}

func TestPrepareChangesMergesProviderSwitchAndRollsBackAtomically(t *testing.T) {
	root := t.TempDir()
	oldSrc := filepath.Join(root, "src", "old.md")
	newSrc := filepath.Join(root, "src", "new.md")
	keepSrc := filepath.Join(root, "src", "keep.md")
	writeRegular(t, oldSrc, "old\n")
	writeRegular(t, newSrc, "new\n")
	writeRegular(t, keepSrc, "keep\n")

	switchTarget := filepath.Join(root, "target", "cmd.md")
	removeTarget := filepath.Join(root, "target", "old-only.md")
	if err := os.MkdirAll(filepath.Dir(switchTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(oldSrc, switchTarget); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(keepSrc, removeTarget); err != nil {
		t.Fatal(err)
	}

	manager := Manager{Label: "command"}
	prepared, err := manager.PrepareChanges(
		[]File{
			{SourcePath: oldSrc, TargetPath: switchTarget},
			{SourcePath: keepSrc, TargetPath: removeTarget},
		},
		[]File{
			{SourcePath: newSrc, TargetPath: switchTarget},
		},
	)
	if err != nil {
		t.Fatalf("PrepareChanges: %v", err)
	}
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply: %v", err)
	}
	assertSymlinkTarget(t, switchTarget, newSrc)
	assertAbsent(t, removeTarget)

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
	assertSymlinkTarget(t, switchTarget, oldSrc)
	assertSymlinkTarget(t, removeTarget, keepSrc)
}

func TestPrepareChangesRejectsEnableConflictWithoutMutatingDisables(t *testing.T) {
	root := t.TempDir()
	srcDisable := filepath.Join(root, "src", "disable.md")
	srcEnable := filepath.Join(root, "src", "enable.md")
	writeRegular(t, srcDisable, "d\n")
	writeRegular(t, srcEnable, "e\n")

	targetDisable := filepath.Join(root, "out", "disable.md")
	targetConflict := filepath.Join(root, "out", "enable.md")
	if err := os.MkdirAll(filepath.Dir(targetDisable), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(srcDisable, targetDisable); err != nil {
		t.Fatal(err)
	}
	writeRegular(t, targetConflict, "unmanaged user file\n")

	_, err := (Manager{Label: "command"}).PrepareChanges(
		[]File{{SourcePath: srcDisable, TargetPath: targetDisable}},
		[]File{{SourcePath: srcEnable, TargetPath: targetConflict}},
	)
	var conflictErr *ConflictError
	if !errors.As(err, &conflictErr) {
		t.Fatalf("PrepareChanges error = %v, want *ConflictError", err)
	}
	// The disable target must remain untouched because preflight failed up front.
	assertSymlinkTarget(t, targetDisable, srcDisable)
}

func TestPreparedVerifyDetectsPostPreflightDrift(t *testing.T) {
	t.Run("target created after preflight", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src", "a.md")
		writeRegular(t, src, "a\n")
		target := filepath.Join(root, "out", "a.md")

		prepared, err := (Manager{Label: "command"}).Prepare([]File{{SourcePath: src, TargetPath: target}}, true)
		if err != nil {
			t.Fatal(err)
		}
		writeRegular(t, target, "raced\n")

		err = prepared.Verify()
		var conflictErr *ConflictError
		if !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "changed after preflight") {
			t.Fatalf("Verify() = %v, want drift ConflictError", err)
		}
	})

	t.Run("source removed after preflight", func(t *testing.T) {
		root := t.TempDir()
		src := filepath.Join(root, "src", "a.md")
		writeRegular(t, src, "a\n")
		target := filepath.Join(root, "out", "a.md")

		prepared, err := (Manager{Label: "command"}).Prepare([]File{{SourcePath: src, TargetPath: target}}, true)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(src); err != nil {
			t.Fatal(err)
		}

		err = prepared.Verify()
		var conflictErr *ConflictError
		if !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "source file changed after preflight") {
			t.Fatalf("Verify() = %v, want source drift ConflictError", err)
		}
	})
}

func TestPreparedRollbackPreservesConcurrentlyModifiedTarget(t *testing.T) {
	root := t.TempDir()
	srcA := filepath.Join(root, "src", "a.md")
	srcB := filepath.Join(root, "src", "b.md")
	writeRegular(t, srcA, "a\n")
	writeRegular(t, srcB, "b\n")

	targetA := filepath.Join(root, "out", "a.md")
	targetB := filepath.Join(root, "out", "b.md")

	prepared, err := (Manager{Label: "command"}).Prepare([]File{
		{SourcePath: srcA, TargetPath: targetA},
		{SourcePath: srcB, TargetPath: targetB},
	}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatal(err)
	}
	// External writer replaces targetA with a regular file after Apply.
	if err := os.Remove(targetA); err != nil {
		t.Fatal(err)
	}
	writeRegular(t, targetA, "external edit\n")

	err = prepared.Rollback()
	if err == nil || !strings.Contains(err.Error(), "preserve concurrently changed target") {
		t.Fatalf("Rollback() error = %v, want concurrent change preservation error", err)
	}
	// Untouched sibling targetB was rolled back; externally edited targetA was preserved.
	assertAbsent(t, targetB)
	data, readErr := os.ReadFile(targetA)
	if readErr != nil || string(data) != "external edit\n" {
		t.Fatalf("targetA = (%q, %v), want external edit preserved", data, readErr)
	}
}

func TestRootConfinementRejectsParentSymlinkEscapes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("preflight and State reject .claude -> outside", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		src := filepath.Join(t.TempDir(), "src", "bot.md")
		writeRegular(t, src, "agent\n")
		if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}

		file := File{
			SourcePath: src,
			TargetPath: filepath.Join(projectRoot, ".claude", "agents", "bot.md"),
			Root:       projectRoot,
		}
		manager := Manager{Label: "agent"}
		if _, err := manager.State([]File{file}); err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("State() error = %v, want root escape error", err)
		}
		_, err := manager.Prepare([]File{file}, true)
		var conflictErr *ConflictError
		if !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Prepare() error = %v, want root escape *ConflictError", err)
		}
		assertAbsent(t, filepath.Join(outside, "agents"))
	})

	t.Run("preflight rejects .claude/agents -> outside and double-bounce escape", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		src := filepath.Join(t.TempDir(), "src", "bot.md")
		writeRegular(t, src, "agent\n")
		if err := os.MkdirAll(filepath.Join(projectRoot, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude", "agents")); err != nil {
			t.Fatal(err)
		}

		file := File{
			SourcePath: src,
			TargetPath: filepath.Join(projectRoot, ".claude", "agents", "bot.md"),
			Root:       projectRoot,
		}
		_, err := (Manager{Label: "agent"}).Prepare([]File{file}, true)
		var conflictErr *ConflictError
		if !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Prepare() error = %v, want root escape *ConflictError", err)
		}
		assertAbsent(t, filepath.Join(outside, "bot.md"))

		// Double-bounce: .claude -> outside, outside/agents -> projectRoot/safe
		projectRoot2 := t.TempDir()
		outside2 := t.TempDir()
		safeInside := filepath.Join(projectRoot2, "safe")
		if err := os.MkdirAll(safeInside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside2, filepath.Join(projectRoot2, ".claude")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(safeInside, filepath.Join(outside2, "agents")); err != nil {
			t.Fatal(err)
		}
		file2 := File{
			SourcePath: src,
			TargetPath: filepath.Join(projectRoot2, ".claude", "agents", "bot.md"),
			Root:       projectRoot2,
		}
		_, err = (Manager{Label: "agent"}).Prepare([]File{file2}, true)
		if !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Prepare(double-bounce) error = %v, want root escape *ConflictError", err)
		}
		assertAbsent(t, filepath.Join(safeInside, "bot.md"))
	})

	t.Run("post-prepare symlink swap fails Verify and Apply closed with zero writes", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		src := filepath.Join(t.TempDir(), "src", "bot.md")
		writeRegular(t, src, "agent\n")

		file := File{
			SourcePath: src,
			TargetPath: filepath.Join(projectRoot, ".claude", "agents", "bot.md"),
			Root:       projectRoot,
		}
		prepared, err := (Manager{Label: "agent"}).Prepare([]File{file}, true)
		if err != nil {
			t.Fatalf("Prepare(): %v", err)
		}

		// Swap .claude to point outside projectRoot after Prepare.
		if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}

		var conflictErr *ConflictError
		if err := prepared.Verify(); !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Verify() after symlink swap = %v, want root escape *ConflictError", err)
		}
		if err := prepared.Apply(); !errors.As(err, &conflictErr) || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Apply() after symlink swap = %v, want root escape *ConflictError", err)
		}
		assertAbsent(t, filepath.Join(outside, "agents"))
		assertAbsent(t, filepath.Join(outside, "agents", "bot.md"))
	})

	t.Run("post-apply symlink swap fails Rollback without deleting outside target", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		src := filepath.Join(t.TempDir(), "src", "bot.md")
		writeRegular(t, src, "agent\n")

		file := File{
			SourcePath: src,
			TargetPath: filepath.Join(projectRoot, ".claude", "agents", "bot.md"),
			Root:       projectRoot,
		}
		prepared, err := (Manager{Label: "agent"}).Prepare([]File{file}, true)
		if err != nil {
			t.Fatalf("Prepare(): %v", err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}
		assertSymlinkTarget(t, file.TargetPath, src)

		outsideAgents := filepath.Join(outside, "agents")
		if err := os.MkdirAll(outsideAgents, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideLink := filepath.Join(outsideAgents, "bot.md")
		if err := os.Symlink(src, outsideLink); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}

		if err := prepared.Rollback(); err != nil {
			t.Fatalf("Rollback() after symlink swap = %v, want nil when original parent was unlinked", err)
		}
		assertSymlinkTarget(t, outsideLink, src)
	})

	t.Run("swapping projectRoot itself after Prepare keeps Verify Apply Rollback and cleanup on pinned root", func(t *testing.T) {
		base := t.TempDir()
		projectRoot := filepath.Join(base, "project")
		movedRoot := filepath.Join(base, "project-moved")
		outside := filepath.Join(base, "outside")
		if err := os.MkdirAll(projectRoot, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(base, "src", "bot.md")
		writeRegular(t, src, "agent\n")

		file := File{
			SourcePath: src,
			TargetPath: filepath.Join(projectRoot, ".claude", "agents", "bot.md"),
			Root:       projectRoot,
		}
		prepared, err := (Manager{Label: "agent"}).Prepare([]File{file}, true)
		if err != nil {
			t.Fatalf("Prepare(): %v", err)
		}
		defer func() { _ = prepared.Close() }()

		// Move projectRoot aside and replace projectRoot with a symlink to outside.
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
		assertSymlinkTarget(t, filepath.Join(movedRoot, ".claude", "agents", "bot.md"), src)
		assertAbsent(t, filepath.Join(outside, ".claude"))

		if err := prepared.Rollback(); err != nil {
			t.Fatalf("Rollback() after projectRoot swap: %v", err)
		}
		assertAbsent(t, filepath.Join(movedRoot, ".claude", "agents", "bot.md"))
		assertAbsent(t, filepath.Join(movedRoot, ".claude"))
		assertAbsent(t, filepath.Join(outside, ".claude"))
	})
}

func writeRegular(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func assertSymlinkTarget(t *testing.T, linkPath, wantSource string) {
	t.Helper()
	got, err := os.Readlink(linkPath)
	if err != nil {
		t.Fatalf("Readlink(%s): %v", linkPath, err)
	}
	if filepath.Clean(got) != filepath.Clean(wantSource) {
		t.Fatalf("symlink %s -> %q, want %q", linkPath, got, wantSource)
	}
}

func assertAbsent(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to be absent, got err=%v", path, err)
	}
}

func TestInspectAndDisableResolveRelativeTargetsAgainstRealParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	root := t.TempDir()
	ssot := filepath.Join(root, "resources", "agents", "shared", "bot.md")
	writeRegular(t, ssot, "ssot\n")
	deepOther := filepath.Join(root, "deep", "resources", "agents", "shared", "bot.md")
	writeRegular(t, deepOther, "external\n")

	realAgentsDir := filepath.Join(root, "deep", "client", "agents")
	if err := os.MkdirAll(realAgentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join("deep", "client"), filepath.Join(root, ".claude")); err != nil {
		t.Fatal(err)
	}

	// From deep/client/agents, ../../resources/... resolves to <root>/deep/resources/...,
	// NOT <root>/resources/... (even though from surface .claude/agents it would!).
	relExternal := filepath.Join("..", "..", "resources", "agents", "shared", "bot.md")
	linkPath := filepath.Join(root, ".claude", "agents", "bot.md")
	if err := os.Symlink(relExternal, linkPath); err != nil {
		t.Fatal(err)
	}

	mgr := Manager{Label: "agent"}
	files := []File{{SourcePath: ssot, TargetPath: linkPath, Root: root}}
	state, err := mgr.State(files)
	if err != nil {
		t.Fatalf("State(): %v", err)
	}
	if state != StateConflict {
		t.Fatalf("State() = %q, want %q", state, StateConflict)
	}
	var conflictErr *ConflictError
	if _, err := mgr.PrepareChanges(files, nil); !errors.As(err, &conflictErr) {
		t.Fatalf("PrepareChanges(disable) error = %v, want *ConflictError", err)
	}
	assertSymlinkTarget(t, linkPath, relExternal)

	// Positive control: ../../../resources/... from deep/client/agents resolves to SSOT.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	relSSOT := filepath.Join("..", "..", "..", "resources", "agents", "shared", "bot.md")
	if err := os.Symlink(relSSOT, linkPath); err != nil {
		t.Fatal(err)
	}
	state, err = mgr.State(files)
	if err != nil {
		t.Fatalf("State(managed relative): %v", err)
	}
	if state != StateEnabled {
		t.Fatalf("State(managed relative) = %q, want %q", state, StateEnabled)
	}
	prepared, err := mgr.PrepareChanges(files, nil)
	if err != nil {
		t.Fatalf("PrepareChanges(disable managed relative): %v", err)
	}
	defer func() { _ = prepared.Close() }()
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	assertAbsent(t, linkPath)
	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	assertSymlinkTarget(t, linkPath, relSSOT)
}

func TestPrepareChangesCanonicalDuplicateAndCaseSensitivity(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("conflicting duplicate Create through symlinked parent is rejected in preflight", func(t *testing.T) {
		root := t.TempDir()
		srcA := filepath.Join(root, "src", "a.md")
		srcB := filepath.Join(root, "src", "b.md")
		writeRegular(t, srcA, "a\n")
		writeRegular(t, srcB, "b\n")

		realDir := filepath.Join(root, "real")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		symDir := filepath.Join(root, "sym")
		if err := os.Symlink(realDir, symDir); err != nil {
			t.Fatal(err)
		}

		mgr := Manager{Label: "agent"}
		var conflictErr *ConflictError
		_, err := mgr.PrepareChanges(nil, []File{
			{SourcePath: srcA, TargetPath: filepath.Join(symDir, "bot.md"), Root: root},
			{SourcePath: srcB, TargetPath: filepath.Join(realDir, "bot.md"), Root: root},
		})
		if !errors.As(err, &conflictErr) {
			t.Fatalf("PrepareChanges(conflicting symlink alias) error = %v, want *ConflictError", err)
		}
		assertAbsent(t, filepath.Join(realDir, "bot.md"))
	})

	t.Run("identical duplicate Create through symlinked parent deduplicates cleanly", func(t *testing.T) {
		root := t.TempDir()
		srcA := filepath.Join(root, "src", "a.md")
		writeRegular(t, srcA, "a\n")

		realDir := filepath.Join(root, "real")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		symDir := filepath.Join(root, "sym")
		if err := os.Symlink(realDir, symDir); err != nil {
			t.Fatal(err)
		}

		mgr := Manager{Label: "agent"}
		prepared, err := mgr.PrepareChanges(nil, []File{
			{SourcePath: srcA, TargetPath: filepath.Join(symDir, "bot.md"), Root: root},
			{SourcePath: srcA, TargetPath: filepath.Join(realDir, "bot.md"), Root: root},
		})
		if err != nil {
			t.Fatalf("PrepareChanges(identical symlink alias): %v", err)
		}
		defer func() { _ = prepared.Close() }()
		if len(prepared.TargetPaths()) != 1 {
			t.Fatalf("TargetPaths() = %v, want deduplicated len 1", prepared.TargetPaths())
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}
		if err := prepared.Finalize(); err != nil {
			t.Fatalf("Finalize(): %v", err)
		}
		assertSymlinkTarget(t, filepath.Join(realDir, "bot.md"), srcA)
	})

	t.Run("distinct symlink slots pointing to same source are not collapsed on disable", func(t *testing.T) {
		root := t.TempDir()
		srcA := filepath.Join(root, "src", "a.md")
		writeRegular(t, srcA, "a\n")
		slot1 := filepath.Join(root, ".claude", "agents", "bot.md")
		slot2 := filepath.Join(root, ".opencode", "agents", "bot.md")
		for _, slot := range []string{slot1, slot2} {
			if err := os.MkdirAll(filepath.Dir(slot), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(srcA, slot); err != nil {
				t.Fatal(err)
			}
		}

		mgr := Manager{Label: "agent"}
		prepared, err := mgr.PrepareChanges([]File{
			{SourcePath: srcA, TargetPath: slot1, Root: root},
			{SourcePath: srcA, TargetPath: slot2, Root: root},
		}, nil)
		if err != nil {
			t.Fatalf("PrepareChanges(disable distinct slots): %v", err)
		}
		defer func() { _ = prepared.Close() }()
		if len(prepared.TargetPaths()) != 2 {
			t.Fatalf("TargetPaths() = %v, want len 2", prepared.TargetPaths())
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}
		if err := prepared.Finalize(); err != nil {
			t.Fatalf("Finalize(): %v", err)
		}
		assertAbsent(t, slot1)
		assertAbsent(t, slot2)
	})

	t.Run("case-variant targets respect directory case sensitivity", func(t *testing.T) {
		root := t.TempDir()
		srcA := filepath.Join(root, "src", "a.md")
		srcB := filepath.Join(root, "src", "b.md")
		writeRegular(t, srcA, "a\n")
		writeRegular(t, srcB, "b\n")

		targetDir := filepath.Join(root, "out")
		if err := os.MkdirAll(targetDir, 0o755); err != nil {
			t.Fatal(err)
		}

		mgr := Manager{Label: "command"}
		files := []File{
			{SourcePath: srcA, TargetPath: filepath.Join(targetDir, "check.md"), Root: root},
			{SourcePath: srcB, TargetPath: filepath.Join(targetDir, "CHECK.md"), Root: root},
		}
		if dirIsCaseInsensitive(targetDir) {
			var conflictErr *ConflictError
			if _, err := mgr.PrepareChanges(nil, files); !errors.As(err, &conflictErr) {
				t.Fatalf("PrepareChanges(case-insensitive dir) error = %v, want *ConflictError", err)
			}
			return
		}
		prepared, err := mgr.PrepareChanges(nil, files)
		if err != nil {
			t.Fatalf("PrepareChanges(case-sensitive dir): %v", err)
		}
		defer func() { _ = prepared.Close() }()
		if len(prepared.TargetPaths()) != 2 {
			t.Fatalf("TargetPaths() = %v, want len 2", prepared.TargetPaths())
		}
	})
}

func TestHopDotDotInLinkTargetResolvesHopBeforeParent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	root := t.TempDir()
	ssotDemo := filepath.Join(root, "catalog", "demo.md")
	otherDemo := filepath.Join(root, "other", "catalog", "demo.md")
	writeRegular(t, ssotDemo, "ssot\n")
	writeRegular(t, otherDemo, "external\n")
	if err := os.MkdirAll(filepath.Join(root, "other", "deep"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(root, "other", "deep"), filepath.Join(root, "hop")); err != nil {
		t.Fatal(err)
	}

	// Externally-owned symlink pointing to hop/../catalog/demo.md resolves to
	// P/other/catalog/demo.md (NOT SSOT P/catalog/demo.md), so State must report
	// StateConflict and disable must refuse to delete it.
	externalSlot := filepath.Join(root, "demo.md")
	rawExternalTarget := strings.Join([]string{"hop", "..", "catalog", "demo.md"}, string(filepath.Separator))
	if err := os.Symlink(rawExternalTarget, externalSlot); err != nil {
		t.Fatal(err)
	}

	mgr := Manager{Label: "command"}
	state, err := mgr.State([]File{{SourcePath: ssotDemo, TargetPath: externalSlot, Root: root}})
	if err != nil {
		t.Fatalf("State(hop/../catalog/demo.md): %v", err)
	}
	if state != StateConflict {
		t.Fatalf("State(hop/../catalog/demo.md) = %q, want %q", state, StateConflict)
	}

	var conflictErr *ConflictError
	if err := mgr.SetEnabled([]File{{SourcePath: ssotDemo, TargetPath: externalSlot, Root: root}}, false); !errors.As(err, &conflictErr) {
		t.Fatalf("disable(hop/../catalog/demo.md) err = %v, want *ConflictError", err)
	}
	assertSymlinkTarget(t, externalSlot, rawExternalTarget)

	// A managed symlink using hop/../../catalog/demo.md genuinely resolves to
	// P/catalog/demo.md, reports StateEnabled, disables cleanly, and restores its
	// exact raw Readlink string on Rollback.
	managedSlot := filepath.Join(root, "managed.md")
	rawManagedTarget := strings.Join([]string{"hop", "..", "..", "catalog", "demo.md"}, string(filepath.Separator))
	if err := os.Symlink(rawManagedTarget, managedSlot); err != nil {
		t.Fatal(err)
	}
	state, err = mgr.State([]File{{SourcePath: ssotDemo, TargetPath: managedSlot, Root: root}})
	if err != nil {
		t.Fatalf("State(hop/../../catalog/demo.md): %v", err)
	}
	if state != StateEnabled {
		t.Fatalf("State(hop/../../catalog/demo.md) = %q, want %q", state, StateEnabled)
	}
	prepared, err := mgr.Prepare([]File{{SourcePath: ssotDemo, TargetPath: managedSlot, Root: root}}, false)
	if err != nil {
		t.Fatalf("Prepare(disable managed): %v", err)
	}
	defer func() { _ = prepared.Close() }()
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	assertAbsent(t, managedSlot)
	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	assertSymlinkTarget(t, managedSlot, rawManagedTarget)
}
