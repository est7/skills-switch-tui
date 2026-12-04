package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/matthewmueller/jsonc"
)

// newHooksFileMode is the mode of a user hook config skills-switch creates:
// Claude settings can hold credentials in env.
const newHooksFileMode = 0o600

// jsonHooksTarget is a Claude Code settings file or a Codex hooks.json. It
// keeps the planned matcher groups of every event, each tagged with its
// index in the file, and renders the change as splices of the original
// bytes: a removal deletes exactly that group, and a new group is appended
// at its event's tail, so no other group moves or is rewritten. jsonc.Patch
// would diff the arrays index by index, rewriting every group after a
// removed one, and reformat the whole file.
type jsonHooksTarget struct {
	requestedPath string
	resolvedPath  string
	kind          client.UserHooksAdapter
	original      []byte
	existed       bool
	mode          os.FileMode
	// originalEvents maps the original's event keys to their group counts.
	originalEvents map[string]int
	planned        map[string][]plannedGroup
	result         []byte
	// writtenMode is the mode commit wrote result with.
	writtenMode os.FileMode
	createdDirs []string
}

// plannedGroup is one matcher group as planned: its index in the original
// file, or -1 for a group this plan appends.
type plannedGroup struct {
	original int
	value    map[string]any
}

func openJSONHooksTarget(path string, adapter client.UserHooksAdapter) (projectionTarget, error) {
	resolved, err := resolveTargetPath(path)
	if err != nil {
		return nil, fmt.Errorf("resolve hook config %s: %w", path, err)
	}
	data, exists, mode, err := atomicfile.Read(resolved)
	if err != nil {
		return nil, fmt.Errorf("read hook config %s: %w", path, err)
	}
	target := &jsonHooksTarget{requestedPath: path, resolvedPath: resolved, kind: adapter, original: data, existed: exists, mode: mode, originalEvents: map[string]int{}, planned: map[string][]plannedGroup{}}
	if !exists {
		return target, nil
	}
	root, err := decodeJSONObject(data)
	if err != nil {
		return nil, fmt.Errorf("parse hook config %s: %w", path, err)
	}
	hooks, err := decodeNativeHooks(root)
	if err != nil {
		return nil, fmt.Errorf("parse hook config %s: %w", path, err)
	}
	for event, groups := range hooks {
		target.originalEvents[event] = len(groups)
		planned := make([]plannedGroup, len(groups))
		for index, group := range groups {
			planned[index] = plannedGroup{original: index, value: group.(map[string]any)}
		}
		target.planned[event] = planned
	}
	return target, nil
}

// decodeJSONObject decodes one strict JSON object, numbers kept as
// written so that no value changes on its way back out.
func decodeJSONObject(data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON value")
	}
	if root == nil {
		return nil, errors.New("must be a JSON object")
	}
	return root, nil
}

func (t *jsonHooksTarget) key() string                      { return t.resolvedPath }
func (t *jsonHooksTarget) adapter() client.UserHooksAdapter { return t.kind }
func (t *jsonHooksTarget) isConfigFile() bool               { return true }

// view is the planned "hooks" object.
func (t *jsonHooksTarget) view() nativeHooks {
	hooks := nativeHooks{}
	for event, groups := range t.planned {
		values := make([]any, len(groups))
		for index, group := range groups {
			values[index] = group.value
		}
		hooks[event] = values
	}
	return hooks
}

