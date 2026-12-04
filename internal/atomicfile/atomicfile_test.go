package atomicfile

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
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

func TestResolveAndCanonicalPathDanglingSymlinkDotDotThroughIntermediateSymlink(t *testing.T) {
	root := t.TempDir()
	deepNested := filepath.Join(root, "deep", "nested")
	if err := os.MkdirAll(deepNested, 0o755); err != nil {
		t.Fatal(err)
	}
	// hop -> deep/nested; .mcp.json -> hop/../config.json where deep/config.json does not exist yet.
	if err := os.Symlink(filepath.Join("deep", "nested"), filepath.Join(root, "hop")); err != nil {
		t.Fatal(err)
	}
	mcpLink := filepath.Join(root, ".mcp.json")
	if err := os.Symlink("hop"+string(filepath.Separator)+".."+string(filepath.Separator)+"config.json", mcpLink); err != nil {
		t.Fatal(err)
	}

	wantTarget := filepath.Join(root, "deep", "config.json")
	wantResolve, err := Resolve(wantTarget)
	if err != nil {
		t.Fatalf("Resolve(wantTarget): %v", err)
	}
	wantCanon, err := CanonicalPath(wantTarget)
	if err != nil {
		t.Fatalf("CanonicalPath(wantTarget): %v", err)
	}

	gotResolve, err := Resolve(mcpLink)
	if err != nil {
		t.Fatalf("Resolve(mcpLink): %v", err)
	}
	if gotResolve != wantResolve {
		t.Fatalf("Resolve(.mcp.json -> hop/../config.json) = %q, want %q", gotResolve, wantResolve)
	}

	gotCanon, err := CanonicalPath(mcpLink)
	if err != nil {
		t.Fatalf("CanonicalPath(mcpLink): %v", err)
	}
	if gotCanon != wantCanon {
		t.Fatalf("CanonicalPath(.mcp.json -> hop/../config.json) = %q, want %q", gotCanon, wantCanon)
	}

	// Multi-hop: second.json -> sub/../.mcp.json where sub -> deep/nested (or another symlink).
	if err := os.MkdirAll(filepath.Join(root, "subreal"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("subreal", filepath.Join(root, "sub")); err != nil {
		t.Fatal(err)
	}
	secondLink := filepath.Join(root, "second.json")
	if err := os.Symlink("sub"+string(filepath.Separator)+".."+string(filepath.Separator)+".mcp.json", secondLink); err != nil {
		t.Fatal(err)
	}
	gotMultiResolve, err := Resolve(secondLink)
	if err != nil {
		t.Fatalf("Resolve(secondLink): %v", err)
	}
	if gotMultiResolve != wantResolve {
		t.Fatalf("Resolve(multi-hop dangling) = %q, want %q", gotMultiResolve, wantResolve)
	}

	// Direct uncleaned path containing hop/../config.json must also expand hop before "..".
	rawHopDotDot := root + string(filepath.Separator) + "hop" + string(filepath.Separator) + ".." + string(filepath.Separator) + "config.json"
	gotRawResolve, err := Resolve(rawHopDotDot)
	if err != nil {
		t.Fatalf("Resolve(rawHopDotDot): %v", err)
	}
	if gotRawResolve != wantResolve {
		t.Fatalf("Resolve(raw hop/../config.json) = %q, want %q", gotRawResolve, wantResolve)
	}

	// EvalPath must match Resolve for the dangling file and also accept directory targets.
	gotEval, err := EvalPath(mcpLink)
	if err != nil {
		t.Fatalf("EvalPath(mcpLink): %v", err)
	}
	if gotEval != wantResolve {
		t.Fatalf("EvalPath(mcpLink) = %q, want %q", gotEval, wantResolve)
	}

	// Dangling intermediate hop: danglingHop -> deep/missing, viaDangling -> danglingHop/../config.json
	// must fail with os.ErrNotExist because "missing" does not exist to traverse "..".
	if err := os.Symlink(filepath.Join("deep", "missing"), filepath.Join(root, "danglinghop")); err != nil {
		t.Fatal(err)
	}
	viaDanglingHop := filepath.Join(root, "via-dangling-hop.json")
	if err := os.Symlink("danglinghop"+string(filepath.Separator)+".."+string(filepath.Separator)+"config.json", viaDanglingHop); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(viaDanglingHop); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Resolve(viaDanglingHop) error = %v, want os.ErrNotExist", err)
	}
	if _, err := CanonicalPath(viaDanglingHop); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("CanonicalPath(viaDanglingHop) error = %v, want os.ErrNotExist", err)
	}

	// Direct ".." or "." across non-existent intermediate segment must fail with os.ErrNotExist.
	missingParentDotDot := filepath.Join(root, "missing") + string(filepath.Separator) + ".." + string(filepath.Separator) + "config.json"
	for _, fn := range []struct {
		name string
		call func(string) (string, error)
	}{
		{"Resolve", Resolve},
		{"CanonicalPath", CanonicalPath},
		{"EvalPath", EvalPath},
	} {
		if _, err := fn.call(missingParentDotDot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s(missing/../config.json) error = %v, want os.ErrNotExist", fn.name, err)
		}
		missingDot := filepath.Join(root, "missing") + string(filepath.Separator) + "."
		if _, err := fn.call(missingDot); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s(missing/.) error = %v, want os.ErrNotExist", fn.name, err)
		}
	}

	// Non-directory traversal via ".", "..", or trailing separator must fail.
	regFile := filepath.Join(root, "regular.json")
	if err := os.WriteFile(regFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(regFile + string(filepath.Separator) + "."); err == nil {
		t.Fatal("Resolve(regular.json/.) unexpectedly succeeded")
	}
	if _, err := Resolve(regFile + string(filepath.Separator) + ".."); err == nil {
		t.Fatal("Resolve(regular.json/..) unexpectedly succeeded")
	}
	for _, fn := range []struct {
		name string
		call func(string) (string, error)
	}{
		{"Resolve", Resolve},
		{"CanonicalPath", CanonicalPath},
		{"EvalPath", EvalPath},
	} {
		if _, err := fn.call(regFile + string(filepath.Separator)); err == nil || !strings.Contains(err.Error(), "not a directory") {
			t.Fatalf("%s(regular.json/) error = %v, want not a directory error", fn.name, err)
		}
	}

	// Trailing separator on an existing directory or non-existent path succeeds for CanonicalPath/EvalPath.
	if gotDir, err := CanonicalPath(deepNested + string(filepath.Separator)); err != nil {
		t.Fatalf("CanonicalPath(dir/): %v", err)
	} else if wantDir, err := CanonicalPath(deepNested); err != nil || gotDir != wantDir {
		t.Fatalf("CanonicalPath(dir/) = %q (err=%v), want %q", gotDir, err, wantDir)
	}
	missingDirWithSlash := filepath.Join(root, "future-dir") + string(filepath.Separator)
	if gotMissing, err := CanonicalPath(missingDirWithSlash); err != nil {
		t.Fatalf("CanonicalPath(future-dir/): %v", err)
	} else if wantMissing, err := CanonicalPath(filepath.Join(root, "future-dir")); err != nil || gotMissing != wantMissing {
		t.Fatalf("CanonicalPath(future-dir/) = %q (err=%v), want %q", gotMissing, err, wantMissing)
	}
	if gotEvalMissing, err := EvalPath(missingDirWithSlash); err != nil {
		t.Fatalf("EvalPath(future-dir/): %v", err)
	} else if wantEvalMissing, err := EvalPath(filepath.Join(root, "future-dir")); err != nil || gotEvalMissing != wantEvalMissing {
		t.Fatalf("EvalPath(future-dir/) = %q (err=%v), want %q", gotEvalMissing, err, wantEvalMissing)
	}

	// R7-B4: Resolve rejects any missing path with a trailing separator (direct
	// input or via final symlink target), while CanonicalPath/EvalPath allow it
	// as a future directory and Resolve allows trailing slash on an intermediate
	// symlink directory when a regular leaf follows.
	if _, err := Resolve(missingDirWithSlash); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Resolve(future-dir/) error = %v, want not a regular file error", err)
	}
	danglingDirLink := filepath.Join(root, "link-to-future-dir")
	if err := os.Symlink("future-dir"+string(filepath.Separator), danglingDirLink); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(danglingDirLink); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Resolve(link -> future-dir/) error = %v, want not a regular file error", err)
	}
	chainedDirLink := filepath.Join(root, "chained-to-future-dir")
	if err := os.Symlink("link-to-future-dir", chainedDirLink); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(chainedDirLink); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Resolve(chained -> link -> future-dir/) error = %v, want not a regular file error", err)
	}
	if _, err := CanonicalPath(danglingDirLink); err != nil {
		t.Fatalf("CanonicalPath(link -> future-dir/): %v", err)
	}
	if _, err := EvalPath(danglingDirLink); err != nil {
		t.Fatalf("EvalPath(link -> future-dir/): %v", err)
	}
	// Trailing slash on raw input when symlink target has no trailing slash.
	danglingFileLink := filepath.Join(root, "link-to-future-file")
	if err := os.Symlink("future-file", danglingFileLink); err != nil {
		t.Fatal(err)
	}
	if _, err := Resolve(danglingFileLink + string(filepath.Separator)); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("Resolve(link/) error = %v, want not a regular file error", err)
	}
	// Intermediate symlink with trailing slash followed by a regular file leaf is valid.
	if gotChild, err := Resolve(filepath.Join(danglingDirLink, "config.json")); err != nil {
		t.Fatalf("Resolve(link-to-future-dir/config.json): %v", err)
	} else if wantChild, err := Resolve(filepath.Join(root, "future-dir", "config.json")); err != nil || gotChild != wantChild {
		t.Fatalf("Resolve(link-to-future-dir/config.json) = %q (err=%v), want %q", gotChild, err, wantChild)
	}

	// Symlink whose target has a trailing separator onto a regular file must also fail.
	regTrailingLink := filepath.Join(root, "link-to-reg-slash")
	if err := os.Symlink(regFile+string(filepath.Separator), regTrailingLink); err != nil {
		t.Fatal(err)
	}
	if _, err := CanonicalPath(regTrailingLink); err == nil || !strings.Contains(err.Error(), "not a directory") {
		t.Fatalf("CanonicalPath(symlink -> regular.json/) error = %v, want not a directory error", err)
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

func TestPermNormalization(t *testing.T) {
	if got := normalizePermForOS("windows", 0o600); got != 0o666 {
		t.Fatalf("normalizePermForOS(windows, 0600) = %#o, want 0666", got)
	}
	if got := normalizePermForOS("windows", 0o644); got != 0o666 {
		t.Fatalf("normalizePermForOS(windows, 0644) = %#o, want 0666", got)
	}
	if got := normalizePermForOS("windows", 0o400); got != 0o444 {
		t.Fatalf("normalizePermForOS(windows, 0400) = %#o, want 0444", got)
	}
	if !equivalentPermForOS("windows", 0o666, 0o600) {
		t.Fatal("equivalentPermForOS(windows, 0666, 0600) = false, want true")
	}
	if equivalentPermForOS("windows", 0o444, 0o600) {
		t.Fatal("equivalentPermForOS(windows, 0444, 0600) = true, want false")
	}
	if equivalentPermForOS("linux", 0o666, 0o600) {
		t.Fatal("equivalentPermForOS(linux, 0666, 0600) = true, want false")
	}
	if !equivalentPermForOS("linux", 0o600, 0o600) {
		t.Fatal("equivalentPermForOS(linux, 0600, 0600) = false, want true")
	}

	target := filepath.Join(t.TempDir(), "secret.json")
	if err := Write(target, []byte("{}\n"), 0o600); err != nil {
		t.Fatalf("Write: %v", err)
	}
	normalized := NormalizePerm(0o600)
	_, _, actual, err := Read(target)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !EquivalentPerm(actual, normalized) {
		t.Fatalf("Read mode = %#o, not equivalent to NormalizePerm(0600) = %#o on %s", actual, normalized, runtime.GOOS)
	}
	if runtime.GOOS != "windows" && normalized != 0o600 {
		t.Fatalf("NormalizePerm(0600) on %s = %#o, want 0600", runtime.GOOS, normalized)
	}
}

func TestMixedCaseSensitiveCaseInsensitiveFolding(t *testing.T) {
	winParent := func(p string) string {
		if len(p) == 3 && p[1] == ':' && p[2] == '\\' {
			return p
		}
		idx := strings.LastIndexByte(p, '\\')
		if idx < 0 {
			return p
		}
		if idx == 2 && p[1] == ':' {
			return p[:3]
		}
		return p[:idx]
	}

	// Simulated Windows NTFS hierarchy:
	//   C:\                     -> CI
	//   C:\Users                -> CI
	//   C:\Users\P              -> CS
	//   C:\Users\P\Dev          -> CI
	//   C:\Users\P\dev          -> CI
	//   C:\Users\P\Dev\CSChild  -> CS
	//   C:\Users\P\Dev\CSChild\SubCI -> CI
	caseInsensitiveDirs := map[string]bool{
		`C:\`:                          true,
		`C:\Users`:                     true,
		`C:\Users\P`:                   false,
		`C:\Users\P\Dev`:               true,
		`C:\Users\P\dev`:               true,
		`C:\Users\P\Dev\CSChild`:       false,
		`C:\Users\P\Dev\CSChild\SubCI`: true,
	}

	canonicalizeSimulated := func(deepestExistingDir, fullPath string) string {
		ci, ok := caseInsensitiveDirs[deepestExistingDir]
		if !ok {
			t.Fatalf("missing simulated dir %q", deepestExistingDir)
		}
		if !ci {
			return fullPath
		}
		prefix, err := caseFoldPrefix(deepestExistingDir, winParent, func(dir string) (bool, error) {
			val, exists := caseInsensitiveDirs[dir]
			if !exists {
				t.Fatalf("missing ancestor dir %q", dir)
			}
			return val, nil
		})
		if err != nil {
			t.Fatalf("caseFoldPrefix(%q): %v", deepestExistingDir, err)
		}
		return foldPathCaseWithSep(fullPath, prefix, `\`)
	}

	// 1. P (CS) exists, P\Dev (CI) exists, P\dev (CI) exists:
	// P\Dev\config.toml and P\dev\config.toml must remain distinct!
	upperDev := canonicalizeSimulated(`C:\Users\P\Dev`, `C:\Users\P\Dev\config.toml`)
	lowerDev := canonicalizeSimulated(`C:\Users\P\dev`, `C:\Users\P\dev\config.toml`)
	if upperDev != `C:\Users\P\Dev\config.toml` {
		t.Fatalf("upperDev = %q, want C:\\Users\\P\\Dev\\config.toml", upperDev)
	}
	if lowerDev != `C:\Users\P\dev\config.toml` {
		t.Fatalf("lowerDev = %q, want C:\\Users\\P\\dev\\config.toml", lowerDev)
	}
	if upperDev == lowerDev {
		t.Fatalf("mixed CS/CI collapsed distinct directories: %q == %q", upperDev, lowerDev)
	}

	// 2. P\Dev (CI) exists, config.toml & CONFIG.toml don't exist (and after creation):
	// both must fold to the exact same canonical identity while preserving P\Dev.
	missingLower := canonicalizeSimulated(`C:\Users\P\Dev`, `C:\Users\P\Dev\config.toml`)
	missingUpper := canonicalizeSimulated(`C:\Users\P\Dev`, `C:\Users\P\Dev\CONFIG.toml`)
	if missingLower != missingUpper || missingUpper != `C:\Users\P\Dev\config.toml` {
		t.Fatalf("missing children in CI dir under CS parent did not fold identically: %q vs %q", missingLower, missingUpper)
	}

	// 3. P (CS) exists, Dev & dev don't exist: must stay distinct.
	missingChildUpper := canonicalizeSimulated(`C:\Users\P`, `C:\Users\P\Dev\config.toml`)
	missingChildLower := canonicalizeSimulated(`C:\Users\P`, `C:\Users\P\dev\config.toml`)
	if missingChildUpper == missingChildLower {
		t.Fatalf("missing children under CS parent collapsed: %q == %q", missingChildUpper, missingChildLower)
	}

	// 4. Nested CS -> CI -> CS -> CI preserves every component up to SubCI and folds descendants.
	nested := canonicalizeSimulated(`C:\Users\P\Dev\CSChild\SubCI`, `C:\Users\P\Dev\CSChild\SubCI\Config.TOML`)
	if nested != `C:\Users\P\Dev\CSChild\SubCI\config.toml` {
		t.Fatalf("nested mixed CS/CI = %q, want C:\\Users\\P\\Dev\\CSChild\\SubCI\\config.toml", nested)
	}

	// 5. All-CI path under C:\ folds the entire path.
	allCI := canonicalizeSimulated(`C:\Users`, `C:\Users\Foo\Config.toml`)
	if allCI != `c:\users\foo\config.toml` {
		t.Fatalf("allCI = %q, want c:\\users\\foo\\config.toml", allCI)
	}
}

func TestResolveChainAndEvalChain(t *testing.T) {
	root, err := EvalPath(t.TempDir())
	if err != nil {
		t.Fatalf("EvalPath(TempDir): %v", err)
	}

	projDir := filepath.Join(root, "proj")
	homeCmdDir := filepath.Join(root, "home", ".claude", "commands")
	sharedDir := filepath.Join(projDir, "resources", "commands", "shared")
	outsideDir := filepath.Join(root, "outside")
	for _, dir := range []string{projDir, homeCmdDir, sharedDir, outsideDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	outsideValid := filepath.Join(outsideDir, "valid.json")
	if err := os.WriteFile(outsideValid, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Chain: .mcp.json -> ~/.claude/commands/config.json -> resources/commands/shared/config.json -> /outside/valid.json
	sharedCfg := filepath.Join(sharedDir, "config.json")
	if err := os.Symlink(outsideValid, sharedCfg); err != nil {
		t.Fatal(err)
	}
	claudeCmdCfg := filepath.Join(homeCmdDir, "config.json")
	if err := os.Symlink(sharedCfg, claudeCmdCfg); err != nil {
		t.Fatal(err)
	}
	mcpLink := filepath.Join(projDir, ".mcp.json")
	if err := os.Symlink(claudeCmdCfg, mcpLink); err != nil {
		t.Fatal(err)
	}

	wantHops := []string{mcpLink, claudeCmdCfg, sharedCfg}
	gotResolved, gotHops, err := ResolveChain(mcpLink)
	if err != nil {
		t.Fatalf("ResolveChain(3-hop): %v", err)
	}
	if gotResolved != outsideValid {
		t.Fatalf("ResolveChain(3-hop) resolved = %q, want %q", gotResolved, outsideValid)
	}
	if !reflect.DeepEqual(gotHops, wantHops) {
		t.Fatalf("ResolveChain(3-hop) hops = %v, want %v", gotHops, wantHops)
	}

	gotEval, gotEvalHops, err := EvalChain(mcpLink)
	if err != nil {
		t.Fatalf("EvalChain(3-hop): %v", err)
	}
	if gotEval != outsideValid || !reflect.DeepEqual(gotEvalHops, wantHops) {
		t.Fatalf("EvalChain(3-hop) = (%q, %v), want (%q, %v)", gotEval, gotEvalHops, outsideValid, wantHops)
	}

	// Intermediate directory symlink with "..": viaHop.json -> hop/../config.json,
	// where hop -> deep/nested and deep/config.json -> /outside/valid.json.
	deepNested := filepath.Join(projDir, "deep", "nested")
	if err := os.MkdirAll(deepNested, 0o755); err != nil {
		t.Fatal(err)
	}
	hopLink := filepath.Join(projDir, "hop")
	if err := os.Symlink(filepath.Join("deep", "nested"), hopLink); err != nil {
		t.Fatal(err)
	}
	deepConfig := filepath.Join(projDir, "deep", "config.json")
	if err := os.Symlink(outsideValid, deepConfig); err != nil {
		t.Fatal(err)
	}
	viaHop := filepath.Join(projDir, "viaHop.json")
	if err := os.Symlink("hop"+string(filepath.Separator)+".."+string(filepath.Separator)+"config.json", viaHop); err != nil {
		t.Fatal(err)
	}
	wantDotDotHops := []string{viaHop, hopLink, deepConfig}
	gotDotDotResolved, gotDotDotHops, err := ResolveChain(viaHop)
	if err != nil {
		t.Fatalf("ResolveChain(hop/..): %v", err)
	}
	if gotDotDotResolved != outsideValid {
		t.Fatalf("ResolveChain(hop/..) resolved = %q, want %q", gotDotDotResolved, outsideValid)
	}
	if !reflect.DeepEqual(gotDotDotHops, wantDotDotHops) {
		t.Fatalf("ResolveChain(hop/..) hops = %v, want %v", gotDotDotHops, wantDotDotHops)
	}

	// Deduplicates repeated intermediate directory symlink hops.
	subDir := filepath.Join(projDir, "sub")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	dirLink := filepath.Join(projDir, "dirlink")
	if err := os.Symlink("sub", dirLink); err != nil {
		t.Fatal(err)
	}
	subTarget := filepath.Join(subDir, "c.json")
	if err := os.WriteFile(subTarget, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	subHop := filepath.Join(subDir, "b.json")
	if err := os.Symlink(filepath.Join("..", "dirlink", "c.json"), subHop); err != nil {
		t.Fatal(err)
	}
	entryLink := filepath.Join(projDir, "entry.json")
	if err := os.Symlink(filepath.Join("dirlink", "b.json"), entryLink); err != nil {
		t.Fatal(err)
	}
	gotDedupResolved, gotDedupHops, err := ResolveChain(entryLink)
	if err != nil {
		t.Fatalf("ResolveChain(dedup): %v", err)
	}
	if gotDedupResolved != subTarget {
		t.Fatalf("ResolveChain(dedup) resolved = %q, want %q", gotDedupResolved, subTarget)
	}
	wantDedupHops := []string{entryLink, dirLink, subHop}
	if !reflect.DeepEqual(gotDedupHops, wantDedupHops) {
		t.Fatalf("ResolveChain(dedup) hops = %v, want %v", gotDedupHops, wantDedupHops)
	}

	// EvalChain accepts directory symlink targets while ResolveChain rejects them.
	dirSymlink := filepath.Join(projDir, "dir-symlink")
	if err := os.Symlink(outsideDir, dirSymlink); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveChain(dirSymlink); err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("ResolveChain(dir-symlink) error = %v, want not a regular file", err)
	}
	gotDirEval, gotDirHops, err := EvalChain(dirSymlink)
	if err != nil {
		t.Fatalf("EvalChain(dir-symlink): %v", err)
	}
	if gotDirEval != outsideDir || !reflect.DeepEqual(gotDirHops, []string{dirSymlink}) {
		t.Fatalf("EvalChain(dir-symlink) = (%q, %v), want (%q, [%q])", gotDirEval, gotDirHops, outsideDir, dirSymlink)
	}
}

func TestRemoveDirectoriesStrict(t *testing.T) {
	root := t.TempDir()

	// Missing and non-empty directories are ignored cleanly.
	nonEmpty := filepath.Join(root, "non-empty")
	if err := os.MkdirAll(nonEmpty, 0o755); err != nil {
		t.Fatal(err)
	}
	keepFile := filepath.Join(nonEmpty, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	emptyDir := filepath.Join(root, "empty", "nested")
	created, err := EnsureParentDirectory(emptyDir)
	if err != nil {
		t.Fatal(err)
	}
	paths := append([]string{filepath.Join(root, "does-not-exist"), nonEmpty}, created...)
	if err := RemoveDirectoriesStrict(paths); err != nil {
		t.Fatalf("RemoveDirectoriesStrict(missing, non-empty, empty) = %v, want nil", err)
	}
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("non-empty dir file removed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "empty")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("empty dir still exists: %v", err)
	}

	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		return
	}
	lockedParent := filepath.Join(root, "locked-parent")
	childDir := filepath.Join(lockedParent, "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedParent, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(lockedParent, 0o755) })

	if err := RemoveDirectoriesStrict([]string{childDir}); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("RemoveDirectoriesStrict(0555 parent) = %v, want permission error", err)
	}
}

func TestResolveTraceRecordsTraversedDirsAcrossDotDotR10B2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}
	root, err := EvalPath(t.TempDir())
	if err != nil {
		t.Fatalf("EvalPath(TempDir): %v", err)
	}

	projDir := filepath.Join(root, "proj")
	skillSlot := filepath.Join(projDir, ".claude", "skills", "copy-skill")
	outsideDir := filepath.Join(root, "outside")
	for _, dir := range []string{skillSlot, outsideDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	outsideCustomMCP := filepath.Join(outsideDir, "custom-mcp.json")
	if err := os.WriteFile(outsideCustomMCP, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// customCfg -> <skillSlot>/../../../../outside/custom-mcp.json where <skillSlot>
	// is an ordinary non-symlink directory popped by "..".
	// Build with strings.Join so filepath.Join does not pre-clean "..".
	customCfg := filepath.Join(projDir, "custom-cfg.json")
	sep := string(filepath.Separator)
	relTarget := strings.Join([]string{".claude", "skills", "copy-skill", "..", "..", "..", "..", "outside", "custom-mcp.json"}, sep)
	if err := os.Symlink(relTarget, customCfg); err != nil {
		t.Fatal(err)
	}

	trace, err := ResolveTrace(customCfg)
	if err != nil {
		t.Fatalf("ResolveTrace(customCfg): %v", err)
	}
	if trace.Resolved != outsideCustomMCP {
		t.Fatalf("ResolveTrace(customCfg).Resolved = %q, want %q", trace.Resolved, outsideCustomMCP)
	}
	if !reflect.DeepEqual(trace.Hops, []string{customCfg}) {
		t.Fatalf("ResolveTrace(customCfg).Hops = %v, want [%q]", trace.Hops, customCfg)
	}
	for _, wantDir := range []string{
		projDir,
		filepath.Join(projDir, ".claude"),
		filepath.Join(projDir, ".claude", "skills"),
		skillSlot,
		outsideDir,
	} {
		if !slices.Contains(trace.TraversedDirs, wantDir) {
			t.Fatalf("ResolveTrace(customCfg).TraversedDirs = %v, missing %q", trace.TraversedDirs, wantDir)
		}
	}
	if slices.Contains(trace.TraversedDirs, outsideCustomMCP) {
		t.Fatalf("ResolveTrace(customCfg).TraversedDirs = %v, must not contain regular file %q", trace.TraversedDirs, outsideCustomMCP)
	}

	// Re-entering a popped directory preserves first-seen order and deduplicates.
	reenterCfg := filepath.Join(projDir, "reenter.json")
	reenterTarget := strings.Join([]string{".claude", "skills", "copy-skill", "..", "copy-skill", "..", "..", "..", "..", "outside", "custom-mcp.json"}, sep)
	if err := os.Symlink(reenterTarget, reenterCfg); err != nil {
		t.Fatal(err)
	}
	reenterTrace, err := ResolveTrace(reenterCfg)
	if err != nil {
		t.Fatalf("ResolveTrace(reenterCfg): %v", err)
	}
	count := 0
	for _, d := range reenterTrace.TraversedDirs {
		if d == skillSlot {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("ResolveTrace(reenterCfg).TraversedDirs has %d occurrences of %q, want 1: %v", count, skillSlot, reenterTrace.TraversedDirs)
	}
	if idxSlot, idxOutside := slices.Index(reenterTrace.TraversedDirs, skillSlot), slices.Index(reenterTrace.TraversedDirs, outsideDir); idxSlot < 0 || idxOutside < 0 || idxSlot >= idxOutside {
		t.Fatalf("ResolveTrace(reenterCfg).TraversedDirs order unexpected: %v", reenterTrace.TraversedDirs)
	}

	// Non-existent final target still records traversed non-symlink directories.
	missingTarget := filepath.Join(outsideDir, "missing.json")
	missingCfg := filepath.Join(projDir, "missing-cfg.json")
	missingRelTarget := strings.Join([]string{".claude", "skills", "copy-skill", "..", "..", "..", "..", "outside", "missing.json"}, sep)
	if err := os.Symlink(missingRelTarget, missingCfg); err != nil {
		t.Fatal(err)
	}
	missingTrace, err := ResolveTrace(missingCfg)
	if err != nil {
		t.Fatalf("ResolveTrace(missingCfg): %v", err)
	}
	if missingTrace.Resolved != missingTarget {
		t.Fatalf("ResolveTrace(missingCfg).Resolved = %q, want %q", missingTrace.Resolved, missingTarget)
	}
	if !slices.Contains(missingTrace.TraversedDirs, skillSlot) {
		t.Fatalf("ResolveTrace(missingCfg).TraversedDirs = %v, missing %q", missingTrace.TraversedDirs, skillSlot)
	}
}
