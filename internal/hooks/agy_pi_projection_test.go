package hooks

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

type fourClientFixture struct {
	t         *testing.T
	root      string
	home      string
	resources string
	claude    string
	codex     string
	agyRoot   string
	piRoot    string
}

const agyPluginManifestFixture = `{
  "name": "skills-switch-guard",
  "version": "1.2.3",
  "description": "Managed guard hooks"
}
`

const agyHooksFixture = `{
  "guard-main": {
    "enabled": true,
    "PreToolUse": [
      {
        "matcher": "run_command",
        "hooks": [
          {"type": "command", "command": "./guard.sh --strict", "timeout": 20}
        ]
      }
    ],
    "Stop": [
      {"type": "command", "command": "./notify.sh"}
    ]
  },
  "guard-audit": {
    "enabled": false,
    "PostToolUse": [
      {
        "matcher": "*",
        "hooks": [
          {"command": "./notify.sh", "timeout": 10}
        ]
      }
    ]
  }
}
`

const piExtensionFixture = "export default function guardExtension() {\n  return { name: 'guard' }\n}\n"

func newFourClientFixture(t *testing.T) fourClientFixture {
	t.Helper()
	root := tempResources(t)
	f := fourClientFixture{
		t:         t,
		root:      root,
		home:      filepath.Join(root, "home"),
		resources: filepath.Join(root, "resources"),
	}
	f.claude = filepath.Join(f.home, ".claude", "settings.json")
	f.codex = filepath.Join(f.home, ".codex", "hooks.json")
	f.agyRoot = filepath.Join(f.home, ".gemini", "config", "plugins")
	f.piRoot = filepath.Join(f.home, ".pi", "agent", "extensions")

	writeFile(t, f.claude, claudeSettingsFixture)
	writeFile(t, f.codex, codexHooksFixture)
	writeFile(t, filepath.Join(f.agyRoot, "me-guard", "plugin.json"), `{"name": "me-guard", "version": "1.0.0"}`)
	writeFile(t, filepath.Join(f.agyRoot, "me-guard", "hooks.json"), `{"me-guard": {"Stop": [{"command": "me stop"}]}}`)
	writeFile(t, filepath.Join(f.piRoot, "existing.ts"), "export default () => {}\n")

	dir := filepath.Join(BundlesRoot(f.resources), "guard")
	writeFile(t, filepath.Join(dir, BundleFile), `id: guard
description: all-four-client test bundle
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
  agy-plugin-dir: agy
  pi-extension: pi/index.ts
`)
	writeFile(t, filepath.Join(dir, "claude.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict", "statusMessage": "Guarding"}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "./notify.sh", "async": true}]}]
}}`)
	writeFile(t, filepath.Join(dir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict", "statusMessage": "Guarding"}]}],
  "SessionEnd": [{"hooks": [{"type": "command", "command": "./notify.sh"}]}]
}}`)
	writeFile(t, filepath.Join(dir, "agy", "plugin.json"), agyPluginManifestFixture)
	writeFile(t, filepath.Join(dir, "agy", "hooks.json"), agyHooksFixture)
	writeFile(t, filepath.Join(dir, "pi", "index.ts"), piExtensionFixture)
	return f
}

func (f fourClientFixture) manager() BundleManager {
	f.t.Helper()
	manager, err := NewBundleManager(f.home, f.resources, client.DefaultRegistry(), testProgram)
	if err != nil {
		f.t.Fatal(err)
	}
	return manager
}

func (f fourClientFixture) apply(manager BundleManager, bundleID string, enabled bool, clients ...client.ID) (ApplyResult, error) {
	ops := make([]BundleOperation, 0, len(clients))
	for _, id := range clients {
		ops = append(ops, BundleOperation{Bundle: bundleID, Client: id, Enabled: enabled})
	}
	return manager.Apply(ops)
}

func (f fourClientFixture) mustApply(bundleID string, enabled bool, clients ...client.ID) ApplyResult {
	f.t.Helper()
	result, err := f.apply(f.manager(), bundleID, enabled, clients...)
	if err != nil {
		f.t.Fatalf("Apply(bundle=%s enabled=%t) error = %v", bundleID, enabled, err)
	}
	return result
}

func (f fourClientFixture) agyPluginDir(bundleID string) string {
	return filepath.Join(f.agyRoot, managedPrefix+bundleID)
}

func (f fourClientFixture) piExtensionLink(bundleID string) string {
	return filepath.Join(f.piRoot, managedPrefix+bundleID+".ts")
}

