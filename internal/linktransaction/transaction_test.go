package linktransaction

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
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
		if err != nil {
			t.Fatalf("Restore() error = %v, want nil when original parent was unlinked", err)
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

func TestConfinedIntraProjectAbsoluteSymlinkDirAllowedAndEscapesRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("intra-project absolute directory symlink works across CheckPath, Create, Replace, Remove, and Restore", func(t *testing.T) {
		projectRoot := t.TempDir()
		realDir := filepath.Join(projectRoot, "real-claude")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}
		src1 := filepath.Join(t.TempDir(), "src1.md")
		src2 := filepath.Join(t.TempDir(), "src2.md")
		if err := os.WriteFile(src1, []byte("one\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(src2, []byte("two\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		if err := CheckPathWithinRoot(projectRoot, target); err != nil {
			t.Fatalf("CheckPathWithinRoot() failed for intra-project absolute symlink: %v", err)
		}

		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, src1).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(Create) failed: %v", err)
		}
		assertTarget(t, filepath.Join(realDir, "agents", "bot.md"), src1)

		replaced, err := (Engine{Label: "test"}).Execute([]Change{
			Replace(target, src1, src2).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(Replace) failed: %v", err)
		}
		assertTarget(t, filepath.Join(realDir, "agents", "bot.md"), src2)

		if err := replaced.Restore(); err != nil {
			t.Fatalf("Restore(Replace) failed: %v", err)
		}
		assertTarget(t, filepath.Join(realDir, "agents", "bot.md"), src1)

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore(Create) failed: %v", err)
		}
		assertMissing(t, filepath.Join(realDir, "agents", "bot.md"))
		assertMissing(t, filepath.Join(realDir, "agents"))
		// .claude and real-claude must remain intact.
		if _, err := os.Lstat(filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatalf("intra-project .claude symlink unexpectedly removed: %v", err)
		}
		if _, err := os.Stat(realDir); err != nil {
			t.Fatalf("real-claude unexpectedly removed: %v", err)
		}
	})

	t.Run("escaping absolute symlink dir is rejected even when chained through intra-project dir", func(t *testing.T) {
		projectRoot := t.TempDir()
		outside := t.TempDir()
		realDir := filepath.Join(projectRoot, "real-claude")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(realDir, "agents")); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		target := filepath.Join(projectRoot, ".claude", "agents", "sub", "bot.md")
		if err := CheckPathWithinRoot(projectRoot, target); err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("CheckPathWithinRoot() error = %v, want root escape error", err)
		}
		_, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, src).WithRoot(projectRoot),
		})
		if err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("Execute() error = %v, want root escape error", err)
		}
		assertMissing(t, filepath.Join(outside, "sub"))
	})

	t.Run("dangling intra-project absolute symlink is rejected as broken symlink", func(t *testing.T) {
		projectRoot := t.TempDir()
		if err := os.Symlink(filepath.Join(projectRoot, "missing-dir"), filepath.Join(projectRoot, ".claude")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(projectRoot, ".claude", "agents", "bot.md")
		if err := CheckPathWithinRoot(projectRoot, target); err == nil || !strings.Contains(err.Error(), "broken symlink") {
			t.Fatalf("CheckPathWithinRoot() error = %v, want broken symlink error", err)
		}
	})
}

func TestReplaceActionIsAtomicWithoutAbsentGap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("concurrent observer never sees link absent during confined or unconfined replace", func(t *testing.T) {
		for _, confined := range []bool{true, false} {
			projectRoot := t.TempDir()
			srcA := filepath.Join(t.TempDir(), "a.md")
			srcB := filepath.Join(t.TempDir(), "b.md")
			if err := os.WriteFile(srcA, []byte("a\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(srcB, []byte("b\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			parent := filepath.Join(projectRoot, "links")
			if err := os.MkdirAll(parent, 0o755); err != nil {
				t.Fatal(err)
			}
			linkPath := filepath.Join(parent, "cmd.md")
			if err := os.Symlink(srcA, linkPath); err != nil {
				t.Fatal(err)
			}

			stop := make(chan struct{})
			errCh := make(chan error, 1)
			var wg sync.WaitGroup
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					select {
					case <-stop:
						return
					default:
					}
					var target string
					var err error
					for attempt := 0; ; attempt++ {
						target, err = os.Readlink(linkPath)
						// On Darwin, readlink(2) can transiently return EINVAL while
						// renameat(2) reclaims the overwritten symlink vnode. Retry
						// briefly before failing; ENOENT (an absent gap) still fails
						// immediately.
						if runtime.GOOS == "darwin" && errors.Is(err, syscall.EINVAL) && attempt < 3 {
							continue
						}
						break
					}
					if err != nil {
						select {
						case errCh <- err:
						default:
						}
						return
					}
					if target != srcA && target != srcB {
						select {
						case errCh <- errors.New("unexpected link target: " + target):
						default:
						}
						return
					}
				}
			}()

			cur, next := srcA, srcB
			for range 50 {
				ch := Replace(linkPath, cur, next)
				if confined {
					ch = ch.WithRoot(projectRoot)
				}
				if _, err := (Engine{Label: "test"}).Execute([]Change{ch}); err != nil {
					close(stop)
					wg.Wait()
					t.Fatalf("Replace(confined=%v) failed: %v", confined, err)
				}
				cur, next = next, cur
			}
			close(stop)
			wg.Wait()

			select {
			case obsErr := <-errCh:
				t.Fatalf("concurrent reader observed gap/bad target (confined=%v): %v", confined, obsErr)
			default:
			}
			entries, err := os.ReadDir(parent)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) != 1 || entries[0].Name() != "cmd.md" {
				t.Fatalf("stray files left in parent dir: %v", entries)
			}
		}
	})

	t.Run("failed replace in read-only parent leaves original symlink untouched", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("chmod 0o555 parent enforcement requires non-root")
		}
		projectRoot := t.TempDir()
		parent := filepath.Join(projectRoot, "links")
		if err := os.MkdirAll(parent, 0o755); err != nil {
			t.Fatal(err)
		}
		srcA := filepath.Join(t.TempDir(), "a.md")
		srcB := filepath.Join(t.TempDir(), "b.md")
		if err := os.WriteFile(srcA, []byte("a\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcB, []byte("b\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		linkPath := filepath.Join(parent, "cmd.md")
		if err := os.Symlink(srcA, linkPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(parent, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(parent, 0o755) })

		if _, err := (Engine{Label: "test"}).Execute([]Change{
			Replace(linkPath, srcA, srcB).WithRoot(projectRoot),
		}); err == nil {
			t.Fatal("Replace succeeded in read-only parent dir")
		}
		assertTarget(t, linkPath, srcA)
	})
}