func (t *jsonHooksTarget) inspect(request projectionRequest) (BundleState, []Conflict, error) {
	expected, err := projectedGroups(request.bundle, t.kind)
	if err != nil {
		return "", nil, err
	}
	rows := bundleRows(t.view().runnerRows(request.clientID), request.bundle.ID)
	if len(rows) == 0 {
		if !request.bundle.Supports(t.kind) {
			return BundleIncompatible, nil, nil
		}
		return BundleDisabled, nil, nil
	}
	_, findings := classifyRows(rows, expected, request.bundle.ID, request.clientID, request.program)
	if len(findings) == 0 {
		return BundleEnabled, nil, nil
	}
	conflicts := make([]Conflict, 0, len(findings))
	for _, finding := range findings {
		conflict := Conflict{Client: request.clientID, Bundle: request.bundle.ID, Path: t.requestedPath, Event: finding.event, Reason: finding.reason}
		if finding.row >= 0 {
			conflict.Position = &Position{Group: rows[finding.row].group, Handler: rows[finding.row].handler}
		}
		conflicts = append(conflicts, conflict)
	}
	return BundleConflict, conflicts, nil
}

func (t *jsonHooksTarget) enable(request projectionRequest) error {
	expected, err := projectedGroups(request.bundle, t.kind)
	if err != nil {
		return err
	}
	if len(expected) == 0 {
		return fmt.Errorf("hook bundle %s has no %s handlers to project", request.bundle.ID, t.kind)
	}
	for _, group := range expected {
		command, err := RunnerCommand(request.program, request.clientID, request.bundle.ID, group.handler)
		if err != nil {
			return err
		}
		t.planned[group.event] = append(t.planned[group.event], plannedGroup{original: -1, value: group.withCommand(command)})
	}
	return nil
}

func (t *jsonHooksTarget) disable(request projectionRequest) error {
	removed := map[string]map[int]bool{}
	for _, row := range bundleRows(t.view().runnerRows(request.clientID), request.bundle.ID) {
		if removed[row.event] == nil {
			removed[row.event] = map[int]bool{}
		}
		removed[row.event][row.group] = true
	}
	for event, groups := range removed {
		kept := t.planned[event][:0:0]
		for index, group := range t.planned[event] {
			if !groups[index] {
				kept = append(kept, group)
			}
		}
		t.planned[event] = kept
	}
	return nil
}

