package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	goruntime "runtime"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/hooks"
)

type hooksCLIFixture struct {
	home      string
	resources string
	binDir    string
	program   string
	base      []string
}

func newHooksCLIFixture(t *testing.T) hooksCLIFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := hooksCLIFixture{
		home:      filepath.Join(root, "home"),
		resources: filepath.Join(root, "resources"),
		binDir:    filepath.Join(root, "bin"),
	}
	for _, dir := range []string{f.home, f.resources, f.binDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.program = filepath.Join(f.binDir, "rig")
	if err := os.WriteFile(f.program, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", f.home)
	t.Setenv("RIG_RESOURCES", "")
	t.Setenv("RIG_LANG", "en")
	t.Setenv("PATH", f.binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	f.base = []string{"--resources", f.resources}

	// Pre-existing hand-written Claude and Codex configs.
	writeTestFile(t, filepath.Join(f.home, ".claude", "settings.json"), "{\n  \"model\": \"opus\",\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\"matcher\": \"Edit\", \"hooks\": [{\"type\": \"command\", \"command\": \"/usr/local/bin/lint\"}]}\n    ]\n  }\n}\n")
	writeTestFile(t, filepath.Join(f.home, ".codex", "hooks.json"), "{\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\"matcher\": \"Bash\", \"hooks\": [{\"type\": \"command\", \"command\": \"/usr/local/bin/me hook pretooluse\"}]}\n    ]\n  }\n}\n")

	// All-four-client bundle "guard".
	guardDir := filepath.Join(hooks.BundlesRoot(f.resources), "guard")
	writeTestFile(t, filepath.Join(guardDir, hooks.BundleFile), `id: guard
description: Four-client safety bundle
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
	writeTestFile(t, filepath.Join(guardDir, "claude.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict"}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "./notify.sh", "async": true}]}]
}}`)
	writeTestFile(t, filepath.Join(guardDir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict"}]}],
  "SessionEnd": [{"hooks": [{"type": "command", "command": "./notify.sh"}]}]
}}`)
	writeTestFile(t, filepath.Join(guardDir, "agy", "plugin.json"), `{"name": "rig-guard", "version": "1.0.0"}`)
	writeTestFile(t, filepath.Join(guardDir, "agy", "hooks.json"), `{
  "guard": {
    "PreToolUse": [{"matcher": "run_command", "hooks": [{"type": "command", "command": "./guard.sh --strict", "timeout": 20}]}],
    "Stop": [{"type": "command", "command": "./notify.sh"}]
  }
}`)
	writeTestFile(t, filepath.Join(guardDir, "pi", "index.ts"), "export default () => {}\n")

	// Subset bundle "claude-only".
	subsetDir := filepath.Join(hooks.BundlesRoot(f.resources), "claude-only")
	writeTestFile(t, filepath.Join(subsetDir, hooks.BundleFile), `id: claude-only
description: Claude only bundle
handlers:
  - id: check
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
`)
	writeTestFile(t, filepath.Join(subsetDir, "claude.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "./check.sh"}]}]}}`)

	return f
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestHooksBundleListHumanAndJSON(t *testing.T) {
	t.Run("empty uninitialized resources root without rig on PATH", func(t *testing.T) {
		home := t.TempDir()
		resources := filepath.Join(t.TempDir(), "fresh-resources")
		t.Setenv("HOME", home)
		t.Setenv("PATH", t.TempDir())
		t.Setenv("RIG_LANG", "en")

		stdout, stderr, err := runSplit(t, "--resources", resources, "hooks", "bundle", "list", "--json")
		if err != nil || stderr != "" {
			t.Fatalf("hooks bundle list --json: err=%v stderr=%q", err, stderr)
		}
		got := decodeJSON[hooksBundleListOutput](t, []byte(stdout))
		if got.Root != hooks.BundlesRoot(resources) || got.PolicyPath != hooks.PolicyPath(resources) {
			t.Fatalf("paths = %+v", got)
		}
		if got.Items == nil || len(got.Items) != 0 || got.Total != 0 || got.Truncated {
			t.Fatalf("items = %#v, want empty non-nil slice", got)
		}

		human, stderr, err := runSplit(t, "--resources", resources, "--pretty", "hooks", "bundle", "list")
		if err != nil || stderr != "" {
			t.Fatalf("hooks bundle list: err=%v stderr=%q", err, stderr)
		}
		if !strings.Contains(human, hooks.BundlesRoot(resources)) || !strings.Contains(human, "no hook bundles") {
			t.Fatalf("human empty output unexpected:\n%s", human)
		}
	})

	t.Run("populated catalog shows all states in human and JSON", func(t *testing.T) {
		f := newHooksCLIFixture(t)
		// Also verify list still works when PATH has no rig.
		t.Setenv("PATH", t.TempDir())

		stdout, stderr, err := runSplit(t, append(f.base, "hooks", "bundle", "list", "--json")...)
		if err != nil || stderr != "" {
			t.Fatalf("hooks bundle list --json: err=%v stderr=%q", err, stderr)
		}
		got := decodeJSON[hooksBundleListOutput](t, []byte(stdout))
		if len(got.Items) != 2 || got.Total != 2 || got.Truncated {
			t.Fatalf("items count = %d, want 2: %+v", len(got.Items), got)
		}
		byID := map[string]hooksBundleView{}
		for _, b := range got.Items {
			byID[b.ID] = b
		}
		guard := byID["guard"]
		if !reflect.DeepEqual(guard.Handlers, []string{"pre-bash", "notify"}) {
			t.Fatalf("guard handlers = %v", guard.Handlers)
		}
		for _, c := range []string{"codex", "claude", "agy", "pi"} {
			if guard.Clients[c] != "disabled" {
				t.Fatalf("guard.Clients[%s] = %q, want disabled", c, guard.Clients[c])
			}
		}
		subset := byID["claude-only"]
		if subset.Clients["claude"] != "disabled" || subset.Clients["codex"] != "incompatible" || subset.Clients["agy"] != "incompatible" || subset.Clients["pi"] != "incompatible" {
			t.Fatalf("claude-only clients = %v", subset.Clients)
		}

		human, stderr, err := runSplit(t, append(f.base, "--pretty", "hooks", "bundle", "list")...)
		if err != nil || stderr != "" {
			t.Fatalf("hooks bundle list: err=%v stderr=%q", err, stderr)
		}
		for _, want := range []string{hooks.BundlesRoot(f.resources), "BUNDLE", "CODEX", "CLAUDE", "AGY", "PI", "DESCRIPTION", "guard", "claude-only", "incompatible", "Four-client safety bundle"} {
			if !strings.Contains(human, want) {
				t.Fatalf("human list output missing %q:\n%s", want, human)
			}
		}
	})
}

func TestHooksBundleEnableDisableAllAndSelectedClients(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("PATH executable and symlinks are Unix-only here")
	}
	f := newHooksCLIFixture(t)

	// Enable with no --client defaults to all 4 compatible clients.
	stdout, stderr, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks bundle enable --json: err=%v stderr=%q", err, stderr)
	}
	enabled := decodeJSON[hooksBundleEnableOutput](t, []byte(stdout))
	if enabled.Action != "enable" || enabled.Bundle != "guard" || !enabled.Changed {
		t.Fatalf("enable output = %+v", enabled)
	}
	if want := []string{"codex", "claude", "agy", "pi"}; !reflect.DeepEqual(enabled.Clients, want) {
		t.Fatalf("enabled clients = %v, want %v", enabled.Clients, want)
	}
	if len(enabled.Operations) != 4 {
		t.Fatalf("operations = %+v, want 4", enabled.Operations)
	}
	if _, err := os.Stat(filepath.Join(f.home, ".gemini", "config", "plugins", "rig-guard", "hooks.json")); err != nil {
		t.Fatalf("agy generated plugin missing: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(f.home, ".pi", "agent", "extensions", "rig-guard.ts")); err != nil {
		t.Fatalf("pi extension link missing: %v", err)
	}

	// Repeat enable reports changed: false.
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("repeat enable --json: err=%v stderr=%q", err, stderr)
	}
	repeat := decodeJSON[hooksBundleEnableOutput](t, []byte(stdout))
	if repeat.Changed {
		t.Fatalf("repeat enable changed = true, want false: %+v", repeat)
	}

	// Human repeat enable reports already enabled.
	human, stderr, err := runSplit(t, append(f.base, "--pretty", "hooks", "bundle", "enable", "guard")...)
	if err != nil || stderr != "" {
		t.Fatalf("repeat enable human: err=%v stderr=%q", err, stderr)
	}
	if !strings.Contains(human, "already enabled") {
		t.Fatalf("repeat enable human = %q", human)
	}

	// Append an external Codex hook group after guard so disabling Codex causes an IndexShift.
	codexPath := filepath.Join(f.home, ".codex", "hooks.json")
	var codexDoc map[string]any
	rawCodex, err := os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawCodex, &codexDoc); err != nil {
		t.Fatal(err)
	}
	codexHooks := codexDoc["hooks"].(map[string]any)
	preGroups := codexHooks["PreToolUse"].([]any)
	codexHooks["PreToolUse"] = append(preGroups, map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": "/bin/later"}},
	})
	patchedCodex, err := json.MarshalIndent(codexDoc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, codexPath, string(patchedCodex)+"\n")

	// Human disable discloses Codex index shift before writing.
	human, stderr, err = runSplit(t, append(f.base, "--pretty", "hooks", "bundle", "disable", "guard", "--client", "codex")...)
	if err != nil || stderr != "" {
		t.Fatalf("disable codex human: err=%v stderr=%q", err, stderr)
	}
	if !strings.Contains(human, "pre_tool_use:2 -> 1") || !strings.Contains(human, "Disabled guard") {
		t.Fatalf("disable codex human missing shift disclosure:\n%s", human)
	}

	// Re-enable codex, re-add a trailing group, and verify disable --json emits shifts cleanly.
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--client", "codex")...); err != nil {
		t.Fatal(err)
	}
	rawCodex, err = os.ReadFile(codexPath)
	if err != nil {
		t.Fatal(err)
	}
	codexDoc = nil
	if err := json.Unmarshal(rawCodex, &codexDoc); err != nil {
		t.Fatal(err)
	}
	codexHooks = codexDoc["hooks"].(map[string]any)
	codexHooks["PreToolUse"] = append(codexHooks["PreToolUse"].([]any), map[string]any{
		"hooks": []any{map[string]any{"type": "command", "command": "/bin/trailing"}},
	})
	patchedCodex, err = json.MarshalIndent(codexDoc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, codexPath, string(patchedCodex)+"\n")

	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "bundle", "disable", "guard", "--client", "codex", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("disable codex --json: err=%v stderr=%q", err, stderr)
	}
	disabledCodex := decodeJSON[hooksBundleDisableOutput](t, []byte(stdout))
	if disabledCodex.Action != "disable" || !disabledCodex.Changed || len(disabledCodex.Shifts) != 1 || disabledCodex.Shifts[0].From != 3 || disabledCodex.Shifts[0].To != 2 {
		t.Fatalf("disable codex json = %+v", disabledCodex)
	}

	// Disable across all remaining clients emits empty shifts array [].
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "bundle", "disable", "guard", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("disable all --json: err=%v stderr=%q", err, stderr)
	}
	disabledAll := decodeJSON[hooksBundleDisableOutput](t, []byte(stdout))
	if !disabledAll.Changed || disabledAll.Shifts == nil || len(disabledAll.Shifts) != 0 {
		t.Fatalf("disable all json = %+v, want changed=true shifts=[]", disabledAll)
	}

	// Repeat disable reports changed: false.
	stdout, stderr, err = runSplit(t, append(f.base, "hooks", "bundle", "disable", "guard", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("repeat disable --json: err=%v stderr=%q", err, stderr)
	}
	if again := decodeJSON[hooksBundleDisableOutput](t, []byte(stdout)); again.Changed {
		t.Fatalf("repeat disable changed = true: %+v", again)
	}

	// Validation errors: incompatible client, unknown client, hostile bundle ID.
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "claude-only", "--client", "agy")...); err == nil || !strings.Contains(err.Error(), "unavailable for agy") {
		t.Fatalf("incompatible client err = %v", err)
	}
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--client", "ghost")...); err == nil || !strings.Contains(err.Error(), "unknown client") {
		t.Fatalf("unknown client err = %v", err)
	}
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "../escape")...); err == nil {
		t.Fatal("hostile bundle ID was accepted")
	}
}

