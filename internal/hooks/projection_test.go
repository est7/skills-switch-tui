package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

const testProgram = "/opt/test/bin/skills-switch"

// projectionFixture is a temp HOME holding hand-written Claude settings
// and a Codex hooks.json, and a resources root with the guard bundle,
// which binds pre-bash to PreToolUse on both clients and notify to Claude
// Stop and Codex SessionEnd.
type projectionFixture struct {
	t         *testing.T
	home      string
	resources string
	claude    string
	codex     string
}

const claudeSettingsFixture = `{
  "model": "opus",
  "env": {"A": "1"},
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit",
        "hooks": [{"type": "command", "command": "/usr/local/bin/lint", "timeout": 30}]
      }
    ]
  },
  "permissions": {"allow": ["Bash(ls:*)"]}
}
`

const codexHooksFixture = `{
  "description": "mine",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/me hook pretooluse"}]},
      {
        "hooks": [
          {"type": "command", "command": "rtk hook", "timeout": 5}
        ]
      }
    ],
    "Stop": [{"hooks": [{"type": "command", "command": "/bin/echo stop"}]}]
  }
}
`

func newProjectionFixture(t *testing.T) projectionFixture {
	t.Helper()
	root := tempResources(t)
	f := projectionFixture{t: t, home: filepath.Join(root, "home"), resources: filepath.Join(root, "resources")}
	f.claude = filepath.Join(f.home, ".claude", "settings.json")
	f.codex = filepath.Join(f.home, ".codex", "hooks.json")
	writeFile(t, f.claude, claudeSettingsFixture)
	writeFile(t, f.codex, codexHooksFixture)
	dir := filepath.Join(BundlesRoot(f.resources), "guard")
	writeFile(t, filepath.Join(dir, BundleFile), `id: guard
description: test bundle
handlers:
  - id: pre-bash
    argv: ["./guard.sh", "--strict"]
    fallback: run
  - id: notify
    argv: ["./notify.sh"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
`)
	writeFile(t, filepath.Join(dir, "claude.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict", "statusMessage": "Guarding"}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "./notify.sh", "async": true}]}]
}}`)
	writeFile(t, filepath.Join(dir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict", "statusMessage": "Guarding"}]}],
  "SessionEnd": [{"hooks": [{"type": "command", "command": "./notify.sh"}]}]
}}`)
	return f
}

func (f projectionFixture) manager() BundleManager {
	f.t.Helper()
	manager, err := NewBundleManager(f.home, f.resources, client.DefaultRegistry(), testProgram)
	if err != nil {
		f.t.Fatal(err)
	}
	return manager
}

func (f projectionFixture) apply(manager BundleManager, enabled bool, clients ...client.ID) (ApplyResult, error) {
	var operations []BundleOperation
	for _, id := range clients {
		operations = append(operations, BundleOperation{Bundle: "guard", Client: id, Enabled: enabled})
	}
	return manager.Apply(operations)
}

func (f projectionFixture) mustApply(enabled bool, clients ...client.ID) ApplyResult {
	f.t.Helper()
	result, err := f.apply(f.manager(), enabled, clients...)
	if err != nil {
		f.t.Fatalf("Apply(enabled=%t) error = %v", enabled, err)
	}
	return result
}

func readBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func decodeFile(t *testing.T, path string) map[string]any {
	t.Helper()
	var root map[string]any
	if err := json.Unmarshal(readBytes(t, path), &root); err != nil {
		t.Fatal(err)
	}
	return root
}

// mutateHooks rewrites path's "hooks" object with change.
func mutateHooks(t *testing.T, path string, change func(hooks map[string]any)) {
	t.Helper()
	root := decodeFile(t, path)
	change(root["hooks"].(map[string]any))
	writeJSONFile(t, path, root)
}

func groupsOf(hooks map[string]any, event string) []any {
	groups, _ := hooks[event].([]any)
	return groups
}

func runner(t *testing.T, program string, id client.ID, handler string) string {
	t.Helper()
	command, err := RunnerCommand(program, id, "guard", handler)
	if err != nil {
		t.Fatal(err)
	}
	return command
}

// assertPureInsertion fails unless before is a subsequence of after: the
// change only inserted bytes.
func assertPureInsertion(t *testing.T, path string, before, after []byte) {
	t.Helper()
	matched := 0
	for _, b := range after {
		if matched < len(before) && before[matched] == b {
			matched++
		}
	}
	if matched != len(before) {
		t.Fatalf("%s is not a pure insertion; only %d of %d original bytes survive in order:\n%s", path, matched, len(before), after)
	}
}

