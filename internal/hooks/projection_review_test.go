package hooks

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// The tests in this file pin codex-23's round 1 review findings S2-1..S2-4.

// S2-1: enabling into a pre-existing empty object or array keeps every
// byte inside it, and disabling keeps a pre-existing empty event or hooks
// object, since nothing proves the enable created it.
func TestProjectionInsertsIntoEmptyContainersWithoutDroppingBytes(t *testing.T) {
	for name, original := range map[string]string{
		"empty root":        "{\t\t\t\t}\r\n",
		"empty hooks":       "{\n  \"hooks\": {\n  }\n}\n",
		"empty event array": "{\"hooks\":{\"PreToolUse\":[\t\t\t\t]},\"model\":\"x\"}",
	} {
		for _, id := range []client.ID{client.Claude, client.Codex} {
			t.Run(name+"/"+string(id), func(t *testing.T) {
				f := newProjectionFixture(t)
				path := map[client.ID]string{client.Claude: f.claude, client.Codex: f.codex}[id]
				if id == client.Codex {
					original = strings.Replace(original, `"model":"x"`, `"description":"x"`, 1)
				}
				writeFile(t, path, original)
				f.mustApply(true, id)
				assertPureInsertion(t, path, []byte(original), readBytes(t, path))
				if state, err := f.manager().State("guard", id); err != nil || state != BundleEnabled {
					t.Fatalf("State = %q, %v", state, err)
				}
				f.mustApply(false, id)
				after := readBytes(t, path)
				assertPureInsertion(t, path, []byte(original), after)
				if state, err := f.manager().State("guard", id); err != nil || state != BundleDisabled {
					t.Fatalf("State after disable = %q, %v", state, err)
				}
			})
		}
	}
}

// S2-2: a settings symlink retargeted between plan and write refuses the
// stale plan and leaves both files alone.
func TestProjectionRefusesAConcurrentSymlinkRetarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newProjectionFixture(t)
	first := filepath.Join(f.home, "dotfiles", "a.json")
	second := filepath.Join(f.home, "dotfiles", "b.json")
	writeFile(t, first, claudeSettingsFixture)
	writeFile(t, second, claudeSettingsFixture)
	if err := os.Remove(f.claude); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(first, f.claude); err != nil {
		t.Fatal(err)
	}
	manager := f.manager()
	manager.beforeWrite = func(string) {
		if err := os.Remove(f.claude); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(second, f.claude); err != nil {
			t.Fatal(err)
		}
	}

	_, err := f.apply(manager, true, client.Claude)

	if err == nil || !strings.Contains(err.Error(), "changed during operation") {
		t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
	}
	for _, path := range []string{first, second} {
		if got := string(readBytes(t, path)); got != claudeSettingsFixture {
			t.Fatalf("%s changed:\n%s", path, got)
		}
	}
}

// S2-2: a mode change between plan and write refuses the stale plan, and a
// mode change after a write keeps rollback from restoring over it.
func TestProjectionRefusesAConcurrentModeChange(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no POSIX file modes")
	}
	t.Run("before write", func(t *testing.T) {
		f := newProjectionFixture(t)
		manager := f.manager()
		manager.beforeWrite = func(string) {
			if err := os.Chmod(f.claude, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		_, err := f.apply(manager, true, client.Claude)
		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
		}
		info, err := os.Stat(f.claude)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v, want the concurrent 0600 kept", info, err)
		}
		if got := string(readBytes(t, f.claude)); got != claudeSettingsFixture {
			t.Fatalf("settings changed:\n%s", got)
		}
	})
	t.Run("before rollback", func(t *testing.T) {
		f := newProjectionFixture(t)
		manager := f.manager()
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if path == f.codex {
				if err := os.Chmod(f.claude, 0o600); err != nil {
					t.Fatal(err)
				}
				return os.ErrPermission
			}
			return os.WriteFile(path, data, mode)
		}
		_, err := f.apply(manager, true, client.Claude, client.Codex)
		if err == nil || !strings.Contains(err.Error(), "refuse to overwrite concurrently changed hook config during rollback") {
			t.Fatalf("Apply error = %v, want the rollback refusal", err)
		}
		info, err := os.Stat(f.claude)
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("mode = %v, %v, want the concurrent 0600 kept", info, err)
		}
	})
}

