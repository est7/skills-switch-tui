package hooks

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// The tests in this file pin codex-23's round 1 review findings S2-1..S2-4
// and round 2 finding S2-2 (parent-directory symlink pinning).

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

func swapSymlink(t *testing.T, linkPath, target string) {
	t.Helper()
	next := linkPath + ".retarget"
	_ = os.Remove(next)
	if err := os.Symlink(target, next); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(next, linkPath); err != nil {
		t.Fatal(err)
	}
}

// S2-2 (round 2): retargeting a symlinked parent config directory (or
// turning a missing parent directory into a symlink) between plan and
// write, or between write and rollback, refuses the stale plan even when
// the new destination holds byte- and mode-identical settings.
func TestProjectionRefusesAConcurrentParentDirSymlinkRetarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	t.Run("before write", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeDir := filepath.Dir(f.claude)
		dotfilesA := filepath.Join(f.home, "dotfiles-a")
		dotfilesB := filepath.Join(f.home, "dotfiles-b")
		settingsA := filepath.Join(dotfilesA, "settings.json")
		settingsB := filepath.Join(dotfilesB, "settings.json")
		writeFile(t, settingsA, claudeSettingsFixture)
		writeFile(t, settingsB, claudeSettingsFixture)
		for _, path := range []string{settingsA, settingsB} {
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.RemoveAll(claudeDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfilesA, claudeDir); err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		manager.beforeWrite = func(string) {
			swapSymlink(t, claudeDir, dotfilesB)
		}

		_, err := f.apply(manager, true, client.Claude)

		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
		}
		for _, path := range []string{settingsA, settingsB} {
			if got := string(readBytes(t, path)); got != claudeSettingsFixture {
				t.Fatalf("%s changed:\n%s", path, got)
			}
		}
	})

	t.Run("before rollback", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeDir := filepath.Dir(f.claude)
		dotfilesA := filepath.Join(f.home, "dotfiles-a")
		dotfilesB := filepath.Join(f.home, "dotfiles-b")
		settingsA := filepath.Join(dotfilesA, "settings.json")
		settingsB := filepath.Join(dotfilesB, "settings.json")
		writeFile(t, settingsA, claudeSettingsFixture)
		if err := os.Chmod(settingsA, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dotfilesB, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(claudeDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfilesA, claudeDir); err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		var writtenClaude []byte
		var writtenMode os.FileMode
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if path == f.codex {
				if err := os.WriteFile(settingsB, writtenClaude, writtenMode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(settingsB, writtenMode); err != nil {
					t.Fatal(err)
				}
				swapSymlink(t, claudeDir, dotfilesB)
				return os.ErrPermission
			}
			writtenClaude = append([]byte(nil), data...)
			writtenMode = mode
			if err := os.WriteFile(path, data, mode); err != nil {
				return err
			}
			return os.Chmod(path, mode)
		}

		_, err := f.apply(manager, true, client.Claude, client.Codex)

		if err == nil || !strings.Contains(err.Error(), "refuse to overwrite concurrently changed hook config during rollback") {
			t.Fatalf("Apply error = %v, want the rollback refusal", err)
		}
		if len(writtenClaude) == 0 {
			t.Fatal("Claude settings were not written before rollback")
		}
		if got := readBytes(t, settingsB); !bytes.Equal(got, writtenClaude) {
			t.Fatalf("rollback overwrote retargeted %s:\n%s", settingsB, got)
		}
		if got := readBytes(t, settingsA); !bytes.Equal(got, writtenClaude) {
			t.Fatalf("refused rollback modified %s:\n%s", settingsA, got)
		}
	})

	t.Run("before write missing file under symlinked parent", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeDir := filepath.Dir(f.claude)
		dotfilesA := filepath.Join(f.home, "dotfiles-a")
		dotfilesB := filepath.Join(f.home, "dotfiles-b")
		for _, dir := range []string{dotfilesA, dotfilesB} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.RemoveAll(claudeDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfilesA, claudeDir); err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		manager.beforeWrite = func(string) {
			swapSymlink(t, claudeDir, dotfilesB)
		}

		_, err := f.apply(manager, true, client.Claude)

		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
		}
		for _, path := range []string{filepath.Join(dotfilesA, "settings.json"), filepath.Join(dotfilesB, "settings.json")} {
			if _, statErr := os.Lstat(path); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("%s unexpectedly exists: %v", path, statErr)
			}
		}
	})

	t.Run("before write missing parent replaced by symlink", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeDir := filepath.Dir(f.claude)
		dotfilesB := filepath.Join(f.home, "dotfiles-b")
		if err := os.MkdirAll(dotfilesB, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(claudeDir); err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		manager.beforeWrite = func(string) {
			if err := os.Symlink(dotfilesB, claudeDir); err != nil {
				t.Fatal(err)
			}
		}

		_, err := f.apply(manager, true, client.Claude)

		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
		}
		if _, statErr := os.Lstat(filepath.Join(dotfilesB, "settings.json")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("dotfiles-b/settings.json unexpectedly exists: %v", statErr)
		}
	})
}

