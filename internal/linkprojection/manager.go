package linkprojection

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaful/agentrig/internal/atomicfile"
	"github.com/loaful/agentrig/internal/linktransaction"
)

type State string

const (
	StateDisabled State = "disabled"
	StateEnabled  State = "enabled"
	StatePartial  State = "partial"
	StateConflict State = "conflict"
	StateBroken   State = "broken"
)

type File struct {
	SourcePath        string
	TargetPath        string
	LegacySourcePaths []string
	// Root optionally confines TargetPath so every existing ancestor between
	// Root and TargetPath's leaf must resolve inside canonical Root. Leave
	// empty for unconfined scopes such as user-global dotfile symlinks.
	Root string
}

type Conflict struct {
	Path   string
	Reason string
}

type ConflictError struct {
	Label     string
	Conflicts []Conflict
}

func (e *ConflictError) Error() string {
	parts := make([]string, 0, len(e.Conflicts))
	for _, conflict := range e.Conflicts {
		parts = append(parts, conflict.Path+": "+conflict.Reason)
	}
	return e.Label + " conflicts: " + strings.Join(parts, "; ")
}

type Manager struct {
	Label string
}

type slotExpectation struct {
	targetPath        string
	root              string
	expectedAbsent    bool
	expectedTarget    string
	validateNewSource string
}

// Prepared is a preflighted, lock-free symlink projection batch ready for
// two-phase execution (TargetPaths -> Verify -> Apply -> Rollback/Finalize).
type Prepared struct {
	manager      Manager
	engine       linktransaction.Engine
	changes      []linktransaction.Change
	targetPaths  []string
	expectations []slotExpectation
	roots        *linktransaction.RootSet

	applied    bool
	rolledBack bool
	finalized  bool
	executed   linktransaction.Applied
}

// TargetPaths returns a copy of every target symlink path inspected by this
// prepared transaction, suitable for passing to filelock.WithExclusiveSet.
func (p *Prepared) TargetPaths() []string {
	if p == nil {
		return nil
	}
	return append([]string(nil), p.targetPaths...)
}

// Changed reports whether Apply will create, replace, or remove at least one
// managed symlink.
func (p *Prepared) Changed() bool {
	return p != nil && len(p.changes) > 0
}

// Verify re-checks every planned source and target slot against the current
// filesystem state, surfacing external drift before any mutation occurs.
func (p *Prepared) Verify() error {
	if p == nil {
		return nil
	}
	if p.applied || p.rolledBack || p.finalized {
		return fmt.Errorf("%s transaction can only be verified before Apply", p.manager.label())
	}
	conflicts := make([]Conflict, 0)
	for _, check := range p.expectations {
		if err := p.roots.CheckPath(check.root, check.targetPath); err != nil {
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: err.Error()})
			continue
		}
		if check.validateNewSource != "" {
			info, err := os.Stat(check.validateNewSource)
			if err != nil || !info.Mode().IsRegular() {
				reason := "source file changed after preflight"
				if err != nil {
					reason += ": " + err.Error()
				}
				conflicts = append(conflicts, Conflict{Path: check.validateNewSource, Reason: reason})
				continue
			}
		}
		if check.expectedAbsent {
			_, err := p.roots.Lstat(check.root, check.targetPath)
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			if err != nil {
				conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "inspect after preflight: " + err.Error()})
				continue
			}
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "target changed after preflight"})
			continue
		}
		matches, exists, conflict, err := inspectLinkWithRoots(p.roots, check.root, check.targetPath, check.expectedTarget)
		if err != nil {
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "inspect after preflight: " + err.Error()})
			continue
		}
		if !exists || conflict || !matches {
			conflicts = append(conflicts, Conflict{Path: check.targetPath, Reason: "target changed after preflight"})
		}
	}
	if len(conflicts) > 0 {
		return p.manager.conflictError(conflicts)
	}
	return nil
}