// treeDigest hashes every file, directory, symlink, and mode under root so
// tests can prove rollback leaves the entire fixture HOME byte-identical.
func treeDigest(t *testing.T, root string) string {
	t.Helper()
	var lines []string
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := os.Lstat(path)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		line := fmt.Sprintf("%s %s", filepath.ToSlash(rel), info.Mode())
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(path)
			if err != nil {
				return err
			}
			line += " -> " + target
		case info.Mode().IsRegular():
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			sum := sha256.Sum256(data)
			line += " " + hex.EncodeToString(sum[:])
		}
		lines = append(lines, line)
		return nil
	})
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// TestProjectionAllFourClientsEnableIdempotentDisable proves spec §3.2 and §4
// item 6 across all four clients: pure insertion into Claude and Codex with
// existing Codex group indices unchanged, generated agy plugin dir with
// rewritten commands and marker, Pi symlink, idempotent repeat enable
// (changed:false), and clean disable preserving unrelated sibling entries.
func TestProjectionAllFourClientsEnableIdempotentDisable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newFourClientFixture(t)
	allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}

	claudeBefore := readBytes(t, f.claude)
	codexBefore := readBytes(t, f.codex)
	codexHashesBefore := codexHashes(t, f.codex)

	result := f.mustApply("guard", true, allClients...)
	if !result.Changed || len(result.Operations) != 4 {
		t.Fatalf("Apply(enable) = %+v, want 4 changed operations", result)
	}
	for _, op := range result.Operations {
		if !op.Changed || !op.Enabled {
			t.Fatalf("operation %+v not changed+enabled", op)
		}
	}

	// Claude and Codex: pure insertion and existing Codex group indices unchanged.
	assertPureInsertion(t, f.claude, claudeBefore, readBytes(t, f.claude))
	assertPureInsertion(t, f.codex, codexBefore, readBytes(t, f.codex))
	codexHashesAfter := codexHashes(t, f.codex)
	for key, wantHash := range codexHashesBefore {
		if codexHashesAfter[key] != wantHash {
			t.Fatalf("Codex hash %s changed from %s to %s", key, wantHash, codexHashesAfter[key])
		}
	}

	// Antigravity: real generated directory with exact 3 files, preserved order & fields, and marker.
	agyDir := f.agyPluginDir("guard")
	info, err := os.Lstat(agyDir)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		t.Fatalf("agy plugin dir = %v %v, want real directory", info, err)
	}
	entries, err := os.ReadDir(agyDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		names = append(names, entry.Name())
	}
	if want := []string{managedMarkerFile, agyPluginHooksFile, agyPluginManifestFile}; !reflect.DeepEqual(names, want) {
		t.Fatalf("agy plugin files = %v, want %v", names, want)
	}
	if got := string(readBytes(t, filepath.Join(agyDir, "plugin.json"))); got != agyPluginManifestFixture {
		t.Fatalf("generated plugin.json differs:\n%s", got)
	}
	hooksText := string(readBytes(t, filepath.Join(agyDir, "hooks.json")))
	if !json.Valid([]byte(hooksText)) {
		t.Fatalf("generated hooks.json is invalid JSON:\n%s", hooksText)
	}
	wantPre := runner(t, testProgram, client.Agy, "pre-bash")
	wantNotify := runner(t, testProgram, client.Agy, "notify")
	for _, wantSubstr := range []string{wantPre, wantNotify, `"enabled": true`, `"enabled": false`, `"matcher": "run_command"`, `"timeout": 20`, `"timeout": 10`} {
		if !strings.Contains(hooksText, wantSubstr) {
			t.Fatalf("generated hooks.json missing %q:\n%s", wantSubstr, hooksText)
		}
	}
	// Preserve named hook and event order: guard-main before guard-audit, PreToolUse before Stop.
	if strings.Index(hooksText, `"guard-main"`) >= strings.Index(hooksText, `"guard-audit"`) ||
		strings.Index(hooksText, `"PreToolUse"`) >= strings.Index(hooksText, `"Stop"`) {
		t.Fatalf("generated hooks.json did not preserve order:\n%s", hooksText)
	}
	var marker managedPluginMarker
	if err := json.Unmarshal(readBytes(t, filepath.Join(agyDir, managedMarkerFile)), &marker); err != nil {
		t.Fatal(err)
	}
	wantSource := canonical(filepath.Join(BundlesRoot(f.resources), "guard", "agy"))
	if marker.Version != 1 || marker.SourcePath != wantSource || !strings.HasPrefix(marker.ContentHash, "sha256:") {
		t.Fatalf("marker = %+v, want version=1 sourcePath=%s sha256:...", marker, wantSource)
	}
	// Unrelated agy plugin survives.
	if _, err := os.Stat(filepath.Join(f.agyRoot, "me-guard", "plugin.json")); err != nil {
		t.Fatalf("unrelated agy plugin vanished: %v", err)
	}

	// Pi: symlink resolving to canonical SSOT entry, unrelated extension untouched.
	piLink := f.piExtensionLink("guard")
	piInfo, err := os.Lstat(piLink)
	if err != nil || piInfo.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("pi link = %v %v, want symlink", piInfo, err)
	}
	resolvedPi, err := filepath.EvalSymlinks(piLink)
	if err != nil {
		t.Fatal(err)
	}
	wantPi := canonical(filepath.Join(BundlesRoot(f.resources), "guard", "pi", "index.ts"))
	if resolvedPi != wantPi {
		t.Fatalf("pi symlink resolves to %s, want %s", resolvedPi, wantPi)
	}
	if _, err := os.Stat(filepath.Join(f.piRoot, "existing.ts")); err != nil {
		t.Fatalf("unrelated pi extension vanished: %v", err)
	}

	// State and InspectStates (both with program and read-only program="").
	for _, prog := range []string{testProgram, ""} {
		bundles, err := LoadBundles(f.resources)
		if err != nil {
			t.Fatal(err)
		}
		states, err := InspectStates(f.home, f.resources, client.DefaultRegistry(), prog, bundles, allClients)
		if err != nil {
			t.Fatalf("InspectStates(program=%q) error = %v", prog, err)
		}
		for _, id := range allClients {
			if states["guard"][id] != BundleEnabled {
				t.Fatalf("InspectStates(program=%q)[guard][%s] = %q, want enabled", prog, id, states["guard"][id])
			}
		}
	}

	// Repeat enable is a strict no-op (changed:false, zero writes).
	homeBeforeRepeat := treeDigest(t, f.home)
	noopManager := f.manager()
	noopManager.writeFile = func(path string, _ []byte, _ os.FileMode) error {
		t.Fatalf("repeat enable unexpectedly wrote %s", path)
		return nil
	}
	noopManager.beforeCommit = func(key string) error {
		t.Fatalf("repeat enable unexpectedly committed %s", key)
		return nil
	}
	repeat, err := f.apply(noopManager, "guard", true, allClients...)
	if err != nil {
		t.Fatalf("repeat Apply error = %v", err)
	}
	if repeat.Changed {
		t.Fatalf("repeat Apply changed = true, want false: %+v", repeat)
	}
	for _, op := range repeat.Operations {
		if op.Changed {
			t.Fatalf("repeat op changed = true: %+v", op)
		}
	}
	if after := treeDigest(t, f.home); after != homeBeforeRepeat {
		t.Fatalf("repeat enable altered HOME:\nbefore:\n%s\nafter:\n%s", homeBeforeRepeat, after)
	}

	// Disable across all four clients removes agy dir and pi link cleanly.
	disabled := f.mustApply("guard", false, allClients...)
	if !disabled.Changed {
		t.Fatalf("disable changed = false, want true")
	}
	if _, err := os.Lstat(agyDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("agy plugin dir still exists after disable: %v", err)
	}
	if _, err := os.Lstat(piLink); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pi link still exists after disable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.agyRoot, "me-guard", "plugin.json")); err != nil {
		t.Fatalf("unrelated agy plugin vanished on disable: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.piRoot, "existing.ts")); err != nil {
		t.Fatalf("unrelated pi extension vanished on disable: %v", err)
	}
	for _, id := range allClients {
		if state, err := f.manager().State("guard", id); err != nil || state != BundleDisabled {
			t.Fatalf("State(%s) after disable = %q, %v, want disabled", id, state, err)
		}
	}
	// Repeat disable is also changed:false.
	repeatDisable := f.mustApply("guard", false, allClients...)
	if repeatDisable.Changed {
		t.Fatalf("repeat disable changed = true, want false")
	}
}