// S2-2 (round 2): creating or updating settings through symlinked parent
// directories (including a symlinked HOME and a relative file symlink
// inside a symlinked config directory) pins the canonical destination and
// preserves symlinks on commit and rollback.
func TestProjectionCreatesAndWritesThroughSymlinkedParents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	t.Run("missing file under symlinked config dir", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeDir := filepath.Dir(f.claude)
		dotfilesA := filepath.Join(f.home, "dotfiles-a")
		if err := os.MkdirAll(dotfilesA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(claudeDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfilesA, claudeDir); err != nil {
			t.Fatal(err)
		}

		// Commit creates dotfiles-a/settings.json cleanly and keeps the symlink.
		f.mustApply(true, client.Claude)
		settingsA := filepath.Join(dotfilesA, "settings.json")
		info, err := os.Stat(settingsA)
		if err != nil || info.Mode().Perm() != newHooksFileMode {
			t.Fatalf("created settings mode = %v, %v, want %v", info, err, os.FileMode(newHooksFileMode))
		}
		if linkInfo, err := os.Lstat(claudeDir); err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("config dir symlink was replaced: %v %v", linkInfo, err)
		}

		// Rollback removes a newly created file under the symlinked dir without removing the symlink or dir.
		if err := os.Remove(settingsA); err != nil {
			t.Fatal(err)
		}
		manager := f.manager()
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if path == f.codex {
				return errors.New("injected write failure")
			}
			return os.WriteFile(path, data, mode)
		}
		if _, err := f.apply(manager, true, client.Claude, client.Codex); err == nil {
			t.Fatal("expected injected write failure")
		}
		if _, err := os.Lstat(settingsA); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created settingsA survived rollback: %v", err)
		}
		if linkInfo, err := os.Lstat(claudeDir); err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("config dir symlink was removed on rollback: %v %v", linkInfo, err)
		}
	})

	t.Run("missing config dir under symlinked HOME", func(t *testing.T) {
		f := newProjectionFixture(t)
		realHome := filepath.Join(filepath.Dir(f.home), "real-home")
		otherHome := filepath.Join(filepath.Dir(f.home), "other-home")
		linkedHome := filepath.Join(filepath.Dir(f.home), "linked-home")
		for _, dir := range []string{realHome, otherHome} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(realHome, linkedHome); err != nil {
			t.Fatal(err)
		}

		// Retargeting linked HOME before write refuses to create settings in either home.
		manager, err := NewBundleManager(linkedHome, f.resources, client.DefaultRegistry(), testProgram)
		if err != nil {
			t.Fatal(err)
		}
		manager.beforeWrite = func(string) {
			swapSymlink(t, linkedHome, otherHome)
		}
		if _, err := f.apply(manager, true, client.Claude); err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want a concurrent-change failure", err)
		}
		for _, home := range []string{realHome, otherHome} {
			if _, statErr := os.Lstat(filepath.Join(home, ".claude", "settings.json")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("settings unexpectedly created under %s: %v", home, statErr)
			}
		}

		// Pointing back to realHome succeeds and creates realHome/.claude/settings.json privately.
		swapSymlink(t, linkedHome, realHome)
		cleanManager, err := NewBundleManager(linkedHome, f.resources, client.DefaultRegistry(), testProgram)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := f.apply(cleanManager, true, client.Claude); err != nil {
			t.Fatalf("Apply under symlinked HOME error = %v", err)
		}
		info, err := os.Stat(filepath.Join(realHome, ".claude", "settings.json"))
		if err != nil || info.Mode().Perm() != newHooksFileMode {
			t.Fatalf("created settings mode = %v, %v, want %v", info, err, os.FileMode(newHooksFileMode))
		}
	})

	t.Run("relative file symlink inside symlinked config dir", func(t *testing.T) {
		f := newProjectionFixture(t)
		claudeDir := filepath.Dir(f.claude)
		repo := filepath.Join(f.home, "repo")
		dotfilesA := filepath.Join(repo, "dotfiles-a")
		shared := filepath.Join(repo, "shared")
		realSettings := filepath.Join(shared, "settings.json")
		writeFile(t, realSettings, claudeSettingsFixture)
		if err := os.MkdirAll(dotfilesA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("..", "shared", "settings.json"), filepath.Join(dotfilesA, "settings.json")); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(claudeDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dotfilesA, claudeDir); err != nil {
			t.Fatal(err)
		}

		f.mustApply(true, client.Claude)

		if !strings.Contains(string(readBytes(t, realSettings)), "guard/pre-bash") {
			t.Fatalf("relative symlink target %s did not receive projection", realSettings)
		}
		if _, err := os.Lstat(filepath.Join(f.home, "shared", "settings.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("relative symlink resolved lexically through parent link: %v", err)
		}
	})
}