// assertDisabledResidue fails unless path, after an enable and a disable,
// holds original's bytes in order and original's hooks plus at most empty
// event keys, and unless a second enable and disable leaves it unchanged.
func assertDisabledResidue(t *testing.T, path string, original []byte) {
	t.Helper()
	disabled := readBytes(t, path)
	assertPureInsertion(t, path, original, disabled)
	var before, after map[string]any
	if err := json.Unmarshal(original, &before); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(disabled, &after); err != nil {
		t.Fatal(err)
	}
	beforeHooks, _ := before["hooks"].(map[string]any)
	afterHooks, _ := after["hooks"].(map[string]any)
	for event, groups := range afterHooks {
		if previous, ok := beforeHooks[event]; ok {
			if !reflect.DeepEqual(groups, previous) {
				t.Fatalf("%s %s = %v after disable, want %v", path, event, groups, previous)
			}
		} else if list, _ := groups.([]any); groups == nil || len(list) != 0 {
			t.Fatalf("%s %s = %v after disable, want an empty list", path, event, groups)
		}
	}
	delete(before, "hooks")
	delete(after, "hooks")
	if !reflect.DeepEqual(before, after) {
		t.Fatalf("%s keys outside hooks = %v after disable, want %v", path, after, before)
	}
	id := client.Claude
	if strings.HasSuffix(path, "hooks.json") {
		id = client.Codex
	}
	f := projectionFixture{t: t, home: filepath.Dir(filepath.Dir(path)), resources: filepath.Join(filepath.Dir(filepath.Dir(filepath.Dir(path))), "resources")}
	f.mustApply(true, id)
	f.mustApply(false, id)
	if again := readBytes(t, path); !bytes.Equal(again, disabled) {
		t.Fatalf("%s after a second enable+disable:\n%s\nwant:\n%s", path, again, disabled)
	}
}

// codexHashes returns every [hooks.state] key of a hooks.json and the
// trusted_hash Codex approves it under.
func codexHashes(t *testing.T, path string) map[string]string {
	t.Helper()
	events, _, err := decodeCodexHooksFile(readBytes(t, path))
	if err != nil {
		t.Fatal(err)
	}
	hashes := map[string]string{}
	for event, groups := range events {
		for groupIndex, group := range groups {
			for handlerIndex, handler := range group.Hooks {
				hash, err := codexDeclaration(event, group.Matcher, handler)
				if err != nil {
					t.Fatal(err)
				}
				hashes[fmt.Sprintf("%s:%s:%d:%d", path, snakeCase(event), groupIndex, handlerIndex)] = hash
			}
		}
	}
	return hashes
}

func TestParseRunnerCommandProjection(t *testing.T) {
	command := runner(t, testProgram, client.Codex, "pre-bash")
	invocation, ok := ParseRunnerCommand(command, client.Codex)
	if want := (RunnerInvocation{Program: testProgram, Bundle: "guard", Handler: "pre-bash"}); !ok || invocation != want {
		t.Fatalf("ParseRunnerCommand(%q) = %+v %t, want %+v", command, invocation, ok, want)
	}
	for _, other := range []string{
		command + " --extra",
		"skills-switch hooks run --client codex guard/pre-bash",
		"'/opt/test/bin/skills-switch-dev' hooks run --client codex guard/pre-bash",
		"'/opt/test/bin/skills-switch' hooks run --client claude guard/pre-bash",
		"'/opt/test/bin/skills-switch' hooks run --client codex guard",
		"/usr/local/bin/me hook pretooluse",
	} {
		if _, ok := ParseRunnerCommand(other, client.Codex); ok {
			t.Fatalf("ParseRunnerCommand accepted %q", other)
		}
	}
	if invocation, ok := ParseRunnerCommand("/old/bin/skills-switch hooks run --client codex guard/pre-bash", client.Codex); !ok || invocation.Program != "/old/bin/skills-switch" {
		t.Fatalf("ParseRunnerCommand did not recognize an unquoted runner at another path: %+v %t", invocation, ok)
	}
}