// Apply executes the prepared symlink changes atomically, retaining the
// reversible handle for a subsequent Rollback call.
func (p *Prepared) Apply() error {
	if p == nil {
		return nil
	}
	if p.applied {
		return fmt.Errorf("%s transaction already applied", p.manager.label())
	}
	if p.rolledBack {
		return fmt.Errorf("%s transaction already rolled back", p.manager.label())
	}
	if p.finalized {
		return fmt.Errorf("%s transaction already finalized", p.manager.label())
	}
	executed, err := p.engine.ExecuteWithRoots(p.changes, p.roots)
	if err != nil {
		_ = p.closeRoots()
		return err
	}
	p.executed = executed
	p.applied = true
	p.rolledBack = false
	return nil
}

// Rollback restores all previously applied symlink changes in reverse order and
// releases pinned root handles. It is a no-op if Apply never succeeded or
// Rollback already ran.
func (p *Prepared) Rollback() error {
	if p == nil || !p.applied || p.rolledBack {
		return nil
	}
	if p.finalized {
		return fmt.Errorf("cannot roll back finalized %s transaction", p.manager.label())
	}
	p.rolledBack = true
	p.applied = false
	err := p.executed.Restore()
	closeErr := p.closeRoots()
	return errors.Join(err, closeErr)
}

// Finalize releases retained parent and pinned root handles after the
// transaction commits. Finalize is idempotent.
func (p *Prepared) Finalize() error {
	if p == nil {
		return nil
	}
	p.finalized = true
	return errors.Join(p.executed.Close(), p.closeRoots())
}

// Close releases any retained parent and pinned root handles retained by this
// prepared transaction. Close is idempotent.
func (p *Prepared) Close() error {
	if p == nil {
		return nil
	}
	return errors.Join(p.executed.Close(), p.closeRoots())
}

func (p *Prepared) closeRoots() error {
	if p.roots == nil {
		return nil
	}
	return p.roots.Close()
}

func (m Manager) State(files []File) (State, error) {
	roots := linktransaction.NewRootSet()
	defer func() { _ = roots.Close() }()

	enabled := 0
	for _, file := range files {
		if err := roots.Pin(file.Root); err != nil {
			return "", err
		}
		if err := roots.CheckPath(file.Root, file.TargetPath); err != nil {
			return "", err
		}
		if info, err := os.Stat(file.SourcePath); err != nil || !info.Mode().IsRegular() {
			return StateBroken, nil
		}
		matches, exists, conflict, err := inspectLinkWithRoots(roots, file.Root, file.TargetPath, file.SourcePath)
		if err != nil {
			return "", err
		}
		if conflict {
			return StateConflict, nil
		}
		if exists && matches {
			enabled++
		}
	}
	switch {
	case enabled == 0:
		return StateDisabled, nil
	case enabled == len(files):
		return StateEnabled, nil
	default:
		return StatePartial, nil
	}
}

func (m Manager) SetEnabled(files []File, enabled bool) error {
	_, err := m.SetEnabledWithResult(files, enabled)
	return err
}

// SetEnabledWithResult applies the projection change and reports whether any
// symlink was created, replaced, or removed.
func (m Manager) SetEnabledWithResult(files []File, enabled bool) (bool, error) {
	prepared, err := m.Prepare(files, enabled)
	if err != nil {
		return false, err
	}
	defer func() { _ = prepared.Close() }()
	changed := prepared.Changed()
	if err := prepared.Apply(); err != nil {
		return false, err
	}
	if err := prepared.Finalize(); err != nil {
		return changed, err
	}
	return changed, nil
}

// Prepare preflights a homogeneous enable or disable file-projection batch.
func (m Manager) Prepare(files []File, enabled bool) (*Prepared, error) {
	if enabled {
		return m.PrepareChanges(nil, files)
	}
	return m.PrepareChanges(files, nil)
}

