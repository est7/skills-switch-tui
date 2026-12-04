package hooks

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/client"
)

type piSlotSnapshot struct {
	existed        bool
	rawTarget      string
	resolvedTarget string
}

type piSlotAction int

const (
	piSlotKeep piSlotAction = iota
	piSlotInstall
	piSlotRemove
)

type piSlot struct {
	bundleID      string
	resolvedPath  string
	requestedPath string
	snapshot      piSlotSnapshot
	action        piSlotAction
	target        string
}

// piExtensionTarget is Pi's user-global extensions directory
// (~/.pi/agent/extensions). Each bundle <id> projects as one symlink
// skills-switch-<id>.ts -> canonical SSOT Pi entry (spec §3.2, C10, C22).
type piExtensionTarget struct {
	requestedRoot  string
	resolvedRoot   string
	kind           client.UserHooksAdapter
	slots          map[string]*piSlot
	createdDirs    []string
	committedSlots []*piSlot
}

func openPiExtensionTarget(path string, adapter client.UserHooksAdapter) (projectionTarget, error) {
	resolved, err := resolveCanonicalPath(path)
	if err != nil {
		return nil, fmt.Errorf("resolve hook extensions directory %s: %w", path, err)
	}
	if info, statErr := os.Stat(resolved); statErr == nil {
		if !info.IsDir() {
			return nil, fmt.Errorf("hook extensions directory %s exists and is not a directory", path)
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return nil, fmt.Errorf("inspect hook extensions directory %s: %w", path, statErr)
	}
	return &piExtensionTarget{
		requestedRoot: path,
		resolvedRoot:  resolved,
		kind:          adapter,
		slots:         map[string]*piSlot{},
	}, nil
}

func (t *piExtensionTarget) key() string                      { return t.resolvedRoot }
func (t *piExtensionTarget) adapter() client.UserHooksAdapter { return t.kind }
func (t *piExtensionTarget) isConfigFile() bool               { return false }
func (t *piExtensionTarget) shifts() []IndexShift             { return nil }

func (t *piExtensionTarget) slot(bundleID string) *piSlot {
	if existing, ok := t.slots[bundleID]; ok {
		return existing
	}
	name := managedPrefix + bundleID + ".ts"
	s := &piSlot{
		bundleID:      bundleID,
		resolvedPath:  filepath.Join(t.resolvedRoot, name),
		requestedPath: filepath.Join(t.requestedRoot, name),
	}
	t.slots[bundleID] = s
	return s
}

func (t *piExtensionTarget) inspect(request projectionRequest) (BundleState, []Conflict, error) {
	slot := t.slot(request.bundle.ID)
	switch slot.action {
	case piSlotRemove:
		if !request.bundle.Supports(t.kind) {
			return BundleIncompatible, nil, nil
		}
		return BundleDisabled, nil, nil
	case piSlotInstall:
		if !request.bundle.Supports(t.kind) {
			return BundleConflict, []Conflict{{
				Client: request.clientID,
				Bundle: request.bundle.ID,
				Path:   slot.requestedPath,
				Reason: "extension link is planned, but the bundle has no pi-extension fragment",
			}}, nil
		}
		expected := canonical(request.bundle.Fragments[t.kind])
		if slot.target == expected {
			return BundleEnabled, nil, nil
		}
		return BundleConflict, []Conflict{{
			Client: request.clientID,
			Bundle: request.bundle.ID,
			Path:   slot.requestedPath,
			Reason: fmt.Sprintf("conflicting planned symlink target %s (want %s)", slot.target, expected),
		}}, nil
	}
	state, conflicts, snapshot, err := inspectPiExtensionSlot(slot.resolvedPath, slot.requestedPath, request)
	if err != nil {
		return "", nil, err
	}
	slot.snapshot = snapshot
	return state, conflicts, nil
}

func (t *piExtensionTarget) enable(request projectionRequest) error {
	if !request.bundle.Supports(t.kind) {
		return fmt.Errorf("hook bundle %s is incompatible with client %s (no %s fragment)", request.bundle.ID, request.clientID, t.kind)
	}
	target := canonical(request.bundle.Fragments[t.kind])
	if err := readPiFragment(target); err != nil {
		return fmt.Errorf("hook bundle %s fragments.%s: %w", request.bundle.ID, t.kind, err)
	}
	slot := t.slot(request.bundle.ID)
	slot.action = piSlotInstall
	slot.target = target
	return nil
}

func (t *piExtensionTarget) disable(request projectionRequest) error {
	slot := t.slot(request.bundle.ID)
	slot.action = piSlotRemove
	slot.target = ""
	return nil
}

func (t *piExtensionTarget) changedSlots() []*piSlot {
	ids := make([]string, 0, len(t.slots))
	for id, slot := range t.slots {
		if slot.action != piSlotKeep {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	changed := make([]*piSlot, 0, len(ids))
	for _, id := range ids {
		changed = append(changed, t.slots[id])
	}
	return changed
}

func (t *piExtensionTarget) render() (bool, error) {
	return len(t.changedSlots()) > 0, nil
}

func (t *piExtensionTarget) verify() error {
	if err := t.verifyRoot(); err != nil {
		return fmt.Errorf("hook extensions directory changed during operation: %s: %w", t.requestedRoot, err)
	}
	for _, slot := range t.changedSlots() {
		if err := verifyPiSlotSnapshot(slot.resolvedPath, slot.snapshot); err != nil {
			return fmt.Errorf("hook extension changed during operation: %s: %w", slot.requestedPath, err)
		}
	}
	return nil
}

func (t *piExtensionTarget) verifyRoot() error {
	resolved, err := resolveCanonicalPath(t.requestedRoot)
	if err != nil {
		return err
	}
	if resolved != t.resolvedRoot {
		return fmt.Errorf("it now leads to %s, not %s", resolved, t.resolvedRoot)
	}
	if info, statErr := os.Stat(resolved); statErr == nil && !info.IsDir() {
		return errors.New("it is no longer a directory")
	} else if statErr != nil && !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}
	return nil
}

func (t *piExtensionTarget) commit(_ writeFunc) error {
	created, err := atomicfile.EnsureParentDirectory(t.resolvedRoot)
	if err != nil {
		return fmt.Errorf("prepare hook extensions directory %s: %w", t.requestedRoot, err)
	}
	var committed []*piSlot
	rollbackLocal := func() error {
		var problems []error
		for i := len(committed) - 1; i >= 0; i-- {
			problems = append(problems, rollbackPiSlot(t.resolvedRoot, committed[i]))
		}
		atomicfile.RemoveDirectories(created)
		return errors.Join(problems...)
	}
	for _, slot := range t.changedSlots() {
		var slotErr error
		switch slot.action {
		case piSlotInstall:
			slotErr = commitPiInstall(t.resolvedRoot, slot)
		case piSlotRemove:
			slotErr = os.Remove(slot.resolvedPath)
			if slotErr != nil {
				slotErr = fmt.Errorf("remove hook extension %s: %w", slot.requestedPath, slotErr)
			}
		}
		if slotErr != nil {
			return errors.Join(slotErr, rollbackLocal())
		}
		committed = append(committed, slot)
	}
	syncDir(t.resolvedRoot)
	t.createdDirs = created
	t.committedSlots = committed
	return nil
}

func (t *piExtensionTarget) rollback() error {
	if err := t.verifyRoot(); err != nil {
		return fmt.Errorf("refuse to overwrite concurrently changed hook extensions directory during rollback: %s: %w", t.requestedRoot, err)
	}
	var problems []error
	for i := len(t.committedSlots) - 1; i >= 0; i-- {
		problems = append(problems, rollbackPiSlot(t.resolvedRoot, t.committedSlots[i]))
	}
	syncDir(t.resolvedRoot)
	atomicfile.RemoveDirectories(t.createdDirs)
	return errors.Join(problems...)
}

func (t *piExtensionTarget) cleanup(func(string) error) []string { return nil }

func commitPiInstall(root string, slot *piSlot) error {
	if _, err := os.Lstat(slot.resolvedPath); err == nil {
		return fmt.Errorf("hook extension changed during operation: %s: already exists", slot.requestedPath)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect hook extension %s: %w", slot.requestedPath, err)
	}
	if err := atomicSymlink(root, slot.target, slot.resolvedPath); err != nil {
		return fmt.Errorf("create hook extension symlink %s: %w", slot.requestedPath, err)
	}
	return nil
}

func rollbackPiSlot(root string, slot *piSlot) error {
	switch slot.action {
	case piSlotInstall:
		info, err := os.Lstat(slot.resolvedPath)
		if err != nil {
			return fmt.Errorf("refuse to overwrite concurrently changed hook extension during rollback: %s: %w", slot.requestedPath, err)
		}
		if info.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("refuse to overwrite concurrently changed hook extension during rollback: %s: no longer a symlink", slot.requestedPath)
		}
		rawTarget, err := os.Readlink(slot.resolvedPath)
		if err != nil || rawTarget != slot.target {
			return fmt.Errorf("refuse to overwrite concurrently changed hook extension during rollback: %s: symlink target changed", slot.requestedPath)
		}
		if err := os.Remove(slot.resolvedPath); err != nil {
			return fmt.Errorf("rollback hook extension %s: %w", slot.requestedPath, err)
		}
		return nil
	case piSlotRemove:
		if _, err := os.Lstat(slot.resolvedPath); err == nil {
			return fmt.Errorf("refuse to overwrite concurrently changed hook extension during rollback: %s: it was recreated", slot.requestedPath)
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("refuse to overwrite concurrently changed hook extension during rollback: %s: %w", slot.requestedPath, err)
		}
		if err := atomicSymlink(root, slot.snapshot.rawTarget, slot.resolvedPath); err != nil {
			return fmt.Errorf("rollback hook extension %s: %w", slot.requestedPath, err)
		}
		return nil
	}
	return nil
}

// atomicSymlink creates a uniquely named temporary symlink in dir pointing to
// target and atomically renames it onto dst.
func atomicSymlink(dir, target, dst string) error {
	var tempPath string
	var created bool
	for range 32 {
		var token [8]byte
		if _, err := rand.Read(token[:]); err != nil {
			return err
		}
		candidate := filepath.Join(dir, ".skills-switch-link-"+hex.EncodeToString(token[:]))
		err := os.Symlink(target, candidate)
		if err == nil {
			tempPath = candidate
			created = true
			break
		}
		if errors.Is(err, os.ErrExist) {
			continue
		}
		return err
	}
	if !created {
		return errors.New("allocate temporary symlink name")
	}
	if err := os.Rename(tempPath, dst); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}

func inspectPiExtensionSlot(resolvedPath, displayPath string, request projectionRequest) (BundleState, []Conflict, piSlotSnapshot, error) {
	conflict := func(reason string) (BundleState, []Conflict, piSlotSnapshot, error) {
		return BundleConflict, []Conflict{{
			Client: request.clientID,
			Bundle: request.bundle.ID,
			Path:   displayPath,
			Reason: reason,
		}}, piSlotSnapshot{existed: true}, nil
	}
	info, err := os.Lstat(resolvedPath)
	if errors.Is(err, os.ErrNotExist) {
		if !request.bundle.Supports(client.UserHooksPiExtension) {
			return BundleIncompatible, nil, piSlotSnapshot{existed: false}, nil
		}
		return BundleDisabled, nil, piSlotSnapshot{existed: false}, nil
	}
	if err != nil {
		return "", nil, piSlotSnapshot{}, fmt.Errorf("inspect hook extension %s: %w", displayPath, err)
	}
	if !request.bundle.Supports(client.UserHooksPiExtension) {
		return conflict("extension entry exists, but the bundle has no pi-extension fragment")
	}
	if info.Mode()&os.ModeSymlink == 0 {
		if info.IsDir() {
			return conflict("exists as a directory, not a managed symlink")
		}
		return conflict("exists as a regular file, not a managed symlink")
	}
	rawTarget, err := os.Readlink(resolvedPath)
	if err != nil {
		return "", nil, piSlotSnapshot{}, fmt.Errorf("read hook extension symlink %s: %w", displayPath, err)
	}
	resolvedTarget, err := filepath.EvalSymlinks(resolvedPath)
	if err != nil {
		return conflict(fmt.Sprintf("broken symlink to %s", rawTarget))
	}
	targetInfo, err := os.Stat(resolvedTarget)
	if err != nil || !targetInfo.Mode().IsRegular() {
		return conflict(fmt.Sprintf("symlink target %s is not a regular file", resolvedTarget))
	}
	expected := canonical(request.bundle.Fragments[client.UserHooksPiExtension])
	if filepath.Clean(resolvedTarget) != filepath.Clean(expected) {
		return conflict(fmt.Sprintf("symlink points to %s, not %s", resolvedTarget, expected))
	}
	return BundleEnabled, nil, piSlotSnapshot{
		existed:        true,
		rawTarget:      rawTarget,
		resolvedTarget: filepath.Clean(resolvedTarget),
	}, nil
}

func verifyPiSlotSnapshot(path string, want piSlotSnapshot) error {
	info, err := os.Lstat(path)
	if !want.existed {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return errors.New("it was created")
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return errors.New("it is no longer a symlink")
	}
	rawTarget, err := os.Readlink(path)
	if err != nil {
		return err
	}
	if rawTarget != want.rawTarget {
		return fmt.Errorf("its target is now %s, not %s", rawTarget, want.rawTarget)
	}
	resolvedTarget, err := filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	if filepath.Clean(resolvedTarget) != want.resolvedTarget {
		return fmt.Errorf("it now resolves to %s, not %s", resolvedTarget, want.resolvedTarget)
	}
	return nil
}
