package atomicfile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

const maxSymlinkHops = 64

type resolvedPath struct {
	real      string
	canonical string
	existed   bool
}

// CanonicalPath resolves path to a stable canonical identity suitable for
// deduplicating lock keys and comparing target paths across parent symlinks,
// leaf symlinks (including dangling links), and case-insensitive filesystems.
// Unlike Resolve, CanonicalPath accepts directories as well as files and
// not-yet-created paths.
func CanonicalPath(path string) (string, error) {
	resolved, err := resolvePath(path)
	if err != nil {
		return "", err
	}
	return resolved.canonical, nil
}

func resolvePath(path string) (resolvedPath, error) {
	if path == "" {
		return resolvedPath{}, errors.New("path must not be empty")
	}
	current, err := filepath.Abs(path)
	if err != nil {
		return resolvedPath{}, err
	}
	seen := make(map[string]bool)
	for range maxSymlinkHops {
		current = filepath.Clean(current)
		if seen[current] {
			return resolvedPath{}, fmt.Errorf("symlink loop at %s", current)
		}
		seen[current] = true
		resolved, next, err := evalDeepestExisting(current)
		if err != nil {
			return resolvedPath{}, err
		}
		if next == "" {
			return resolved, nil
		}
		current = next
	}
	return resolvedPath{}, fmt.Errorf("symlink chain exceeds %d links: %s", maxSymlinkHops, path)
}

// evalDeepestExisting evaluates symlinks and platform canonical casing on the
// deepest existing prefix of clean, then reattaches any missing tail. If a
// dangling symlink is encountered at the leaf or an ancestor directory, it
// returns the expanded destination as next for another hop.
func evalDeepestExisting(clean string) (resolvedPath, string, error) {
	var tail []string
	for current := clean; ; {
		evaluated, evalErr := filepath.EvalSymlinks(current)
		if evalErr == nil {
			exact, foldPrefix, caseInsensitive, err := canonicalizeExisting(evaluated)
			if err != nil {
				return resolvedPath{}, "", err
			}
			if len(tail) > 0 {
				info, statErr := os.Stat(exact)
				if statErr != nil {
					return resolvedPath{}, "", statErr
				}
				if !info.IsDir() {
					return resolvedPath{}, "", fmt.Errorf("%s exists and is not a directory", exact)
				}
			}
			realFull := joinTail(exact, tail)
			canonicalFull := realFull
			if caseInsensitive {
				canonicalFull = foldPathCase(realFull, foldPrefix)
			}
			return resolvedPath{
				real:      realFull,
				canonical: canonicalFull,
				existed:   len(tail) == 0,
			}, "", nil
		}
		if !errors.Is(evalErr, os.ErrNotExist) {
			return resolvedPath{}, "", evalErr
		}
		info, lstatErr := os.Lstat(current)
		if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			next, readErr := expandDanglingLink(current, tail)
			if readErr != nil {
				return resolvedPath{}, "", readErr
			}
			return resolvedPath{}, next, nil
		}
		if lstatErr != nil && !errors.Is(lstatErr, os.ErrNotExist) {
			return resolvedPath{}, "", lstatErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			realFull := joinTail(current, tail)
			return resolvedPath{
				real:      realFull,
				canonical: foldMissingRoot(realFull),
				existed:   false,
			}, "", nil
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}

func expandDanglingLink(linkPath string, tail []string) (string, error) {
	target, err := os.Readlink(linkPath)
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(target) {
		parent, err := filepath.EvalSymlinks(filepath.Dir(linkPath))
		if err != nil {
			return "", err
		}
		target = filepath.Join(parent, target)
	}
	return joinTail(target, tail), nil
}

func joinTail(base string, reversedTail []string) string {
	path := base
	for index := len(reversedTail) - 1; index >= 0; index-- {
		path = filepath.Join(path, reversedTail[index])
	}
	return filepath.Clean(path)
}

func foldPathCase(path, mountPrefix string) string {
	return foldPathCaseWithSep(path, mountPrefix, string(filepath.Separator))
}

func foldPathCaseWithSep(path, mountPrefix, sep string) string {
	if mountPrefix != "" && mountPrefix != sep {
		if path == mountPrefix {
			return path
		}
		prefix := mountPrefix
		if !strings.HasSuffix(prefix, sep) {
			prefix += sep
		}
		if strings.HasPrefix(path, prefix) {
			return mountPrefix + strings.ToLower(path[len(mountPrefix):])
		}
	}
	return strings.ToLower(path)
}

// caseFoldPrefix walks ancestors of a case-insensitive directory to find the
// top of its contiguous case-insensitive subtree beneath the deepest
// case-sensitive ancestor. Components up to and including the returned prefix
// retain their exact on-disk casing; descendants beneath it are folded.
func caseFoldPrefix(dirPath string, parentFn func(string) string, isCaseInsensitive func(string) (bool, error)) (string, error) {
	cur := parentFn(dirPath)
	for cur != "" && cur != dirPath {
		caseInsensitive, err := isCaseInsensitive(cur)
		if err != nil {
			return "", err
		}
		if !caseInsensitive {
			return dirPath, nil
		}
		next := parentFn(cur)
		if next == cur {
			break
		}
		dirPath = cur
		cur = next
	}
	return "", nil
}
