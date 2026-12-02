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
	// hadHooks reports a "hooks" key in the original; originalEvents its
	// event keys and their group counts.
	hadHooks       bool
	originalEvents map[string]int
	planned        map[string][]plannedGroup
	result         []byte
	createdDirs    []string
}

// plannedGroup is one matcher group as planned: its index in the original
// file, or -1 for a group this plan appends.
type plannedGroup struct {
	original int
	value    map[string]any
}

func openJSONHooksTarget(path string, adapter client.UserHooksAdapter) (projectionTarget, error) {
	resolved, err := atomicfile.Resolve(path)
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
	_, target.hadHooks = root["hooks"]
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

// keeps reports whether event stays a key of the rendered "hooks": an
// event this plan empties of every group it had is removed, so a disable
// undoes the key its enable added, and an event the plan only adds to
// appears once it holds a group.
func (t *jsonHooksTarget) keeps(event string) bool {
	count, existed := t.originalEvents[event]
	if existed {
		return count == 0 || len(t.planned[event]) > 0
	}
	return len(t.planned[event]) > 0
}

// splices turns the plan into byte edits of base: per event, the removed
// groups go with one adjoining comma each and new groups are appended
// after the last one; an emptied event, or a "hooks" object left with no
// event, is removed whole.
func (t *jsonHooksTarget) splices(document jsonDocument) ([]splice, error) {
	root := document.root.Value.(*jsonc.Object)
	rootChildren := memberSpans(root)
	hooksIndex, hasHooks := document.member(root, "hooks")
	if !hasHooks {
		added := map[string]any{}
		for event := range t.planned {
			if t.keeps(event) {
				added[event] = t.view()[event]
			}
		}
		if len(added) == 0 {
			return nil, nil
		}
		item, err := document.memberItem(document.root, rootChildren, "hooks", added)
		if err != nil {
			return nil, err
		}
		return document.editComposite(document.root, rootChildren, nil, [][]byte{item}), nil
	}
	hooksValue := root.Members[hooksIndex].Value
	hooks := hooksValue.Value.(*jsonc.Object)
	hooksChildren := memberSpans(hooks)
	removedEvents := map[int]bool{}
	var splices []splice
	for index, member := range hooks.Members {
		event := member.Name.Value.(jsonc.Literal).String()
		if last, _ := document.member(hooks, event); last != index {
			continue
		}
		if !t.keeps(event) {
			removedEvents[index] = true
			continue
		}
		array := member.Value
		removed := map[int]bool{}
		for original := range t.originalEvents[event] {
			removed[original] = true
		}
		var items [][]byte
		children := elementSpans(array.Value.(*jsonc.Array))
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
	if len(removedEvents) > 0 && len(removedEvents) == len(hooks.Members) && t.addedEvents() == 0 {
		return document.editComposite(document.root, rootChildren, map[int]bool{hooksIndex: true}, nil), nil
	}
	var items [][]byte
	for _, event := range sortedKeys(t.planned) {
		if _, existed := t.originalEvents[event]; existed || !t.keeps(event) {
			continue
		}
		item, err := document.memberItem(hooksValue, hooksChildren, event, t.view()[event])
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	return append(splices, document.editComposite(hooksValue, hooksChildren, removedEvents, items)...), nil
}

// addedEvents counts the events the plan adds to "hooks".
func (t *jsonHooksTarget) addedEvents() int {
	added := 0
	for event := range t.planned {
		if _, existed := t.originalEvents[event]; !existed && t.keeps(event) {
			added++
		}
	}
	return added
}

func (t *jsonHooksTarget) render() (bool, error) {
	base := t.original
	if !t.existed {
		base = []byte("{}\n")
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
	for event := range want {
		if !t.keeps(event) {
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

func (t *jsonHooksTarget) verify() error {
	current, exists, _, err := atomicfile.Read(t.resolvedPath)
	if err != nil {
		return fmt.Errorf("recheck hook config %s: %w", t.requestedPath, err)
	}
	if exists != t.existed || !bytes.Equal(current, t.original) {
		return fmt.Errorf("hook config changed during operation: %s", t.requestedPath)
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
	return nil
}

// rollback restores the original, unless the file changed after the
// write, which it then leaves alone and reports.
func (t *jsonHooksTarget) rollback() error {
	current, exists, _, err := atomicfile.Read(t.resolvedPath)
	if err != nil {
		return err
	}
	if !exists || !bytes.Equal(current, t.result) {
		return fmt.Errorf("refuse to overwrite concurrently changed hook config during rollback: %s", t.requestedPath)
	}
	if t.existed {
		err = atomicfile.Write(t.resolvedPath, t.original, t.mode)
	} else if err = os.Remove(t.resolvedPath); errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	atomicfile.RemoveDirectories(t.createdDirs)
	return err
}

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