// TestProjectionEnableIsPureTailInsertion proves spec §4 item 6 on Claude
// and Codex: enabling appends one dedicated group per handler at each event
// tail and changes no other byte, so every existing Codex group keeps its
// index and trusted_hash.
func TestProjectionEnableIsPureTailInsertion(t *testing.T) {
	f := newProjectionFixture(t)
	claudeBefore, codexBefore := readBytes(t, f.claude), readBytes(t, f.codex)
	hashesBefore := codexHashes(t, f.codex)

	result := f.mustApply(true, client.Claude, client.Codex)

	if !result.Changed || len(result.Shifts) != 0 {
		t.Fatalf("result = %+v, want changed with no shifts", result)
	}
	for _, operation := range result.Operations {
		if !operation.Changed {
			t.Fatalf("operation %+v reports no change", operation)
		}
	}
	claudeAfter, codexAfter := readBytes(t, f.claude), readBytes(t, f.codex)
	assertPureInsertion(t, f.claude, claudeBefore, claudeAfter)
	assertPureInsertion(t, f.codex, codexBefore, codexAfter)
	if _, _, err := decodeCodexHooksFile(codexAfter); err != nil {
		t.Fatalf("Codex rejects the projected hooks.json: %v", err)
	}
	hashesAfter := codexHashes(t, f.codex)
	for key, hash := range hashesBefore {
		if hashesAfter[key] != hash {
			t.Fatalf("Codex hook %s hash = %q after enable, want %q", key, hashesAfter[key], hash)
		}
	}

	claude := decodeFile(t, f.claude)
	for _, key := range []string{"model", "env", "permissions"} {
		var before map[string]any
		_ = json.Unmarshal(claudeBefore, &before)
		if !reflect.DeepEqual(claude[key], before[key]) {
			t.Fatalf("Claude settings %s = %v, want %v", key, claude[key], before[key])
		}
	}
	claudeHooks := claude["hooks"].(map[string]any)
	pre := groupsOf(claudeHooks, "PreToolUse")
	if len(pre) != 2 {
		t.Fatalf("Claude PreToolUse = %v, want the external group then the managed one", pre)
	}
	wantPre := map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": runner(t, testProgram, client.Claude, "pre-bash"), "statusMessage": "Guarding"}}}
	if !reflect.DeepEqual(pre[1], wantPre) {
		t.Fatalf("Claude managed PreToolUse group = %v, want %v", pre[1], wantPre)
	}
	wantStop := []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": runner(t, testProgram, client.Claude, "notify"), "async": true}}}}
	if stop := groupsOf(claudeHooks, "Stop"); !reflect.DeepEqual(stop, wantStop) {
		t.Fatalf("Claude Stop = %v, want %v", stop, wantStop)
	}

	codex := decodeFile(t, f.codex)
	codexHooks := codex["hooks"].(map[string]any)
	codexPre := groupsOf(codexHooks, "PreToolUse")
	wantCodexPre := map[string]any{"matcher": "Bash", "hooks": []any{map[string]any{"type": "command", "command": runner(t, testProgram, client.Codex, "pre-bash"), "statusMessage": "Guarding"}}}
	if len(codexPre) != 3 || !reflect.DeepEqual(codexPre[2], wantCodexPre) {
		t.Fatalf("Codex PreToolUse = %v, want the managed group at index 2", codexPre)
	}
	wantEnd := []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": runner(t, testProgram, client.Codex, "notify"), "timeout": float64(3)}}}}
	if end := groupsOf(codexHooks, "SessionEnd"); !reflect.DeepEqual(end, wantEnd) {
		t.Fatalf("Codex SessionEnd = %v, want %v", end, wantEnd)
	}

	manager := f.manager()
	for _, id := range []client.ID{client.Claude, client.Codex} {
		if state, err := manager.State("guard", id); err != nil || state != BundleEnabled {
			t.Fatalf("State(guard, %s) = %q, %v, want enabled", id, state, err)
		}
	}
}

func TestProjectionEnableAgainChangesNothing(t *testing.T) {
	f := newProjectionFixture(t)
	f.mustApply(true, client.Claude, client.Codex)
	claudeBefore, codexBefore := readBytes(t, f.claude), readBytes(t, f.codex)
	manager := f.manager()
	writes := 0
	manager.writeFile = func(string, []byte, os.FileMode) error {
		writes++
		return nil
	}

	result, err := f.apply(manager, true, client.Claude, client.Codex)
	if err != nil {
		t.Fatal(err)
	}
	if result.Changed || writes != 0 {
		t.Fatalf("repeat enable = %+v with %d writes, want changed:false and no write", result, writes)
	}
	for _, operation := range result.Operations {
		if operation.Changed {
			t.Fatalf("repeat enable operation %+v reports a change", operation)
		}
	}
	if !bytes.Equal(readBytes(t, f.claude), claudeBefore) || !bytes.Equal(readBytes(t, f.codex), codexBefore) {
		t.Fatal("repeat enable changed a file")
	}
}