// S2-3: a policy that does not fit the pair is what the runner replaces
// with the handler's fallback, so audit reports that fallback, not the
// declared fields, and says why.
func TestProjectionAuditShowsTheRunnerFallbackForAnUnfitPolicy(t *testing.T) {
	f := newProjectionFixture(t)
	f.mustApply(true, client.Codex)
	writeFile(t, PolicyPath(f.resources), "overrides:\n  guard/notify: {enabled: false, timeout: 4s}\n")

	report := f.audit(client.Codex)

	item := find(t, report, byCommand(runner(t, testProgram, client.Codex, "notify")), "notify row")
	bundle, err := LoadBundle(f.resources, "guard")
	if err != nil {
		t.Fatal(err)
	}
	handler, _ := bundle.Handler("notify")
	pair := bundle.HandlerBindings("notify", client.UserHooksCodexJSON)[0].Pair()
	policy, policyErr := LoadPolicy(f.resources)
	verdict := Evaluate(policy, policyErr, Invocation{Bundle: "guard", Handler: handler, Pair: pair})
	want := map[string]string{
		"enabled":    map[bool]string{true: "true", false: "false"}[verdict.Run],
		"unattended": "run",
		"repos":      "any",
		"timeout":    verdict.Timeout.String(),
		"failMode":   string(verdict.FailMode),
		"fallback":   string(FallbackRun),
	}
	for key, value := range want {
		if item.Policy[key] != value {
			t.Fatalf("Policy = %v, want %v (Evaluate: %+v)", item.Policy, want, verdict)
		}
	}
	if !hasDriftDiagnostic(report, client.Codex, "invalid-policy", PolicyPath(f.resources), "guard/notify on codex-json SessionEnd: ") {
		t.Fatalf("diagnostics = %+v, want invalid-policy for guard/notify", report.Diagnostics)
	}

	// The runner indeed runs the handler with the fallback.
	dir := filepath.Join(BundlesRoot(f.resources), "guard")
	writeFile(t, filepath.Join(dir, "notify.sh"), "#!/bin/sh\necho ran\n")
	if err := os.Chmod(filepath.Join(dir, "notify.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return
	}
	outcome, err := Run(context.Background(), RunOptions{ResourcesRoot: f.resources, Clients: client.DefaultRegistry(), Client: client.Codex, Target: "guard/notify", Stdin: strings.NewReader(`{"hook_event_name":"SessionEnd"}`)})
	if err != nil || !bytes.Contains(outcome.Stdout, []byte("ran")) {
		t.Fatalf("Run = %+v, %v, want the handler to run under fallback run", outcome, err)
	}
}

// S2-4: Preview plans like Apply and reports the Codex index shifts a
// disable would cause without writing anything.
func TestProjectionPreviewReportsShiftsBeforeWriting(t *testing.T) {
	f := newProjectionFixture(t)
	f.mustApply(true, client.Codex)
	mutateHooks(t, f.codex, func(hooks map[string]any) {
		hooks["PreToolUse"] = append(groupsOf(hooks, "PreToolUse"), map[string]any{"hooks": []any{map[string]any{"type": "command", "command": "/bin/later"}}})
	})
	before := readBytes(t, f.codex)
	manager := f.manager()
	manager.writeFile = func(string, []byte, os.FileMode) error {
		t.Fatal("Preview wrote a file")
		return nil
	}

	result, err := f.preview(manager, false, client.Codex)

	if err != nil {
		t.Fatal(err)
	}
	want := []IndexShift{{Path: f.codex, Event: "PreToolUse", From: 3, To: 2}}
	if !result.Changed || len(result.Shifts) != 1 || result.Shifts[0] != want[0] {
		t.Fatalf("Preview = %+v, want changed with shifts %+v", result, want)
	}
	if !bytes.Equal(readBytes(t, f.codex), before) {
		t.Fatal("Preview changed hooks.json")
	}
}

func (f projectionFixture) preview(manager BundleManager, enabled bool, clients ...client.ID) (ApplyResult, error) {
	var operations []BundleOperation
	for _, id := range clients {
		operations = append(operations, BundleOperation{Bundle: "guard", Client: id, Enabled: enabled})
	}
	return manager.Preview(operations)
}
