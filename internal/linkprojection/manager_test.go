package linkprojection

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
