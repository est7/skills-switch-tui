package projection

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/catalog"
)

type globalLockCheck struct {
	path  string
	skill catalog.Skill
}

type absentSlotCheck struct {
	path           string
	parentBaseline *slotParentBaseline
}

// PreparedApply is a validated, lock-free two-phase skill projection plan.
// Callers own any inter-process locking (such as filelock.WithExclusiveSet
// over TargetPaths); Verify, Apply, Rollback, and Finalize guard against
// external concurrent modifications.
type PreparedApply struct {
	manager          Manager
	changes          []slotChange
	targetPaths      []string
	globalLockChecks []globalLockCheck
	absentSlotChecks []absentSlotCheck
	enableSources    []string
	beforeApply      func(slotChange) error
	applied          *appliedTransaction
	appliedDone      bool
	rolledBack       bool
	finalized        bool
}

// TargetPaths returns the sorted, deduplicated canonical target directories
// touched or checked by this plan, including both global and project skill
// directories when a global enable auto-promotes/retires a project projection.
func (p *PreparedApply) TargetPaths() []string {
	if p == nil || len(p.targetPaths) == 0 {
		return nil
	}
	return append([]string(nil), p.targetPaths...)
}

// Changed reports whether applying this plan will mutate at least one slot.
func (p *PreparedApply) Changed() bool {
	return p != nil && len(p.changes) > 0
}

// ChangedSlots returns the sorted, deduplicated resolved slot paths mutated by
// this prepared plan, including implicit project auto-promotion retirements.
func (p *PreparedApply) ChangedSlots() []string {
	if p == nil || len(p.changes) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(p.changes))
	slots := make([]string, 0, len(p.changes))
	for _, change := range p.changes {
		slot := slotPathKey(change.path)
		if slot == "" {
			continue
		}
		if _, exists := seen[slot]; exists {
			continue
		}
		seen[slot] = struct{}{}
		slots = append(slots, slot)
	}
	sort.Strings(slots)
	return slots
}

// MutatesPath reports whether this prepared plan includes a slot mutation for
// path, comparing canonicalized parent directories so parent symlinks match
// without dereferencing a target symlink slot itself.
func (p *PreparedApply) MutatesPath(path string) bool {
	if p == nil || path == "" || len(p.changes) == 0 {
		return false
	}
	want := slotPathKey(path)
	if want == "" {
		return false
	}
	for _, change := range p.changes {
		if slotPathKey(change.path) == want {
			return true
		}
	}
	return false
}

func slotPathKey(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	clean := filepath.Clean(path)
	dir := filepath.Dir(clean)
	base := filepath.Base(clean)
	if canonDir, err := atomicfile.CanonicalPath(dir); err == nil {
		return filepath.Join(canonDir, base)
	}
	return canonicalSlotPath(clean)
}

