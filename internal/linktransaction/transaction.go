// Package linktransaction executes reversible batches of symbolic-link changes.
// Callers own projection policy and source validation; this package owns the
// filesystem transaction, concurrent-change checks, and rollback semantics.
package linktransaction

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
)

type action int

const (
	invalidAction action = iota
	createAction
	removeAction
	replaceAction
)

type Change struct {
	action         action
	path           string
	target         string
	expectedTarget string
	root           string
}

func Create(path, target string) Change {
	return Change{action: createAction, path: path, target: target}
}

func Remove(path, expectedTarget string) Change {
	return Change{action: removeAction, path: path, expectedTarget: expectedTarget}
}

func Replace(path, expectedTarget, target string) Change {
	return Change{action: replaceAction, path: path, target: target, expectedTarget: expectedTarget}
}

// WithRoot returns a copy of c confined so every existing ancestor between
// root and c's target leaf must resolve inside canonical root during validate,
// directory creation, apply, and rollback. An empty root leaves c unconfined.
func (c Change) WithRoot(root string) Change {
	c.root = root
	return c
}

// TargetMatcher decides whether an on-disk symlink target is the target a
// caller planned against. The actual target is the raw value from Readlink.
type TargetMatcher func(linkPath, actualTarget, expectedTarget string) bool

type Engine struct {
	Label          string
	ValidateTarget func(string) error
	Conflict       func(path, reason string) error
	MatchTarget    TargetMatcher
	beforeApply    func(Change)
}

type createdDirectory struct {
	path string
	root string
}

// Applied is a successfully executed transaction that can later be restored.
// Restore is concurrency-safe: it never overwrites a path changed by another
// actor after the transaction completed.
type Applied struct {
	engine             Engine
	changes            []Change
	createdDirectories []createdDirectory
}

func (a Applied) Restore() error {
	err := a.engine.rollback(a.changes)
	cleanupDirectories(a.createdDirectories)
	return err
}

func (e Engine) Execute(changes []Change) (Applied, error) {
	if len(changes) == 0 {
		return Applied{engine: e}, nil
	}
	executed := make([]Change, 0, len(changes))
	createdDirectories := make([]createdDirectory, 0)
	for _, next := range changes {
		if e.beforeApply != nil {
			e.beforeApply(next)
		}
		if err := e.validate(next); err != nil {
			return Applied{}, e.fail(err, executed, createdDirectories)
		}
		if next.action == createAction {
			created, err := ensureDirectory(filepath.Dir(next.path), next.root)
			if err != nil {
				return Applied{}, e.fail(fmt.Errorf("create %s directory: %w", e.label(), err), executed, createdDirectories)
			}
			for _, dir := range created {
				createdDirectories = append(createdDirectories, createdDirectory{path: dir, root: next.root})
			}
			// Directory creation widens the race window, so recheck immediately
			// before mutating the target path.
			if err := e.validate(next); err != nil {
				return Applied{}, e.fail(err, executed, createdDirectories)
			}
		}
		if err := e.apply(next); err != nil {
			return Applied{}, e.fail(fmt.Errorf("apply %s change %s: %w", e.label(), next.path, err), executed, createdDirectories)
		}
		executed = append(executed, next)
	}
	return Applied{
		engine:             e,
		changes:            append([]Change(nil), executed...),
		createdDirectories: append([]createdDirectory(nil), createdDirectories...),
	}, nil
}

func (e Engine) validate(next Change) error {
	if err := next.validate(); err != nil {
		return fmt.Errorf("invalid %s change: %w", e.label(), err)
	}
	if err := CheckPathWithinRoot(next.root, next.path); err != nil {
		return e.conflict(next.path, err.Error())
	}
	if (next.action == createAction || next.action == replaceAction) && e.ValidateTarget != nil {
		if err := e.ValidateTarget(next.target); err != nil {
			return err
		}
	}
	expected := next.target
	if next.action == removeAction || next.action == replaceAction {
		expected = next.expectedTarget
	}
	matches, exists, conflict, err := e.inspect(next.path, expected)
	if err != nil {
		return e.conflict(next.path, "inspect after preflight: "+err.Error())
	}
	if next.action == createAction && !exists && !conflict {
		return nil
	}
	if (next.action == removeAction || next.action == replaceAction) && exists && matches && !conflict {
		return nil
	}
	return e.conflict(next.path, "target changed after preflight")
}