func TestProjectionDisableWithoutRowsChangesNothing(t *testing.T) {
	f := newProjectionFixture(t)
	if err := os.Remove(f.claude); err != nil {
		t.Fatal(err)
	}
	codexBefore := readBytes(t, f.codex)
	result := f.mustApply(false, client.Claude, client.Codex)
	if result.Changed {
		t.Fatalf("disable of a disabled bundle = %+v, want changed:false", result)
	}
	if _, err := os.Lstat(f.claude); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disable created %s: %v", f.claude, err)
	}
	if !bytes.Equal(readBytes(t, f.codex), codexBefore) {
		t.Fatal("disable of a disabled bundle changed hooks.json")
	}
}

// TestProjectionDisableRemovesOnlyManagedGroups proves disable removes the
// bundle's groups and nothing else, round-trips to the original bytes when
// nothing was added after it, and reports each later Codex group whose
// index the removal shifts.
func TestProjectionDisableRemovesOnlyManagedGroups(t *testing.T) {
	t.Run("keeps every other byte", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeBefore, codexBefore := readBytes(t, f.claude), readBytes(t, f.codex)
		f.mustApply(true, client.Claude, client.Codex)
		result := f.mustApply(false, client.Claude, client.Codex)
		if !result.Changed || len(result.Shifts) != 0 {
			t.Fatalf("disable = %+v, want changed with no shifts", result)
		}
		assertDisabledResidue(t, f.claude, claudeBefore)
		assertDisabledResidue(t, f.codex, codexBefore)
	})
	t.Run("later groups shift", func(t *testing.T) {
		f := newProjectionFixture(t)
		f.mustApply(true, client.Codex)
		otherBundle := "'" + testProgram + "' hooks run --client codex audit/log"
		otherClient := runner(t, testProgram, client.Claude, "pre-bash")
		mutateHooks(t, f.codex, func(hooks map[string]any) {
			hooks["PreToolUse"] = append(groupsOf(hooks, "PreToolUse"),
				map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "/bin/later"}}},
				map[string]any{"hooks": []any{map[string]any{"type": "command", "command": otherBundle}}},
			)
			hooks["SessionEnd"] = append(groupsOf(hooks, "SessionEnd"),
				map[string]any{"hooks": []any{map[string]any{"type": "command", "command": otherClient}}},
			)
		})
		before := codexHashes(t, f.codex)

		result := f.mustApply(false, client.Codex)

		want := []IndexShift{
			{Path: f.codex, Event: "PreToolUse", From: 3, To: 2},
			{Path: f.codex, Event: "PreToolUse", From: 4, To: 3},
			{Path: f.codex, Event: "SessionEnd", From: 1, To: 0},
		}
		if !reflect.DeepEqual(result.Shifts, want) {
			t.Fatalf("shifts = %+v, want %+v", result.Shifts, want)
		}
		if got := result.Shifts[0].String(); got != f.codex+":pre_tool_use:3 -> 2" {
			t.Fatalf("shift notice = %q", got)
		}
		hooks := decodeFile(t, f.codex)["hooks"].(map[string]any)
		var commands []string
		for _, event := range []string{"PreToolUse", "SessionEnd", "Stop"} {
			for _, group := range groupsOf(hooks, event) {
				for _, handler := range group.(map[string]any)["hooks"].([]any) {
					commands = append(commands, event+" "+handler.(map[string]any)["command"].(string))
				}
			}
		}
		wantCommands := []string{
			"PreToolUse /usr/local/bin/me hook pretooluse", "PreToolUse rtk hook", "PreToolUse /bin/later", "PreToolUse " + otherBundle,
			"SessionEnd " + otherClient, "Stop /bin/echo stop",
		}
		if !reflect.DeepEqual(commands, wantCommands) {
			t.Fatalf("hooks after disable = %q, want %q", commands, wantCommands)
		}
		after := codexHashes(t, f.codex)
		for _, key := range []string{f.codex + ":pre_tool_use:0:0", f.codex + ":pre_tool_use:1:0", f.codex + ":stop:0:0"} {
			if after[key] != before[key] {
				t.Fatalf("unshifted hook %s changed hash", key)
			}
		}
	})
}