// Verify re-checks every planned slot precondition and global-lock check
// without mutating disk.
func (p *PreparedApply) Verify() error {
	if p == nil {
		return nil
	}
	if p.appliedDone || p.rolledBack || p.finalized {
		return errors.New("prepared skill projection can only be verified before Apply")
	}
	for _, sourceDir := range p.enableSources {
		if err := validateSkillSource(sourceDir); err != nil {
			return &ConflictError{Conflicts: []Conflict{{Path: sourceDir, Reason: "source SKILL.md changed after preflight: " + err.Error()}}}
		}
	}
	for _, check := range p.globalLockChecks {
		if _, err := os.Lstat(check.path); err == nil {
			if !p.manager.yieldsSlot(check.path, check.skill) {
				return &ConflictError{Conflicts: []Conflict{{Path: check.path, Reason: "skill is globally configured; disable global scope first"}}}
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return &ConflictError{Conflicts: []Conflict{{Path: check.path, Reason: err.Error()}}}
		}
	}
	if err := p.verifyAbsentSlotChecks(); err != nil {
		return err
	}
	for _, next := range p.changes {
		if err := validateSlotChange(next); err != nil {
			return err
		}
	}
	return nil
}

func (p *PreparedApply) verifyAbsentSlotChecks() error {
	for _, check := range p.absentSlotChecks {
		if err := verifyAbsentSlotCheck(check); err != nil {
			return err
		}
	}
	return nil
}

func verifyAbsentSlotCheck(check absentSlotCheck) error {
	if check.parentBaseline != nil {
		if err := verifySlotParentBaseline(check.path, check.parentBaseline); err != nil {
			return &ConflictError{Conflicts: []Conflict{{Path: check.path, Reason: err.Error()}}}
		}
	}
	actual, err := inspectEntry(check.path)
	if err != nil {
		return &ConflictError{Conflicts: []Conflict{{Path: check.path, Reason: "inspect after preflight: " + err.Error()}}}
	}
	if actual.kind != entryAbsent {
		return &ConflictError{Conflicts: []Conflict{{Path: check.path, Reason: "project slot changed after preflight"}}}
	}
	return nil
}

// Apply executes all planned slot changes while retaining copy stashes so
// Rollback can restore them if a later cross-resource step fails. If any slot
// fails mid-apply, earlier slots in this plan are rolled back before returning.
func (p *PreparedApply) Apply() error {
	if p == nil {
		return nil
	}
	if p.appliedDone {
		return errors.New("prepared skill projection was already applied")
	}
	if p.rolledBack {
		return errors.New("prepared skill projection was already rolled back")
	}
	if p.finalized {
		return errors.New("prepared skill projection was already finalized")
	}
	if err := p.Verify(); err != nil {
		return err
	}
	applied, err := executeSlotChangesWithChecks(p.changes, true, p.beforeApply, p.verifyAbsentSlotChecks)
	if err != nil {
		return err
	}
	p.applied = applied
	p.appliedDone = true
	return nil
}

// Rollback reverses every applied slot change in reverse order, restoring
// symlinks and stashed managed copies without overwriting concurrent external
// modifications. Rollback is idempotent and a no-op if Apply has not succeeded.
func (p *PreparedApply) Rollback() error {
	if p == nil || !p.appliedDone || p.rolledBack {
		return nil
	}
	if p.finalized {
		return errors.New("cannot roll back finalized skill projection")
	}
	p.rolledBack = true
	return p.applied.Restore()
}

// Finalize deletes retained copy stashes after the outer transaction commits.
// Finalize is idempotent and a no-op if Apply has not succeeded or Rollback
// has already run.
func (p *PreparedApply) Finalize() error {
	if p == nil || !p.appliedDone || p.rolledBack || p.finalized {
		return nil
	}
	p.finalized = true
	return p.applied.Commit()
}

// Close releases any retained directory handles held by this prepared apply.
// Close is idempotent.
func (p *PreparedApply) Close() error {
	if p == nil {
		return nil
	}
	return p.applied.Close()
}

type slotKind int

const (
	slotAbsent slotKind = iota
	slotSymlink
	slotCopy
)

type slotSpec struct {
	kind      slotKind
	target    string
	rawTarget string
	hash      string
}

type slotParentHop struct {
	path   string
	target string
}

type slotParentBaseline struct {
	canonicalParent string
	hops            []slotParentHop
	ancestorPath    string
	ancestorInfo    os.FileInfo
}

type slotChange struct {
	path           string
	expected       slotSpec
	desired        slotSpec
	retargetTag    bool
	parentBaseline *slotParentBaseline
}

type executedSlotChange struct {
	change      slotChange
	appliedHash string
	stashPath   string
}

type retainedDirParent struct {
	root     *os.Root
	info     os.FileInfo
	once     *sync.Once
	closeErr error
}

func (r *retainedDirParent) close() error {
	if r == nil || r.root == nil {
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

type createdDir struct {
	path           string
	leaf           string
	parent         retainedDirParent
	dirInfo        os.FileInfo
	parentBaseline *slotParentBaseline
}

type appliedTransaction struct {
	changes            []executedSlotChange
	createdDirectories []createdDir
	committed          bool
	restored           bool
}

func (a *appliedTransaction) Restore() error {
	if a == nil {
		return nil
	}
	a.restored = true
	var rollbackErrors []error
	for index := len(a.changes) - 1; index >= 0; index-- {
		if err := rollbackExecutedChange(&a.changes[index], true); err != nil {
			rollbackErrors = append(rollbackErrors, err)
			continue
		}
		if a.changes[index].stashPath != "" {
			_ = os.RemoveAll(a.changes[index].stashPath)
			a.changes[index].stashPath = ""
		}
	}
	if err := cleanupCreatedDirs(a.createdDirectories); err != nil {
		rollbackErrors = append(rollbackErrors, err)
	}
	return errors.Join(rollbackErrors...)
}

func (a *appliedTransaction) Commit() error {
	if a == nil || a.committed || a.restored {
		return nil
	}
	a.committed = true
	var errs []error
	for index := range a.changes {
		if a.changes[index].stashPath != "" {
			if err := os.RemoveAll(a.changes[index].stashPath); err != nil {
				errs = append(errs, err)
				continue
			}
			a.changes[index].stashPath = ""
		}
	}
	if closeErr := closeCreatedDirHandles(a.createdDirectories); closeErr != nil {
		errs = append(errs, closeErr)
	}
	return errors.Join(errs...)
}

func (a *appliedTransaction) Close() error {
	if a == nil {
		return nil
	}
	return closeCreatedDirHandles(a.createdDirectories)
}

func executeSlotChanges(changes []slotChange, keepStashes bool) (*appliedTransaction, error) {
	return executeSlotChangesWithChecks(changes, keepStashes, nil, nil)
}

func executeSlotChangesWithHook(changes []slotChange, keepStashes bool, beforeApply func(slotChange) error) (*appliedTransaction, error) {
	return executeSlotChangesWithChecks(changes, keepStashes, beforeApply, nil)
}

func executeSlotChangesWithChecks(changes []slotChange, keepStashes bool, beforeApply func(slotChange) error, verifyBeforeMutate func() error) (*appliedTransaction, error) {
	if len(changes) == 0 {
		return &appliedTransaction{}, nil
	}
	executed := make([]executedSlotChange, 0, len(changes))
	createdDirs := make([]createdDir, 0)
	fail := func(applyErr error) (*appliedTransaction, error) {
		var rollbackErrors []error
		for index := len(executed) - 1; index >= 0; index-- {
			if err := rollbackExecutedChange(&executed[index], true); err != nil {
				rollbackErrors = append(rollbackErrors, err)
				continue
			}
			if executed[index].stashPath != "" {
				_ = os.RemoveAll(executed[index].stashPath)
				executed[index].stashPath = ""
			}
		}
		if err := cleanupCreatedDirs(createdDirs); err != nil {
			rollbackErrors = append(rollbackErrors, err)
		}
		if len(rollbackErrors) == 0 {
			return nil, applyErr
		}
		return nil, errors.Join(applyErr, fmt.Errorf("rollback skill projection changes: %w", errors.Join(rollbackErrors...)))
	}

	for _, next := range changes {
		if beforeApply != nil {
			if err := beforeApply(next); err != nil {
				return fail(err)
			}
		}
		if verifyBeforeMutate != nil {
			if err := verifyBeforeMutate(); err != nil {
				return fail(err)
			}
		}
		if err := validateSlotChange(next); err != nil {
			return fail(err)
		}
		if next.expected.kind == slotAbsent && next.desired.kind != slotAbsent {
			created, err := ensureProjectionDirectory(next.path, next.parentBaseline)
			createdDirs = append(createdDirs, created...)
			if err != nil {
				return fail(fmt.Errorf("create skill projection directory: %w", err))
			}
			if err := validateSlotChange(next); err != nil {
				return fail(err)
			}
			// Now that filepath.Dir(next.path) exists, refresh the parent
			// baseline so rollback also pins the newly created directory inode.
			appliedBaseline, err := captureSlotParentBaseline(next.path)
			if err != nil {
				return fail(&ConflictError{Conflicts: []Conflict{{Path: next.path, Reason: err.Error()}}})
			}
			next.parentBaseline = appliedBaseline
		}
		record, err := applySlotChange(next)
		if err != nil {
			return fail(err)
		}
		executed = append(executed, record)
	}

	applied := &appliedTransaction{
		changes:            executed,
		createdDirectories: createdDirs,
	}
	if !keepStashes {
		// Commit immediately when callers do not hold a staged Retirement for
		// deferred rollback (Apply, RefreshCopies, RetargetSource).
		_ = applied.Commit()
	}
	return applied, nil
}

func captureSlotParentBaseline(slotPath string) (*slotParentBaseline, error) {
	parentDir := filepath.Dir(filepath.Clean(slotPath))
	_, hops, err := atomicfile.EvalChain(parentDir)
	if err != nil {
		return nil, err
	}
	canonParent, err := atomicfile.CanonicalPath(parentDir)
	if err != nil {
		return nil, err
	}
	hopList := make([]slotParentHop, 0, len(hops))
	for _, hop := range hops {
		target, readErr := os.Readlink(hop)
		if readErr != nil {
			return nil, fmt.Errorf("read parent symlink %s: %w", hop, readErr)
		}
		hopList = append(hopList, slotParentHop{path: hop, target: target})
	}
	ancestorPath, ancestorInfo, err := deepestExistingParentDir(parentDir)
	if err != nil {
		return nil, err
	}
	return &slotParentBaseline{
		canonicalParent: canonParent,
		hops:            hopList,
		ancestorPath:    ancestorPath,
		ancestorInfo:    ancestorInfo,
	}, nil
}

func deepestExistingParentDir(dir string) (string, os.FileInfo, error) {
	for cur := filepath.Clean(dir); ; cur = filepath.Dir(cur) {
		info, err := os.Stat(cur)
		if err == nil {
			if !info.IsDir() {
				return "", nil, fmt.Errorf("%s exists and is not a directory", cur)
			}
			return cur, info, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", nil, err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", nil, err
		}
	}
}

func verifySlotParentBaseline(slotPath string, baseline *slotParentBaseline) error {
	parentDir := filepath.Dir(filepath.Clean(slotPath))
	_, currentHops, err := atomicfile.EvalChain(parentDir)
	if err != nil {
		return fmt.Errorf("parent directory changed after preflight: %w", err)
	}
	currentCanon, err := atomicfile.CanonicalPath(parentDir)
	if err != nil {
		return fmt.Errorf("parent directory changed after preflight: %w", err)
	}
	if currentCanon != baseline.canonicalParent {
		return fmt.Errorf("parent directory changed after preflight: resolved %s, expected %s", currentCanon, baseline.canonicalParent)
	}
	if len(currentHops) != len(baseline.hops) {
		expectedPaths := make([]string, len(baseline.hops))
		for i, hop := range baseline.hops {
			expectedPaths[i] = hop.path
		}
		return fmt.Errorf("parent symlink chain changed after preflight: hops %v, expected %v", currentHops, expectedPaths)
	}
	for i, expectedHop := range baseline.hops {
		if currentHops[i] != expectedHop.path {
			return fmt.Errorf("parent symlink chain changed after preflight: hop %s, expected %s", currentHops[i], expectedHop.path)
		}
		target, readErr := os.Readlink(expectedHop.path)
		if readErr != nil {
			return fmt.Errorf("parent symlink changed after preflight at %s: %w", expectedHop.path, readErr)
		}
		if target != expectedHop.target {
			return fmt.Errorf("parent symlink target changed after preflight at %s: was %q, now %q", expectedHop.path, expectedHop.target, target)
		}
	}
	if baseline.ancestorPath != "" && baseline.ancestorInfo != nil {
		currentInfo, statErr := os.Stat(baseline.ancestorPath)
		if statErr != nil {
			return fmt.Errorf("parent ancestor changed after preflight at %s: %w", baseline.ancestorPath, statErr)
		}
		if !currentInfo.IsDir() {
			return fmt.Errorf("parent ancestor changed after preflight at %s: not a directory", baseline.ancestorPath)
		}
		if !os.SameFile(currentInfo, baseline.ancestorInfo) {
			return fmt.Errorf("parent ancestor identity changed after preflight at %s", baseline.ancestorPath)
		}
	}
	return nil
}

func validateSlotChange(next slotChange) error {
	if next.parentBaseline != nil {
		if err := verifySlotParentBaseline(next.path, next.parentBaseline); err != nil {
			return &ConflictError{Conflicts: []Conflict{{Path: next.path, Reason: err.Error()}}}
		}
	}
	if next.desired.kind == slotSymlink || next.desired.kind == slotCopy {
		if err := validateSkillSource(next.desired.target); err != nil {
			return &ConflictError{Conflicts: []Conflict{{Path: next.desired.target, Reason: "source SKILL.md changed after preflight: " + err.Error()}}}
		}
	}
	actual, err := inspectEntry(next.path)
	if err != nil {
		return &ConflictError{Conflicts: []Conflict{{Path: next.path, Reason: "inspect after preflight: " + err.Error()}}}
	}
	if !entryMatchesSpec(actual, next.expected) {
		return &ConflictError{Conflicts: []Conflict{{Path: next.path, Reason: "target changed after preflight"}}}
	}
	return nil
}

func entryMatchesSpec(actual inspectedEntry, spec slotSpec) bool {
	switch spec.kind {
	case slotAbsent:
		return actual.kind == entryAbsent
	case slotSymlink:
		if actual.kind != entrySymlink {
			return false
		}
		if spec.rawTarget != "" {
			return actual.rawLinkTarget == spec.rawTarget
		}
		return canonicalPath(actual.resolvedTarget) == canonicalPath(spec.target)
	case slotCopy:
		if actual.kind != entryManagedCopy {
			return false
		}
		if canonicalPath(actual.resolvedTarget) != canonicalPath(spec.target) {
			return false
		}
		if spec.hash != "" && actual.contentHash != spec.hash {
			return false
		}
		return true
	default:
		return false
	}
}

func applySlotChange(next slotChange) (executedSlotChange, error) {
	record := executedSlotChange{change: next}

	// Fast-path for source migrate retargeting an existing clean managed copy:
	// rewrite only the marker's sourcePath atomically in place.
	if next.retargetTag && next.expected.kind == slotCopy && next.desired.kind == slotCopy {
		marker := managedCopyMarker{
			Version:     managedCopyMarkerVersion,
			SourcePath:  canonicalPath(next.desired.target),
			ContentHash: next.expected.hash,
		}
		if err := writeManagedCopyMarker(next.path, marker); err != nil {
			return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, err)
		}
		record.appliedHash = marker.ContentHash
		return record, nil
	}

	var stagedDir string
	if next.desired.kind == slotCopy {
		var marker managedCopyMarker
		var err error
		stagedDir, marker, err = stageManagedCopy(next.desired.target, filepath.Dir(next.path))
		if err != nil {
			return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, err)
		}
		record.appliedHash = marker.ContentHash
	}
	cleanupStaged := func() {
		if stagedDir != "" {
			_ = os.RemoveAll(stagedDir)
		}
	}

	// Remove or stash the existing slot entry first when replacing or deleting.
	switch next.expected.kind {
	case slotSymlink:
		if err := os.Remove(next.path); err != nil {
			cleanupStaged()
			return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, err)
		}
	case slotCopy:
		resolvedParent, err := atomicfile.EvalPath(filepath.Dir(next.path))
		if err != nil {
			cleanupStaged()
			return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, err)
		}
		stash, err := reserveStashPath(resolvedParent)
		if err != nil {
			cleanupStaged()
			return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, err)
		}
		if err := os.Rename(next.path, stash); err != nil {
			cleanupStaged()
			return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, err)
		}
		record.stashPath = stash
	}

	// Install the desired entry.
	var installErr error
	switch next.desired.kind {
	case slotAbsent:
		return record, nil
	case slotSymlink:
		installErr = os.Symlink(next.desired.target, next.path)
	case slotCopy:
		installErr = os.Rename(stagedDir, next.path)
		if installErr == nil {
			stagedDir = ""
		}
	}
	if installErr == nil {
		return record, nil
	}

	// Local recovery when installing the replacement failed after removing/stashing expected.
	cleanupStaged()
	if next.parentBaseline != nil {
		if err := verifySlotParentBaseline(next.path, next.parentBaseline); err != nil {
			return executedSlotChange{}, errors.Join(
				fmt.Errorf("apply skill projection change %s: %w", next.path, installErr),
				&ConflictError{Conflicts: []Conflict{{Path: next.path, Reason: err.Error()}}},
			)
		}
	}
	restoreErr := restoreOriginalSlot(next.path, next.expected, record.stashPath)
	if restoreErr != nil {
		return executedSlotChange{}, errors.Join(
			fmt.Errorf("apply skill projection change %s: %w", next.path, installErr),
			restoreErr,
		)
	}
	return executedSlotChange{}, fmt.Errorf("apply skill projection change %s: %w", next.path, installErr)
}