// PrepareChanges preflights a mixed disable and enable batch in one pass.
// When the same target path appears in both disableFiles and enableFiles, the
// two intents merge into a single atomic Replace change so a provider switch
// never leaves a gap and never mutates disk before every conflict is checked.
func (m Manager) PrepareChanges(disableFiles, enableFiles []File) (*Prepared, error) {
	roots := linktransaction.NewRootSet()
	success := false
	defer func() {
		if !success {
			_ = roots.Close()
		}
	}()

	conflicts := make([]Conflict, 0)
	order := make([]string, 0, len(disableFiles)+len(enableFiles))
	seenOrder := make(map[string]bool, len(disableFiles)+len(enableFiles))
	recordOrder := func(target string) {
		if !seenOrder[target] {
			seenOrder[target] = true
			order = append(order, target)
		}
	}

	disableByTarget := make(map[string]File, len(disableFiles))
	for _, file := range disableFiles {
		targetKey := canonicalSlotKey(file.TargetPath)
		if previous, exists := disableByTarget[targetKey]; exists && canonicalSourceKey(previous.SourcePath) != canonicalSourceKey(file.SourcePath) {
			conflicts = append(conflicts, Conflict{Path: file.TargetPath, Reason: "multiple disable sources map to the same target"})
			continue
		}
		disableByTarget[targetKey] = file
		recordOrder(targetKey)
	}

	enableByTarget := make(map[string]File, len(enableFiles))
	for _, file := range enableFiles {
		info, err := os.Stat(file.SourcePath)
		if err != nil || !info.Mode().IsRegular() {
			reason := "source file is unavailable"
			if err != nil {
				reason += ": " + err.Error()
			}
			conflicts = append(conflicts, Conflict{Path: file.SourcePath, Reason: reason})
			continue
		}
		targetKey := canonicalSlotKey(file.TargetPath)
		if previous, exists := enableByTarget[targetKey]; exists && canonicalSourceKey(previous.SourcePath) != canonicalSourceKey(file.SourcePath) {
			conflicts = append(conflicts, Conflict{Path: file.TargetPath, Reason: "multiple sources map to the same target"})
			continue
		}
		enableByTarget[targetKey] = file
		recordOrder(targetKey)
	}

	changes := make([]linktransaction.Change, 0, len(order))
	expectations := make([]slotExpectation, 0, len(order))
	targetPaths := make([]string, 0, len(order))

	for _, targetKey := range order {
		disableFile, hasDisable := disableByTarget[targetKey]
		enableFile, hasEnable := enableByTarget[targetKey]
		if hasEnable {
			targetPaths = append(targetPaths, filepath.Clean(enableFile.TargetPath))
		} else {
			targetPaths = append(targetPaths, filepath.Clean(disableFile.TargetPath))
		}

		switch {
		case hasDisable && hasEnable:
			change, expect, conflict := planSwitchTarget(roots, disableFile, enableFile)
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if change != nil {
				changes = append(changes, *change)
			}
			expectations = append(expectations, expect)
		case hasEnable:
			change, expect, conflict := planEnableTarget(roots, enableFile)
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if change != nil {
				changes = append(changes, *change)
			}
			expectations = append(expectations, expect)
		case hasDisable:
			change, expect, conflict := planDisableTarget(roots, disableFile)
			if conflict != nil {
				conflicts = append(conflicts, *conflict)
				continue
			}
			if change != nil {
				changes = append(changes, *change)
			}
			expectations = append(expectations, expect)
		}
	}

	if len(conflicts) > 0 {
		return nil, m.conflictError(conflicts)
	}

	success = true
	return &Prepared{
		manager:      m,
		engine:       m.newEngine(),
		changes:      changes,
		targetPaths:  targetPaths,
		expectations: expectations,
		roots:        roots,
	}, nil
}

func pinAndCheckRoot(roots *linktransaction.RootSet, root, targetPath string) *Conflict {
	if root == "" {
		return nil
	}
	if err := roots.Pin(root); err != nil {
		return &Conflict{Path: targetPath, Reason: err.Error()}
	}
	if err := roots.CheckPath(root, targetPath); err != nil {
		return &Conflict{Path: targetPath, Reason: err.Error()}
	}
	return nil
}