// TestProjectionConflict proves a row that runs the bundle but is not
// exactly its projection makes the bundle a conflict that neither enable
// nor disable touches, and that audit reports it as drift.
func TestProjectionConflict(t *testing.T) {
	type mutation func(t *testing.T, id client.ID, hooks map[string]any)
	managedGroup := func(hooks map[string]any) map[string]any {
		groups := groupsOf(hooks, "PreToolUse")
		return groups[len(groups)-1].(map[string]any)
	}
	managedHandler := func(hooks map[string]any) map[string]any {
		return managedGroup(hooks)["hooks"].([]any)[0].(map[string]any)
	}
	for _, tt := range []struct {
		name   string
		mutate mutation
		reason string
	}{
		{"altered statusMessage", func(_ *testing.T, _ client.ID, hooks map[string]any) {
			managedHandler(hooks)["statusMessage"] = "Changed"
		}, "fields differ from the bundle fragment: statusMessage"},
		{"altered matcher", func(_ *testing.T, _ client.ID, hooks map[string]any) {
			managedGroup(hooks)["matcher"] = "Edit"
		}, "fields differ from the bundle fragment: matcher"},
		{"added timeout", func(_ *testing.T, _ client.ID, hooks map[string]any) {
			managedHandler(hooks)["timeout"] = 30
		}, "fields differ from the bundle fragment: timeout"},
		{"added async", func(_ *testing.T, _ client.ID, hooks map[string]any) {
			managedHandler(hooks)["async"] = true
		}, "fields differ from the bundle fragment: async"},
		{"runner path drift", func(t *testing.T, id client.ID, hooks map[string]any) {
			managedHandler(hooks)["command"] = runner(t, "/old/bin/skills-switch", id, "pre-bash")
		}, "runner program /old/bin/skills-switch is not " + testProgram},
		{"non-canonical command", func(t *testing.T, id client.ID, hooks map[string]any) {
			managedHandler(hooks)["command"] = testProgram + " hooks run --client " + string(id) + " guard/pre-bash"
		}, "is not the canonical runner command"},
		{"duplicate row", func(_ *testing.T, _ client.ID, hooks map[string]any) {
			hooks["PreToolUse"] = append(groupsOf(hooks, "PreToolUse"), managedGroup(hooks))
		}, "duplicates an earlier guard/pre-bash row on PreToolUse"},
		{"extra handler in the group", func(_ *testing.T, _ client.ID, hooks map[string]any) {
			group := managedGroup(hooks)
			group["hooks"] = append(group["hooks"].([]any), map[string]any{"type": "command", "command": "/bin/true"})
		}, "shares its matcher group with 1 other handlers"},
		{"partial", func(_ *testing.T, id client.ID, hooks map[string]any) {
			if id == client.Claude {
				delete(hooks, "Stop")
			} else {
				delete(hooks, "SessionEnd")
			}
		}, "so the projection is partial"},
		{"orphaned handler", func(t *testing.T, id client.ID, hooks map[string]any) {
			hooks["PreToolUse"] = append(groupsOf(hooks, "PreToolUse"), map[string]any{"hooks": []any{map[string]any{"type": "command", "command": runner(t, testProgram, id, "removed")}}})
		}, `the bundle projects no handler "removed" here`},
		{"handler on another event", func(t *testing.T, id client.ID, hooks map[string]any) {
			hooks["PostToolUse"] = []any{map[string]any{"hooks": []any{map[string]any{"type": "command", "command": runner(t, testProgram, id, "pre-bash")}}}}
		}, "the bundle does not bind guard/pre-bash to PostToolUse"},
	} {
		for _, id := range []client.ID{client.Claude, client.Codex} {
			t.Run(tt.name+"/"+string(id), func(t *testing.T) {
				f := newProjectionFixture(t)
				f.mustApply(true, id)
				path := map[client.ID]string{client.Claude: f.claude, client.Codex: f.codex}[id]
				mutateHooks(t, path, func(hooks map[string]any) { tt.mutate(t, id, hooks) })
				before := readBytes(t, path)
				manager := f.manager()

				if state, err := manager.State("guard", id); err != nil || state != BundleConflict {
					t.Fatalf("State = %q, %v, want conflict", state, err)
				}
				for _, enabled := range []bool{true, false} {
					_, err := f.apply(manager, enabled, id)
					var conflict *ConflictError
					if !errors.As(err, &conflict) || !strings.Contains(err.Error(), tt.reason) {
						t.Fatalf("Apply(enabled=%t) error = %v, want a conflict naming %q", enabled, err, tt.reason)
					}
					if conflict.Conflicts[0].Client != id || conflict.Conflicts[0].Bundle != "guard" || conflict.Conflicts[0].Path != path {
						t.Fatalf("conflict = %+v", conflict.Conflicts[0])
					}
					if !bytes.Equal(readBytes(t, path), before) {
						t.Fatalf("Apply(enabled=%t) changed a conflicting file", enabled)
					}
				}
				report := f.audit(id)
				if !hasDriftDiagnostic(report, id, "drift", path, tt.reason) {
					t.Fatalf("audit diagnostics = %+v, want drift naming %q", report.Diagnostics, tt.reason)
				}
			})
		}
	}
}