// TestProjectionFourClientFailureOnLastTargetRollsBackAllTargets proves spec
// §4 item 9 across all four adapters: injecting a failure on the 4th target of
// an enable or disable leaves every target byte-identical to its preimage,
// including directory listings and absent created parent dirs.
func TestProjectionFourClientFailureOnLastTargetRollsBackAllTargets(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}

	t.Run("enable with existing targets fails on 4th target (pi)", func(t *testing.T) {
		f := newFourClientFixture(t)
		before := treeDigest(t, f.home)
		manager := f.manager()
		var order []string
		manager.beforeCommit = func(key string) error {
			order = append(order, key)
			if key == canonical(f.piRoot) {
				return errors.New("injected failure on 4th target")
			}
			return nil
		}
		_, err := f.apply(manager, "guard", true, allClients...)
		if err == nil || !strings.Contains(err.Error(), "injected failure on 4th target") {
			t.Fatalf("Apply error = %v, want injected failure", err)
		}
		if len(order) != 4 || order[3] != canonical(f.piRoot) {
			t.Fatalf("commit order = %v, want 4 targets ending at %s", order, canonical(f.piRoot))
		}
		if after := treeDigest(t, f.home); after != before {
			t.Fatalf("HOME not byte-identical after rollback:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	t.Run("enable with absent client dirs removes created parent dirs on 4th failure", func(t *testing.T) {
		f := newFourClientFixture(t)
		for _, dir := range []string{
			filepath.Join(f.home, ".claude"),
			filepath.Join(f.home, ".codex"),
			filepath.Join(f.home, ".gemini"),
			filepath.Join(f.home, ".pi"),
		} {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
		}
		before := treeDigest(t, f.home)
		manager := f.manager()
		manager.beforeCommit = func(key string) error {
			if key == canonical(f.piRoot) {
				return errors.New("injected failure on pi")
			}
			return nil
		}
		_, err := f.apply(manager, "guard", true, allClients...)
		if err == nil || !strings.Contains(err.Error(), "injected failure on pi") {
			t.Fatalf("Apply error = %v, want injected failure", err)
		}
		if after := treeDigest(t, f.home); after != before {
			t.Fatalf("created dirs survived rollback:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	t.Run("disable across 4 clients restores all targets on 4th failure", func(t *testing.T) {
		f := newFourClientFixture(t)
		f.mustApply("guard", true, allClients...)
		before := treeDigest(t, f.home)
		manager := f.manager()
		manager.beforeCommit = func(key string) error {
			if key == canonical(f.piRoot) {
				return errors.New("injected disable failure on 4th target")
			}
			return nil
		}
		_, err := f.apply(manager, "guard", false, allClients...)
		if err == nil || !strings.Contains(err.Error(), "injected disable failure on 4th target") {
			t.Fatalf("Apply error = %v, want injected failure", err)
		}
		if after := treeDigest(t, f.home); after != before {
			t.Fatalf("HOME not byte-identical after disable rollback:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	t.Run("pi rolls back cleanly when a later custom target fails", func(t *testing.T) {
		f := newFourClientFixture(t)
		if err := os.RemoveAll(filepath.Join(f.home, ".pi")); err != nil {
			t.Fatal(err)
		}
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"z-codex": {UserHooksTarget: ".z-codex/hooks.json", UserHooksAdapter: client.UserHooksCodexJSON},
		})
		if err != nil {
			t.Fatal(err)
		}
		before := treeDigest(t, f.home)
		manager, err := NewBundleManager(f.home, f.resources, registry, testProgram)
		if err != nil {
			t.Fatal(err)
		}
		zTarget := canonical(filepath.Join(f.home, ".z-codex", "hooks.json"))
		manager.beforeCommit = func(key string) error {
			if key == zTarget {
				return errors.New("injected failure after pi")
			}
			return nil
		}
		_, err = f.apply(manager, "guard", true, client.Agy, client.Claude, client.Pi, client.ID("z-codex"))
		if err == nil || !strings.Contains(err.Error(), "injected failure after pi") {
			t.Fatalf("Apply error = %v, want injected failure", err)
		}
		if after := treeDigest(t, f.home); after != before {
			t.Fatalf("HOME (including absent .pi) not restored after rollback:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})

	t.Run("agy staging write failure leaves no temp dir behind", func(t *testing.T) {
		f := newFourClientFixture(t)
		before := treeDigest(t, f.home)
		manager := f.manager()
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if filepath.Base(path) == agyPluginHooksFile {
				return errors.New("injected agy hooks write failure")
			}
			return os.WriteFile(path, data, mode)
		}
		_, err := f.apply(manager, "guard", true, allClients...)
		if err == nil || !strings.Contains(err.Error(), "injected agy hooks write failure") {
			t.Fatalf("Apply error = %v, want agy write failure", err)
		}
		if after := treeDigest(t, f.home); after != before {
			t.Fatalf("agy staging leak or unclean rollback:\nbefore:\n%s\nafter:\n%s", before, after)
		}
	})
}

func TestProjectionAgyConflictAndConcurrentSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	conflictCases := []struct {
		name   string
		setup  func(t *testing.T, f fourClientFixture)
		reason string
	}{
		{
			name: "symlink instead of real dir",
			setup: func(t *testing.T, f fourClientFixture) {
				elsewhere := filepath.Join(f.home, "other-plugin")
				writeFile(t, filepath.Join(elsewhere, "plugin.json"), agyPluginManifestFixture)
				if err := os.Symlink(elsewhere, f.agyPluginDir("guard")); err != nil {
					t.Fatal(err)
				}
			},
			reason: "exists as a symlink",
		},
		{
			name: "regular file at slot",
			setup: func(t *testing.T, f fourClientFixture) {
				writeFile(t, f.agyPluginDir("guard"), "not a dir\n")
			},
			reason: "exists and is not a directory",
		},
		{
			name: "directory without managed marker",
			setup: func(t *testing.T, f fourClientFixture) {
				dir := f.agyPluginDir("guard")
				writeFile(t, filepath.Join(dir, "plugin.json"), agyPluginManifestFixture)
				writeFile(t, filepath.Join(dir, "hooks.json"), agyHooksFixture)
			},
			reason: "missing .skills-switch-managed.json marker",
		},
		{
			name: "altered plugin.json",
			setup: func(t *testing.T, f fourClientFixture) {
				f.mustApply("guard", true, client.Agy)
				writeFile(t, filepath.Join(f.agyPluginDir("guard"), "plugin.json"), `{"name": "tampered"}`)
			},
			reason: "do not match marker contentHash",
		},
		{
			name: "altered hooks.json",
			setup: func(t *testing.T, f fourClientFixture) {
				f.mustApply("guard", true, client.Agy)
				writeFile(t, filepath.Join(f.agyPluginDir("guard"), "hooks.json"), `{"guard-main": {"Stop": [{"command": "tampered"}]}}`)
			},
			reason: "do not match marker contentHash",
		},
		{
			name: "altered marker",
			setup: func(t *testing.T, f fourClientFixture) {
				f.mustApply("guard", true, client.Agy)
				writeFile(t, filepath.Join(f.agyPluginDir("guard"), managedMarkerFile), `{"version": 1, "sourcePath": "/wrong", "contentHash": "sha256:00"}`)
			},
			reason: "marker sourcePath",
		},
		{
			name: "extra file inside plugin dir",
			setup: func(t *testing.T, f fourClientFixture) {
				f.mustApply("guard", true, client.Agy)
				writeFile(t, filepath.Join(f.agyPluginDir("guard"), "extra.txt"), "stray\n")
			},
			reason: `contains unexpected entry "extra.txt"`,
		},
	}

	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFourClientFixture(t)
			tc.setup(t, f)
			before := treeDigest(t, f.home)
			if state, err := f.manager().State("guard", client.Agy); err != nil || state != BundleConflict {
				t.Fatalf("State = %q, %v, want conflict", state, err)
			}
			for _, enabled := range []bool{true, false} {
				_, err := f.apply(f.manager(), "guard", enabled, client.Agy)
				var conflict *ConflictError
				if !errors.As(err, &conflict) || !strings.Contains(err.Error(), tc.reason) {
					t.Fatalf("Apply(enabled=%t) error = %v, want ConflictError containing %q", enabled, err, tc.reason)
				}
				if after := treeDigest(t, f.home); after != before {
					t.Fatalf("Apply(enabled=%t) mutated conflicting agy dir", enabled)
				}
			}
		})
	}

	t.Run("runner binary path drift", func(t *testing.T) {
		f := newFourClientFixture(t)
		f.mustApply("guard", true, client.Agy)
		moved, err := NewBundleManager(f.home, f.resources, client.DefaultRegistry(), "/usr/local/bin/skills-switch")
		if err != nil {
			t.Fatal(err)
		}
		if state, err := moved.State("guard", client.Agy); err != nil || state != BundleConflict {
			t.Fatalf("State with moved binary = %q, %v, want conflict", state, err)
		}
		_, err = f.apply(moved, "guard", true, client.Agy)
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "runner program "+testProgram+" is not /usr/local/bin/skills-switch") {
			t.Fatalf("Apply error = %v, want runner drift conflict", err)
		}
	})

	t.Run("parent symlink retarget before commit", func(t *testing.T) {
		f := newFourClientFixture(t)
		dirA := filepath.Join(f.home, "plugins-a")
		dirB := filepath.Join(f.home, "plugins-b")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dirB, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(f.agyRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirA, f.agyRoot); err != nil {
			t.Fatal(err)
		}
		manager := f.manager()
		manager.beforeWrite = func(string) {
			swapSymlink(t, f.agyRoot, dirB)
		}
		_, err := f.apply(manager, "guard", true, client.Agy)
		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want concurrent change error", err)
		}
		for _, dir := range []string{dirA, dirB} {
			if _, statErr := os.Lstat(filepath.Join(dir, "skills-switch-guard")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("plugin unexpectedly written to %s", dir)
			}
		}
	})

	t.Run("rollback refuses to clobber concurrent agy edit", func(t *testing.T) {
		f := newFourClientFixture(t)
		manager := f.manager()
		manager.beforeCommit = func(key string) error {
			if key == canonical(f.codex) {
				writeFile(t, filepath.Join(f.agyPluginDir("guard"), "extra.txt"), "user-added\n")
				return errors.New("late codex failure")
			}
			return nil
		}
		_, err := f.apply(manager, "guard", true, client.Agy, client.Codex)
		if err == nil || !strings.Contains(err.Error(), "refuse to overwrite concurrently changed hook plugin during rollback") {
			t.Fatalf("Apply error = %v, want rollback refusal", err)
		}
		if got := string(readBytes(t, filepath.Join(f.agyPluginDir("guard"), "extra.txt"))); got != "user-added\n" {
			t.Fatalf("concurrent file was lost: %q", got)
		}
	})
}