func TestMultiChangeNestedDirectoryRollbackRemovesAllCreatedDirs(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("confined mid-transaction failure cleans up a/b before a", func(t *testing.T) {
		projectRoot := t.TempDir()
		src := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		p1 := filepath.Join(projectRoot, "a", "one.md")
		p2 := filepath.Join(projectRoot, "a", "b", "two.md")
		p3 := filepath.Join(projectRoot, "blocker.md")
		if err := os.WriteFile(p3, []byte("conflict\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if _, err := (Engine{Label: "test"}).Execute([]Change{
			Create(p1, src).WithRoot(projectRoot),
			Create(p2, src).WithRoot(projectRoot),
			Create(p3, src).WithRoot(projectRoot),
		}); err == nil {
			t.Fatal("Execute() succeeded despite Change 3 conflict")
		}
		assertMissing(t, p1)
		assertMissing(t, p2)
		assertMissing(t, filepath.Join(projectRoot, "a", "b"))
		assertMissing(t, filepath.Join(projectRoot, "a"))
	})

	t.Run("Applied.Restore across multi-change nested dirs removes a/b and a", func(t *testing.T) {
		for _, confined := range []bool{true, false} {
			projectRoot := t.TempDir()
			src := filepath.Join(t.TempDir(), "src.md")
			if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			c1 := Create(filepath.Join(projectRoot, "a", "one.md"), src)
			c2 := Create(filepath.Join(projectRoot, "a", "b", "two.md"), src)
			if confined {
				c1 = c1.WithRoot(projectRoot)
				c2 = c2.WithRoot(projectRoot)
			}
			applied, err := (Engine{Label: "test"}).Execute([]Change{c1, c2})
			if err != nil {
				t.Fatalf("Execute(confined=%v) failed: %v", confined, err)
			}
			if err := applied.Restore(); err != nil {
				t.Fatalf("Restore(confined=%v) failed: %v", confined, err)
			}
			assertMissing(t, filepath.Join(projectRoot, "a", "b"))
			assertMissing(t, filepath.Join(projectRoot, "a"))
		}
	})
}