// TestHooksBundleCatalogLeavesLegacyHooksListGoldenUnchanged proves spec §3.1
// and C8: populating hooks/.bundles/ with bundles and policy.yaml leaves the
// v0.20.0 project `hooks list --json` output byte-identical to its golden.
func TestHooksBundleCatalogLeavesLegacyHooksListGoldenUnchanged(t *testing.T) {
	resourceRoot, projectRoot, base := mutationFixture(t)
	t.Setenv("HOME", t.TempDir())
	for _, path := range []string{"hooks/shared/guard.sh", "hooks/claude-only/audit.sh", "hooks/codex-only/nested/stop.sh"} {
		full := filepath.Join(resourceRoot, filepath.FromSlash(path))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// Populate .bundles/ with a real bundle and policy.yaml alongside legacy hooks.
	guardDir := filepath.Join(hooks.BundlesRoot(resourceRoot), "guard")
	writeTestFile(t, filepath.Join(guardDir, hooks.BundleFile), `id: guard
description: managed bundle
handlers:
  - id: pre
    argv: ["./pre.sh"]
    fallback: run
fragments:
  claude-json: claude.json
`)
	writeTestFile(t, filepath.Join(guardDir, "claude.json"), `{"hooks": {"PreToolUse": [{"hooks": [{"type": "command", "command": "./pre.sh"}]}]}}`)
	writeTestFile(t, hooks.PolicyPath(resourceRoot), "enabled: true\ntimeout: 20s\n")

	if _, err := execute(t, append(base, "hooks", "enable", "shared/guard.sh", "--client", "claude")...); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(projectRoot, ".codex", "hooks"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectRoot, ".codex", "hooks", "guard.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, err := runSplit(t, append(base, "hooks", "list", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks list --json: err = %v stderr = %q", err, stderr)
	}
	listed := decodeJSON[userResourceListOutput](t, []byte(stdout))
	itemsBytes, err := json.MarshalIndent(listed.Items, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	itemsBytes = append(itemsBytes, '\n')
	want, err := os.ReadFile(filepath.Join("testdata", "hooks-list.golden.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(itemsBytes, want) {
		t.Fatalf("hooks list --json items drifted when .bundles/ is populated:\n%s", itemsBytes)
	}
}

func TestHooksBundleHelpIsLocalized(t *testing.T) {
	for _, args := range [][]string{
		{"--lang", "zh", "--pretty", "hooks", "bundle", "--help"},
		{"--lang", "zh", "--pretty", "hooks", "bundle", "list", "--help"},
		{"--lang", "zh", "--pretty", "hooks", "bundle", "enable", "--help"},
		{"--lang", "zh", "--pretty", "hooks", "bundle", "disable", "--help"},
	} {
		out, err := execute(t, args...)
		if err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(string(out), "Hook bundle") {
			t.Fatalf("%v not localized:\n%s", args, out)
		}
	}
}

type hookWriterFunc func([]byte) (int, error)

func (f hookWriterFunc) Write(p []byte) (int, error) { return f(p) }

// S3-2 regression: hooks bundle disable must plan once, disclose shifts from
// that exact plan before writing, propagate notice-write failures before
// committing, and refuse to commit if a concurrent edit adds an unannounced
// Codex group during notice output.
func TestHooksBundleDisableDisclosesExactCommittedPlan(t *testing.T) {
	if goruntime.GOOS == "windows" {
		t.Skip("PATH executable and symlinks are Unix-only here")
	}
	appendCodexGroup := func(t *testing.T, codexPath, cmd string) {
		t.Helper()
		raw, err := os.ReadFile(codexPath)
		if err != nil {
			t.Fatal(err)
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			t.Fatal(err)
		}
		hooksMap := doc["hooks"].(map[string]any)
		hooksMap["PreToolUse"] = append(hooksMap["PreToolUse"].([]any), map[string]any{
			"hooks": []any{map[string]any{"type": "command", "command": cmd}},
		})
		encoded, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, codexPath, string(encoded)+"\n")
	}

	t.Run("concurrent codex edit during shift disclosure aborts commit", func(t *testing.T) {
		f := newHooksCLIFixture(t)
		if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--client", "codex")...); err != nil {
			t.Fatal(err)
		}
		codexPath := filepath.Join(f.home, ".codex", "hooks.json")
		appendCodexGroup(t, codexPath, "/bin/first")

		var stdout, stderr bytes.Buffer
		mutated := false
		command := NewRootCommand("test")
		command.SetOut(hookWriterFunc(func(p []byte) (int, error) {
			if !mutated && strings.Contains(string(p), "pre_tool_use:2 -> 1") {
				mutated = true
				appendCodexGroup(t, codexPath, "/bin/second")
			}
			return stdout.Write(p)
		}))
		command.SetErr(&stderr)
		command.SetArgs(append(f.base, "--pretty", "hooks", "bundle", "disable", "guard", "--client", "codex"))
		err := command.Execute()
		if !mutated {
			t.Fatalf("shift notice was never written (stdout=%q err=%v)", stdout.String(), err)
		}
		if err == nil || !strings.Contains(err.Error(), "changed during operation") {
			t.Fatalf("disable after concurrent edit during notice = %v, want concurrent-change refusal", err)
		}
		after, readErr := os.ReadFile(codexPath)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !strings.Contains(string(after), "guard/pre-bash") || !strings.Contains(string(after), "/bin/second") {
			t.Fatalf("disable committed unannounced shift or lost concurrent group:\n%s", after)
		}
	})

	t.Run("notice write failure aborts before committing", func(t *testing.T) {
		f := newHooksCLIFixture(t)
		if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--client", "codex")...); err != nil {
			t.Fatal(err)
		}
		codexPath := filepath.Join(f.home, ".codex", "hooks.json")
		appendCodexGroup(t, codexPath, "/bin/first")
		before, err := os.ReadFile(codexPath)
		if err != nil {
			t.Fatal(err)
		}

		command := NewRootCommand("test")
		command.SetOut(hookWriterFunc(func([]byte) (int, error) {
			return 0, errors.New("broken stdout pipe")
		}))
		command.SetErr(&bytes.Buffer{})
		command.SetArgs(append(f.base, "--pretty", "hooks", "bundle", "disable", "guard", "--client", "codex"))
		err = command.Execute()
		if err == nil || !strings.Contains(err.Error(), "broken stdout pipe") {
			t.Fatalf("disable with failing stdout = %v, want write error", err)
		}
		after, readErr := os.ReadFile(codexPath)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if !bytes.Equal(after, before) {
			t.Fatalf("disable wrote codex hooks.json despite failing notice output")
		}
	})
}

