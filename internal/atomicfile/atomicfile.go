// Package atomicfile holds the file primitives every shared-config
// transaction uses: resolve a config path through its symlinks, read it with
// its mode, write it atomically, and create and remove the parent
// directories a new file needs.
package atomicfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Resolve follows symlinks in both parent directories and the final path
// component to the file a write must replace, so an atomic rename never turns
// a symlinked config into a plain file and symlinked parent directories resolve
// to the same underlying target. A missing final target resolves with its
// deepest existing ancestor canonicalized; any existing non-regular file is an
// error.
func Resolve(path string) (string, error) {
	resolved, err := resolvePath(path)
	if err != nil {
		return "", err
	}
	if !resolved.existed {
		return resolved.real, nil
	}
	info, err := os.Lstat(resolved.real)
	if errors.Is(err, os.ErrNotExist) {
		return resolved.real, nil
	}
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("config path is not a regular file: %s", resolved.real)
	}
	return resolved.real, nil
}

// Read returns path's bytes, whether it exists, and its permission bits. A
// missing file is not an error.
func Read(path string) ([]byte, bool, os.FileMode, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, 0, nil
	}
	if err != nil {
		return nil, false, 0, err
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, false, 0, err
	}
	return data, true, info.Mode().Perm(), nil
}

// Write replaces path with data through a synced temporary file in the
// same directory and a rename.
func Write(path string, data []byte, mode os.FileMode) error {
	temporary, err := os.CreateTemp(filepath.Dir(path), ".agents-switch-*")
	if err != nil {
		return err
	}
	temporaryPath := temporary.Name()
	defer os.Remove(temporaryPath)
	if _, err := temporary.Write(data); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Chmod(mode.Perm()); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Sync(); err != nil {
		temporary.Close()
		return err
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(temporaryPath, path); err != nil {
		return err
	}
	if directory, err := os.Open(filepath.Dir(path)); err == nil {
		_ = directory.Sync()
		_ = directory.Close()
	}
	return nil
}

// NormalizePerm normalizes mode to the permission bits preserved by the
// current OS on regular files. On Windows, Go only toggles
// FILE_ATTRIBUTE_READONLY and os.Stat reports 0o666 (writable) or 0o444
// (read-only).
func NormalizePerm(mode os.FileMode) os.FileMode {
	return normalizePermForOS(runtime.GOOS, mode)
}

func normalizePermForOS(goos string, mode os.FileMode) os.FileMode {
	perm := mode.Perm()
	if goos == "windows" {
		if perm&0o200 == 0 {
			return 0o444
		}
		return 0o666
	}
	return perm
}

// EquivalentPerm reports whether a and b represent the same effective regular
// file permissions on the current OS.
func EquivalentPerm(a, b os.FileMode) bool {
	return equivalentPermForOS(runtime.GOOS, a, b)
}

func equivalentPermForOS(goos string, a, b os.FileMode) bool {
	return normalizePermForOS(goos, a) == normalizePermForOS(goos, b)
}

// ActualPerm returns path's current permission bits from os.Stat, falling back
// to NormalizePerm(fallback) when path cannot be stat'd.
func ActualPerm(path string, fallback os.FileMode) os.FileMode {
	info, err := os.Stat(path)
	if err != nil {
		return NormalizePerm(fallback)
	}
	return info.Mode().Perm()
}

// EnsureParentDirectory creates path and its missing ancestors and returns
// the directories it created, deepest first, for RemoveDirectories to undo.
func EnsureParentDirectory(path string) ([]string, error) {
	missing := make([]string, 0)
	for current := path; ; current = filepath.Dir(current) {
		info, err := os.Stat(current)
		if err == nil {
			if !info.IsDir() {
				return nil, fmt.Errorf("%s exists and is not a directory", current)
			}
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		missing = append(missing, current)
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
	}
	if err := os.MkdirAll(path, 0o755); err != nil {
		return nil, err
	}
	return missing, nil
}

// RemoveDirectories removes the directories EnsureParentDirectory created,
// leaving any that are no longer empty.
func RemoveDirectories(paths []string) {
	for _, path := range paths {
		_ = os.Remove(path)
	}
}
