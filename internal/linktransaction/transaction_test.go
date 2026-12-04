package linktransaction

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestExecuteAndRestoreAllActions(t *testing.T) {
	root := t.TempDir()
	createPath := filepath.Join(root, "created", "link")
	removePath := filepath.Join(root, "removed")
	replacePath := filepath.Join(root, "replaced")
	oldRemove := filepath.Join(root, "old-remove")
	oldReplace := filepath.Join(root, "old-replace")
	newCreate := filepath.Join(root, "new-create")
	newReplace := filepath.Join(root, "new-replace")
	if err := os.Symlink(oldRemove, removePath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(oldReplace, replacePath); err != nil {
		t.Fatal(err)
	}

	applied, err := (Engine{Label: "test"}).Execute([]Change{
		Create(createPath, newCreate),
		Remove(removePath, oldRemove),
		Replace(replacePath, oldReplace, newReplace),
	})
	if err != nil {
		t.Fatal(err)
	}
	assertTarget(t, createPath, newCreate)
	assertMissing(t, removePath)
	assertTarget(t, replacePath, newReplace)

	if err := applied.Restore(); err != nil {
		t.Fatal(err)
	}
	assertMissing(t, createPath)
	assertMissing(t, filepath.Dir(createPath))
	assertTarget(t, removePath, oldRemove)
	assertTarget(t, replacePath, oldReplace)
}

func TestRollbackPreservesConcurrentlyChangedTarget(t *testing.T) {
	root := t.TempDir()
	first := filepath.Join(root, "first")
	second := filepath.Join(root, "second")
	engine := Engine{
		Label: "test",
		beforeApply: func(next Change) {
			if next.path != second {
				return
			}
			if err := os.Remove(first); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(first, []byte("user-owned\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(second, []byte("blocks transaction\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}
	_, err := engine.Execute([]Change{
		Create(first, filepath.Join(root, "source-one")),
		Create(second, filepath.Join(root, "source-two")),
	})
	if err == nil || !strings.Contains(err.Error(), "preserve concurrently changed target") {
		t.Fatalf("Execute error = %v, want concurrent-change rollback error", err)
	}
	contents, readErr := os.ReadFile(first)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(contents) != "user-owned\n" {
		t.Fatalf("first contents = %q", contents)
	}
}

func TestRemovePreservesTargetChangedBeforeApply(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "managed")
	expected := filepath.Join(root, "source")
	if err := os.Symlink(expected, path); err != nil {
		t.Fatal(err)
	}
	engine := Engine{
		Label: "test",
		beforeApply: func(next Change) {
			if next.path != path {
				return
			}
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte("user-owned\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	}

	if _, err := engine.Execute([]Change{Remove(path, expected)}); err == nil {
		t.Fatal("Remove succeeded after target changed")
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(contents) != "user-owned\n" {
		t.Fatalf("replacement contents = %q", contents)
	}
}

func TestEquivalentTargetMatchesRelativeLink(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "links", "item")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "sources", "item")
	relative, err := filepath.Rel(filepath.Dir(path), target)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(relative, path); err != nil {
		t.Fatal(err)
	}
	_, err = (Engine{MatchTarget: EquivalentTarget}).Execute([]Change{Remove(path, relative)})
	if err != nil {
		t.Fatal(err)
	}
	assertMissing(t, path)
}

func TestExecuteRejectsChangeNotBuiltByConstructor(t *testing.T) {
	_, err := (Engine{Label: "test"}).Execute([]Change{{}})
	if err == nil || !strings.Contains(err.Error(), "must be created with Create, Remove, or Replace") {
		t.Fatalf("Execute error = %v, want invalid Change error", err)
	}
}

func TestExecuteRejectsIncompleteConstructedChanges(t *testing.T) {
	tests := []struct {
		name   string
		change Change
	}{
		{name: "create path", change: Create("", "/source")},
		{name: "create target", change: Create("/link", "")},
		{name: "remove expected target", change: Remove("/link", "")},
		{name: "replace expected target", change: Replace("/link", "", "/new")},
		{name: "replace new target", change: Replace("/link", "/old", "")},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := (Engine{Label: "test"}).Execute([]Change{test.change}); err == nil {
				t.Fatalf("Execute(%s) succeeded", test.name)
			}
		})
	}
}

func TestConfinedExecuteAndRollbackRefuseSymlinkEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("parent symlink escaping root blocks Execute with zero writes outside", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		source := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(source, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}

		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		_, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, source).WithRoot(projectRoot),
		})
		if err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Execute() error = %v, want root escape error", err)
		}
		assertMissing(t, filepath.Join(outside, "agents"))
		assertMissing(t, filepath.Join(outside, "agents", "bot.md"))
	})

	t.Run("dangling parent symlink escaping root is rejected", func(t *testing.T) {
		projectRoot := t.TempDir()
		outsideMissing := filepath.Join(t.TempDir(), "does-not-exist")
		source := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(source, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideMissing, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}

		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		_, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, source).WithRoot(projectRoot),
		})
		if err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Execute() error = %v, want root escape error", err)
		}
		assertMissing(t, outsideMissing)
	})

	t.Run("mid-apply symlink swap before create is rejected", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		source := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(source, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		engine := Engine{
			Label: "test",
			beforeApply: func(Change) {
				if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
					t.Fatal(err)
				}
			},
		}
		_, err := engine.Execute([]Change{
			Create(target, source).WithRoot(projectRoot),
		})
		if err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Execute() error = %v, want root escape error", err)
		}
		assertMissing(t, filepath.Join(outside, "agents"))
	})

	t.Run("rollback refuses to remove target or dirs when parent symlink escapes root", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		source := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(source, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, source).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(): %v", err)
		}
		assertTarget(t, target, source)

		// Plant an identical symlink outside projectRoot and swap .claude -> outside.
		outsideAgents := filepath.Join(outside, "agents")
		if err := os.MkdirAll(outsideAgents, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideTarget := filepath.Join(outsideAgents, "bot.md")
		if err := os.Symlink(source, outsideTarget); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}

		err = applied.Restore()
		if err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Restore() error = %v, want root escape refusal", err)
		}
		// Outside symlink and directory MUST remain untouched.
		assertTarget(t, outsideTarget, source)
		if info, statErr := os.Stat(outsideAgents); statErr != nil || !info.IsDir() {
			t.Fatalf("outside agents dir damaged: %v, %v", info, statErr)
		}
	})

	t.Run("internal symlink inside root is allowed and unconfined allows outside parent", func(t *testing.T) {
		projectRoot := t.TempDir()
		realDir := filepath.Join(projectRoot, "real-claude")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("real-claude", filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}
		source := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(source, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, source).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("confined internal symlink Execute(): %v", err)
		}
		assertTarget(t, target, source)
		if err := applied.Restore(); err != nil {
			t.Fatalf("confined internal symlink Restore(): %v", err)
		}
		assertMissing(t, target)

		// Unconfined change (empty root) allows parent symlinks outside base dir.
		homeDir := t.TempDir()
		dotfiles := t.TempDir()
		if err := os.Symlink(dotfiles, filepath.Join(homeDir, ".claude")); err != nil {
			t.Fatal(err)
		}
		globalTarget := filepath.Join(homeDir, ".claude", "commands", "cmd.md")
		globalApplied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(globalTarget, source),
		})
		if err != nil {
			t.Fatalf("unconfined Execute(): %v", err)
		}
		assertTarget(t, filepath.Join(dotfiles, "commands", "cmd.md"), source)
		if err := globalApplied.Restore(); err != nil {
			t.Fatalf("unconfined Restore(): %v", err)
		}
	})

	t.Run("swapping projectRoot itself to an outside symlink after pinning cannot redirect apply rollback or cleanup", func(t *testing.T) {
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
		source := filepath.Join(base, "src.md")
		if err := os.WriteFile(source, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		// Plant an identical target inside outside so any non-pinned path lookup
		// during apply/rollback/cleanup would collide or delete outside state.
		outsideAgents := filepath.Join(outside, ".claude", "agents")
		if err := os.MkdirAll(outsideAgents, 0o755); err != nil {
			t.Fatal(err)
		}
		outsideBait := filepath.Join(outsideAgents, "bait.md")
		if err := os.WriteFile(outsideBait, []byte("outside-bait\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		swapped := false
		engine := Engine{
			Label: "test",
			beforeApply: func(Change) {
				if swapped {
					return
				}
				swapped = true
				if err := os.Rename(projectRoot, movedRoot); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(outside, projectRoot); err != nil {
					t.Fatal(err)
				}
			},
		}

		applied, err := engine.Execute([]Change{
			Create(target, source).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute() with pinned root after root swap failed: %v", err)
		}
		defer func() { _ = applied.Close() }()

		// Applied strictly to the originally pinned root (movedRoot), never outside.
		assertTarget(t, filepath.Join(movedRoot, ".claude", "agents", "bot.md"), source)
		assertMissing(t, filepath.Join(outsideAgents, "bot.md"))

		// Rollback & directory cleanup must likewise operate on the originally pinned
		// root fd and leave outside and its bait file untouched.
		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore() after root swap failed: %v", err)
		}
		assertMissing(t, filepath.Join(movedRoot, ".claude", "agents", "bot.md"))
		assertMissing(t, filepath.Join(movedRoot, ".claude", "agents"))
		assertMissing(t, filepath.Join(movedRoot, ".claude"))
		data, readErr := os.ReadFile(outsideBait)
		if readErr != nil || string(data) != "outside-bait\n" {
			t.Fatalf("outside bait file damaged: %q, %v", data, readErr)
		}
	})
}

func assertTarget(t *testing.T, path, want string) {
	t.Helper()
	got, err := os.Readlink(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("target %s = %q, want %q", path, got, want)
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Lstat(%s) error = %v, want not exist", path, err)
	}
}
