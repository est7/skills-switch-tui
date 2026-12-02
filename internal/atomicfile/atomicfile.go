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
)

// Resolve follows path's symlink chain to the file a write must replace, so
// an atomic rename never turns a symlinked config into a plain file. A
// missing final target resolves to itself; any other non-regular file is an
// error.
func Resolve(path string) (string, error) {
	current, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	seen := make(map[string]bool)
	for range 64 {
		current = filepath.Clean(current)
		if seen[current] {
			return "", fmt.Errorf("symlink loop at %s", current)
		}
		seen[current] = true
		info, err := os.Lstat(current)
		if errors.Is(err, os.ErrNotExist) {
			return current, nil
		}
		if err != nil {
			return "", err
		}
		if info.Mode()&os.ModeSymlink == 0 {
			if !info.Mode().IsRegular() {
				return "", fmt.Errorf("config path is not a regular file: %s", current)
			}
			return current, nil
		}
		target, err := os.Readlink(current)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(current), target)
		}
		current = target
	}
	return "", fmt.Errorf("symlink chain exceeds 64 links: %s", path)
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