func rollbackExecutedChange(record *executedSlotChange, useStash bool) error {
	next := record.change
	if next.parentBaseline != nil {
		if err := verifySlotParentBaseline(next.path, next.parentBaseline); err != nil {
			return &ConflictError{Conflicts: []Conflict{{Path: next.path, Reason: err.Error()}}}
		}
	}
	if next.retargetTag && next.expected.kind == slotCopy && next.desired.kind == slotCopy {
		actual, err := inspectEntry(next.path)
		if err != nil {
			return fmt.Errorf("inspect %s: %w", next.path, err)
		}
		expectedCurrent := slotSpec{kind: slotCopy, target: next.desired.target, hash: record.appliedHash}
		if entryMatchesSpec(actual, next.expected) {
			return nil
		}
		if !entryMatchesSpec(actual, expectedCurrent) {
			return fmt.Errorf("preserve concurrently changed target %s", next.path)
		}
		marker := managedCopyMarker{
			Version:     managedCopyMarkerVersion,
			SourcePath:  canonicalPath(next.expected.target),
			ContentHash: next.expected.hash,
		}
		return writeManagedCopyMarker(next.path, marker)
	}

	actual, err := inspectEntry(next.path)
	if err != nil {
		return fmt.Errorf("inspect %s: %w", next.path, err)
	}
	if entryMatchesSpec(actual, next.expected) {
		return nil
	}
	appliedSpec := next.desired
	if appliedSpec.kind == slotCopy {
		appliedSpec.hash = record.appliedHash
	}
	if actual.kind != entryAbsent && !entryMatchesSpec(actual, appliedSpec) {
		return fmt.Errorf("preserve concurrently changed target %s", next.path)
	}
	if actual.kind != entryAbsent {
		if actual.kind == entrySymlink {
			if err := os.Remove(next.path); err != nil {
				return fmt.Errorf("remove %s: %w", next.path, err)
			}
		} else if err := os.RemoveAll(next.path); err != nil {
			return fmt.Errorf("remove %s: %w", next.path, err)
		}
	}
	stash := ""
	if useStash {
		stash = record.stashPath
	}
	if err := restoreOriginalSlot(next.path, next.expected, stash); err != nil {
		return err
	}
	if stash != "" {
		record.stashPath = ""
	}
	return nil
}