func planEnableTarget(roots *linktransaction.RootSet, file File) (*linktransaction.Change, slotExpectation, *Conflict) {
	if conflict := pinAndCheckRoot(roots, file.Root, file.TargetPath); conflict != nil {
		return nil, slotExpectation{}, conflict
	}
	matches, exists, conflict, err := inspectLinkWithRoots(roots, file.Root, file.TargetPath, file.SourcePath)
	if err != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: err.Error()}
	}
	_, legacyManaged, legacyErr := matchingLegacySourceWithRoots(roots, file.Root, file.TargetPath, file.LegacySourcePaths)
	if legacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: legacyErr.Error()}
	}
	if conflict && !legacyManaged {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "target is not this managed symlink"}
	}
	if legacyManaged {
		originalTarget, readErr := roots.Readlink(file.Root, file.TargetPath)
		if readErr != nil {
			return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "read managed legacy link: " + readErr.Error()}
		}
		change := linktransaction.Replace(file.TargetPath, originalTarget, file.SourcePath).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:        file.TargetPath,
			root:              file.Root,
			expectedTarget:    resolveLinkTargetWithRoots(roots, file.Root, file.TargetPath, originalTarget),
			validateNewSource: file.SourcePath,
		}, nil
	}
	if !exists {
		change := linktransaction.Create(file.TargetPath, file.SourcePath).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:        file.TargetPath,
			root:              file.Root,
			expectedAbsent:    true,
			validateNewSource: file.SourcePath,
		}, nil
	}
	if matches {
		return nil, slotExpectation{
			targetPath:        file.TargetPath,
			root:              file.Root,
			expectedTarget:    file.SourcePath,
			validateNewSource: file.SourcePath,
		}, nil
	}
	return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "target is not this managed symlink"}
}

func planDisableTarget(roots *linktransaction.RootSet, file File) (*linktransaction.Change, slotExpectation, *Conflict) {
	if conflict := pinAndCheckRoot(roots, file.Root, file.TargetPath); conflict != nil {
		return nil, slotExpectation{}, conflict
	}
	matches, exists, conflict, err := inspectLinkWithRoots(roots, file.Root, file.TargetPath, file.SourcePath)
	if err != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: err.Error()}
	}
	_, legacyManaged, legacyErr := matchingLegacySourceWithRoots(roots, file.Root, file.TargetPath, file.LegacySourcePaths)
	if legacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: legacyErr.Error()}
	}
	if conflict && !legacyManaged {
		return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "target is not this managed symlink"}
	}
	if legacyManaged {
		originalTarget, readErr := roots.Readlink(file.Root, file.TargetPath)
		if readErr != nil {
			return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "read managed legacy link: " + readErr.Error()}
		}
		change := linktransaction.Remove(file.TargetPath, originalTarget).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:     file.TargetPath,
			root:           file.Root,
			expectedTarget: resolveLinkTargetWithRoots(roots, file.Root, file.TargetPath, originalTarget),
		}, nil
	}
	if exists && matches {
		originalTarget, readErr := roots.Readlink(file.Root, file.TargetPath)
		if readErr != nil {
			return nil, slotExpectation{}, &Conflict{Path: file.TargetPath, Reason: "read managed link: " + readErr.Error()}
		}
		change := linktransaction.Remove(file.TargetPath, originalTarget).WithRoot(file.Root)
		return &change, slotExpectation{
			targetPath:     file.TargetPath,
			root:           file.Root,
			expectedTarget: resolveLinkTargetWithRoots(roots, file.Root, file.TargetPath, originalTarget),
		}, nil
	}
	return nil, slotExpectation{
		targetPath:     file.TargetPath,
		root:           file.Root,
		expectedAbsent: true,
	}, nil
}

