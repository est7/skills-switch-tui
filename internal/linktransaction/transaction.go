// Package linktransaction executes reversible batches of symbolic-link changes.
// Callers own projection policy and source validation; this package owns the
// filesystem transaction, concurrent-change checks, and rollback semantics.
package linktransaction

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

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

type retainedParent struct {
	root     *os.Root
	ownsRoot bool
	info     os.FileInfo
	once     *sync.Once
	closeErr error
}

func openRetainedParent(pinnedRoot *os.Root, resolvedParent string) (retainedParent, error) {
	if resolvedParent == "" || resolvedParent == "." {
		info, err := pinnedRoot.Stat(".")
		if err != nil {
			return retainedParent{}, err
		}
		return retainedParent{root: pinnedRoot, ownsRoot: false, info: info}, nil
	}
	return openOwnedParent(pinnedRoot, resolvedParent)
}

func openOwnedParent(baseRoot *os.Root, resolvedParent string) (retainedParent, error) {
	rel := resolvedParent
	if rel == "" {
		rel = "."
	}
	parentRoot, err := baseRoot.OpenRoot(rel)
	if err != nil {
		return retainedParent{}, err
	}
	info, err := parentRoot.Stat(".")
	if err != nil {
		_ = parentRoot.Close()
		return retainedParent{}, err
	}
	return retainedParent{
		root:     parentRoot,
		ownsRoot: true,
		info:     info,
		once:     &sync.Once{},
	}, nil
}

func openUnconfinedParent(linkPath string) (retainedParent, string, string, error) {
	if linkPath == "" || os.IsPathSeparator(linkPath[len(linkPath)-1]) {
		return retainedParent{}, "", "", fmt.Errorf("invalid link path %s", linkPath)
	}
	parentDir, leaf := splitRawParentLeaf(linkPath)
	if leaf == "" || leaf == "." || leaf == ".." {
		return retainedParent{}, "", "", fmt.Errorf("invalid link path %s", linkPath)
	}
	resolvedParent, err := atomicfile.EvalPath(parentDir)
	if err != nil {
		return retainedParent{}, "", "", err
	}
	parentRoot, err := os.OpenRoot(resolvedParent)
	if err != nil {
		return retainedParent{}, "", "", err
	}
	info, err := parentRoot.Stat(".")
	if err != nil {
		_ = parentRoot.Close()
		return retainedParent{}, "", "", err
	}
	return retainedParent{
		root:     parentRoot,
		ownsRoot: true,
		info:     info,
		once:     &sync.Once{},
	}, resolvedParent, leaf, nil
}

// splitRawParentLeaf splits path into parent and leaf without filepath.Clean so
// unexpanded symlink segments before ".." are preserved for atomicfile.EvalPath.
func splitRawParentLeaf(path string) (parent, leaf string) {
	volLen := len(filepath.VolumeName(path))
	lastSep := -1
	for i := len(path) - 1; i >= volLen; i-- {
		if os.IsPathSeparator(path[i]) {
			lastSep = i
			break
		}
	}
	if lastSep < 0 {
		if volLen > 0 {
			return path[:volLen], path[volLen:]
		}
		return ".", path
	}
	if lastSep == volLen || lastSep == 0 {
		return path[:lastSep+1], path[lastSep+1:]
	}
	return path[:lastSep], path[lastSep+1:]
}

func (r *retainedParent) close() error {
	if r == nil || !r.ownsRoot || r.root == nil {
		return nil
	}
	if r.once != nil {
		r.once.Do(func() {
			r.closeErr = r.root.Close()
		})
		return r.closeErr
	}
	return r.root.Close()
}

type createdDirectory struct {
	path          string
	relPath       string
	root          string
	canonicalPath string
	leaf          string
	parent        retainedParent
	dirInfo       os.FileInfo
}

type pinnedLocation struct {
	absRoot        string
	resolvedParent string
	resolvedRel    string
	parent         retainedParent
}

type appliedChange struct {
	change         Change
	absRoot        string
	resolvedParent string
	resolvedRel    string
	parent         retainedParent
}

type pinnedRoot struct {
	root          *os.Root
	canonicalPath string
}

// RootSet holds pinned *os.Root directory handles keyed by cleaned absolute
// root path so preflight, verification, apply, rollback, and directory cleanup
// operate on the same root directory descriptors opened at preflight.
type RootSet struct {
	mu     sync.Mutex
	roots  map[string]pinnedRoot
	closed bool
}

// NewRootSet creates an empty RootSet ready to pin confinement roots.
func NewRootSet() *RootSet {
	return &RootSet{roots: make(map[string]pinnedRoot)}
}

// Pin opens and retains an *os.Root handle for root if it has not already been
// pinned in this set. An empty root is a no-op.
func (s *RootSet) Pin(root string) error {
	if root == "" {
		return nil
	}
	if s == nil {
		return errors.New("root set is nil")
	}
	absRoot, err := cleanAbsPath(root)
	if err != nil {
		return fmt.Errorf("resolve root %s: %w", root, err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return fmt.Errorf("root set is closed")
	}
	if _, ok := s.roots[absRoot]; ok {
		return nil
	}
	opened, err := os.OpenRoot(absRoot)
	if err != nil {
		return fmt.Errorf("open root %s: %w", root, err)
	}
	canonicalPath, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		_ = opened.Close()
		return fmt.Errorf("resolve canonical root %s: %w", root, err)
	}
	s.roots[absRoot] = pinnedRoot{
		root:          opened,
		canonicalPath: filepath.Clean(canonicalPath),
	}
	return nil
}