func (f projectionFixture) audit(only ...client.ID) Report {
	f.t.Helper()
	report, err := Audit(Options{UserHome: f.home, ResourcesRoot: f.resources, Clients: client.DefaultRegistry(), Only: only, RunnerProgram: testProgram})
	if err != nil {
		f.t.Fatal(err)
	}
	return report
}

func hasDriftDiagnostic(report Report, id client.ID, code, path, text string) bool {
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Client == id && diagnostic.Code == code && diagnostic.Path == path && strings.Contains(diagnostic.Message, text) {
			return true
		}
	}
	return false
}

// TestProjectionFailureOnLastTargetRollsBack proves spec §4 item 9 for
// Claude and Codex: a write failure on the last target leaves every target
// byte-identical to its preimage, a created file and directory included.
func TestProjectionFailureOnLastTargetRollsBack(t *testing.T) {
	for _, claudeExists := range []bool{true, false} {
		t.Run(fmt.Sprintf("claude settings exist %t", claudeExists), func(t *testing.T) {
			f := newProjectionFixture(t)
			if !claudeExists {
				if err := os.RemoveAll(filepath.Dir(f.claude)); err != nil {
					t.Fatal(err)
				}
			}
			codexBefore := readBytes(t, f.codex)
			var claudeBefore []byte
			if claudeExists {
				claudeBefore = readBytes(t, f.claude)
			}
			manager := f.manager()
			var written []string
			manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
				written = append(written, path)
				if path == f.codex {
					return errors.New("injected write failure")
				}
				return os.WriteFile(path, data, mode)
			}

			_, err := f.apply(manager, true, client.Claude, client.Codex)

			if err == nil || !strings.Contains(err.Error(), "injected write failure") {
				t.Fatalf("Apply error = %v, want the injected failure", err)
			}
			if want := []string{f.claude, f.codex}; !reflect.DeepEqual(written, want) {
				t.Fatalf("writes = %q, want %q", written, want)
			}
			if !bytes.Equal(readBytes(t, f.codex), codexBefore) {
				t.Fatal("hooks.json changed")
			}
			if claudeExists {
				if !bytes.Equal(readBytes(t, f.claude), claudeBefore) {
					t.Fatal("Claude settings were not restored")
				}
				return
			}
			if _, err := os.Lstat(filepath.Dir(f.claude)); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("the created Claude config dir survived rollback: %v", err)
			}
		})
	}
}

func TestProjectionConcurrentEditIsNeverOverwritten(t *testing.T) {
	f := newProjectionFixture(t)
	claudeBefore := readBytes(t, f.claude)
	manager := f.manager()
	manager.beforeWrite = func(path string) {
		if path == f.codex {
			writeFile(t, f.codex, "{\"hooks\": {}}\n")
		}
	}

	_, err := f.apply(manager, true, client.Claude, client.Codex)

	if err == nil || !strings.Contains(err.Error(), "changed during operation") {
		t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
	}
	if !bytes.Equal(readBytes(t, f.claude), claudeBefore) {
		t.Fatal("the earlier Claude write was not rolled back")
	}
	if got := string(readBytes(t, f.codex)); got != "{\"hooks\": {}}\n" {
		t.Fatalf("the concurrent hooks.json edit was overwritten: %q", got)
	}
}

func TestProjectionRollbackLeavesAConcurrentEditAlone(t *testing.T) {
	f := newProjectionFixture(t)
	manager := f.manager()
	manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if path == f.codex {
			writeFile(t, f.claude, "{}\n")
			return errors.New("injected write failure")
		}
		return os.WriteFile(path, data, mode)
	}

	_, err := f.apply(manager, true, client.Claude, client.Codex)

	if err == nil || !strings.Contains(err.Error(), "refuse to overwrite concurrently changed hook config during rollback") {
		t.Fatalf("Apply error = %v, want the rollback refusal", err)
	}
	if got := string(readBytes(t, f.claude)); got != "{}\n" {
		t.Fatalf("rollback overwrote a concurrent Claude edit: %q", got)
	}
}