func (e Engine) apply(next Change) error {
	switch next.action {
	case createAction:
		return os.Symlink(next.target, next.path)
	case removeAction:
		return os.Remove(next.path)
	case replaceAction:
		if err := os.Remove(next.path); err != nil {
			return err
		}
		if err := os.Symlink(next.target, next.path); err != nil {
			if confineErr := CheckPathWithinRoot(next.root, next.path); confineErr != nil {
				return errors.Join(err, fmt.Errorf("refuse unsafe restore after failed replacement: %w", confineErr))
			}
			_, exists, _, inspectErr := e.inspect(next.path, next.target)
			if inspectErr != nil {
				return errors.Join(err, fmt.Errorf("inspect failed replacement: %w", inspectErr))
			}
			if exists {
				return errors.Join(err, fmt.Errorf("preserve concurrently changed target %s", next.path))
			}
			if restoreErr := os.Symlink(next.expectedTarget, next.path); restoreErr != nil {
				return errors.Join(err, fmt.Errorf("restore original target: %w", restoreErr))
			}
			return err
		}
		return nil
	default:
		return fmt.Errorf("unknown %s action %d", e.label(), next.action)
	}
}

func (e Engine) fail(applyErr error, executed []Change, createdDirectories []createdDirectory) error {
	rollbackErr := e.rollback(executed)
	cleanupDirectories(createdDirectories)
	if rollbackErr == nil {
		return applyErr
	}
	return errors.Join(applyErr, fmt.Errorf("rollback %s changes: %w", e.label(), rollbackErr))
}

func (e Engine) rollback(changes []Change) error {
	var rollbackErrors []error
	for index := len(changes) - 1; index >= 0; index-- {
		next := changes[index]
		if err := CheckPathWithinRoot(next.root, next.path); err != nil {
			rollbackErrors = append(rollbackErrors, fmt.Errorf("refuse rollback outside root for %s: %w", next.path, err))
			continue
		}
		switch next.action {
		case createAction:
			matches, exists, conflict, err := e.inspect(next.path, next.target)
			if err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect %s: %w", next.path, err))
				continue
			}
			if !exists {
				continue
			}
			if conflict || !matches {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("preserve concurrently changed target %s", next.path))
				continue
			}
			if err := os.Remove(next.path); err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("remove %s: %w", next.path, err))
			}
		case removeAction:
			original := next.expectedTarget
			matches, exists, conflict, err := e.inspect(next.path, original)
			if err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect %s: %w", next.path, err))
				continue
			}
			if exists {
				if conflict || !matches {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("preserve concurrently changed target %s", next.path))
				}
				continue
			}
			if err := os.Symlink(original, next.path); err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("restore %s: %w", next.path, err))
			}
		case replaceAction:
			original := next.expectedTarget
			originalMatches, exists, originalConflict, err := e.inspect(next.path, original)
			if err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect %s: %w", next.path, err))
				continue
			}
			if exists && originalMatches && !originalConflict {
				continue
			}
			newMatches, _, newConflict, err := e.inspect(next.path, next.target)
			if err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("inspect %s: %w", next.path, err))
				continue
			}
			if exists && (newConflict || !newMatches) {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("preserve concurrently changed target %s", next.path))
				continue
			}
			if exists {
				if err := os.Remove(next.path); err != nil {
					rollbackErrors = append(rollbackErrors, fmt.Errorf("restore %s: %w", next.path, err))
					continue
				}
			}
			if err := os.Symlink(original, next.path); err != nil {
				rollbackErrors = append(rollbackErrors, fmt.Errorf("restore %s: %w", next.path, err))
			}
		}
	}
	return errors.Join(rollbackErrors...)
}