// Close closes every pinned *os.Root handle in the set. Close is idempotent.
func (s *RootSet) Close() error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	toClose := s.roots
	s.roots = nil
	s.mu.Unlock()

	var errs []error
	for _, entry := range toClose {
		if err := entry.root.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *RootSet) get(absRoot string) (pinnedRoot, bool) {
	if s == nil {
		return pinnedRoot{}, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed || s.roots == nil {
		return pinnedRoot{}, false
	}
	r, ok := s.roots[absRoot]
	return r, ok
}

func (s *RootSet) resolveTarget(root, targetPath string, allowRootItself bool) (pinnedRoot, string, string, error) {
	absRoot, err := cleanAbsPath(root)
	if err != nil {
		return pinnedRoot{}, "", "", fmt.Errorf("resolve root %s: %w", root, err)
	}
	absTarget, err := cleanAbsPath(targetPath)
	if err != nil {
		return pinnedRoot{}, "", "", fmt.Errorf("resolve target %s: %w", targetPath, err)
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || (!allowRootItself && rel == ".") {
		return pinnedRoot{}, "", "", fmt.Errorf("path %s escapes root %s", targetPath, root)
	}
	pinned, ok := s.get(absRoot)
	if !ok {
		return pinnedRoot{}, "", "", fmt.Errorf("root %s is not pinned", root)
	}
	return pinned, absRoot, rel, nil
}

// CheckPath verifies that targetPath lies lexically within root and that every
// existing ancestor directory resolves inside the pinned *os.Root without
// escaping via symlinks.
func (s *RootSet) CheckPath(root, targetPath string) error {
	if root == "" {
		return nil
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, targetPath, false)
	if err != nil {
		return err
	}
	_, err = resolveLeafWithinPinnedRoot(pinned, absRoot, root, targetPath, rel)
	return err
}

// Lstat inspects targetPath using the pinned *os.Root when root is non-empty.
func (s *RootSet) Lstat(root, targetPath string) (os.FileInfo, error) {
	if root == "" {
		return os.Lstat(targetPath)
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, targetPath, false)
	if err != nil {
		return nil, err
	}
	resolvedRel, err := resolveLeafWithinPinnedRoot(pinned, absRoot, root, targetPath, rel)
	if err != nil {
		return nil, err
	}
	info, err := pinned.root.Lstat(resolvedRel)
	return info, wrapRootEscapeErr(root, targetPath, err)
}

// Readlink reads the symlink at targetPath using the pinned *os.Root when root
// is non-empty.
func (s *RootSet) Readlink(root, targetPath string) (string, error) {
	if root == "" {
		return os.Readlink(targetPath)
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, targetPath, false)
	if err != nil {
		return "", err
	}
	resolvedRel, err := resolveLeafWithinPinnedRoot(pinned, absRoot, root, targetPath, rel)
	if err != nil {
		return "", err
	}
	target, err := pinned.root.Readlink(resolvedRel)
	return target, wrapRootEscapeErr(root, targetPath, err)
}

// ResolveParent resolves the canonical real parent directory for targetPath.
// When root is non-empty, every existing ancestor between root and targetPath's
// leaf is walked inside the pinned *os.Root.
func (s *RootSet) ResolveParent(root, targetPath string) (string, error) {
	if root == "" {
		parentDir, _ := splitRawParentLeaf(targetPath)
		return atomicfile.CanonicalPath(parentDir)
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, targetPath, false)
	if err != nil {
		return "", err
	}
	resolvedRel, err := resolveLeafWithinPinnedRoot(pinned, absRoot, root, targetPath, rel)
	if err != nil {
		return "", err
	}
	resolvedParent, _ := splitResolvedParentLeaf(resolvedRel)
	parentPath := pinned.canonicalPath
	if resolvedParent != "" {
		parentPath = filepath.Join(pinned.canonicalPath, resolvedParent)
	}
	if canon, canonErr := atomicfile.CanonicalPath(parentPath); canonErr == nil {
		return canon, nil
	}
	return filepath.Clean(parentPath), nil
}

// Symlink creates a symlink at linkPath pointing to target using the pinned
// *os.Root when root is non-empty.
func (s *RootSet) Symlink(root, target, linkPath string) error {
	loc, err := s.symlinkPinned(root, target, linkPath)
	return errors.Join(err, loc.parent.close())
}

func (s *RootSet) symlinkPinned(root, target, linkPath string) (pinnedLocation, error) {
	if root == "" {
		parent, resolvedParent, leaf, err := openUnconfinedParent(linkPath)
		if err != nil {
			return pinnedLocation{}, err
		}
		if err := createSymlinkInParent(parent.root, target, leaf); err != nil {
			_ = parent.close()
			return pinnedLocation{}, err
		}
		return pinnedLocation{
			resolvedParent: resolvedParent,
			resolvedRel:    leaf,
			parent:         parent,
		}, nil
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, linkPath, false)
	if err != nil {
		return pinnedLocation{}, err
	}
	resolvedRel, err := resolveLeafWithinPinnedRoot(pinned, absRoot, root, linkPath, rel)
	if err != nil {
		return pinnedLocation{}, err
	}
	resolvedParent, leaf := splitResolvedParentLeaf(resolvedRel)
	parent, err := openRetainedParent(pinned.root, resolvedParent)
	if err != nil {
		return pinnedLocation{}, wrapRootEscapeErr(root, linkPath, err)
	}
	if err := createSymlinkInParent(parent.root, target, leaf); err != nil {
		_ = parent.close()
		return pinnedLocation{}, wrapRootEscapeErr(root, linkPath, err)
	}
	return pinnedLocation{
		absRoot:        absRoot,
		resolvedParent: resolvedParent,
		resolvedRel:    resolvedRel,
		parent:         parent,
	}, nil
}

// ReplaceSymlink atomically replaces the symlink at linkPath with a symlink
// pointing to target by creating a unique sibling temporary symlink and renaming
// it over linkPath without leaving an absent gap.
func (s *RootSet) ReplaceSymlink(root, target, linkPath string) error {
	loc, err := s.replaceSymlinkPinned(root, target, linkPath)
	return errors.Join(err, loc.parent.close())
}

func (s *RootSet) replaceSymlinkPinned(root, target, linkPath string) (pinnedLocation, error) {
	if root == "" {
		parent, resolvedParent, leaf, err := openUnconfinedParent(linkPath)
		if err != nil {
			return pinnedLocation{}, err
		}
		if err := replaceSymlinkInRoot(parent.root, target, leaf); err != nil {
			_ = parent.close()
			return pinnedLocation{}, err
		}
		return pinnedLocation{
			resolvedParent: resolvedParent,
			resolvedRel:    leaf,
			parent:         parent,
		}, nil
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, linkPath, false)
	if err != nil {
		return pinnedLocation{}, err
	}
	resolvedRel, err := resolveLeafWithinPinnedRoot(pinned, absRoot, root, linkPath, rel)
	if err != nil {
		return pinnedLocation{}, err
	}
	resolvedParent, leaf := splitResolvedParentLeaf(resolvedRel)
	parent, err := openRetainedParent(pinned.root, resolvedParent)
	if err != nil {
		return pinnedLocation{}, wrapRootEscapeErr(root, linkPath, err)
	}
	if err := replaceSymlinkInRoot(parent.root, target, leaf); err != nil {
		_ = parent.close()
		return pinnedLocation{}, wrapRootEscapeErr(root, linkPath, err)
	}
	return pinnedLocation{
		absRoot:        absRoot,
		resolvedParent: resolvedParent,
		resolvedRel:    resolvedRel,
		parent:         parent,
	}, nil
}

// Remove deletes targetPath using the pinned *os.Root when root is non-empty.
func (s *RootSet) Remove(root, targetPath string) error {
	loc, err := s.removePinned(root, targetPath)
	return errors.Join(err, loc.parent.close())
}

func (s *RootSet) removePinned(root, targetPath string) (pinnedLocation, error) {
	if root == "" {
		parent, resolvedParent, leaf, err := openUnconfinedParent(targetPath)
		if err != nil {
			return pinnedLocation{}, err
		}
		if err := parent.root.Remove(leaf); err != nil {
			_ = parent.close()
			return pinnedLocation{}, err
		}
		return pinnedLocation{
			resolvedParent: resolvedParent,
			resolvedRel:    leaf,
			parent:         parent,
		}, nil
	}
	pinned, absRoot, rel, err := s.resolveTarget(root, targetPath, false)
	if err != nil {
		return pinnedLocation{}, err
	}
	resolvedRel, err := resolveLeafWithinPinnedRoot(pinned, absRoot, root, targetPath, rel)
	if err != nil {
		return pinnedLocation{}, err
	}
	resolvedParent, leaf := splitResolvedParentLeaf(resolvedRel)
	parent, err := openRetainedParent(pinned.root, resolvedParent)
	if err != nil {
		return pinnedLocation{}, wrapRootEscapeErr(root, targetPath, err)
	}
	if err := parent.root.Remove(leaf); err != nil {
		_ = parent.close()
		return pinnedLocation{}, wrapRootEscapeErr(root, targetPath, err)
	}
	return pinnedLocation{
		absRoot:        absRoot,
		resolvedParent: resolvedParent,
		resolvedRel:    resolvedRel,
		parent:         parent,
	}, nil
}

func splitResolvedParentLeaf(resolvedRel string) (parentRel, leaf string) {
	parentRel = filepath.Dir(resolvedRel)
	if parentRel == "." {
		parentRel = ""
	}
	return parentRel, filepath.Base(resolvedRel)
}

func replaceSymlinkInRoot(parentRoot *os.Root, target, leaf string) error {
	tmpRel, err := createTempSymlinkInRoot(parentRoot, target)
	if err != nil {
		return err
	}
	if err := parentRoot.Rename(tmpRel, leaf); err != nil {
		_ = parentRoot.Remove(tmpRel)
		return err
	}
	return nil
}

func createTempSymlinkInRoot(r *os.Root, target string) (string, error) {
	return createTempSymlinkWith(func(name string) (string, error) {
		return name, createSymlinkInParent(r, target, name)
	})
}

func createTempSymlinkWith(create func(name string) (string, error)) (string, error) {
	const maxAttempts = 16
	var raw [8]byte
	for range maxAttempts {
		if _, err := rand.Read(raw[:]); err != nil {
			return "", fmt.Errorf("generate temporary symlink name: %w", err)
		}
		name := ".skills-switch-link-" + hex.EncodeToString(raw[:]) + ".tmp"
		path, err := create(name)
		if err == nil {
			return path, nil
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return "", err
	}
	return "", errors.New("allocate temporary symlink name: too many collisions")
}

func cleanAbsPath(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.Clean(abs), nil
}

func wrapRootEscapeErr(root, targetPath string, err error) error {
	if err == nil {
		return nil
	}
	if root != "" && strings.Contains(err.Error(), "escapes") {
		return fmt.Errorf("path %s escapes root %s: %w", targetPath, root, err)
	}
	return err
}

type walkComponent struct {
	name          string
	originSymlink string
}

func resolveLeafWithinPinnedRoot(pinned pinnedRoot, absRoot, rootLabel, targetLabel, rel string) (string, error) {
	parentRel := filepath.Dir(rel)
	leaf := filepath.Base(rel)
	if parentRel == "." {
		return leaf, nil
	}
	resolvedParent, _, err := walkDirWithinPinnedRoot(pinned, absRoot, rootLabel, targetLabel, parentRel, false, nil)
	if err != nil {
		return "", err
	}
	if resolvedParent == "" {
		return leaf, nil
	}
	return filepath.Join(resolvedParent, leaf), nil
}

// walkDirWithinPinnedRoot walks dirRel segment-by-segment inside pinned.root.
// Relative symlinks and intra-project absolute symlinks (whose canonical targets
// lie inside pinned.canonicalPath) are followed safely within the pinned root,
// while escaping or broken symlinks are rejected. When createMissing is true,
// missing directory components are created via pinned.root.Mkdir and recorded.
func walkDirWithinPinnedRoot(pinned pinnedRoot, absRoot, rootLabel, targetLabel, dirRel string, createMissing bool, roots *RootSet) (string, []createdDirectory, error) {
	const maxSymlinkHops = 40
	const maxExistRetries = 8

	parts := splitRawRelComponents(dirRel, "")
	resolvedDir := ""
	var created []createdDirectory
	hops := 0
	existRetries := 0

	rollbackCreated := func(cause error) error {
		if !createMissing || len(created) == 0 {
			return cause
		}
		rev := reverseCreatedDirs(created)
		if cleanupErr := cleanupDirectoriesWithRoots(rev, roots); cleanupErr != nil {
			return errors.Join(cause, cleanupErr)
		}
		return cause
	}

	for len(parts) > 0 {
		comp := parts[0]
		parts = parts[1:]
		if comp.name == "" || comp.name == "." {
			continue
		}
		if comp.name == ".." {
			if resolvedDir == "" {
				return "", nil, rollbackCreated(fmt.Errorf("path %s escapes root %s", targetLabel, rootLabel))
			}
			resolvedDir = filepath.Dir(resolvedDir)
			if resolvedDir == "." {
				resolvedDir = ""
			}
			continue
		}

		candidate := comp.name
		if resolvedDir != "" {
			candidate = filepath.Join(resolvedDir, comp.name)
		}

		info, lstatErr := pinned.root.Lstat(candidate)
		if errors.Is(lstatErr, os.ErrNotExist) {
			if comp.originSymlink != "" {
				return "", nil, rollbackCreated(fmt.Errorf("parent %s is a broken symlink", filepath.Join(rootLabel, comp.originSymlink)))
			}
			if !createMissing {
				remaining := make([]string, 0, 1+len(parts))
				remaining = append(remaining, candidate)
				for _, p := range parts {
					remaining = append(remaining, p.name)
				}
				return filepath.Join(remaining...), nil, nil
			}
			parent, parentErr := openRetainedParent(pinned.root, resolvedDir)
			if parentErr != nil {
				return "", nil, rollbackCreated(wrapRootEscapeErr(rootLabel, filepath.Join(absRoot, candidate), parentErr))
			}
			mkErr := parent.root.Mkdir(comp.name, 0o755)
			if mkErr != nil {
				_ = parent.close()
				if errors.Is(mkErr, os.ErrExist) && existRetries < maxExistRetries {
					existRetries++
					parts = append([]walkComponent{comp}, parts...)
					continue
				}
				return "", nil, rollbackCreated(wrapRootEscapeErr(rootLabel, filepath.Join(absRoot, candidate), mkErr))
			}
			dirInfo, statErr := parent.root.Lstat(comp.name)
			if statErr != nil {
				_ = parent.close()
				return "", nil, rollbackCreated(wrapRootEscapeErr(rootLabel, filepath.Join(absRoot, candidate), statErr))
			}
			if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
				_ = parent.close()
				return "", nil, rollbackCreated(fmt.Errorf("%s exists and is not a directory", filepath.Join(rootLabel, candidate)))
			}
			created = append(created, createdDirectory{
				path:          filepath.Join(absRoot, candidate),
				relPath:       candidate,
				root:          absRoot,
				canonicalPath: filepath.Join(pinned.canonicalPath, candidate),
				leaf:          comp.name,
				parent:        parent,
				dirInfo:       dirInfo,
			})
			resolvedDir = candidate
			continue
		}
		if lstatErr != nil {
			wrapped := wrapRootEscapeErr(rootLabel, targetLabel, lstatErr)
			if wrapped != lstatErr {
				return "", nil, rollbackCreated(wrapped)
			}
			return "", nil, rollbackCreated(fmt.Errorf("inspect %s: %w", filepath.Join(rootLabel, candidate), lstatErr))
		}

		if info.Mode()&os.ModeSymlink != 0 {
			hops++
			if hops > maxSymlinkHops {
				return "", nil, rollbackCreated(fmt.Errorf("inspect %s: too many levels of symbolic links", filepath.Join(rootLabel, candidate)))
			}
			linkTarget, readErr := pinned.root.Readlink(candidate)
			if readErr != nil {
				wrapped := wrapRootEscapeErr(rootLabel, targetLabel, readErr)
				if wrapped != readErr {
					return "", nil, rollbackCreated(wrapped)
				}
				return "", nil, rollbackCreated(fmt.Errorf("inspect %s: %w", filepath.Join(rootLabel, candidate), readErr))
			}
			origin := comp.originSymlink
			if origin == "" {
				origin = candidate
			}
			if isRelativeSymlinkTarget(linkTarget) {
				targetParts := splitRawRelComponents(linkTarget, origin)
				parts = append(targetParts, parts...)
				continue
			}
			rootInfo, rootInfoErr := pinned.root.Stat(".")
			if rootInfoErr != nil {
				return "", nil, rollbackCreated(fmt.Errorf("inspect %s: %w", rootLabel, wrapRootEscapeErr(rootLabel, targetLabel, rootInfoErr)))
			}
			relInsideRoot, brokenInside, absErr := resolveAbsoluteSymlinkInsideRootInfo(rootInfo, linkTarget, rootLabel, targetLabel)
			if absErr != nil {
				return "", nil, rollbackCreated(absErr)
			}
			if brokenInside {
				return "", nil, rollbackCreated(fmt.Errorf("parent %s is a broken symlink", filepath.Join(rootLabel, origin)))
			}
			resolvedDir = ""
			if relInsideRoot != "." {
				targetParts := splitRawRelComponents(relInsideRoot, origin)
				parts = append(targetParts, parts...)
			}
			continue
		}

		if !info.IsDir() {
			return "", nil, rollbackCreated(fmt.Errorf("%s exists and is not a directory", filepath.Join(rootLabel, candidate)))
		}
		resolvedDir = candidate
	}
	return resolvedDir, created, nil
}

// splitRawRelComponents preserves raw path segments (including "..") so
// symlink targets like "hop/../items" resolve "hop" before popping "..".
func splitRawRelComponents(rel, originSymlink string) []walkComponent {
	raw := strings.Split(filepath.ToSlash(rel), "/")
	out := make([]walkComponent, 0, len(raw))
	for _, seg := range raw {
		if seg == "" || seg == "." {
			continue
		}
		out = append(out, walkComponent{name: seg, originSymlink: originSymlink})
	}
	return out
}

func isRelativeSymlinkTarget(target string) bool {
	if filepath.IsAbs(target) || filepath.VolumeName(target) != "" {
		return false
	}
	if os.PathSeparator == '\\' && (strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\")) {
		return false
	}
	return true
}

func resolveAbsoluteSymlinkInsideCanonical(canonicalRoot, linkTarget, rootLabel, targetLabel string) (rel string, brokenInside bool, err error) {
	rootInfo, err := os.Stat(canonicalRoot)
	if err != nil {
		return "", false, fmt.Errorf("inspect %s: %w", canonicalRoot, err)
	}
	return resolveAbsoluteSymlinkInsideRootInfo(rootInfo, linkTarget, rootLabel, targetLabel)
}

func resolveAbsoluteSymlinkInsideRootInfo(rootInfo os.FileInfo, linkTarget, rootLabel, targetLabel string) (rel string, brokenInside bool, err error) {
	resolved, rem, exists, evalErr := evalRawAbsolutePath(linkTarget)
	if evalErr != nil {
		return "", false, fmt.Errorf("inspect %s: %w", linkTarget, evalErr)
	}
	relPath, inside, idErr := relWithinRootByIdentity(rootInfo, resolved)
	if idErr != nil {
		return "", false, fmt.Errorf("inspect %s: %w", resolved, idErr)
	}
	if !inside {
		return "", false, fmt.Errorf("path %s escapes root %s", targetLabel, rootLabel)
	}
	if exists {
		return relPath, false, nil
	}
	joined := filepath.Clean(filepath.Join(relPath, rem))
	if joined == ".." || strings.HasPrefix(joined, ".."+string(filepath.Separator)) {
		return "", false, fmt.Errorf("path %s escapes root %s", targetLabel, rootLabel)
	}
	return "", true, nil
}

// relWithinRootByIdentity walks existing ancestors of targetPath from leaf to
// root using os.SameFile against rootInfo so mixed case-insensitive parents
// with case-sensitive children on Windows/macOS never fail string prefix checks.
func relWithinRootByIdentity(rootInfo os.FileInfo, targetPath string) (string, bool, error) {
	cur := filepath.Clean(targetPath)
	var tail []string
	for {
		info, err := os.Lstat(cur)
		if err != nil {
			return "", false, err
		}
		if os.SameFile(rootInfo, info) {
			if len(tail) == 0 {
				return ".", true, nil
			}
			for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
				tail[i], tail[j] = tail[j], tail[i]
			}
			return filepath.Join(tail...), true, nil
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", false, nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// evalRawAbsolutePath walks an absolute path segment-by-segment without
// pre-cleaning ".." across unexpanded symlinks, returning either the canonical
// resolved path (exists == true) or the canonical deepest existing ancestor and
// remaining segments (exists == false).
func evalRawAbsolutePath(rawPath string) (resolved, remainder string, exists bool, err error) {
	const maxLinks = 255
	dest, parts := splitVolumeAndRawSegments(rawPath)
	volLen := len(dest)
	linksWalked := 0

	for i := 0; i < len(parts); {
		seg := parts[i]
		if seg == ".." {
			if len(dest) > volLen {
				r := len(dest) - 1
				for ; r >= volLen; r-- {
					if os.IsPathSeparator(dest[r]) {
						break
					}
				}
				if r < volLen {
					dest = dest[:volLen]
				} else {
					dest = dest[:r]
				}
			}
			i++
			continue
		}

		prevDest := dest
		nextDest := dest
		if len(nextDest) > volLen {
			nextDest += string(filepath.Separator)
		}
		nextDest += seg

		info, lstatErr := os.Lstat(nextDest)
		if errors.Is(lstatErr, os.ErrNotExist) {
			canonicalAnc, canonErr := filepath.EvalSymlinks(prevDest)
			if canonErr != nil {
				return "", "", false, canonErr
			}
			return canonicalAnc, filepath.Join(parts[i:]...), false, nil
		}
		if lstatErr != nil {
			return "", "", false, lstatErr
		}

		if info.Mode()&os.ModeSymlink != 0 {
			linksWalked++
			if linksWalked > maxLinks {
				return "", "", false, errors.New("too many levels of symbolic links")
			}
			link, readErr := os.Readlink(nextDest)
			if readErr != nil {
				return "", "", false, readErr
			}
			if !isRelativeSymlinkTarget(link) {
				newPrefix, linkSegs := splitVolumeAndRawSegments(link)
				if os.PathSeparator == '\\' && filepath.VolumeName(link) == "" {
					newPrefix = filepath.VolumeName(dest) + newPrefix
				}
				dest = newPrefix
				volLen = len(dest)
				parts = append(linkSegs, parts[i+1:]...)
				i = 0
				continue
			}
			_, linkSegs := splitVolumeAndRawSegments(link)
			dest = prevDest
			parts = append(linkSegs, parts[i+1:]...)
			i = 0
			continue
		}

		if !info.IsDir() && i+1 < len(parts) {
			return "", "", false, fmt.Errorf("%s is not a directory", nextDest)
		}
		dest = nextDest
		i++
	}

	canonical, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return "", "", false, err
	}
	return canonical, "", true, nil
}

func splitVolumeAndRawSegments(path string) (prefix string, segs []string) {
	volLen := len(filepath.VolumeName(path))
	if volLen < len(path) && os.IsPathSeparator(path[volLen]) {
		volLen++
	}
	prefix = path[:volLen]
	rest := path[volLen:]
	for start := 0; start < len(rest); {
		for start < len(rest) && os.IsPathSeparator(rest[start]) {
			start++
		}
		end := start
		for end < len(rest) && !os.IsPathSeparator(rest[end]) {
			end++
		}
		if end > start {
			seg := rest[start:end]
			if seg != "." {
				segs = append(segs, seg)
			}
		}
		start = end
	}
	return prefix, segs
}

// Applied is a successfully executed transaction that can later be restored.
// Restore is concurrency-safe: it never overwrites a path changed by another
// actor after the transaction completed.
type Applied struct {
	engine             Engine
	changes            []appliedChange
	createdDirectories []createdDirectory
	roots              *RootSet
	ownsRoots          bool
}

func (a Applied) Restore() error {
	err := a.engine.rollbackWithRoots(a.changes, a.roots)
	// Close retained link-parent handles before removing created subdirectories:
	// on Windows os.OpenRoot opens directory handles without FILE_SHARE_DELETE,
	// so keeping rec.parent.root open on a newly created dir blocks its removal.
	err = errors.Join(err, closeRetainedChangeHandles(a.changes))
	err = errors.Join(err, cleanupDirectoriesWithRoots(a.createdDirectories, a.roots))
	if a.ownsRoots && a.roots != nil {
		err = errors.Join(err, a.roots.Close())
	}
	return err
}

// Close releases any retained parent and pinned *os.Root handles owned by this
// Applied result. Close is idempotent.
func (a Applied) Close() error {
	err := closeRetainedHandles(a.changes, a.createdDirectories)
	if a.ownsRoots && a.roots != nil {
		err = errors.Join(err, a.roots.Close())
	}
	return err
}

func closeCreatedDirectoryHandles(dirs []createdDirectory) error {
	var errs []error
	for i := len(dirs) - 1; i >= 0; i-- {
		if err := dirs[i].parent.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func closeRetainedChangeHandles(changes []appliedChange) error {
	var errs []error
	for i := len(changes) - 1; i >= 0; i-- {
		if err := changes[i].parent.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func closeRetainedHandles(changes []appliedChange, dirs []createdDirectory) error {
	return errors.Join(
		closeRetainedChangeHandles(changes),
		closeCreatedDirectoryHandles(dirs),
	)
}

func (e Engine) Execute(changes []Change) (Applied, error) {
	if len(changes) == 0 {
		return Applied{engine: e}, nil
	}
	roots := NewRootSet()
	success := false
	defer func() {
		if !success {
			_ = roots.Close()
		}
	}()
	for _, change := range changes {
		if change.root != "" {
			if err := roots.Pin(change.root); err != nil {
				return Applied{}, e.conflict(change.path, err.Error())
			}
		}
	}
	applied, err := e.executeWithRoots(changes, roots, true)
	if err != nil {
		return Applied{}, err
	}
	success = true
	return applied, nil
}

// ExecuteWithRoots runs changes using caller-pinned root handles without taking
// ownership of roots. Every non-empty Change.root must already be pinned in roots.
func (e Engine) ExecuteWithRoots(changes []Change, roots *RootSet) (Applied, error) {
	if len(changes) == 0 {
		return Applied{engine: e, roots: roots}, nil
	}
	return e.executeWithRoots(changes, roots, false)
}

func (e Engine) executeWithRoots(changes []Change, roots *RootSet, ownsRoots bool) (Applied, error) {
	executed := make([]appliedChange, 0, len(changes))
	createdDirectories := make([]createdDirectory, 0)
	for _, next := range changes {
		if e.beforeApply != nil {
			e.beforeApply(next)
		}
		if err := e.validateWithRoots(next, roots); err != nil {
			return Applied{}, e.failWithRoots(err, executed, createdDirectories, roots)
		}
		if next.action == createAction {
			created, err := ensureDirectoryWithRoots(filepath.Dir(next.path), next.root, roots)
			if err != nil {
				return Applied{}, e.failWithRoots(fmt.Errorf("create %s directory: %w", e.label(), err), executed, createdDirectories, roots)
			}
			createdDirectories = append(createdDirectories, created...)
			// Directory creation widens the race window, so recheck immediately
			// before mutating the target path.
			if err := e.validateWithRoots(next, roots); err != nil {
				return Applied{}, e.failWithRoots(err, executed, createdDirectories, roots)
			}
		}
		applied, err := e.applyWithRoots(next, roots)
		if err != nil {
			return Applied{}, e.failWithRoots(fmt.Errorf("apply %s change %s: %w", e.label(), next.path, err), executed, createdDirectories, roots)
		}
		executed = append(executed, applied)
	}
	return Applied{
		engine:             e,
		changes:            append([]appliedChange(nil), executed...),
		createdDirectories: append([]createdDirectory(nil), createdDirectories...),
		roots:              roots,
		ownsRoots:          ownsRoots,
	}, nil
}

func (e Engine) validateWithRoots(next Change, roots *RootSet) error {
	if err := next.validate(); err != nil {
		return fmt.Errorf("invalid %s change: %w", e.label(), err)
	}
	if err := roots.CheckPath(next.root, next.path); err != nil {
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
	matches, exists, conflict, err := e.inspectWithRoots(roots, next.root, next.path, expected)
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

func (e Engine) applyWithRoots(next Change, roots *RootSet) (appliedChange, error) {
	var loc pinnedLocation
	var err error
	switch next.action {
	case createAction:
		loc, err = roots.symlinkPinned(next.root, next.target, next.path)
	case removeAction:
		loc, err = roots.removePinned(next.root, next.path)
	case replaceAction:
		loc, err = roots.replaceSymlinkPinned(next.root, next.target, next.path)
	default:
		return appliedChange{}, fmt.Errorf("unknown %s action %d", e.label(), next.action)
	}
	if err != nil {
		return appliedChange{}, err
	}
	return appliedChange{
		change:         next,
		absRoot:        loc.absRoot,
		resolvedParent: loc.resolvedParent,
		resolvedRel:    loc.resolvedRel,
		parent:         loc.parent,
	}, nil
}

func (e Engine) failWithRoots(applyErr error, executed []appliedChange, createdDirectories []createdDirectory, roots *RootSet) error {
	rollbackErr := e.rollbackWithRoots(executed, roots)
	// Close retained link-parent handles before removing created directories so
	// handles held on a newly created subdirectory do not block removal on Windows.
	closeErr := closeRetainedChangeHandles(executed)
	cleanupErr := cleanupDirectoriesWithRoots(createdDirectories, roots)
	combinedRollback := errors.Join(rollbackErr, closeErr, cleanupErr)
	if combinedRollback == nil {
		return applyErr
	}
	return errors.Join(applyErr, fmt.Errorf("rollback %s changes: %w", e.label(), combinedRollback))
}

func (e Engine) rollbackWithRoots(changes []appliedChange, roots *RootSet) error {
	var rollbackErrors []error
	for index := len(changes) - 1; index >= 0; index-- {
		if err := e.rollbackChangeWithRoots(changes[index], roots); err != nil {
			rollbackErrors = append(rollbackErrors, err)
		}
	}
	return errors.Join(rollbackErrors...)
}

func (e Engine) rollbackChangeWithRoots(rec appliedChange, roots *RootSet) error {
	next := rec.change
	if next.root != "" {
		if _, ok := roots.get(rec.absRoot); !ok {
			return fmt.Errorf("refuse rollback outside root for %s: root %s is not pinned", next.path, next.root)
		}
	}
	if rec.parent.root == nil {
		if next.root != "" {
			return fmt.Errorf("refuse rollback outside root for %s: missing retained parent root", next.path)
		}
		return fmt.Errorf("refuse rollback for %s: missing retained parent root", next.path)
	}
	if rec.parent.info != nil {
		curParent, statErr := rec.parent.root.Stat(".")
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) && next.action == createAction {
				return nil
			}
			if next.root != "" {
				statErr = wrapRootEscapeErr(next.root, next.path, statErr)
			}
			return fmt.Errorf("inspect %s: %w", next.path, statErr)
		}
		if !os.SameFile(rec.parent.info, curParent) {
			if next.root != "" {
				return fmt.Errorf("refuse rollback outside root for %s: parent directory identity changed", next.path)
			}
			return fmt.Errorf("refuse rollback for %s: parent directory identity changed", next.path)
		}
	}

	leaf := filepath.Base(rec.resolvedRel)
	linkPath := next.path
	if rec.absRoot != "" {
		linkPath = filepath.Join(rec.absRoot, rec.resolvedRel)
	} else if rec.resolvedParent != "" {
		linkPath = filepath.Join(rec.resolvedParent, leaf)
	}
	return e.rollbackInOps(next, linkPath, pinnedLinkOps(rec.parent.root, leaf, next.root, next.path))
}

type linkSlotOps struct {
	lstat    func() (os.FileInfo, error)
	readlink func() (string, error)
	symlink  func(target string) error
	replace  func(target string) error
	remove   func() error
}

func pinnedLinkOps(parentRoot *os.Root, leaf, rootLabel, targetLabel string) linkSlotOps {
	return linkSlotOps{
		lstat: func() (os.FileInfo, error) {
			info, err := parentRoot.Lstat(leaf)
			return info, wrapRootEscapeErr(rootLabel, targetLabel, err)
		},
		readlink: func() (string, error) {
			target, err := parentRoot.Readlink(leaf)
			return target, wrapRootEscapeErr(rootLabel, targetLabel, err)
		},
		symlink: func(target string) error {
			return wrapRootEscapeErr(rootLabel, targetLabel, createSymlinkInParent(parentRoot, target, leaf))
		},
		replace: func(target string) error {
			return wrapRootEscapeErr(rootLabel, targetLabel, replaceSymlinkInRoot(parentRoot, target, leaf))
		},
		remove: func() error {
			return wrapRootEscapeErr(rootLabel, targetLabel, parentRoot.Remove(leaf))
		},
	}
}

func (e Engine) rollbackInOps(next Change, linkPath string, ops linkSlotOps) error {
	switch next.action {
	case createAction:
		matches, exists, conflict, err := e.inspectSlot(ops, linkPath, next.target)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", next.path, err)
		}
		if !exists {
			return nil
		}
		if conflict || !matches {
			return fmt.Errorf("preserve concurrently changed target %s", next.path)
		}
		if err := ops.remove(); err != nil {
			return fmt.Errorf("remove %s: %w", next.path, err)
		}
		return nil
	case removeAction:
		original := next.expectedTarget
		matches, exists, conflict, err := e.inspectSlot(ops, linkPath, original)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", next.path, err)
		}
		if exists {
			if conflict || !matches {
				return fmt.Errorf("preserve concurrently changed target %s", next.path)
			}
			return nil
		}
		if err := ops.symlink(original); err != nil {
			return fmt.Errorf("restore %s: %w", next.path, err)
		}
		return nil
	case replaceAction:
		original := next.expectedTarget
		originalMatches, exists, originalConflict, err := e.inspectSlot(ops, linkPath, original)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", next.path, err)
		}
		if exists && originalMatches && !originalConflict {
			return nil
		}
		newMatches, _, newConflict, err := e.inspectSlot(ops, linkPath, next.target)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", next.path, err)
		}
		if exists && (newConflict || !newMatches) {
			return fmt.Errorf("preserve concurrently changed target %s", next.path)
		}
		if exists {
			if err := ops.replace(original); err != nil {
				return fmt.Errorf("restore %s: %w", next.path, err)
			}
			return nil
		}
		if err := ops.symlink(original); err != nil {
			return fmt.Errorf("restore %s: %w", next.path, err)
		}
		return nil
	default:
		return nil
	}
}

func (e Engine) inspectWithRoots(roots *RootSet, root, path, expectedTarget string) (matches, exists, conflict bool, err error) {
	return e.inspectSlot(linkSlotOps{
		lstat:    func() (os.FileInfo, error) { return roots.Lstat(root, path) },
		readlink: func() (string, error) { return roots.Readlink(root, path) },
	}, path, expectedTarget)
}

func (e Engine) inspectSlot(ops linkSlotOps, linkPath, expectedTarget string) (matches, exists, conflict bool, err error) {
	info, err := ops.lstat()
	if errors.Is(err, os.ErrNotExist) {
		return false, false, false, nil
	}
	if err != nil {
		return false, false, false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return false, true, true, nil
	}
	actualTarget, err := ops.readlink()
	if err != nil {
		return false, true, false, err
	}
	matcher := e.MatchTarget
	if matcher == nil {
		matcher = ExactTarget
	}
	if !matcher(linkPath, actualTarget, expectedTarget) {
		return false, true, true, nil
	}
	return true, true, false, nil
}

func ExactTarget(_ string, actualTarget, expectedTarget string) bool {
	return actualTarget == expectedTarget
}

func EquivalentTarget(linkPath, actualTarget, expectedTarget string) bool {
	if actualTarget == expectedTarget {
		return true
	}
	rawParent, _ := splitRawParentLeaf(linkPath)
	parentDir := rawParent
	if canonParent, err := atomicfile.CanonicalPath(rawParent); err == nil {
		parentDir = canonParent
	}
	resolve := func(target string) (string, bool) {
		if isRelativeSymlinkTarget(target) {
			if strings.HasSuffix(parentDir, string(filepath.Separator)) {
				target = parentDir + target
			} else {
				target = parentDir + string(filepath.Separator) + target
			}
		}
		if target == "" || os.IsPathSeparator(target[len(target)-1]) {
			canon, err := atomicfile.CanonicalPath(target)
			return canon, err == nil
		}
		rawDir, base := splitRawParentLeaf(target)
		if base == "" || base == "." || base == ".." {
			canon, err := atomicfile.CanonicalPath(target)
			return canon, err == nil
		}
		evalDir, err := atomicfile.EvalPath(rawDir)
		if err != nil {
			return "", false
		}
		if canonDir, canonErr := atomicfile.CanonicalPath(evalDir); canonErr == nil {
			return filepath.Join(canonDir, base), true
		}
		return filepath.Join(evalDir, base), true
	}
	resolvedActual, okActual := resolve(actualTarget)
	resolvedExpected, okExpected := resolve(expectedTarget)
	if !okActual || !okExpected {
		return false
	}
	return resolvedActual == resolvedExpected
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
// resolves inside the opened *os.Root (rejecting intermediate symlinks that
// escape root, including dangling links). The leaf itself is not dereferenced
// because managed symlinks legitimately point to SSOT sources outside root.
// An empty root disables confinement checks.
func CheckPathWithinRoot(root, targetPath string) error {
	if root == "" {
		return nil
	}
	roots := NewRootSet()
	defer func() { _ = roots.Close() }()
	if err := roots.Pin(root); err != nil {
		return err
	}
	return roots.CheckPath(root, targetPath)
}

func ensureDirectoryWithRoots(path, root string, roots *RootSet) ([]createdDirectory, error) {
	if root != "" {
		return ensureConfinedDirectoryWithRoots(path, root, roots)
	}
	return ensureUnconfinedDirectory(path)
}

func ensureUnconfinedDirectory(path string) ([]createdDirectory, error) {
	cleanPath := filepath.Clean(path)
	var missingSegs []string
	var existingAncestor string
	for current := cleanPath; ; {
		info, err := os.Lstat(current)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 {
				targetInfo, statErr := os.Stat(current)
				if statErr != nil {
					if errors.Is(statErr, os.ErrNotExist) {
						return nil, fmt.Errorf("parent %s is a broken symlink", current)
					}
					return nil, statErr
				}
				if !targetInfo.IsDir() {
					return nil, fmt.Errorf("%s exists and is not a directory", current)
				}
			} else if !info.IsDir() {
				return nil, fmt.Errorf("%s exists and is not a directory", current)
			}
			existingAncestor = current
			break
		}
		if !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
		parent := filepath.Dir(current)
		if parent == current {
			existingAncestor = current
			break
		}
		missingSegs = append(missingSegs, filepath.Base(current))
		current = parent
	}
	if len(missingSegs) == 0 {
		return nil, nil
	}
	for i, j := 0, len(missingSegs)-1; i < j; i, j = i+1, j-1 {
		missingSegs[i], missingSegs[j] = missingSegs[j], missingSegs[i]
	}

	canonBase, err := filepath.EvalSymlinks(existingAncestor)
	if err != nil {
		return nil, err
	}
	baseRoot, err := os.OpenRoot(canonBase)
	if err != nil {
		return nil, err
	}
	defer func() { _ = baseRoot.Close() }()

	created := make([]createdDirectory, 0, len(missingSegs))
	rollbackCreated := func(cause error) error {
		if len(created) == 0 {
			return cause
		}
		rev := reverseCreatedDirs(created)
		if cleanupErr := cleanupDirectoriesWithRoots(rev, nil); cleanupErr != nil {
			return errors.Join(cause, cleanupErr)
		}
		return cause
	}

	resolvedDir := ""
	for _, seg := range missingSegs {
		candidate := seg
		if resolvedDir != "" {
			candidate = filepath.Join(resolvedDir, seg)
		}
		parent, parentErr := openOwnedParent(baseRoot, resolvedDir)
		if parentErr != nil {
			return nil, rollbackCreated(parentErr)
		}
		if mkErr := parent.root.Mkdir(seg, 0o755); mkErr != nil {
			if errors.Is(mkErr, os.ErrExist) {
				existingInfo, statErr := parent.root.Lstat(seg)
				_ = parent.close()
				if statErr != nil {
					return nil, rollbackCreated(statErr)
				}
				if existingInfo.Mode()&os.ModeSymlink != 0 || !existingInfo.IsDir() {
					return nil, rollbackCreated(fmt.Errorf("%s exists and is not a directory", filepath.Join(existingAncestor, candidate)))
				}
				resolvedDir = candidate
				continue
			}
			_ = parent.close()
			return nil, rollbackCreated(mkErr)
		}
		dirInfo, statErr := parent.root.Lstat(seg)
		if statErr != nil {
			_ = parent.close()
			return nil, rollbackCreated(statErr)
		}
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			_ = parent.close()
			return nil, rollbackCreated(fmt.Errorf("%s exists and is not a directory", filepath.Join(existingAncestor, candidate)))
		}
		created = append(created, createdDirectory{
			path:          filepath.Join(existingAncestor, candidate),
			relPath:       candidate,
			canonicalPath: filepath.Join(canonBase, candidate),
			leaf:          seg,
			parent:        parent,
			dirInfo:       dirInfo,
		})
		resolvedDir = candidate
	}
	return reverseCreatedDirs(created), nil
}

// ensureConfinedDirectoryWithRoots creates missing directory components one
// step at a time through the pinned *os.Root so neither an intermediate
// symlink nor a swapped root path can redirect creation outside the pinned root.
// Returns created directories deepest-first.
func ensureConfinedDirectoryWithRoots(path, root string, roots *RootSet) ([]createdDirectory, error) {
	pinned, absRoot, rel, err := roots.resolveTarget(root, path, true)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return nil, nil
	}
	_, created, err := walkDirWithinPinnedRoot(pinned, absRoot, root, path, rel, true, roots)
	if err != nil {
		return nil, err
	}
	return reverseCreatedDirs(created), nil
}

func reverseCreatedDirs(items []createdDirectory) []createdDirectory {
	out := make([]createdDirectory, len(items))
	for i := range items {
		out[i] = items[len(items)-1-i]
	}
	return out
}

func cleanupDirectoriesWithRoots(dirs []createdDirectory, roots *RootSet) error {
	if len(dirs) == 0 {
		return nil
	}
	canonicalPathFor := func(dir createdDirectory) string {
		if dir.canonicalPath != "" {
			return filepath.ToSlash(filepath.Clean(dir.canonicalPath))
		}
		if dir.root != "" {
			if pinned, ok := roots.get(dir.root); ok {
				return filepath.ToSlash(filepath.Clean(filepath.Join(pinned.canonicalPath, dir.relPath)))
			}
		}
		if resolved, err := atomicfile.CanonicalPath(dir.path); err == nil {
			return filepath.ToSlash(filepath.Clean(resolved))
		}
		return filepath.ToSlash(filepath.Clean(dir.path))
	}

	type orderedDir struct {
		dir       createdDirectory
		canonPath string
	}
	ordered := make([]orderedDir, 0, len(dirs))
	var errs []error
	for _, dir := range dirs {
		canon := canonicalPathFor(dir)
		duplicate := false
		for _, prev := range ordered {
			if sameCreatedDirectory(dir, prev.dir, canon, prev.canonPath) {
				duplicate = true
				break
			}
		}
		if duplicate {
			if err := dir.parent.close(); err != nil {
				errs = append(errs, err)
			}
			continue
		}
		ordered = append(ordered, orderedDir{dir: dir, canonPath: canon})
	}

	sort.Slice(ordered, func(i, j int) bool {
		pi := ordered[i].canonPath
		pj := ordered[j].canonPath
		di := strings.Count(pi, "/")
		dj := strings.Count(pj, "/")
		if di != dj {
			return di > dj
		}
		if len(pi) != len(pj) {
			return len(pi) > len(pj)
		}
		return pi > pj
	})

	for _, item := range ordered {
		if err := cleanupSingleCreatedDirectory(item.dir, roots); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func sameCreatedDirectory(a, b createdDirectory, canonA, canonB string) bool {
	if a.dirInfo != nil && b.dirInfo != nil {
		return os.SameFile(a.dirInfo, b.dirInfo)
	}
	return canonA == canonB
}

func handleCreatedDirMetadataErr(dir createdDirectory, targetPath string, err error) error {
	closeErr := dir.parent.close()
	if errors.Is(err, os.ErrNotExist) {
		return closeErr
	}
	if dir.root != "" {
		err = wrapRootEscapeErr(dir.root, dir.path, err)
	}
	return errors.Join(fmt.Errorf("inspect created directory %s: %w", targetPath, err), closeErr)
}

func cleanupSingleCreatedDirectory(dir createdDirectory, roots *RootSet) error {
	if dir.root != "" {
		if _, ok := roots.get(dir.root); !ok {
			return dir.parent.close()
		}
	}
	var removeErr error
	if dir.parent.root != nil && dir.leaf != "" {
		if dir.parent.info != nil {
			curParent, statErr := dir.parent.root.Stat(".")
			if statErr != nil {
				return handleCreatedDirMetadataErr(dir, filepath.Dir(dir.path), statErr)
			}
			if !os.SameFile(dir.parent.info, curParent) {
				return dir.parent.close()
			}
		}
		info, err := dir.parent.root.Lstat(dir.leaf)
		if err != nil {
			return handleCreatedDirMetadataErr(dir, dir.path, err)
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return dir.parent.close()
		}
		if dir.dirInfo != nil && !os.SameFile(dir.dirInfo, info) {
			return dir.parent.close()
		}
		if err := dir.parent.root.Remove(dir.leaf); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) {
			removeErr = fmt.Errorf("remove created directory %s: %w", dir.path, err)
		}
		return errors.Join(removeErr, dir.parent.close())
	}
	if dir.root != "" {
		return dir.parent.close()
	}
	info, err := os.Lstat(dir.path)
	if err != nil {
		return handleCreatedDirMetadataErr(dir, dir.path, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return dir.parent.close()
	}
	if err := os.Remove(dir.path); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) {
		removeErr = fmt.Errorf("remove created directory %s: %w", dir.path, err)
	}
	return errors.Join(removeErr, dir.parent.close())
}