func TestRollbackUsesPinnedApplyParentWhenIntraProjectSymlinkSwitches(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("create rollback undoes dirA and leaves matching link in dirB untouched", func(t *testing.T) {
		projectRoot := t.TempDir()
		dirA := filepath.Join(projectRoot, "dirA")
		dirB := filepath.Join(projectRoot, "dirB")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		bLink := filepath.Join(dirB, "agents", "bot.md")
		if err := os.Symlink(src, bLink); err != nil {
			t.Fatal(err)
		}
		claudeLink := filepath.Join(projectRoot, ".claude")
		if err := os.Symlink("dirA", claudeLink); err != nil {
			t.Fatal(err)
		}

		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(filepath.Join(claudeLink, "agents", "bot.md"), src).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(Create) failed: %v", err)
		}
		assertTarget(t, filepath.Join(dirA, "agents", "bot.md"), src)

		if err := os.Remove(claudeLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("dirB", claudeLink); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore() failed: %v", err)
		}
		assertMissing(t, filepath.Join(dirA, "agents", "bot.md"))
		assertMissing(t, filepath.Join(dirA, "agents"))
		assertTarget(t, bLink, src)
	})

	t.Run("remove and replace rollback restore dirA without touching dirB", func(t *testing.T) {
		projectRoot := t.TempDir()
		dirA := filepath.Join(projectRoot, "dirA")
		dirB := filepath.Join(projectRoot, "dirB")
		if err := os.MkdirAll(filepath.Join(dirA, "agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "agents"), 0o755); err != nil {
			t.Fatal(err)
		}
		srcOld := filepath.Join(t.TempDir(), "old.md")
		srcNew := filepath.Join(t.TempDir(), "new.md")
		if err := os.WriteFile(srcOld, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcNew, []byte("new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		aRemove := filepath.Join(dirA, "agents", "rem.md")
		aReplace := filepath.Join(dirA, "agents", "rep.md")
		if err := os.Symlink(srcOld, aRemove); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(srcOld, aReplace); err != nil {
			t.Fatal(err)
		}
		bReplace := filepath.Join(dirB, "agents", "rep.md")
		if err := os.Symlink(srcNew, bReplace); err != nil {
			t.Fatal(err)
		}
		claudeLink := filepath.Join(projectRoot, ".claude")
		if err := os.Symlink("dirA", claudeLink); err != nil {
			t.Fatal(err)
		}

		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Remove(filepath.Join(claudeLink, "agents", "rem.md"), srcOld).WithRoot(projectRoot),
			Replace(filepath.Join(claudeLink, "agents", "rep.md"), srcOld, srcNew).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(Remove, Replace) failed: %v", err)
		}
		assertMissing(t, aRemove)
		assertTarget(t, aReplace, srcNew)

		if err := os.Remove(claudeLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("dirB", claudeLink); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore() failed: %v", err)
		}
		assertTarget(t, aRemove, srcOld)
		assertTarget(t, aReplace, srcOld)
		assertMissing(t, filepath.Join(dirB, "agents", "rem.md"))
		assertTarget(t, bReplace, srcNew)
	})
}

func TestConfinedChainedSymlinkWithParentSegmentResolvesBeforeCleaning(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	setup := func(t *testing.T, linkTarget string) (projectRoot, src string) {
		t.Helper()
		projectRoot = t.TempDir()
		if err := os.MkdirAll(filepath.Join(projectRoot, "deep", "leaf"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(projectRoot, "deep", "items"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(projectRoot, "items"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("deep", "leaf"), filepath.Join(projectRoot, "hop")); err != nil {
			t.Fatal(err)
		}
		if linkTarget != "" {
			if err := os.Symlink(linkTarget, filepath.Join(projectRoot, "link")); err != nil {
				t.Fatal(err)
			}
		}
		src = filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		return projectRoot, src
	}

	t.Run("relative chained symlink with .. resolves hop before ..", func(t *testing.T) {
		relTarget := "hop" + string(filepath.Separator) + ".." + string(filepath.Separator) + "items"
		projectRoot, src := setup(t, relTarget)
		target := filepath.Join(projectRoot, "link", "agents", "bot.md")
		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, src).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute() failed: %v", err)
		}
		assertTarget(t, filepath.Join(projectRoot, "deep", "items", "agents", "bot.md"), src)
		assertMissing(t, filepath.Join(projectRoot, "items", "agents"))

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore() failed: %v", err)
		}
		assertMissing(t, filepath.Join(projectRoot, "deep", "items", "agents", "bot.md"))
		assertMissing(t, filepath.Join(projectRoot, "deep", "items", "agents"))
	})

	t.Run("absolute chained symlink with .. resolves hop before ..", func(t *testing.T) {
		projectRoot, src := setup(t, "")
		absTarget := projectRoot + string(filepath.Separator) + "hop" + string(filepath.Separator) + ".." + string(filepath.Separator) + "items"
		if err := os.Symlink(absTarget, filepath.Join(projectRoot, "link")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(projectRoot, "link", "agents", "bot.md")
		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, src).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute() failed: %v", err)
		}
		assertTarget(t, filepath.Join(projectRoot, "deep", "items", "agents", "bot.md"), src)
		assertMissing(t, filepath.Join(projectRoot, "items", "agents"))

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore() failed: %v", err)
		}
		assertMissing(t, filepath.Join(projectRoot, "deep", "items", "agents", "bot.md"))
		assertMissing(t, filepath.Join(projectRoot, "deep", "items", "agents"))
	})

	t.Run("absolute symlink with escaping hop followed by .. and missing leaf is rejected as escape", func(t *testing.T) {
		projectRoot := t.TempDir()
		outsideSub := filepath.Join(t.TempDir(), "sub")
		if err := os.MkdirAll(outsideSub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideSub, filepath.Join(projectRoot, "escape-hop")); err != nil {
			t.Fatal(err)
		}
		absTarget := projectRoot + string(filepath.Separator) + "escape-hop" + string(filepath.Separator) + ".." + string(filepath.Separator) + "missing"
		if err := os.Symlink(absTarget, filepath.Join(projectRoot, "link")); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(projectRoot, "link", "bot.md")
		if err := CheckPathWithinRoot(projectRoot, target); err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("CheckPathWithinRoot() error = %v, want root escape error", err)
		}
	})
}