func (e Engine) inspect(path, expectedTarget string) (matches, exists, conflict bool, err error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, false, nil
	}
	if err != nil {
		return false, false, false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return false, true, true, nil
	}
	actualTarget, err := os.Readlink(path)
	if err != nil {
		return false, true, false, err
	}
	matcher := e.MatchTarget
	if matcher == nil {
		matcher = ExactTarget
	}
	if !matcher(path, actualTarget, expectedTarget) {
		return false, true, true, nil
	}
	return true, true, false, nil
}

func ExactTarget(_ string, actualTarget, expectedTarget string) bool {
	return actualTarget == expectedTarget
}

func EquivalentTarget(linkPath, actualTarget, expectedTarget string) bool {
	resolve := func(target string) string {
		if !filepath.IsAbs(target) {
			target = filepath.Join(filepath.Dir(linkPath), target)
		}
		return filepath.Clean(target)
	}
	return resolve(actualTarget) == resolve(expectedTarget)
}

func (e Engine) conflict(path, reason string) error {
	if e.Conflict != nil {
		return e.Conflict(path, reason)
	}
	return fmt.Errorf("%s conflict at %s: %s", e.label(), path, reason)
}

func (e Engine) label() string {
	if strings.TrimSpace(e.Label) == "" {
		return "link transaction"
	}
	return e.Label
}

func (c Change) validate() error {
	if c.action != createAction && c.action != removeAction && c.action != replaceAction {
		return errors.New("change must be created with Create, Remove, or Replace")
	}
	if c.path == "" {
		return errors.New("path is required")
	}
	switch c.action {
	case createAction:
		if c.target == "" {
			return errors.New("create target is required")
		}
	case removeAction:
		if c.expectedTarget == "" {
			return errors.New("remove expected target is required")
		}
	case replaceAction:
		if c.expectedTarget == "" || c.target == "" {
			return errors.New("replace expected and new targets are required")
		}
	}
	return nil
}

// CheckPathWithinRoot verifies that targetPath lies lexically inside root and
// that every existing ancestor directory between root and targetPath's leaf
// resolves inside canonical root (rejecting intermediate symlinks that escape
// root, including dangling links). The leaf itself is not dereferenced because
// managed symlinks legitimately point to SSOT sources outside root.
// An empty root disables confinement checks.
func CheckPathWithinRoot(root, targetPath string) error {
	if root == "" {
		return nil
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return fmt.Errorf("resolve root %s: %w", root, err)
	}
	absRoot = filepath.Clean(absRoot)
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return fmt.Errorf("resolve target %s: %w", targetPath, err)
	}
	absTarget = filepath.Clean(absTarget)

	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path %s escapes root %s", targetPath, root)
	}

	canonRoot, err := atomicfile.CanonicalPath(absRoot)
	if err != nil {
		return fmt.Errorf("resolve root %s: %w", root, err)
	}
	if rootInfo, statErr := os.Stat(absRoot); statErr == nil && !rootInfo.IsDir() {
		return fmt.Errorf("root %s exists and is not a directory", root)
	}

	parentRel := filepath.Dir(rel)
	if parentRel == "." {
		return nil
	}

	current := absRoot
	for _, component := range strings.Split(parentRel, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		_, lstatErr := os.Lstat(current)
		if errors.Is(lstatErr, os.ErrNotExist) {
			break
		}
		if lstatErr != nil {
			return fmt.Errorf("inspect %s: %w", current, lstatErr)
		}
		canonCurrent, canonErr := atomicfile.CanonicalPath(current)
		if canonErr != nil {
			return fmt.Errorf("resolve %s: %w", current, canonErr)
		}
		if !isWithinRoot(canonCurrent, canonRoot) {
			return fmt.Errorf("path %s escapes root %s via symlink %s -> %s", targetPath, root, current, canonCurrent)
		}
		info, statErr := os.Stat(current)
		if errors.Is(statErr, os.ErrNotExist) {
			return fmt.Errorf("parent %s is a broken symlink", current)
		}
		if statErr != nil {
			return fmt.Errorf("inspect %s: %w", current, statErr)
		}
		if !info.IsDir() {
			return fmt.Errorf("%s exists and is not a directory", current)
		}
	}
	return nil
}