func TestProjectionPiConflictAndConcurrentSafety(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	conflictCases := []struct {
		name   string
		setup  func(t *testing.T, f fourClientFixture)
		reason string
	}{
		{
			name: "regular file",
			setup: func(t *testing.T, f fourClientFixture) {
				writeFile(t, f.piExtensionLink("guard"), "export default () => {}\n")
			},
			reason: "exists as a regular file",
		},
		{
			name: "directory",
			setup: func(t *testing.T, f fourClientFixture) {
				if err := os.MkdirAll(f.piExtensionLink("guard"), 0o755); err != nil {
					t.Fatal(err)
				}
			},
			reason: "exists as a directory",
		},
		{
			name: "broken symlink",
			setup: func(t *testing.T, f fourClientFixture) {
				if err := os.Symlink(filepath.Join(f.home, "missing.ts"), f.piExtensionLink("guard")); err != nil {
					t.Fatal(err)
				}
			},
			reason: "broken symlink",
		},
		{
			name: "symlink to another file",
			setup: func(t *testing.T, f fourClientFixture) {
				other := filepath.Join(f.home, "other.ts")
				writeFile(t, other, "export default () => {}\n")
				if err := os.Symlink(other, f.piExtensionLink("guard")); err != nil {
					t.Fatal(err)
				}
			},
			reason: "symlink points to",
		},
	}

	for _, tc := range conflictCases {
		t.Run(tc.name, func(t *testing.T) {
			f := newFourClientFixture(t)
			tc.setup(t, f)
			before := treeDigest(t, f.home)
			if state, err := f.manager().State("guard", client.Pi); err != nil || state != BundleConflict {
				t.Fatalf("State = %q, %v, want conflict", state, err)
			}
			for _, enabled := range []bool{true, false} {
				_, err := f.apply(f.manager(), "guard", enabled, client.Pi)
				var conflict *ConflictError
				if !errors.As(err, &conflict) || !strings.Contains(err.Error(), tc.reason) {
					t.Fatalf("Apply(enabled=%t) error = %v, want ConflictError containing %q", enabled, err, tc.reason)
				}
				if after := treeDigest(t, f.home); after != before {
					t.Fatalf("Apply(enabled=%t) mutated conflicting pi slot", enabled)
				}
			}
		})
	}

	t.Run("parent symlink retarget before commit", func(t *testing.T) {
		f := newFourClientFixture(t)
		dirA := filepath.Join(f.home, "ext-a")
		dirB := filepath.Join(f.home, "ext-b")
		if err := os.MkdirAll(dirA, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(dirB, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.RemoveAll(f.piRoot); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(dirA, f.piRoot); err != nil {
			t.Fatal(err)
		}
		manager := f.manager()
		manager.beforeWrite = func(string) {
			swapSymlink(t, f.piRoot, dirB)
		}
		_, err := f.apply(manager, "guard", true, client.Pi)
		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("Apply error = %v, want concurrent change error", err)
		}
		for _, dir := range []string{dirA, dirB} {
			if _, statErr := os.Lstat(filepath.Join(dir, "skills-switch-guard.ts")); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("extension link unexpectedly written to %s", dir)
			}
		}
	})
}