// S3-3 Round 2 regression: when all targets have already committed during
// `hooks bundle disable` and only post-commit backup removal fails (e.g. an
// immutable file inside the moved agy plugin backup), the command must NOT
// discard the committed result as a rolled-back failure; it returns changed:true
// with a warning naming the exact retained quarantine path, and hooks audit
// must not load the quarantine directory as an active plugin.
func TestHooksBundleDisableReportsCleanupWarningWhenBackupCannotBeRemoved(t *testing.T) {
	if goruntime.GOOS != "darwin" {
		t.Skip("uses macOS user-immutable flag (chflags uchg) without root")
	}
	f := newHooksCLIFixture(t)
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--client", "agy", "--client", "codex")...); err != nil {
		t.Fatalf("enable: %v", err)
	}
	agyDir := filepath.Join(f.home, ".gemini", "config", "plugins", "rig-guard")
	hooksPath := filepath.Join(agyDir, "hooks.json")
	if out, err := exec.Command("chflags", "uchg", hooksPath).CombinedOutput(); err != nil {
		t.Skipf("chflags uchg unavailable in this environment: %v (%s)", err, out)
	}
	t.Cleanup(func() {
		// Clear uchg anywhere under HOME/.gemini so t.TempDir cleanup succeeds.
		_ = exec.Command("chflags", "-R", "nouchg", filepath.Join(f.home, ".gemini")).Run()
	})

	stdout, stderr, err := runSplit(t, append(f.base, "hooks", "bundle", "disable", "guard", "--client", "agy", "--client", "codex", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("hooks bundle disable --json with immutable backup file: err=%v stderr=%q stdout=%q", err, stderr, stdout)
	}
	got := decodeJSON[hooksBundleDisableOutput](t, []byte(stdout))
	if got.Action != "disable" || !got.Changed || len(got.Warnings) == 0 {
		t.Fatalf("disable output = %+v, want changed=true with cleanup warning", got)
	}
	if !strings.Contains(got.Warnings[0], ".rig-disable-guard-") {
		t.Fatalf("warning %q does not name retained quarantine backup path", got.Warnings[0])
	}
	if _, statErr := os.Lstat(agyDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("active agy plugin dir still present: %v", statErr)
	}

	// hooks audit must not treat the retained quarantine directory as an active plugin
	// and must report leftover-backup with the exact path for recovery.
	auditOut, auditErrOut, auditErr := runSplit(t, append(f.base, "hooks", "audit", "--client", "agy", "--json")...)
	if auditErr != nil || auditErrOut != "" {
		t.Fatalf("hooks audit --client agy --json: err=%v stderr=%q", auditErr, auditErrOut)
	}
	report := decodeJSON[hooks.Report](t, []byte(auditOut))
	if len(report.Items) != 0 {
		t.Fatalf("hooks audit loaded quarantined backup as active plugin items: %+v", report.Items)
	}
	var sawLeftover bool
	for _, d := range report.Diagnostics {
		if d.Client == client.Agy && d.Code == "leftover-backup" && strings.Contains(d.Path, ".rig-disable-guard-") {
			sawLeftover = true
		}
	}
	if !sawLeftover {
		t.Fatalf("hooks audit diagnostics = %+v, want leftover-backup naming quarantine path", report.Diagnostics)
	}

	// Human mode also exits 0, confirms disable on stdout, and prints the warning to stderr.
	if _, _, err := runSplit(t, append(f.base, "hooks", "bundle", "enable", "guard", "--client", "agy")...); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	if out, err := exec.Command("chflags", "uchg", hooksPath).CombinedOutput(); err != nil {
		t.Fatalf("chflags uchg (second run): %v (%s)", err, out)
	}
	humanOut, humanErrOut, humanErr := runSplit(t, append(f.base, "--pretty", "hooks", "bundle", "disable", "guard", "--client", "agy")...)
	if humanErr != nil {
		t.Fatalf("human hooks bundle disable with immutable backup: err=%v stderr=%q stdout=%q", humanErr, humanErrOut, humanOut)
	}
	if !strings.Contains(humanOut, "Disabled guard for agy") {
		t.Fatalf("human stdout = %q, want disabled confirmation", humanOut)
	}
	if !strings.Contains(humanErrOut, "Warning:") || !strings.Contains(humanErrOut, ".rig-disable-guard-") {
		t.Fatalf("human stderr = %q, want cleanup warning with quarantine path", humanErrOut)
	}
}
