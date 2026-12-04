package filelock

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
)

// WithExclusive serializes a read-modify-write transaction across processes.
// The lock file is intentionally persistent; the kernel releases the advisory
// lock automatically when the process exits.
func WithExclusive(target string, operation func() error) error {
	return WithExclusiveSet([]string{target}, operation)
}

// WithExclusiveSet acquires exclusive advisory locks for every target in a
// deterministic canonical order (canonicalized through parent/leaf symlinks
// and case-insensitive filesystems, deduplicated, and sorted lexicographically),
// runs operation, and releases locks in reverse acquisition order. Because OS
// advisory locks (flock / LockFileEx) are non-reentrant across distinct file
// descriptions, deduplicating canonical aliases prevents self-deadlock while
// global lexicographic ordering prevents cross-process AB/BA deadlocks.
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

func canonicalTargetPath(target string) (string, error) {
	if target == "" {
		return "", errors.New("lock target must not be empty")
	}
	canonical, err := atomicfile.CanonicalPath(target)
	if err != nil {
		return "", fmt.Errorf("resolve lock target %s: %w", target, err)
	}
	return canonical, nil
}
