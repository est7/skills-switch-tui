package filelock

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
)

// WithExclusive serializes a read-modify-write transaction across processes.
// The lock file is intentionally persistent; the kernel releases the advisory
// lock automatically when the process exits.
func WithExclusive(target string, operation func() error) error {
	return WithExclusiveSet([]string{target}, operation)
}

// WithExclusiveSet acquires exclusive advisory locks for every target in a
// deterministic canonical order (canonicalized through symlinks, deduplicated,
// and sorted lexicographically), runs operation, and releases locks in reverse
// acquisition order. Because OS advisory locks (flock / LockFileEx) are
// non-reentrant across distinct file descriptions, deduplicating canonical
// symlink aliases prevents self-deadlock while global lexicographic ordering
// prevents cross-process AB/BA deadlocks.
func WithExclusiveSet(targets []string, operation func() error) error {
	if len(targets) == 0 {
		return operation()
	}
	seen := make(map[string]struct{}, len(targets))
	canonicalTargets := make([]string, 0, len(targets))
	for _, target := range targets {
		resolved, err := canonicalTargetPath(target)
		if err != nil {
			return err
		}
		if _, exists := seen[resolved]; exists {
			continue
		}
		seen[resolved] = struct{}{}
		canonicalTargets = append(canonicalTargets, resolved)
	}
	sort.Strings(canonicalTargets)

	lockRoot := filepath.Join(os.TempDir(), "skills-switch-locks")
	if err := os.MkdirAll(lockRoot, 0o700); err != nil {
		return fmt.Errorf("create lock directory: %w", err)
	}

	releases := make([]func(), 0, len(canonicalTargets))
	releaseAll := func() {
		for index := len(releases) - 1; index >= 0; index-- {
			releases[index]()
		}
	}
	defer releaseAll()

	for _, canonical := range canonicalTargets {
		digest := sha256.Sum256([]byte(canonical))
		lockPath := filepath.Join(lockRoot, fmt.Sprintf("%x.lock", digest))
		release, err := acquireExclusiveLock(lockPath)
		if err != nil {
			return err
		}
		releases = append(releases, release)
	}
	return operation()
}

// canonicalTargetPath resolves target to an absolute path with symlinks
// resolved through the deepest existing ancestor (and follows dangling leaf
// symlinks up to a bounded hop count) so two aliases of the same file always
// map to the same lock file.
func canonicalTargetPath(target string) (string, error) {
	if target == "" {
		return "", errors.New("lock target must not be empty")
	}
	absolute, err := filepath.Abs(target)
	if err != nil {
		return "", fmt.Errorf("resolve lock target: %w", err)
	}
	const maxSymlinkHops = 40
	current := filepath.Clean(absolute)
	for hop := 0; hop < maxSymlinkHops; hop++ {
		if resolved, evalErr := filepath.EvalSymlinks(current); evalErr == nil {
			return filepath.Clean(resolved), nil
		} else if !errors.Is(evalErr, fs.ErrNotExist) {
			return "", fmt.Errorf("resolve lock target %s: %w", target, evalErr)
		}
		// If the leaf itself is a dangling symlink, follow it so a symlink to a
		// not-yet-created file shares the same lock key as its destination path.
		if info, lstatErr := os.Lstat(current); lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			linkTarget, readErr := os.Readlink(current)
			if readErr != nil {
				return "", fmt.Errorf("read lock target symlink %s: %w", current, readErr)
			}
			if !filepath.IsAbs(linkTarget) {
				linkTarget = filepath.Join(filepath.Dir(current), linkTarget)
			}
			current = filepath.Clean(linkTarget)
			continue
		}
		return resolveDeepestExistingAncestor(current)
	}
	return "", fmt.Errorf("resolve lock target %s: too many symlink levels", target)
}

func resolveDeepestExistingAncestor(clean string) (string, error) {
	var tail []string
	for current := clean; ; {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			for index := len(tail) - 1; index >= 0; index-- {
				resolved = filepath.Join(resolved, tail[index])
			}
			return filepath.Clean(resolved), nil
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return "", fmt.Errorf("resolve lock target %s: %w", clean, err)
		}
		parent := filepath.Dir(current)
		if parent == current {
			return clean, nil
		}
		tail = append(tail, filepath.Base(current))
		current = parent
	}
}