func planSwitchTarget(roots *linktransaction.RootSet, disableFile, enableFile File) (*linktransaction.Change, slotExpectation, *Conflict) {
	if conflict := pinAndCheckRoot(roots, disableFile.Root, disableFile.TargetPath); conflict != nil {
		return nil, slotExpectation{}, conflict
	}
	if conflict := pinAndCheckRoot(roots, enableFile.Root, enableFile.TargetPath); conflict != nil {
		return nil, slotExpectation{}, conflict
	}
	root := enableFile.Root
	if root == "" {
		root = disableFile.Root
	}
	if filepath.Clean(disableFile.SourcePath) == filepath.Clean(enableFile.SourcePath) {
		merged := enableFile
		merged.Root = root
		return planEnableTarget(roots, merged)
	}
	matchesEnable, exists, _, err := inspectLinkWithRoots(roots, root, enableFile.TargetPath, enableFile.SourcePath)
	if err != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: err.Error()}
	}
	if !exists {
		change := linktransaction.Create(enableFile.TargetPath, enableFile.SourcePath).WithRoot(root)
		return &change, slotExpectation{
			targetPath:        enableFile.TargetPath,
			root:              root,
			expectedAbsent:    true,
			validateNewSource: enableFile.SourcePath,
		}, nil
	}
	if matchesEnable {
		return nil, slotExpectation{
			targetPath:        enableFile.TargetPath,
			root:              root,
			expectedTarget:    enableFile.SourcePath,
			validateNewSource: enableFile.SourcePath,
		}, nil
	}
	matchesDisable, _, _, disableErr := inspectLinkWithRoots(roots, disableFile.Root, disableFile.TargetPath, disableFile.SourcePath)
	if disableErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: disableFile.TargetPath, Reason: disableErr.Error()}
	}
	_, disableLegacy, disableLegacyErr := matchingLegacySourceWithRoots(roots, disableFile.Root, disableFile.TargetPath, disableFile.LegacySourcePaths)
	if disableLegacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: disableFile.TargetPath, Reason: disableLegacyErr.Error()}
	}
	_, enableLegacy, enableLegacyErr := matchingLegacySourceWithRoots(roots, enableFile.Root, enableFile.TargetPath, enableFile.LegacySourcePaths)
	if enableLegacyErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: enableLegacyErr.Error()}
	}
	if !matchesDisable && !disableLegacy && !enableLegacy {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: "target is not this managed symlink"}
	}
	originalTarget, readErr := roots.Readlink(root, enableFile.TargetPath)
	if readErr != nil {
		return nil, slotExpectation{}, &Conflict{Path: enableFile.TargetPath, Reason: "read managed link: " + readErr.Error()}
	}
	change := linktransaction.Replace(enableFile.TargetPath, originalTarget, enableFile.SourcePath).WithRoot(root)
	return &change, slotExpectation{
		targetPath:        enableFile.TargetPath,
		root:              root,
		expectedTarget:    resolveLinkTargetWithRoots(roots, root, enableFile.TargetPath, originalTarget),
		validateNewSource: enableFile.SourcePath,
	}, nil
}

func (m Manager) newEngine() linktransaction.Engine {
	return linktransaction.Engine{
		Label:       m.label(),
		MatchTarget: linktransaction.EquivalentTarget,
		Conflict: func(path, reason string) error {
			return m.conflictError([]Conflict{{Path: path, Reason: reason}})
		},
		ValidateTarget: func(target string) error {
			info, err := os.Stat(target)
			if err == nil && info.Mode().IsRegular() {
				return nil
			}
			reason := "source file changed after preflight"
			if err != nil {
				reason += ": " + err.Error()
			}
			return m.conflictError([]Conflict{{Path: target, Reason: reason}})
		},
	}
}

func canonicalSlotKey(targetPath string) string {
	if targetPath == "" {
		return ""
	}
	clean := filepath.Clean(targetPath)
	info, err := os.Lstat(clean)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		dir := filepath.Dir(clean)
		canonDir, dirErr := atomicfile.CanonicalPath(dir)
		if dirErr == nil {
			base := filepath.Base(clean)
			if dirIsCaseInsensitive(canonDir) {
				base = strings.ToLower(base)
			}
			return filepath.Join(canonDir, base)
		}
	}
	if canon, canonErr := atomicfile.CanonicalPath(clean); canonErr == nil {
		return canon
	}
	return clean
}

func canonicalSourceKey(sourcePath string) string {
	clean := filepath.Clean(sourcePath)
	if canon, err := atomicfile.CanonicalPath(clean); err == nil {
		return canon
	}
	return clean
}