func isWithinRoot(candidate, root string) bool {
	if candidate == root {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(root, sep) {
		return strings.HasPrefix(candidate, root)
	}
	return strings.HasPrefix(candidate, root+sep)
}

func ensureDirectory(path, root string) ([]string, error) {
	if root != "" {
		return ensureConfinedDirectory(path, root)
	}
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

// ensureConfinedDirectory creates missing directory components one step at a
// time from root down to path, re-checking canonical root confinement before
// creating each component so a swapped intermediate symlink cannot redirect
// directory creation outside root. Returns created directories deepest-first.
func ensureConfinedDirectory(path, root string) ([]string, error) {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return nil, fmt.Errorf("resolve root %s: %w", root, err)
	}
	absRoot = filepath.Clean(absRoot)
	absDir, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("resolve directory %s: %w", path, err)
	}
	absDir = filepath.Clean(absDir)

	rel, err := filepath.Rel(absRoot, absDir)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return nil, fmt.Errorf("directory %s escapes root %s", path, root)
	}
	canonRoot, err := atomicfile.CanonicalPath(absRoot)
	if err != nil {
		return nil, fmt.Errorf("resolve root %s: %w", root, err)
	}
	if rootInfo, statErr := os.Stat(absRoot); statErr == nil {
		if !rootInfo.IsDir() {
			return nil, fmt.Errorf("root %s exists and is not a directory", root)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, statErr
	} else {
		return nil, fmt.Errorf("root %s does not exist", root)
	}
	if rel == "." {
		return nil, nil
	}

	var created []string
	current := absRoot
	for _, component := range strings.Split(rel, string(filepath.Separator)) {
		current = filepath.Join(current, component)
		if err := CheckPathWithinRoot(absRoot, current); err != nil {
			cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
			return nil, err
		}
		_, lstatErr := os.Lstat(current)
		if errors.Is(lstatErr, os.ErrNotExist) {
			if mkErr := os.Mkdir(current, 0o755); mkErr != nil && !errors.Is(mkErr, os.ErrExist) {
				cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
				return nil, mkErr
			} else if mkErr == nil {
				created = append(created, current)
				continue
			}
		} else if lstatErr != nil {
			cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
			return nil, lstatErr
		}
		canonCurrent, canonErr := atomicfile.CanonicalPath(current)
		if canonErr != nil {
			cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
			return nil, fmt.Errorf("resolve %s: %w", current, canonErr)
		}
		if !isWithinRoot(canonCurrent, canonRoot) {
			cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
			return nil, fmt.Errorf("directory %s escapes root %s via symlink %s -> %s", path, root, current, canonCurrent)
		}
		info, statErr := os.Stat(current)
		if statErr != nil {
			cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
			return nil, statErr
		}
		if !info.IsDir() {
			cleanupDirectories(wrapCreatedDirs(reverseStrings(created), root))
			return nil, fmt.Errorf("%s exists and is not a directory", current)
		}
	}
	return reverseStrings(created), nil
}

func reverseStrings(items []string) []string {
	out := make([]string, len(items))
	for i := range items {
		out[i] = items[len(items)-1-i]
	}
	return out
}

func wrapCreatedDirs(paths []string, root string) []createdDirectory {
	out := make([]createdDirectory, len(paths))
	for i, path := range paths {
		out[i] = createdDirectory{path: path, root: root}
	}
	return out
}

func cleanupDirectories(dirs []createdDirectory) {
	for _, dir := range dirs {
		if dir.root != "" {
			if err := CheckPathWithinRoot(dir.root, dir.path); err != nil {
				continue
			}
			canonRoot, rootErr := atomicfile.CanonicalPath(dir.root)
			canonDir, dirErr := atomicfile.CanonicalPath(dir.path)
			if rootErr != nil || dirErr != nil || !isWithinRoot(canonDir, canonRoot) {
				continue
			}
		}
		info, err := os.Lstat(dir.path)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			continue
		}
		_ = os.Remove(dir.path)
	}
}
