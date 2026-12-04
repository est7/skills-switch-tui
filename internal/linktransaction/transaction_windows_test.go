//go:build windows

package linktransaction

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"golang.org/x/sys/windows"
)

func requireWindowsSymlinks(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	probe := filepath.Join(dir, "probe")
	target := filepath.Join(dir, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatal(err)
	}
	err := os.Symlink(target, probe)
	if err != nil {
		if errors.Is(err, syscall.EPERM) || strings.Contains(err.Error(), "required privilege") {
			t.Skipf("Windows symlink creation requires Developer Mode or elevation: %v", err)
		}
		t.Fatal(err)
	}
	_ = os.Remove(probe)
}

func assertWindowsDirectoryReparsePoint(t *testing.T, path string) {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	attrs, err := windows.GetFileAttributes(ptr)
	if err != nil {
		t.Fatalf("GetFileAttributes(%s): %v", path, err)
	}
	if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0 {
		t.Fatalf("%s is not a reparse point (attrs=%#x)", path, attrs)
	}
	if attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
		t.Fatalf("%s is a file symlink instead of a directory symlink (attrs=%#x)", path, attrs)
	}
}

func TestWindowsDirectorySymlinksUseDirectoryFlagForAbsoluteAndTrailingTargets(t *testing.T) {
	requireWindowsSymlinks(t)

	root := t.TempDir()
	ssotDir := filepath.Join(root, "ssot", "my-skill")
	otherDir := filepath.Join(root, "ssot", "other-skill")
	for _, dir := range []string{ssotDir, otherDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("name: "+filepath.Base(dir)+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	absLink := filepath.Join(root, "client", "skills", "my-skill")
	danglingTrailingLink := filepath.Join(root, "client", "skills", "future-dir")
	danglingTarget := filepath.Join(root, "ssot", "future-skill") + `\`

	applied, err := (Engine{Label: "test"}).Execute([]Change{
		Create(absLink, ssotDir),
		Create(danglingTrailingLink, danglingTarget),
	})
	if err != nil {
		t.Fatalf("Execute(Create): %v", err)
	}
	assertWindowsDirectoryReparsePoint(t, absLink)
	assertWindowsDirectoryReparsePoint(t, danglingTrailingLink)

	data, err := os.ReadFile(filepath.Join(absLink, "SKILL.md"))
	if err != nil || string(data) != "name: my-skill\n" {
		t.Fatalf("ReadFile through abs directory symlink = %q, %v", string(data), err)
	}

	replaced, err := (Engine{Label: "test", MatchTarget: EquivalentTarget}).Execute([]Change{
		Replace(absLink, ssotDir, otherDir),
	})
	if err != nil {
		t.Fatalf("Execute(Replace): %v", err)
	}
	assertWindowsDirectoryReparsePoint(t, absLink)
	data, err = os.ReadFile(filepath.Join(absLink, "SKILL.md"))
	if err != nil || string(data) != "name: other-skill\n" {
		t.Fatalf("ReadFile through replaced directory symlink = %q, %v", string(data), err)
	}
	if err := replaced.Restore(); err != nil {
		t.Fatalf("replaced.Restore(): %v", err)
	}
	assertWindowsDirectoryReparsePoint(t, absLink)
	if err := applied.Restore(); err != nil {
		t.Fatalf("applied.Restore(): %v", err)
	}
	assertMissing(t, absLink)
	assertMissing(t, filepath.Dir(absLink))
}

func TestWindowsSymlinkLeafSafetyAndSourceResolution(t *testing.T) {
	for _, unsafe := range []string{"", ".", "..", `a\b`, "a/b", "foo:bar", "bad?name", "NUL", "CON", "COM1"} {
		if isSafeSymlinkLeaf(unsafe) {
			t.Fatalf("isSafeSymlinkLeaf(%q) = true, want false", unsafe)
		}
	}
	for _, safe := range []string{"skill", ".skills-switch-link-1234.tmp", "my.skill"} {
		if !isSafeSymlinkLeaf(safe) {
			t.Fatalf("isSafeSymlinkLeaf(%q) = false, want true", safe)
		}
	}

	parentDir := `C:\Work\client\skills`
	cases := []struct {
		target       string
		wantPath     string
		wantTrailing bool
	}{
		{`C:\SSOT\my-skill`, `C:\SSOT\my-skill`, false},
		{`C:\SSOT\future\`, `C:\SSOT\future\`, true},
		{`..\ssot\my-skill`, `C:\Work\client\ssot\my-skill`, false},
		{`\Shared\skill`, `C:\Shared\skill`, false},
	}
	for _, tc := range cases {
		gotPath, gotTrailing := resolveWindowsSymlinkSource(parentDir, tc.target)
		if gotPath != tc.wantPath || gotTrailing != tc.wantTrailing {
			t.Fatalf("resolveWindowsSymlinkSource(%q, %q) = (%q, %v), want (%q, %v)",
				parentDir, tc.target, gotPath, gotTrailing, tc.wantPath, tc.wantTrailing)
		}
	}
}
