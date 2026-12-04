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

		if err := prepared.Rollback(); err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Rollback() after symlink swap = %v, want root escape error", err)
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