// splices turns the plan into byte edits of base: per event, the removed
// groups go with one adjoining separator each and new groups are appended
// after the last one; an event the plan adds groups to gets its key. A
// disable keeps every key, even one it leaves holding no group: with
// ownership by equality alone, an event array the user wrote empty and one
// an enable created look the same afterwards, so removing it would not be
// sound.
func (t *jsonHooksTarget) splices(document jsonDocument) ([]splice, error) {
	root := document.root.Value.(*jsonc.Object)
	rootChildren := memberSpans(root)
	added := t.addedEvents()
	hooksIndex, hasHooks := document.member(root, "hooks")
	if !hasHooks {
		if len(added) == 0 {
			return nil, nil
		}
		value := map[string]any{}
		for _, event := range added {
			value[event] = t.view()[event]
		}
		item, err := document.memberItem(document.root, rootChildren, "hooks", value)
		if err != nil {
			return nil, err
		}
		return document.editComposite(document.root, rootChildren, nil, [][]byte{item}), nil
	}
	hooksValue := root.Members[hooksIndex].Value
	hooks := hooksValue.Value.(*jsonc.Object)
	var splices []splice
	for index, member := range hooks.Members {
		event := member.Name.Value.(jsonc.Literal).String()
		if last, _ := document.member(hooks, event); last != index {
			continue
		}
		array := member.Value
		children := elementSpans(array.Value.(*jsonc.Array))
		removed := map[int]bool{}
		for original := range t.originalEvents[event] {
			removed[original] = true
		}
		var items [][]byte
		for _, group := range t.planned[event] {
			if group.original >= 0 {
				delete(removed, group.original)
				continue
			}
			item, err := document.item(array, children, group.value)
			if err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		splices = append(splices, document.editComposite(array, children, removed, items)...)
	}
	hooksChildren := memberSpans(hooks)
	var items [][]byte
	for _, event := range added {
		item, err := document.memberItem(hooksValue, hooksChildren, event, t.view()[event])
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return append(splices, document.editComposite(hooksValue, hooksChildren, nil, items)...), nil
}

// addedEvents lists, in name order, the events the file lacks that the
// plan adds groups to.
func (t *jsonHooksTarget) addedEvents() []string {
	var added []string
	for _, event := range sortedKeys(t.planned) {
		if _, existed := t.originalEvents[event]; !existed && len(t.planned[event]) > 0 {
			added = append(added, event)
		}
	}
	return added
}

func (t *jsonHooksTarget) render() (bool, error) {
	base := t.original
	if !t.existed {
		// A new file is written pretty, as Claude and Codex write theirs.
		base = []byte("{\n}\n")
	}
	document, err := parseJSONDocument(base)
	if err != nil {
		return false, fmt.Errorf("parse hook config %s: %w", t.requestedPath, err)
	}
	splices, err := t.splices(document)
	if err != nil {
		return false, fmt.Errorf("render hook config %s: %w", t.requestedPath, err)
	}
	if len(splices) == 0 {
		t.result = t.original
		return false, nil
	}
	result, err := applySplices(base, splices)
	if err == nil {
		err = t.check(result)
	}
	if err != nil {
		return false, fmt.Errorf("render hook config %s: %w", t.requestedPath, err)
	}
	t.result = result
	return true, nil
}

// check proves the rendered file is valid JSON its client loads, holding
// exactly the planned groups.
func (t *jsonHooksTarget) check(result []byte) error {
	if !json.Valid(result) {
		return errors.New("the patched file is not valid JSON")
	}
	root, err := decodeJSONObject(result)
	if err != nil {
		return err
	}
	hooks, err := decodeNativeHooks(root)
	if err != nil {
		return err
	}
	want := t.view()
	for event, groups := range want {
		if _, existed := t.originalEvents[event]; !existed && len(groups) == 0 {
			delete(want, event)
		}
	}
	if !reflect.DeepEqual(map[string][]any(hooks), map[string][]any(want)) {
		return errors.New("the patched hooks differ from the plan")
	}
	if t.kind == client.UserHooksCodexJSON {
		if _, _, err := decodeCodexHooksFile(result); err != nil {
			return fmt.Errorf("the patched file is not one Codex loads: %w", err)
		}
	}
	return nil
}

// verify fails unless the requested path still leads to the file the plan
// read, with the same bytes and, when it existed, the same mode: a
// retargeted symlink or a permission change since must not be written
// over.
func (t *jsonHooksTarget) verify() error {
	if err := t.expect(t.existed, t.original, t.mode); err != nil {
		return fmt.Errorf("hook config changed during operation: %s: %w", t.requestedPath, err)
	}
	return nil
}

const maxTargetSymlinkHops = 64

// resolveTargetPath resolves path to the canonical file a write must
// replace, following symlinks in both parent directories and the final
// component. When the target or trailing parent directories do not exist
// yet, it canonicalizes the deepest existing ancestor (following any
// dangling symlink at that boundary too) and carries the missing tail, so
// retargeting a symlinked parent directory changes the resolved path.
func resolveTargetPath(path string) (string, error) {
	resolved, err := resolveCanonicalPath(path)
	if err != nil {
		return "", err
	}
	return atomicfile.Resolve(resolved)
}

func resolveCanonicalPath(path string) (string, error) {
	current, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	seen := make(map[string]bool)
	for range maxTargetSymlinkHops {
		current = filepath.Clean(current)
		if seen[current] {
			return "", fmt.Errorf("symlink loop at %s", current)
		}
		seen[current] = true
		resolved, next, err := evalDeepestExisting(current)
		if err != nil {
			return "", err
		}
		if next == "" {
			return resolved, nil
		}
		current = next
	}
	return "", fmt.Errorf("symlink chain exceeds %d links: %s", maxTargetSymlinkHops, path)
}

// evalDeepestExisting evaluates symlinks on the deepest existing prefix of
// clean and reattaches any missing tail. If the deepest existing prefix is
// a dangling symlink, it returns the expanded path as next for another hop.
func evalDeepestExisting(clean string) (string, string, error) {
	var tail []string
	for current := clean; ; {
		resolved, err := filepath.EvalSymlinks(current)
		if err == nil {
			if len(tail) > 0 {
				info, statErr := os.Stat(resolved)
				if statErr != nil {
					return "", "", statErr
				}
				if !info.IsDir() {
					return "", "", fmt.Errorf("%s exists and is not a directory", resolved)
				}
			}
			return joinTail(resolved, tail), "", nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return "", "", err
		}
		info, lstatErr := os.Lstat(current)
		if lstatErr == nil && info.Mode()&os.ModeSymlink != 0 {
			next, readErr := expandDanglingLink(current, tail)
			if readErr != nil {
				return "", "", readErr
			}
			return "", next, nil
		}
		if lstatErr != nil && !errors.Is(lstatErr, os.ErrNotExist) {
			return "", "", lstatErr
		}
		parent := filepath.Dir(current)
		if parent == current {
			return clean, "", nil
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
	result := base
	for index := len(reversedTail) - 1; index >= 0; index-- {
		result = filepath.Join(result, reversedTail[index])
	}
	return result
}

// expect checks the file the requested path leads to against a state.
func (t *jsonHooksTarget) expect(exists bool, data []byte, mode os.FileMode) error {
	resolved, err := resolveTargetPath(t.requestedPath)
	if err != nil {
		return err
	}
	if resolved != t.resolvedPath {
		return fmt.Errorf("it now leads to %s, not %s", resolved, t.resolvedPath)
	}
	current, currentExists, currentMode, err := atomicfile.Read(resolved)
	switch {
	case err != nil:
		return err
	case currentExists != exists:
		return errors.New("it was created or removed")
	case !bytes.Equal(current, data):
		return errors.New("its content differs")
	case exists && !atomicfile.EquivalentPerm(currentMode, mode):
		return fmt.Errorf("its mode is %v, not %v", currentMode, mode)
	}
	return nil
}

func (t *jsonHooksTarget) commit(write writeFunc) error {
	created, err := atomicfile.EnsureParentDirectory(filepath.Dir(t.resolvedPath))
	if err != nil {
		return fmt.Errorf("prepare hook config directory for %s: %w", t.requestedPath, err)
	}
	mode := t.mode
	if !t.existed {
		mode = newHooksFileMode
	}
	if err := write(t.resolvedPath, t.result, mode); err != nil {
		atomicfile.RemoveDirectories(created)
		return fmt.Errorf("write hook config %s: %w", t.requestedPath, err)
	}
	t.createdDirs = created
	t.writtenMode = atomicfile.ActualPerm(t.resolvedPath, mode)
	return nil
}

// rollback restores the original, unless the file changed after the
// write, by retarget, content, or mode, which it then leaves alone and
// reports.
func (t *jsonHooksTarget) rollback() error {
	if err := t.expect(true, t.result, t.writtenMode); err != nil {
		return fmt.Errorf("refuse to overwrite concurrently changed hook config during rollback: %s: %w", t.requestedPath, err)
	}
	var err error
	if t.existed {
		err = atomicfile.Write(t.resolvedPath, t.original, t.mode)
	} else if err = os.Remove(t.resolvedPath); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	atomicfile.RemoveDirectories(t.createdDirs)
	return err
}

func (t *jsonHooksTarget) cleanup(func(string) error) []string { return nil }

// shifts lists the Codex groups a removal moved to a lower index. Claude
// keys nothing by index.
func (t *jsonHooksTarget) shifts() []IndexShift {
	if t.kind != client.UserHooksCodexJSON {
		return nil
	}
	var shifts []IndexShift
	for _, event := range sortedKeys(t.planned) {
		for index, group := range t.planned[event] {
			if group.original > index {
				shifts = append(shifts, IndexShift{Path: t.requestedPath, Event: event, From: group.original, To: index})
			}
		}
	}
	return shifts
}