func TestRollbackCleansNestedDirsAcrossAliasedDeepProjectRootAndShallowHome(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	base := t.TempDir()
	realRoot := filepath.Join(base, "r")
	if err := os.MkdirAll(realRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	aliasParent := filepath.Join(base, "very", "deep", "nested", "alias")
	if err := os.MkdirAll(aliasParent, 0o755); err != nil {
		t.Fatal(err)
	}
	aliasedProjectRoot := filepath.Join(aliasParent, "project")
	if err := os.Symlink(realRoot, aliasedProjectRoot); err != nil {
		t.Fatal(err)
	}
	userHome := filepath.Join(base, "u")
	if err := os.Symlink(filepath.Join(realRoot, "shared"), userHome); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(base, "src.md")
	if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	applied, err := (Engine{Label: "test"}).Execute([]Change{
		Create(filepath.Join(aliasedProjectRoot, "shared", "one.md"), src).WithRoot(aliasedProjectRoot),
		Create(filepath.Join(userHome, "nested", "two.md"), src),
	})
	if err != nil {
		t.Fatalf("Execute() failed: %v", err)
	}
	assertTarget(t, filepath.Join(realRoot, "shared", "one.md"), src)
	assertTarget(t, filepath.Join(realRoot, "shared", "nested", "two.md"), src)

	if err := applied.Restore(); err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	assertMissing(t, filepath.Join(realRoot, "shared", "nested"))
	assertMissing(t, filepath.Join(realRoot, "shared"))
}

func TestRollbackUsesRetainedParentHandleWhenRealParentDirectoryIsReplaced(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("create and createdDirectory rollback operate on renamed agents-old without touching replacement agents", func(t *testing.T) {
		projectRoot := t.TempDir()
		agentsDir := filepath.Join(projectRoot, ".claude", "agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(t.TempDir(), "src.md")
		otherSrc := filepath.Join(t.TempDir(), "other.md")
		for _, p := range []string{src, otherSrc} {
			if err := os.WriteFile(p, []byte("ok\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		target := filepath.Join(agentsDir, "sub", "bot.md")
		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Create(target, src).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(Create): %v", err)
		}
		defer func() {
			if closeErr := applied.Close(); closeErr != nil {
				t.Fatalf("Close(): %v", closeErr)
			}
		}()
		assertTarget(t, target, src)

		// Rename agents -> agents-old and plant a replacement agents/sub/bot.md.
		agentsOld := filepath.Join(projectRoot, ".claude", "agents-old")
		if err := os.Rename(agentsDir, agentsOld); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(agentsDir, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		replacementLink := filepath.Join(agentsDir, "sub", "bot.md")
		if err := os.Symlink(otherSrc, replacementLink); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore(): %v", err)
		}
		assertMissing(t, filepath.Join(agentsOld, "sub", "bot.md"))
		assertMissing(t, filepath.Join(agentsOld, "sub"))
		assertTarget(t, replacementLink, otherSrc)

		// Second Close must remain idempotent with zero error.
		if err := applied.Close(); err != nil {
			t.Fatalf("second Close(): %v", err)
		}
	})

	t.Run("remove and replace rollback restore agents-old without touching replacement agents", func(t *testing.T) {
		projectRoot := t.TempDir()
		agentsDir := filepath.Join(projectRoot, ".claude", "agents")
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		srcOld := filepath.Join(t.TempDir(), "old.md")
		srcNew := filepath.Join(t.TempDir(), "new.md")
		srcKeep := filepath.Join(t.TempDir(), "keep.md")
		for _, p := range []string{srcOld, srcNew, srcKeep} {
			if err := os.WriteFile(p, []byte("ok\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}

		remLink := filepath.Join(agentsDir, "rem.md")
		repLink := filepath.Join(agentsDir, "rep.md")
		if err := os.Symlink(srcOld, remLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(srcOld, repLink); err != nil {
			t.Fatal(err)
		}

		applied, err := (Engine{Label: "test"}).Execute([]Change{
			Remove(remLink, srcOld).WithRoot(projectRoot),
			Replace(repLink, srcOld, srcNew).WithRoot(projectRoot),
		})
		if err != nil {
			t.Fatalf("Execute(Remove, Replace): %v", err)
		}

		agentsOld := filepath.Join(projectRoot, ".claude", "agents-old")
		if err := os.Rename(agentsDir, agentsOld); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(agentsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		replacementRep := filepath.Join(agentsDir, "rep.md")
		if err := os.Symlink(srcKeep, replacementRep); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore(): %v", err)
		}
		assertTarget(t, filepath.Join(agentsOld, "rem.md"), srcOld)
		assertTarget(t, filepath.Join(agentsOld, "rep.md"), srcOld)
		assertMissing(t, filepath.Join(agentsDir, "rem.md"))
		assertTarget(t, replacementRep, srcKeep)
	})
}

func TestResolveAbsoluteSymlinkInsideCanonicalIsCaseSensitive(t *testing.T) {
	t.Run("relWithinRootByIdentity enforces filesystem identity and sibling boundaries", func(t *testing.T) {
		base := t.TempDir()
		devRoot := filepath.Join(base, "Dev")
		devItems := filepath.Join(devRoot, "items")
		siblingItems := filepath.Join(base, "Dev2", "items")
		if err := os.MkdirAll(devItems, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(siblingItems, 0o755); err != nil {
			t.Fatal(err)
		}
		rootInfo, err := os.Stat(devRoot)
		if err != nil {
			t.Fatal(err)
		}

		if rel, ok, err := relWithinRootByIdentity(rootInfo, siblingItems); err != nil || ok {
			t.Fatalf("relWithinRootByIdentity(%q, Dev2/items) = (%q, %v, %v), want false", devRoot, rel, ok, err)
		}
		if rel, ok, err := relWithinRootByIdentity(rootInfo, devRoot); err != nil || !ok || rel != "." {
			t.Fatalf("relWithinRootByIdentity(%q, same) = (%q, %v, %v), want (\".\", true, nil)", devRoot, rel, ok, err)
		}
		if rel, ok, err := relWithinRootByIdentity(rootInfo, devItems); err != nil || !ok || rel != "items" {
			t.Fatalf("relWithinRootByIdentity(%q, items) = (%q, %v, %v), want (\"items\", true, nil)", devRoot, rel, ok, err)
		}
		if _, statErr := os.Lstat(filepath.Join(base, "dev")); errors.Is(statErr, os.ErrNotExist) {
			lowerItems := filepath.Join(base, "dev", "items")
			if err := os.MkdirAll(lowerItems, 0o755); err != nil {
				t.Fatal(err)
			}
			if rel, ok, err := relWithinRootByIdentity(rootInfo, lowerItems); err != nil || ok {
				t.Fatalf("relWithinRootByIdentity(CS dev/items) = (%q, %v, %v), want false", rel, ok, err)
			}
		}
	})

	t.Run("resolveAbsoluteSymlinkInsideCanonical handles valid, dangling, sibling, and case-variant identity paths", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require privileges on Windows")
		}
		base := t.TempDir()
		devRoot := filepath.Join(base, "Dev")
		devItems := filepath.Join(devRoot, "items")
		sensitiveItems := filepath.Join(devRoot, "Sensitive", "items")
		siblingItems := filepath.Join(base, "Dev2", "items")
		if err := os.MkdirAll(devItems, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(sensitiveItems, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(siblingItems, 0o755); err != nil {
			t.Fatal(err)
		}

		rel, broken, err := resolveAbsoluteSymlinkInsideCanonical(devRoot, devItems, devRoot, devItems)
		if err != nil || broken || rel != "items" {
			t.Fatalf("resolveAbsoluteSymlinkInsideCanonical(inside) = (%q, %v, %v), want (\"items\", false, nil)", rel, broken, err)
		}

		// When parent filesystem is case-insensitive (e.g. Windows C:\Repo vs c:\repo),
		// os.SameFile accepts the mixed-case child while preserving exact relative segments.
		lowerRoot := filepath.Join(base, "dev")
		if lowerInfo, statErr := os.Stat(lowerRoot); statErr == nil {
			devInfo, err := os.Stat(devRoot)
			if err != nil {
				t.Fatal(err)
			}
			if os.SameFile(devInfo, lowerInfo) {
				rel, broken, err := resolveAbsoluteSymlinkInsideCanonical(lowerRoot, sensitiveItems, lowerRoot, sensitiveItems)
				wantRel := filepath.Join("Sensitive", "items")
				if err != nil || broken || rel != wantRel {
					t.Fatalf("resolveAbsoluteSymlinkInsideCanonical(mixed-case CI root) = (%q, %v, %v), want (%q, false, nil)", rel, broken, err, wantRel)
				}
			}
		}

		_, broken, err = resolveAbsoluteSymlinkInsideCanonical(devRoot, filepath.Join(devRoot, "missing"), devRoot, "missing")
		if err != nil || !broken {
			t.Fatalf("resolveAbsoluteSymlinkInsideCanonical(dangling inside) = (_, %v, %v), want broken=true, err=nil", broken, err)
		}

		if _, _, err := resolveAbsoluteSymlinkInsideCanonical(devRoot, siblingItems, devRoot, siblingItems); err == nil || !strings.Contains(err.Error(), "escapes root") {
			t.Fatalf("resolveAbsoluteSymlinkInsideCanonical(sibling) err = %v, want escapes root", err)
		}

		// On case-sensitive filesystems, P/dev/items is distinct from P/Dev and must be rejected as an escape.
		if _, statErr := os.Lstat(filepath.Join(base, "dev")); errors.Is(statErr, os.ErrNotExist) {
			lowerItems := filepath.Join(base, "dev", "items")
			if err := os.MkdirAll(lowerItems, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, _, err := resolveAbsoluteSymlinkInsideCanonical(devRoot, lowerItems, devRoot, lowerItems); err == nil || !strings.Contains(err.Error(), "escapes root") {
				t.Fatalf("resolveAbsoluteSymlinkInsideCanonical(case-mismatch on CS dir) err = %v, want escapes root", err)
			}
		}
	})
}

func TestUnconfinedRollbackAndDirCleanupRetainParentHandle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("remove rollback restores link in original dir A after symlink swaps A to B", func(t *testing.T) {
		root := t.TempDir()
		dirA := filepath.Join(root, "dirA")
		dirB := filepath.Join(root, "dirB")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dirB, 0o755); err != nil {
			t.Fatal(err)
		}
		ssotDir := filepath.Join(root, "ssot")
		if err := os.MkdirAll(ssotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		srcOld := filepath.Join(ssotDir, "old.md")
		if err := os.WriteFile(srcOld, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		commandsLink := filepath.Join(root, "commands")
		if err := os.Symlink(dirA, commandsLink); err != nil {
			t.Fatal(err)
		}
		slot := filepath.Join(commandsLink, "cmd.md")
		if err := os.Symlink(srcOld, slot); err != nil {
			t.Fatal(err)
		}

		applied, err := (Engine{Label: "command"}).Execute([]Change{
			Remove(slot, srcOld),
		})
		if err != nil {
			t.Fatalf("Execute(Remove): %v", err)
		}
		assertMissing(t, filepath.Join(dirA, "cmd.md"))

		// Swap global commands symlink from dirA to dirB before rollback.
		if err := os.Remove(commandsLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, commandsLink); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore(): %v", err)
		}
		assertTarget(t, filepath.Join(dirA, "cmd.md"), srcOld)
		assertMissing(t, filepath.Join(dirB, "cmd.md"))
	})

	t.Run("create rollback removes link and cleans up created dir inside A after symlink swaps A to B", func(t *testing.T) {
		root := t.TempDir()
		dirA := filepath.Join(root, "dirA")
		dirB := filepath.Join(root, "dirB")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dirB, "sub"), 0o755); err != nil {
			t.Fatal(err)
		}
		ssotDir := filepath.Join(root, "ssot")
		if err := os.MkdirAll(ssotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		srcNew := filepath.Join(ssotDir, "new.md")
		srcKeep := filepath.Join(ssotDir, "keep.md")
		if err := os.WriteFile(srcNew, []byte("new\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(srcKeep, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(srcKeep, filepath.Join(dirB, "sub", "cmd.md")); err != nil {
			t.Fatal(err)
		}

		commandsLink := filepath.Join(root, "commands")
		if err := os.Symlink(dirA, commandsLink); err != nil {
			t.Fatal(err)
		}
		slot := filepath.Join(commandsLink, "sub", "cmd.md")

		applied, err := (Engine{Label: "command"}).Execute([]Change{
			Create(slot, srcNew),
		})
		if err != nil {
			t.Fatalf("Execute(Create): %v", err)
		}
		assertTarget(t, filepath.Join(dirA, "sub", "cmd.md"), srcNew)

		// Swap global commands symlink from dirA to dirB before rollback.
		if err := os.Remove(commandsLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirB, commandsLink); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore(): %v", err)
		}
		assertMissing(t, filepath.Join(dirA, "sub", "cmd.md"))
		assertMissing(t, filepath.Join(dirA, "sub"))
		assertTarget(t, filepath.Join(dirB, "sub", "cmd.md"), srcKeep)
	})
}

func TestAliasFlipMidBatchCleansUpCreatedDirsInBothTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	setupAliasFlip := func(t *testing.T) (root, dirA, dirB, commandsLink, src1, src2 string) {
		t.Helper()
		root = t.TempDir()
		dirA = filepath.Join(root, "dirA")
		dirB = filepath.Join(root, "dirB")
		for _, dir := range []string{dirA, dirB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		ssotDir := filepath.Join(root, "ssot")
		if err := os.MkdirAll(ssotDir, 0o755); err != nil {
			t.Fatal(err)
		}
		src1 = filepath.Join(ssotDir, "one.md")
		src2 = filepath.Join(ssotDir, "two.md")
		for _, p := range []string{src1, src2} {
			if err := os.WriteFile(p, []byte("ok\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		commandsLink = filepath.Join(root, "commands")
		if err := os.Symlink(dirA, commandsLink); err != nil {
			t.Fatal(err)
		}
		return root, dirA, dirB, commandsLink, src1, src2
	}

	t.Run("Applied.Restore removes created subdirs in both A and B after alias flip", func(t *testing.T) {
		_, dirA, dirB, commandsLink, src1, src2 := setupAliasFlip(t)
		slotOne := filepath.Join(commandsLink, "sub", "deep", "one.md")
		slotTwo := filepath.Join(commandsLink, "sub", "deep", "two.md")

		engine := Engine{
			Label: "command",
			beforeApply: func(next Change) {
				if next.path != slotTwo {
					return
				}
				if err := os.Remove(commandsLink); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(dirB, commandsLink); err != nil {
					t.Fatal(err)
				}
			},
		}
		applied, err := engine.Execute([]Change{
			Create(slotOne, src1),
			Create(slotTwo, src2),
		})
		if err != nil {
			t.Fatalf("Execute(): %v", err)
		}
		assertTarget(t, filepath.Join(dirA, "sub", "deep", "one.md"), src1)
		assertTarget(t, filepath.Join(dirB, "sub", "deep", "two.md"), src2)

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore(): %v", err)
		}
		assertMissing(t, filepath.Join(dirA, "sub", "deep", "one.md"))
		assertMissing(t, filepath.Join(dirA, "sub", "deep"))
		assertMissing(t, filepath.Join(dirA, "sub"))
		assertMissing(t, filepath.Join(dirB, "sub", "deep", "two.md"))
		assertMissing(t, filepath.Join(dirB, "sub", "deep"))
		assertMissing(t, filepath.Join(dirB, "sub"))
	})

	t.Run("failWithRoots removes created subdirs in both A and B after alias flip", func(t *testing.T) {
		root, dirA, dirB, commandsLink, src1, src2 := setupAliasFlip(t)
		slotOne := filepath.Join(commandsLink, "sub", "deep", "one.md")
		slotTwo := filepath.Join(commandsLink, "sub", "deep", "two.md")
		blocker := filepath.Join(root, "blocker.md")

		engine := Engine{
			Label: "command",
			beforeApply: func(next Change) {
				switch next.path {
				case slotTwo:
					if err := os.Remove(commandsLink); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(dirB, commandsLink); err != nil {
						t.Fatal(err)
					}
				case blocker:
					if err := os.WriteFile(blocker, []byte("conflict\n"), 0o644); err != nil {
						t.Fatal(err)
					}
				}
			},
		}
		_, err := engine.Execute([]Change{
			Create(slotOne, src1),
			Create(slotTwo, src2),
			Create(blocker, src1),
		})
		if err == nil {
			t.Fatal("Execute() succeeded, want conflict error on blocker")
		}
		assertMissing(t, filepath.Join(dirA, "sub", "deep", "one.md"))
		assertMissing(t, filepath.Join(dirA, "sub", "deep"))
		assertMissing(t, filepath.Join(dirA, "sub"))
		assertMissing(t, filepath.Join(dirB, "sub", "deep", "two.md"))
		assertMissing(t, filepath.Join(dirB, "sub", "deep"))
		assertMissing(t, filepath.Join(dirB, "sub"))
	})

	t.Run("Restore ignores non-empty created parent while removing empty subdirs", func(t *testing.T) {
		_, dirA, dirB, commandsLink, src1, src2 := setupAliasFlip(t)
		slotOne := filepath.Join(commandsLink, "sub", "deep", "one.md")
		slotTwo := filepath.Join(commandsLink, "sub", "deep", "two.md")

		engine := Engine{
			Label: "command",
			beforeApply: func(next Change) {
				if next.path != slotTwo {
					return
				}
				if err := os.Remove(commandsLink); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(dirB, commandsLink); err != nil {
					t.Fatal(err)
				}
			},
		}
		applied, err := engine.Execute([]Change{
			Create(slotOne, src1),
			Create(slotTwo, src2),
		})
		if err != nil {
			t.Fatalf("Execute(): %v", err)
		}

		// Plant an unrelated file inside dirA/sub so dirA/sub stays non-empty.
		keepFile := filepath.Join(dirA, "sub", "keep.txt")
		if err := os.WriteFile(keepFile, []byte("keep\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		if err := applied.Restore(); err != nil {
			t.Fatalf("Restore() error = %v, want nil when created dir became non-empty", err)
		}
		assertMissing(t, filepath.Join(dirA, "sub", "deep"))
		if _, err := os.Stat(keepFile); err != nil {
			t.Fatalf("keepFile removed unexpectedly: %v", err)
		}
		assertMissing(t, filepath.Join(dirB, "sub", "deep"))
		assertMissing(t, filepath.Join(dirB, "sub"))
	})
}

func TestRestoreSurfacesMetadataErrorsDuringCreatedDirCleanup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("chmod permission enforcement requires POSIX")
	}
	if os.Geteuid() == 0 {
		t.Skip("chmod permission enforcement requires non-root")
	}

	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{name: "read-only parent 0o555 blocks Remove with EACCES", mode: 0o555},
		{name: "unsearchable parent 0o000 blocks Lstat with EACCES", mode: 0o000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			projectRoot := t.TempDir()
			src := filepath.Join(t.TempDir(), "src.md")
			if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			// Create nested directories parent/nested/sub/cmd.md where parent/nested
			// is newly created and becomes the parent of newly created sub.
			nestedParent := filepath.Join(projectRoot, "nested")
			linkPath := filepath.Join(nestedParent, "sub", "cmd.md")
			applied, err := (Engine{Label: "test"}).Execute([]Change{
				Create(linkPath, src).WithRoot(projectRoot),
			})
			if err != nil {
				t.Fatalf("Execute(): %v", err)
			}
			t.Cleanup(func() {
				_ = os.Chmod(nestedParent, 0o755)
				_ = applied.Close()
			})

			if err := os.Chmod(nestedParent, tc.mode); err != nil {
				t.Fatal(err)
			}

			err = applied.Restore()
			if err == nil {
				t.Fatalf("Restore() = nil with parent mode %#o, want non-nil permission error", tc.mode)
			}
			if !errors.Is(err, os.ErrPermission) {
				t.Fatalf("Restore() error = %v, want os.ErrPermission", err)
			}

			// Restore permissions and verify the nested directory was indeed left behind.
			if err := os.Chmod(nestedParent, 0o755); err != nil {
				t.Fatal(err)
			}
			if _, statErr := os.Stat(filepath.Join(nestedParent, "sub")); statErr != nil {
				t.Fatalf("expected nested sub directory to still exist after failed cleanup: %v", statErr)
			}
		})
	}

	t.Run("failWithRoots surfaces EACCES when created dir parent becomes 0o000 before mid-batch failure", func(t *testing.T) {
		projectRoot := t.TempDir()
		src := filepath.Join(t.TempDir(), "src.md")
		if err := os.WriteFile(src, []byte("ok\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		nestedParent := filepath.Join(projectRoot, "nested")
		linkPath := filepath.Join(nestedParent, "sub", "cmd.md")
		blocker := filepath.Join(projectRoot, "blocker.md")
		t.Cleanup(func() { _ = os.Chmod(nestedParent, 0o755) })

		engine := Engine{
			Label: "test",
			beforeApply: func(next Change) {
				if next.path != blocker {
					return
				}
				if err := os.WriteFile(blocker, []byte("conflict\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(nestedParent, 0o000); err != nil {
					t.Fatal(err)
				}
			},
		}
		_, err := engine.Execute([]Change{
			Create(linkPath, src).WithRoot(projectRoot),
			Create(blocker, src).WithRoot(projectRoot),
		})
		if err == nil {
			t.Fatal("Execute() = nil, want conflict and cleanup permission error")
		}
		if !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Execute() error = %v, want os.ErrPermission from cleanup", err)
		}
	})

	t.Run("cleanupSingleCreatedDirectory surfaces non-ErrNotExist metadata errors and tolerates ErrNotExist", func(t *testing.T) {
		tmp := t.TempDir()
		lockedParent := filepath.Join(tmp, "locked")
		missingSub := filepath.Join(lockedParent, "sub")
		if err := os.MkdirAll(missingSub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(lockedParent, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(lockedParent, 0o755) })

		// Fallback os.Lstat path (no retained parent root): EACCES must surface.
		if err := cleanupSingleCreatedDirectory(createdDirectory{path: missingSub}, nil); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("cleanupSingleCreatedDirectory(os.Lstat EACCES) = %v, want os.ErrPermission", err)
		}

		// Fallback os.Lstat path: ErrNotExist must return nil.
		if err := cleanupSingleCreatedDirectory(createdDirectory{path: filepath.Join(tmp, "nonexistent")}, nil); err != nil {
			t.Fatalf("cleanupSingleCreatedDirectory(os.Lstat ErrNotExist) = %v, want nil", err)
		}

		// Pinned parent Lstat: EACCES must surface AND close owned parent handle.
		openDir := filepath.Join(tmp, "open-parent")
		if err := os.MkdirAll(openDir, 0o755); err != nil {
			t.Fatal(err)
		}
		parentRoot, err := os.OpenRoot(openDir)
		if err != nil {
			t.Fatal(err)
		}
		parentInfo, err := parentRoot.Stat(".")
		if err != nil {
			_ = parentRoot.Close()
			t.Fatal(err)
		}
		if err := os.Chmod(openDir, 0o000); err != nil {
			_ = parentRoot.Close()
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(openDir, 0o755) })

		dir := createdDirectory{
			path: filepath.Join(openDir, "leaf"),
			leaf: "leaf",
			parent: retainedParent{
				root:     parentRoot,
				info:     parentInfo,
				ownsRoot: true,
				once:     &sync.Once{},
			},
		}
		if err := cleanupSingleCreatedDirectory(dir, nil); !errors.Is(err, os.ErrPermission) {
			t.Fatalf("cleanupSingleCreatedDirectory(parent.Lstat EACCES) = %v, want os.ErrPermission", err)
		}
		if _, statErr := parentRoot.Stat("."); !errors.Is(statErr, os.ErrClosed) {
			t.Fatalf("expected owned parent handle to be closed on metadata error, got Stat(.) = %v", statErr)
		}

		// Pinned parent Lstat ErrNotExist must return nil and close parent handle.
		okDir := filepath.Join(tmp, "ok-parent")
		if err := os.MkdirAll(okDir, 0o755); err != nil {
			t.Fatal(err)
		}
		okRoot, err := os.OpenRoot(okDir)
		if err != nil {
			t.Fatal(err)
		}
		okInfo, err := okRoot.Stat(".")
		if err != nil {
			_ = okRoot.Close()
			t.Fatal(err)
		}
		missingDir := createdDirectory{
			path: filepath.Join(okDir, "absent"),
			leaf: "absent",
			parent: retainedParent{
				root:     okRoot,
				info:     okInfo,
				ownsRoot: true,
				once:     &sync.Once{},
			},
		}
		if err := cleanupSingleCreatedDirectory(missingDir, nil); err != nil {
			t.Fatalf("cleanupSingleCreatedDirectory(parent.Lstat ErrNotExist) = %v, want nil", err)
		}
		if _, statErr := okRoot.Stat("."); !errors.Is(statErr, os.ErrClosed) {
			t.Fatalf("expected owned parent handle to be closed on ErrNotExist, got Stat(.) = %v", statErr)
		}

		// Pinned parent Stat(".") non-ErrNotExist (e.g. closed handle) must surface.
		closedRoot, err := os.OpenRoot(okDir)
		if err != nil {
			t.Fatal(err)
		}
		closedInfo, err := closedRoot.Stat(".")
		if err != nil {
			_ = closedRoot.Close()
			t.Fatal(err)
		}
		if err := closedRoot.Close(); err != nil {
			t.Fatal(err)
		}
		closedDir := createdDirectory{
			path: filepath.Join(okDir, "leaf"),
			leaf: "leaf",
			parent: retainedParent{
				root:     closedRoot,
				info:     closedInfo,
				ownsRoot: false,
			},
		}
		if err := cleanupSingleCreatedDirectory(closedDir, nil); !errors.Is(err, os.ErrClosed) {
			t.Fatalf("cleanupSingleCreatedDirectory(Stat('.') closed) = %v, want os.ErrClosed", err)
		}
	})
}