func TestProjectionCreatesMissingSettingsPrivately(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX file modes")
	}
	f := newProjectionFixture(t)
	if err := os.RemoveAll(filepath.Dir(f.claude)); err != nil {
		t.Fatal(err)
	}
	f.mustApply(true, client.Claude)
	info, err := os.Stat(f.claude)
	if err != nil || info.Mode().Perm() != newHooksFileMode {
		t.Fatalf("created settings mode = %v, %v, want %v", info, err, os.FileMode(newHooksFileMode))
	}
	if state, err := f.manager().State("guard", client.Claude); err != nil || state != BundleEnabled {
		t.Fatalf("State = %q, %v", state, err)
	}
	f.mustApply(false, client.Claude)
	assertDisabledResidue(t, f.claude, []byte("{\n}\n"))
	if state, err := f.manager().State("guard", client.Claude); err != nil || state != BundleDisabled {
		t.Fatalf("State after disable = %q, %v", state, err)
	}
}

func TestProjectionWritesThroughASymlinkedSettingsFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newProjectionFixture(t)
	real := filepath.Join(f.home, "dotfiles", "settings.json")
	writeFile(t, real, claudeSettingsFixture)
	if err := os.Remove(f.claude); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(real, f.claude); err != nil {
		t.Fatal(err)
	}
	f.mustApply(true, client.Claude)
	if info, err := os.Lstat(f.claude); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("settings link was replaced: %v %v", info, err)
	}
	if !strings.Contains(string(readBytes(t, real)), "guard/pre-bash") {
		t.Fatal("the link target did not receive the projection")
	}
}

func TestProjectionRefusesWhatItCannotProject(t *testing.T) {
	f := newProjectionFixture(t)
	manager := f.manager()
	for _, id := range []client.ID{client.Agy, client.Pi} {
		if _, err := f.apply(manager, true, id); err == nil || !strings.Contains(err.Error(), "cannot be projected through the") {
			t.Fatalf("Apply on %s error = %v, want unsupported adapter", id, err)
		}
	}
	if _, err := manager.Apply([]BundleOperation{{Bundle: "guard", Client: client.Claude, Enabled: true}, {Bundle: "guard", Client: client.Claude, Enabled: false}}); err == nil || !strings.Contains(err.Error(), "both enabled and disabled") {
		t.Fatalf("contradictory Apply error = %v", err)
	}
	if _, err := NewBundleManager(f.home, f.resources, client.DefaultRegistry(), "/opt/homebrew/Cellar/skills-switch/1/bin/skills-switch"); err == nil {
		t.Fatal("NewBundleManager accepted a Cellar program")
	}

	writeFile(t, PolicyPath(f.resources), "overrides:\n  guard/notify: {failMode: closed}\n")
	before := readBytes(t, f.claude)
	if _, err := f.apply(manager, true, client.Claude); err == nil || !strings.Contains(err.Error(), "failMode: closed needs an enforcing pair") {
		t.Fatalf("Apply with an unfit policy error = %v", err)
	}
	if !bytes.Equal(readBytes(t, f.claude), before) {
		t.Fatal("a policy refusal wrote the settings")
	}

	writeFile(t, f.codex, "{\"hooks\": {\"PreToolUse\": {}}}\n")
	if _, err := f.apply(manager, true, client.Codex); err == nil || !strings.Contains(err.Error(), "must be a list of matcher groups") {
		t.Fatalf("Apply on a malformed hooks.json error = %v", err)
	}
}