func TestProjectionIncompatibleBundleHandling(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newFourClientFixture(t)
	dir := filepath.Join(BundlesRoot(f.resources), "claude-pi-only")
	writeFile(t, filepath.Join(dir, BundleFile), `id: claude-pi-only
description: subset bundle
handlers:
  - id: check
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
  pi-extension: pi/index.ts
`)
	writeFile(t, filepath.Join(dir, "claude.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "./check.sh"}]}]}}`)
	writeFile(t, filepath.Join(dir, "pi", "index.ts"), piExtensionFixture)

	manager := f.manager()
	for id, want := range map[client.ID]BundleState{
		client.Claude: BundleDisabled,
		client.Pi:     BundleDisabled,
		client.Codex:  BundleIncompatible,
		client.Agy:    BundleIncompatible,
	} {
		got, err := manager.State("claude-pi-only", id)
		if err != nil || got != want {
			t.Fatalf("State(%s) = %q, %v, want %q", id, got, err, want)
		}
	}
	for _, id := range []client.ID{client.Codex, client.Agy} {
		for _, enabled := range []bool{true, false} {
			if _, err := f.apply(manager, "claude-pi-only", enabled, id); err == nil || !strings.Contains(err.Error(), "is incompatible with client") {
				t.Fatalf("Apply(enabled=%t, %s) error = %v, want incompatibility error", enabled, id, err)
			}
		}
	}
}

func TestProjectionAuditParityAgyAndPi(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newFourClientFixture(t)
	writeFile(t, PolicyPath(f.resources), `overrides:
  guard/pre-bash:
    timeout: 15s
    failMode: closed
  guard/notify:
    unattended: skip
`)
	f.mustApply("guard", true, client.Agy, client.Pi)

	report, err := Audit(Options{
		UserHome:      f.home,
		ResourcesRoot: f.resources,
		Clients:       client.DefaultRegistry(),
		Only:          []client.ID{client.Agy, client.Pi},
		RunnerProgram: testProgram,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range report.Diagnostics {
		if d.Code == "drift" || d.Code == "invalid-policy" {
			t.Fatalf("exact projection reported unexpected diagnostic: %+v", d)
		}
	}

	agyPre := find(t, report, byCommand(runner(t, testProgram, client.Agy, "pre-bash")), "agy pre-bash item")
	if agyPre.Owner != OwnerManaged || agyPre.Policy["timeout"] != "15s" || agyPre.Policy["failMode"] != "closed" || agyPre.Policy["enabled"] != "true" {
		t.Fatalf("agy pre-bash item = %+v", agyPre)
	}
	agyStop := find(t, report, func(item Item) bool {
		return item.Client == client.Agy && item.Event == "Stop" && item.Source.Plugin == "skills-switch-guard"
	}, "agy stop item")
	if agyStop.Owner != OwnerManaged || agyStop.Policy["unattended"] != "skip" {
		t.Fatalf("agy stop item = %+v", agyStop)
	}

	piItem := find(t, report, byPath(f.piExtensionLink("guard")), "pi managed extension")
	wantPiPolicy := map[string]string{
		"enabled":    "n/a",
		"unattended": "n/a",
		"repos":      "n/a",
		"timeout":    "n/a",
		"failMode":   "n/a",
	}
	if piItem.Owner != OwnerManaged || !reflect.DeepEqual(piItem.Policy, wantPiPolicy) {
		t.Fatalf("pi managed item = %+v, want owner=managed policy=%v", piItem, wantPiPolicy)
	}

	// Runner binary drift on agy reports drift diagnostic.
	movedReport, err := Audit(Options{
		UserHome:      f.home,
		ResourcesRoot: f.resources,
		Clients:       client.DefaultRegistry(),
		Only:          []client.ID{client.Agy},
		RunnerProgram: "/usr/local/bin/skills-switch",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasDriftDiagnostic(movedReport, client.Agy, "drift", f.agyPluginDir("guard"), "runner program "+testProgram+" is not /usr/local/bin/skills-switch") {
		t.Fatalf("moved binary agy diagnostics = %+v, want runner drift", movedReport.Diagnostics)
	}

	// Unfit policy on agy PreToolUse reports invalid-policy and applies fallback.
	writeFile(t, PolicyPath(f.resources), "overrides:\n  guard/pre-bash: {failMode: open}\n")
	unfitReport, err := Audit(Options{
		UserHome:      f.home,
		ResourcesRoot: f.resources,
		Clients:       client.DefaultRegistry(),
		Only:          []client.ID{client.Agy},
		RunnerProgram: testProgram,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !hasDriftDiagnostic(unfitReport, client.Agy, "invalid-policy", PolicyPath(f.resources), "guard/pre-bash on agy-plugin-dir PreToolUse") {
		t.Fatalf("unfit policy diagnostics = %+v, want invalid-policy", unfitReport.Diagnostics)
	}
	agyPreFallback := find(t, unfitReport, byCommand(runner(t, testProgram, client.Agy, "pre-bash")), "agy pre-bash fallback")
	if agyPreFallback.Policy["fallback"] != string(FallbackRun) || agyPreFallback.Policy["failMode"] != string(FailClosed) {
		t.Fatalf("agy fallback policy = %v, want fallback=run failMode=closed", agyPreFallback.Policy)
	}
}

// S3-3 regression: disabling an agy plugin directory must work atomically via
// whole-directory rename-to-backup even when the directory is 0555 (with 0444
// files), and rolling back a failed 4-client disable must restore the exact
// original inodes and permissions without leaving backup directories behind.
func TestProjectionAgyDisableAtomicBackupAndReadOnlyRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX directory permissions and symlinks are Unix-only here")
	}

	makeReadOnlyPlugin := func(t *testing.T, dir string) {
		t.Helper()
		t.Cleanup(func() {
			_ = os.Chmod(dir, 0o755)
			for _, name := range agyManagedFileOrder {
				_ = os.Chmod(filepath.Join(dir, name), 0o644)
			}
		})
		for _, name := range agyManagedFileOrder {
			if err := os.Chmod(filepath.Join(dir, name), 0o444); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
	}

	t.Run("disable removes 0555 managed agy plugin cleanly", func(t *testing.T) {
		f := newFourClientFixture(t)
		f.mustApply("guard", true, client.Agy)
		agyDir := f.agyPluginDir("guard")
		makeReadOnlyPlugin(t, agyDir)

		result := f.mustApply("guard", false, client.Agy)
		if !result.Changed {
			t.Fatal("disable changed = false, want true")
		}
		if _, err := os.Lstat(agyDir); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("0555 agy plugin dir still exists after disable: %v", err)
		}
		for _, dir := range []string{f.agyRoot, filepath.Dir(f.agyRoot)} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".skills-switch-") {
					t.Fatalf("leftover backup/staging entry in %s: %s", dir, entry.Name())
				}
			}
		}
	})

	t.Run("4-client disable rollback restores exact inodes and 0555 mode", func(t *testing.T) {
		f := newFourClientFixture(t)
		allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}
		f.mustApply("guard", true, allClients...)
		agyDir := f.agyPluginDir("guard")
		makeReadOnlyPlugin(t, agyDir)

		dirInfoBefore, err := os.Stat(agyDir)
		if err != nil {
			t.Fatal(err)
		}
		pluginInfoBefore, err := os.Stat(filepath.Join(agyDir, agyPluginManifestFile))
		if err != nil {
			t.Fatal(err)
		}
		hooksInfoBefore, err := os.Stat(filepath.Join(agyDir, agyPluginHooksFile))
		if err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		manager.beforeCommit = func(key string) error {
			if key == canonical(f.piRoot) {
				return errors.New("injected 4th-target disable failure")
			}
			return nil
		}
		_, err = f.apply(manager, "guard", false, allClients...)
		if err == nil || !strings.Contains(err.Error(), "injected 4th-target disable failure") {
			t.Fatalf("Apply(disable) error = %v, want injected failure", err)
		}

		dirInfoAfter, err := os.Stat(agyDir)
		if err != nil {
			t.Fatalf("agy dir missing after rollback: %v", err)
		}
		pluginInfoAfter, err := os.Stat(filepath.Join(agyDir, agyPluginManifestFile))
		if err != nil {
			t.Fatalf("plugin.json missing after rollback: %v", err)
		}
		hooksInfoAfter, err := os.Stat(filepath.Join(agyDir, agyPluginHooksFile))
		if err != nil {
			t.Fatalf("hooks.json missing after rollback: %v", err)
		}
		if !os.SameFile(dirInfoBefore, dirInfoAfter) || !os.SameFile(pluginInfoBefore, pluginInfoAfter) || !os.SameFile(hooksInfoBefore, hooksInfoAfter) {
			t.Fatal("agy disable rollback recreated files instead of renaming original backup directory back")
		}
		if dirInfoAfter.Mode().Perm() != 0o555 {
			t.Fatalf("agy dir mode after rollback = %v, want 0555", dirInfoAfter.Mode().Perm())
		}
		for _, dir := range []string{f.agyRoot, filepath.Dir(f.agyRoot)} {
			entries, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			for _, entry := range entries {
				if strings.HasPrefix(entry.Name(), ".skills-switch-") {
					t.Fatalf("leftover backup dir in %s after rollback: %s", dir, entry.Name())
				}
			}
		}
	})
}

// S3-3 Round 2 regression: post-commit backup removal failures must NOT turn a
// committed disable transaction into a rolled-back error. Apply preserves the
// committed result with Warnings naming the exact retained quarantine path,
// and hooks.Audit never loads quarantined backups as active plugins while
// surfacing a leftover-backup diagnostic for recovery.
func TestProjectionAgyPostCommitCleanupWarningAndAuditQuarantine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	t.Run("post-commit cleanup failure preserves committed 4-client disable and emits warning", func(t *testing.T) {
		f := newFourClientFixture(t)
		allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}
		f.mustApply("guard", true, allClients...)

		var retainedPath string
		manager := f.manager()
		manager.removeBackup = func(path string) error {
			retainedPath = path
			return os.ErrPermission
		}
		result, err := f.apply(manager, "guard", false, allClients...)
		if err != nil {
			t.Fatalf("Apply(disable) with cleanup failure returned error: %v", err)
		}
		if !result.Changed {
			t.Fatalf("Apply(disable) changed = false, want true")
		}
		if len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], retainedPath) {
			t.Fatalf("Apply(disable) warnings = %v, want 1 warning containing %q", result.Warnings, retainedPath)
		}
		if filepath.Dir(retainedPath) != canonical(filepath.Dir(f.agyRoot)) {
			t.Fatalf("quarantine backup path = %q, want sibling in parent config dir %q", retainedPath, canonical(filepath.Dir(f.agyRoot)))
		}
		for _, id := range allClients {
			if state, stateErr := f.manager().State("guard", id); stateErr != nil || state != BundleDisabled {
				t.Fatalf("State(%s) after committed disable = %q, %v, want disabled", id, state, stateErr)
			}
		}

		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Agy},
			RunnerProgram: testProgram,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Items) != 1 || report.Items[0].Source.Plugin != "me-guard" {
			t.Fatalf("Audit items = %+v, want only pre-existing native plugin me-guard (no items from quarantined backup)", report.Items)
		}
		if !hasDriftDiagnostic(report, client.Agy, "leftover-backup", filepath.Join(filepath.Dir(f.agyRoot), filepath.Base(retainedPath)), "retained backup") {
			t.Fatalf("Audit diagnostics = %+v, want leftover-backup diagnostic for %s", report.Diagnostics, retainedPath)
		}
	})

	t.Run("fallback leftover backup inside plugins dir is skipped as plugin and diagnosed", func(t *testing.T) {
		f := newFourClientFixture(t)
		f.mustApply("guard", true, client.Agy)
		fallbackDir := filepath.Join(f.agyRoot, ".skills-switch-disable-guard-deadbeef")
		if err := os.Rename(f.agyPluginDir("guard"), fallbackDir); err != nil {
			t.Fatal(err)
		}
		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Agy},
			RunnerProgram: testProgram,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(report.Items) != 1 || report.Items[0].Source.Plugin != "me-guard" {
			t.Fatalf("Audit items = %+v, want only pre-existing native plugin me-guard (no items from fallback backup)", report.Items)
		}
		if !hasDriftDiagnostic(report, client.Agy, "leftover-backup", fallbackDir, "retained backup") {
			t.Fatalf("Audit diagnostics = %+v, want leftover-backup diagnostic for %s", report.Diagnostics, fallbackDir)
		}
	})
}