func restoreOriginalSlot(path string, expected slotSpec, stashPath string) error {
	switch expected.kind {
	case slotAbsent:
		return nil
	case slotSymlink:
		target := expected.rawTarget
		if target == "" {
			target = expected.target
		}
		if err := os.Symlink(target, path); err != nil {
			return fmt.Errorf("restore %s: %w", path, err)
		}
		return nil
	case slotCopy:
		if stashPath != "" {
			if err := os.Rename(stashPath, path); err != nil {
				return fmt.Errorf("restore %s (backup preserved at %s): %w", path, stashPath, err)
			}
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("prepare restore directory for %s: %w", path, err)
		}
		staged, _, err := stageManagedCopy(expected.target, filepath.Dir(path))
		if err != nil {
			return fmt.Errorf("restore %s: %w", path, err)
		}
		if err := os.Rename(staged, path); err != nil {
			_ = os.RemoveAll(staged)
			return fmt.Errorf("restore %s: %w", path, err)
		}
		return nil
	default:
		return nil
	}
}

func reserveStashPath(dir string) (string, error) {
	file, err := os.CreateTemp(dir, ".skills-switch-stash-*")
	if err != nil {
		return "", err
	}
	name := file.Name()
	if err := file.Close(); err != nil {
		_ = os.Remove(name)
		return "", err
	}
	if err := os.Remove(name); err != nil {
		return "", err
	}
	return name, nil
}