func dirIsCaseInsensitive(canonDir string) bool {
	for idx := range 16 {
		probe := fmt.Sprintf(".rig-case-probe-%d-A", idx)
		candidate := filepath.Join(canonDir, probe)
		if _, err := os.Lstat(candidate); !errors.Is(err, os.ErrNotExist) {
			continue
		}
		canonProbe, err := atomicfile.CanonicalPath(candidate)
		if err != nil {
			return false
		}
		return filepath.Base(canonProbe) != probe
	}
	return false
}

func isRelativeTarget(target string) bool {
	if filepath.IsAbs(target) || filepath.VolumeName(target) != "" {
		return false
	}
	if os.PathSeparator == '\\' && (strings.HasPrefix(target, "/") || strings.HasPrefix(target, "\\")) {
		return false
	}
	return true
}

func canonicalTargetParent(path string) string {
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if canonDir, err := atomicfile.CanonicalPath(dir); err == nil {
		if dirIsCaseInsensitive(canonDir) {
			base = strings.ToLower(base)
		}
		return filepath.Join(canonDir, base)
	}
	return clean
}

func resolveLinkTargetWithRoots(roots *linktransaction.RootSet, root, linkPath, rawTarget string) string {
	if rawTarget == "" {
		return ""
	}
	resolved := rawTarget
	if isRelativeTarget(rawTarget) {
		parentDir := filepath.Dir(linkPath)
		if roots != nil {
			if realParent, err := roots.ResolveParent(root, linkPath); err == nil && realParent != "" {
				parentDir = realParent
			}
		} else if canonParent, err := atomicfile.CanonicalPath(parentDir); err == nil {
			parentDir = canonParent
		}
		if strings.HasSuffix(parentDir, string(filepath.Separator)) {
			resolved = parentDir + rawTarget
		} else {
			resolved = parentDir + string(filepath.Separator) + rawTarget
		}
	}
	return resolveRawTargetParent(resolved)
}

// resolveRawTargetParent expands intermediate symlinks segment-by-segment via
// atomicfile.EvalPath before resolving ".." segments, without dereferencing a
// final non-traversal leaf segment.
func resolveRawTargetParent(rawPath string) string {
	if rawPath == "" {
		return ""
	}
	if os.IsPathSeparator(rawPath[len(rawPath)-1]) {
		canon, err := atomicfile.CanonicalPath(rawPath)
		if err != nil {
			return ""
		}
		return canon
	}
	rawDir, base := splitRawParentLeaf(rawPath)
	if base == "" || base == "." || base == ".." {
		canon, err := atomicfile.CanonicalPath(rawPath)
		if err != nil {
			return ""
		}
		return canon
	}
	evalDir, err := atomicfile.EvalPath(rawDir)
	if err != nil {
		return ""
	}
	canonDir, err := atomicfile.CanonicalPath(evalDir)
	if err != nil {
		canonDir = evalDir
	}
	if dirIsCaseInsensitive(canonDir) {
		base = strings.ToLower(base)
	}
	return filepath.Join(canonDir, base)
}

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

func matchingLegacySourceWithRoots(roots *linktransaction.RootSet, root, path string, sources []string) (string, bool, error) {
	for _, source := range sources {
		matches, exists, conflict, err := inspectLinkWithRoots(roots, root, path, source)
		if err != nil {
			return "", false, err
		}
		if exists && matches && !conflict {
			return source, true, nil
		}
	}
	return "", false, nil
}

func (m Manager) conflictError(conflicts []Conflict) error {
	return &ConflictError{Label: m.label(), Conflicts: conflicts}
}

func (m Manager) label() string {
	if strings.TrimSpace(m.Label) == "" {
		return "file projection"
	}
	return m.Label
}

func inspectLinkWithRoots(roots *linktransaction.RootSet, root, path, source string) (matches, exists, conflict bool, err error) {
	info, err := roots.Lstat(root, path)
	if errors.Is(err, os.ErrNotExist) {
		return false, false, false, nil
	}
	if err != nil {
		return false, false, false, err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return false, true, true, nil
	}
	target, err := roots.Readlink(root, path)
	if err != nil {
		return false, true, false, err
	}
	if resolveLinkTargetWithRoots(roots, root, path, target) != canonicalTargetParent(source) {
		return false, true, true, nil
	}
	return true, true, false, nil
}