// S3-5 regression: hooks audit must emit drift diagnostics whenever a known
// bundle's agy plugin slot or Pi extension link conflicts with its projection,
// including when the agy managed marker is removed or a Pi symlink is
// retargeted outside .bundles/ or broken.
func TestProjectionAuditReportsDriftForConflictedAgyAndPiSlots(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	t.Run("agy marker removed still reports drift and keeps runner policy", func(t *testing.T) {
		f := newFourClientFixture(t)
		f.mustApply("guard", true, client.Agy)
		if err := os.Remove(filepath.Join(f.agyPluginDir("guard"), managedMarkerFile)); err != nil {
			t.Fatal(err)
		}
		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Agy},
			RunnerProgram: testProgram,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !hasDriftDiagnostic(report, client.Agy, "drift", f.agyPluginDir("guard"), "missing .skills-switch-managed.json marker") {
			t.Fatalf("diagnostics = %+v, want agy missing-marker drift", report.Diagnostics)
		}
		pre := find(t, report, byCommand(runner(t, testProgram, client.Agy, "pre-bash")), "agy runner row")
		if pre.Owner != OwnerManaged || pre.Policy["failMode"] != string(FailClosed) {
			t.Fatalf("agy runner row after marker removal = %+v, want owner=managed with effective policy", pre)
		}
	})

	t.Run("agy slot replaced with regular file reports drift", func(t *testing.T) {
		f := newFourClientFixture(t)
		writeFile(t, f.agyPluginDir("guard"), "not a directory\n")
		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Agy},
			RunnerProgram: testProgram,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !hasDriftDiagnostic(report, client.Agy, "drift", f.agyPluginDir("guard"), "exists and is not a directory") {
			t.Fatalf("diagnostics = %+v, want agy non-dir drift", report.Diagnostics)
		}
	})

	t.Run("pi symlink retargeted outside .bundles reports drift with external ownership", func(t *testing.T) {
		f := newFourClientFixture(t)
		f.mustApply("guard", true, client.Pi)
		outside := filepath.Join(f.home, "outside.ts")
		writeFile(t, outside, "export default () => {}\n")
		swapSymlink(t, f.piExtensionLink("guard"), outside)

		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Pi},
			RunnerProgram: testProgram,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !hasDriftDiagnostic(report, client.Pi, "drift", f.piExtensionLink("guard"), "symlink points to") {
			t.Fatalf("diagnostics = %+v, want pi retarget drift", report.Diagnostics)
		}
		item := find(t, report, byPath(f.piExtensionLink("guard")), "retargeted pi extension")
		if item.Owner != OwnerExternal {
			t.Fatalf("retargeted pi item owner = %q, want external", item.Owner)
		}
	})

	t.Run("broken pi symlink reports drift even though Pi loader skips it", func(t *testing.T) {
		f := newFourClientFixture(t)
		if err := os.Symlink(filepath.Join(f.home, "missing.ts"), f.piExtensionLink("guard")); err != nil {
			t.Fatal(err)
		}
		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Pi},
			RunnerProgram: testProgram,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !hasDriftDiagnostic(report, client.Pi, "drift", f.piExtensionLink("guard"), "broken symlink") {
			t.Fatalf("diagnostics = %+v, want pi broken-symlink drift", report.Diagnostics)
		}
	})
}