func reverseCreatedProjectionDirs(items []createdDir) []createdDir {
	out := make([]createdDir, len(items))
	for i := range items {
		out[i] = items[len(items)-1-i]
	}
	return out
}

func ensureProjectionDirectory(slotPath string, parentBaseline *slotParentBaseline) ([]createdDir, error) {
	parentDir := filepath.Dir(filepath.Clean(slotPath))
	var (
		ancestorPath string
		ancestorInfo os.FileInfo
		err          error
	)
	if parentBaseline != nil {
		if err := verifySlotParentBaseline(slotPath, parentBaseline); err != nil {
			return nil, &ConflictError{Conflicts: []Conflict{{Path: slotPath, Reason: err.Error()}}}
		}
		ancestorPath = parentBaseline.ancestorPath
		ancestorInfo = parentBaseline.ancestorInfo
	}
	if ancestorPath == "" {
		ancestorPath, ancestorInfo, err = deepestExistingParentDir(parentDir)
		if err != nil {
			return nil, err
		}
	}
	rel, err := filepath.Rel(ancestorPath, parentDir)
	if err != nil {
		return nil, err
	}
	if rel == "." {
		return nil, nil
	}
	rawSegs := strings.Split(filepath.ToSlash(rel), "/")
	segs := make([]string, 0, len(rawSegs))
	for _, seg := range rawSegs {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return nil, fmt.Errorf("invalid projection directory %s under ancestor %s", parentDir, ancestorPath)
		}
		segs = append(segs, seg)
	}
	if len(segs) == 0 {
		return nil, nil
	}

	canonAncestor, err := atomicfile.EvalPath(ancestorPath)
	if err != nil {
		return nil, err
	}
	baseRoot, err := os.OpenRoot(canonAncestor)
	if err != nil {
		return nil, err
	}
	defer func() { _ = baseRoot.Close() }()

	rootInfo, err := baseRoot.Stat(".")
	if err != nil {
		return nil, err
	}
	if ancestorInfo != nil && !os.SameFile(rootInfo, ancestorInfo) {
		return nil, &ConflictError{Conflicts: []Conflict{{Path: slotPath, Reason: fmt.Sprintf("parent ancestor identity changed after preflight at %s", ancestorPath)}}}
	}

	created := make([]createdDir, 0, len(segs))
	resolvedRel := ""
	for _, seg := range segs {
		candidate := seg
		if resolvedRel != "" {
			candidate = filepath.Join(resolvedRel, seg)
		}
		openRel := resolvedRel
		if openRel == "" {
			openRel = "."
		}
		parentRoot, openErr := baseRoot.OpenRoot(openRel)
		if openErr != nil {
			return reverseCreatedProjectionDirs(created), openErr
		}
		parentInfo, statErr := parentRoot.Stat(".")
		if statErr != nil {
			_ = parentRoot.Close()
			return reverseCreatedProjectionDirs(created), statErr
		}
		parent := retainedDirParent{
			root: parentRoot,
			info: parentInfo,
			once: &sync.Once{},
		}
		if mkErr := parent.root.Mkdir(seg, 0o755); mkErr != nil {
			if errors.Is(mkErr, os.ErrExist) {
				existingInfo, lstatErr := parent.root.Lstat(seg)
				_ = parent.close()
				if lstatErr != nil {
					return reverseCreatedProjectionDirs(created), lstatErr
				}
				if existingInfo.Mode()&os.ModeSymlink != 0 || !existingInfo.IsDir() {
					return reverseCreatedProjectionDirs(created), fmt.Errorf("%s exists and is not a directory", filepath.Join(ancestorPath, candidate))
				}
				resolvedRel = candidate
				continue
			}
			_ = parent.close()
			return reverseCreatedProjectionDirs(created), mkErr
		}
		dirInfo, lstatErr := parent.root.Lstat(seg)
		if lstatErr != nil {
			_ = parent.close()
			return reverseCreatedProjectionDirs(created), lstatErr
		}
		if dirInfo.Mode()&os.ModeSymlink != 0 || !dirInfo.IsDir() {
			_ = parent.close()
			return reverseCreatedProjectionDirs(created), fmt.Errorf("%s exists and is not a directory", filepath.Join(ancestorPath, candidate))
		}
		dirPath := filepath.Join(ancestorPath, candidate)
		created = append(created, createdDir{
			path:    dirPath,
			leaf:    seg,
			parent:  parent,
			dirInfo: dirInfo,
		})
		dirBaseline, baseErr := captureSlotParentBaseline(dirPath)
		if baseErr != nil {
			return reverseCreatedProjectionDirs(created), baseErr
		}
		created[len(created)-1].parentBaseline = dirBaseline
		resolvedRel = candidate
	}
	return reverseCreatedProjectionDirs(created), nil
}

