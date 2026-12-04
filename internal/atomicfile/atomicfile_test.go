package atomicfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveAndCanonicalPathParentSymlink(t *testing.T) {
	root := t.TempDir()
	homeCodex := filepath.Join(root, "home", ".codex")
	repoDir := filepath.Join(root, "repo")
	if err := os.MkdirAll(homeCodex, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	repoCodex := filepath.Join(repoDir, ".codex")
	if err := os.Symlink(homeCodex, repoCodex); err != nil {
		t.Fatal(err)
	}

	// Non-existent file under symlinked parent must resolve identically to the real parent.
	viaLink := filepath.Join(repoCodex, "config.toml")
	viaReal := filepath.Join(homeCodex, "config.toml")

	gotLinkResolve, err := Resolve(viaLink)
	if err != nil {
		t.Fatalf("Resolve(viaLink): %v", err)
	}
	gotRealResolve, err := Resolve(viaReal)
	if err != nil {
		t.Fatalf("Resolve(viaReal): %v", err)
	}
	if gotLinkResolve != gotRealResolve {
		t.Fatalf("Resolve mismatch for missing leaf under parent symlink:\n viaLink = %q\n viaReal = %q", gotLinkResolve, gotRealResolve)
	}

	gotLinkCanon, err := CanonicalPath(viaLink)
	if err != nil {
		t.Fatalf("CanonicalPath(viaLink): %v", err)
	}
	gotRealCanon, err := CanonicalPath(viaReal)
	if err != nil {
		t.Fatalf("CanonicalPath(viaReal): %v", err)
	}
	if gotLinkCanon != gotRealCanon {
		t.Fatalf("CanonicalPath mismatch for missing leaf under parent symlink:\n viaLink = %q\n viaReal = %q", gotLinkCanon, gotRealCanon)
	}

	// Create the file and verify both Resolve and CanonicalPath still match (and CanonicalPath is invariant across creation).
	if err := os.WriteFile(viaReal, []byte("[mcp_servers]\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gotLinkResolveAfter, err := Resolve(viaLink)
	if err != nil {
		t.Fatalf("Resolve(viaLink) after create: %v", err)
	}
	gotRealResolveAfter, err := Resolve(viaReal)
	if err != nil {
		t.Fatalf("Resolve(viaReal) after create: %v", err)
	}
	if gotLinkResolveAfter != gotRealResolveAfter {
		t.Fatalf("Resolve mismatch after create:\n viaLink = %q\n viaReal = %q", gotLinkResolveAfter, gotRealResolveAfter)
	}
	gotRealCanonAfter, err := CanonicalPath(viaReal)
	if err != nil {
		t.Fatalf("CanonicalPath(viaReal) after create: %v", err)
	}
	if gotRealCanonAfter != gotRealCanon {
		t.Fatalf("CanonicalPath changed across file creation: before=%q after=%q", gotRealCanon, gotRealCanonAfter)
	}
}

func TestResolveAndCanonicalPathDanglingSymlinks(t *testing.T) {
	root := t.TempDir()

	// 1. Dangling leaf symlink.
	leafDest := filepath.Join(root, "dotfiles", "claude.json")
	leafLink := filepath.Join(root, ".claude.json")
	if err := os.Symlink(leafDest, leafLink); err != nil {
		t.Fatal(err)
	}
	gotResolve, err := Resolve(leafLink)
	if err != nil {
		t.Fatalf("Resolve(dangling leaf): %v", err)
	}
	wantResolve, err := Resolve(leafDest)
	if err != nil {
		t.Fatalf("Resolve(leafDest): %v", err)
	}
	if gotResolve != wantResolve {
		t.Fatalf("dangling leaf Resolve = %q, want %q", gotResolve, wantResolve)
	}

	// 2. Dangling parent directory symlink (relative target).
	parentLink := filepath.Join(root, "repo", ".codex")
	if err := os.MkdirAll(filepath.Dir(parentLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../missing-home/.codex", parentLink); err != nil {
		t.Fatal(err)
	}
	viaDanglingParent := filepath.Join(parentLink, "config.toml")
	directDest := filepath.Join(root, "missing-home", ".codex", "config.toml")

	gotParentResolve, err := Resolve(viaDanglingParent)
	if err != nil {
		t.Fatalf("Resolve(dangling parent): %v", err)
	}
	wantParentResolve, err := Resolve(directDest)
	if err != nil {
		t.Fatalf("Resolve(directDest): %v", err)
	}
	if gotParentResolve != wantParentResolve {
		t.Fatalf("dangling parent Resolve = %q, want %q", gotParentResolve, wantParentResolve)
	}

	gotParentCanon, err := CanonicalPath(viaDanglingParent)
	if err != nil {
		t.Fatalf("CanonicalPath(dangling parent): %v", err)
	}
	wantParentCanon, err := CanonicalPath(directDest)
	if err != nil {
		t.Fatalf("CanonicalPath(directDest): %v", err)
	}
	if gotParentCanon != wantParentCanon {
		t.Fatalf("dangling parent CanonicalPath = %q, want %q", gotParentCanon, wantParentCanon)
	}
}

func TestResolveAndCanonicalPathErrors(t *testing.T) {
	root := t.TempDir()

	// Empty path.
	if _, err := Resolve(""); err == nil {
		t.Fatal("Resolve(\"\") unexpectedly succeeded")
	}
	if _, err := CanonicalPath(""); err == nil {
		t.Fatal("CanonicalPath(\"\") unexpectedly succeeded")
	}

	// Symlink loop.
	loopA := filepath.Join(root, "loopA")
	loopB := filepath.Join(root, "loopB")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(loopA); err == nil {
		t.Fatal("Resolve(symlink loop) unexpectedly succeeded")
	}
	if _, err := CanonicalPath(loopA); err == nil {
		t.Fatal("CanonicalPath(symlink loop) unexpectedly succeeded")
	}

	// Directory: Resolve must reject non-regular files, CanonicalPath must accept directories.
	subDir := filepath.Join(root, "subdir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(subDir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Resolve(dir) error = %v, want non-regular file error", err)
	}
	if _, err := CanonicalPath(subDir); err != nil {
		t.Fatalf("CanonicalPath(dir): %v", err)
	}

	// Regular file as intermediate parent directory must fail for both.
	regFile := filepath.Join(root, "regular.txt")
	if err := os.WriteFile(regFile, []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	childUnderFile := filepath.Join(regFile, "child.json")
	if _, err := Resolve(childUnderFile); err == nil {
		t.Fatal("Resolve(file/child) unexpectedly succeeded")
	}
	if _, err := CanonicalPath(childUnderFile); err == nil {
		t.Fatal("CanonicalPath(file/child) unexpectedly succeeded")
	}
}

func isCaseInsensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "CaseSensitivityProbe")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	_, err := os.Stat(filepath.Join(dir, "casesensitivityprobe"))
	return err == nil
}

func TestCanonicalPathCaseInsensitiveVolume(t *testing.T) {
	root := t.TempDir()
	if !isCaseInsensitiveDir(t, root) {
		t.Skip("temp directory is on a case-sensitive filesystem")
	}

	subDir := filepath.Join(root, "SubDir")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Non-existent paths differing only in case must share CanonicalPath.
	upperMissing := filepath.Join(root, "SubDir", "FutureDir", "Config.toml")
	lowerMissing := filepath.Join(root, "subdir", "futuredir", "config.toml")
	canonUpperMissing, err := CanonicalPath(upperMissing)
	if err != nil {
		t.Fatalf("CanonicalPath(upperMissing): %v", err)
	}
	canonLowerMissing, err := CanonicalPath(lowerMissing)
	if err != nil {
		t.Fatalf("CanonicalPath(lowerMissing): %v", err)
	}
	if canonUpperMissing != canonLowerMissing {
		t.Fatalf("CanonicalPath mismatch on case-insensitive volume (missing):\n upper = %q\n lower = %q", canonUpperMissing, canonLowerMissing)
	}

	// Resolve preserves requested casing of non-existent leaf while resolving existing ancestor casing.
	resolvedUpperMissing, err := Resolve(upperMissing)
	if err != nil {
		t.Fatalf("Resolve(upperMissing): %v", err)
	}
	if filepath.Base(resolvedUpperMissing) != "Config.toml" {
		t.Fatalf("Resolve(upperMissing) = %q, want preserved leaf name Config.toml", resolvedUpperMissing)
	}

	// 2. CanonicalPath must stay invariant across file creation, and existing
	// case-variant paths must match in both Resolve and CanonicalPath.
	if err := os.MkdirAll(filepath.Dir(upperMissing), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(upperMissing, []byte("ok\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	canonAfterCreate, err := CanonicalPath(upperMissing)
	if err != nil {
		t.Fatalf("CanonicalPath(upperMissing) after create: %v", err)
	}
	if canonAfterCreate != canonUpperMissing {
		t.Fatalf("CanonicalPath changed across file creation on case-insensitive volume:\n before = %q\n after  = %q", canonUpperMissing, canonAfterCreate)
	}
	canonLowerExisting, err := CanonicalPath(lowerMissing)
	if err != nil {
		t.Fatalf("CanonicalPath(lowerMissing) after create: %v", err)
	}
	if canonLowerExisting != canonAfterCreate {
		t.Fatalf("CanonicalPath mismatch on case-insensitive volume (existing):\n upper = %q\n lower = %q", canonAfterCreate, canonLowerExisting)
	}

	resolvedUpperExisting, err := Resolve(upperMissing)
	if err != nil {
		t.Fatalf("Resolve(upperMissing) after create: %v", err)
	}
	resolvedLowerExisting, err := Resolve(lowerMissing)
	if err != nil {
		t.Fatalf("Resolve(lowerMissing) after create: %v", err)
	}
	if resolvedUpperExisting != resolvedLowerExisting {
		t.Fatalf("Resolve mismatch on case-insensitive volume (existing):\n upper = %q\n lower = %q", resolvedUpperExisting, resolvedLowerExisting)
	}
}