// TestProjectionAuditReportsManagedPolicyAndDrift proves spec §3.4: rows
// of an exact projection are managed and show their effective policy;
// a moved runner or a missing bundle is drift.
func TestProjectionAuditReportsManagedPolicyAndDrift(t *testing.T) {
	f := newProjectionFixture(t)
	writeFile(t, PolicyPath(f.resources), "overrides:\n  guard/pre-bash: {timeout: 20s, failMode: closed}\n")
	f.mustApply(true, client.Claude, client.Codex)

	report := f.audit(client.Claude, client.Codex)
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "drift" || diagnostic.Code == "invalid-policy" {
			t.Fatalf("exact projection reports %+v", diagnostic)
		}
	}
	managed := 0
	for _, item := range report.Items {
		if _, ok := ParseRunnerCommand(item.Command, item.Client); !ok {
			if item.Owner != OwnerExternal {
				t.Fatalf("external row %+v is not external", item)
			}
			continue
		}
		managed++
		if item.Owner != OwnerManaged || item.Policy["enabled"] != "true" || item.Policy["unattended"] != "run" || item.Policy["repos"] != "any" {
			t.Fatalf("managed row %+v", item)
		}
		if strings.HasSuffix(item.Command, "guard/pre-bash") && (item.Policy["timeout"] != "20s" || item.Policy["failMode"] != "closed") {
			t.Fatalf("pre-bash policy = %v", item.Policy)
		}
		if item.Client == client.Codex && item.Event == "SessionEnd" && item.Policy["timeout"] != "2.7s" {
			t.Fatalf("Codex SessionEnd default timeout = %v", item.Policy)
		}
	}
	if managed != 4 {
		t.Fatalf("managed rows = %d, want 4", managed)
	}

	moved, err := Audit(Options{UserHome: f.home, ResourcesRoot: f.resources, Clients: client.DefaultRegistry(), Only: []client.ID{client.Codex}, RunnerProgram: "/new/bin/skills-switch"})
	if err != nil {
		t.Fatal(err)
	}
	if !hasDriftDiagnostic(moved, client.Codex, "drift", f.codex, "runner program "+testProgram+" is not /new/bin/skills-switch") {
		t.Fatalf("diagnostics = %+v, want runner drift", moved.Diagnostics)
	}

	withoutResources, err := Audit(Options{UserHome: f.home, Clients: client.DefaultRegistry(), Only: []client.ID{client.Claude}})
	if err != nil {
		t.Fatal(err)
	}
	for _, item := range withoutResources.Items {
		if item.Owner == OwnerManaged || item.Policy != nil {
			t.Fatalf("without a resources root %+v is judged", item)
		}
	}

	if err := os.RemoveAll(filepath.Join(BundlesRoot(f.resources), "guard")); err != nil {
		t.Fatal(err)
	}
	missing := f.audit(client.Claude)
	if !hasDriftDiagnostic(missing, client.Claude, "drift", f.claude, "runs hook bundle guard, which cannot be loaded") {
		t.Fatalf("diagnostics = %+v, want a missing-bundle drift", missing.Diagnostics)
	}
	if item := find(t, missing, byCommand(runner(t, testProgram, client.Claude, "notify")), "notify row"); item.Owner != OwnerManaged || item.Policy != nil {
		t.Fatalf("row of a missing bundle = %+v, want managed without policy", item)
	}
}

// TestProjectionKeepsForeignFormatting proves enable only inserts bytes and
// disable removes only what enable wrote, leaving empty event keys,
// whatever layout the user's file has, since Claude and Codex config is
// hand-edited and dotfile-synced.
func TestProjectionKeepsForeignFormatting(t *testing.T) {
	for name, original := range map[string]string{
		"tabs":       "{\n\t\"model\": \"x\",\n\t\"hooks\": {\n\t\t\"Stop\": [\n\t\t\t{\"hooks\": [{\"type\": \"command\", \"command\": \"q\"}]}\n\t\t]\n\t}\n}\n",
		"one line":   `{"hooks":{"PreToolUse":[{"hooks":[{"type":"command","command":"a"}]}]},"z":1}`,
		"no hooks":   "{\n    \"model\": \"x\"\n}\n",
		"empty file": "{}",
		"long group": "{\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\"matcher\": \"Bash\", \"hooks\": [{\"type\": \"command\", \"command\": \"/usr/local/bin/me hook pretooluse --agent claude --strict\"}]}\n    ]\n  }\n}\n",
	} {
		for _, id := range []client.ID{client.Claude, client.Codex} {
			t.Run(name+"/"+string(id), func(t *testing.T) {
				f := newProjectionFixture(t)
				path := map[client.ID]string{client.Claude: f.claude, client.Codex: f.codex}[id]
				if id == client.Codex {
					original = strings.Replace(original, "\"model\": \"x\"", "\"description\": \"x\"", 1)
					original = strings.Replace(original, `,"z":1`, "", 1)
				}
				writeFile(t, path, original)
				f.mustApply(true, id)
				enabled := readBytes(t, path)
				assertPureInsertion(t, path, []byte(original), enabled)
				if state, err := f.manager().State("guard", id); err != nil || state != BundleEnabled {
					t.Fatalf("State = %q, %v\n%s", state, err, enabled)
				}
				f.mustApply(false, id)
				assertDisabledResidue(t, path, []byte(original))
			})
		}
	}
}