func closeCreatedDirHandles(dirs []createdDir) error {
	var errs []error
	for i := range dirs {
		if err := dirs[i].parent.close(); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func cleanupCreatedDirs(dirs []createdDir) error {
	if len(dirs) == 0 {
		return nil
	}
	ordered := append([]createdDir(nil), dirs...)
	sort.SliceStable(ordered, func(i, j int) bool {
		pi := filepath.ToSlash(filepath.Clean(ordered[i].path))
		pj := filepath.ToSlash(filepath.Clean(ordered[j].path))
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
	var errs []error
	for i := range ordered {
		if err := cleanupSingleCreatedDir(ordered[i]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func cleanupSingleCreatedDir(dir createdDir) error {
	defer func() { _ = dir.parent.close() }()
	if dir.parentBaseline != nil {
		if err := verifySlotParentBaseline(dir.path, dir.parentBaseline); err != nil {
			return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: err.Error()}}}, dir.parent.close())
		}
	}
	if dir.parent.root != nil && dir.leaf != "" {
		if dir.parent.info != nil {
			curParent, statErr := dir.parent.root.Stat(".")
			if statErr != nil {
				return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: statErr.Error()}}}, dir.parent.close())
			}
			if !os.SameFile(dir.parent.info, curParent) {
				return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: "created directory parent identity changed after preflight"}}}, dir.parent.close())
			}
		}
		info, err := dir.parent.root.Lstat(dir.leaf)
		if errors.Is(err, os.ErrNotExist) {
			return dir.parent.close()
		}
		if err != nil {
			return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: err.Error()}}}, dir.parent.close())
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() || (dir.dirInfo != nil && !os.SameFile(info, dir.dirInfo)) {
			return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: "created directory identity changed after preflight"}}}, dir.parent.close())
		}
		if err := dir.parent.root.Remove(dir.leaf); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) {
			return errors.Join(err, dir.parent.close())
		}
		return dir.parent.close()
	}
	info, err := os.Lstat(dir.path)
	if errors.Is(err, os.ErrNotExist) {
		return dir.parent.close()
	}
	if err != nil {
		return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: err.Error()}}}, dir.parent.close())
	}
	if !info.IsDir() || (dir.dirInfo != nil && !os.SameFile(info, dir.dirInfo)) {
		return errors.Join(&ConflictError{Conflicts: []Conflict{{Path: dir.path, Reason: "created directory identity changed after preflight"}}}, dir.parent.close())
	}
	if err := os.Remove(dir.path); err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, os.ErrExist) {
		return errors.Join(err, dir.parent.close())
	}
	return dir.parent.close()
}

func isStagingEntryName(name string) bool {
	return strings.HasPrefix(name, ".skills-switch-copy-") || strings.HasPrefix(name, ".skills-switch-stash-")
}
