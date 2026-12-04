package tui

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

type hooksTUIFixture struct {
	root        string
	resources   string
	projectRoot string
	userHome    string
	program     string
	claudePath  string
	codexPath   string
	agyRoot     string
	piRoot      string
}

func newHooksTUIFixture(t *testing.T) hooksTUIFixture {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := hooksTUIFixture{
		root:        root,
		resources:   filepath.Join(root, "resources"),
		projectRoot: filepath.Join(root, "project"),
		userHome:    filepath.Join(root, "home"),
		program:     filepath.Join(root, "bin", "skills-switch"),
	}
	f.claudePath = filepath.Join(f.userHome, ".claude", "settings.json")
	f.codexPath = filepath.Join(f.userHome, ".codex", "hooks.json")
	f.agyRoot = filepath.Join(f.userHome, ".gemini", "config", "plugins")
	f.piRoot = filepath.Join(f.userHome, ".pi", "agent", "extensions")

	for _, dir := range []string{f.resources, f.projectRoot, f.userHome} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeTUITestFile(t, f.program, "#!/bin/sh\nexit 0\n", 0o755)
	writeSkill(t, filepath.Join(f.resources, "skills", "local", "shared", "portable"), "portable")

	// Legacy project hook under <resources>/hooks/claude-only/audit.sh.
	writeTUITestFile(t, filepath.Join(f.resources, "hooks", "claude-only", "audit.sh"), "#!/bin/sh\nexit 0\n", 0o755)

	// Pre-existing unmanaged hooks across all 4 clients.
	writeTUITestFile(t, f.claudePath, "{\n  \"model\": \"opus\",\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\"matcher\": \"Edit\", \"hooks\": [{\"type\": \"command\", \"command\": \"/usr/local/bin/lint\"}]}\n    ]\n  }\n}\n", 0o644)
	writeTUITestFile(t, f.codexPath, "{\n  \"hooks\": {\n    \"PreToolUse\": [\n      {\"matcher\": \"Bash\", \"hooks\": [{\"type\": \"command\", \"command\": \"/usr/local/bin/me hook pretooluse\"}]}\n    ]\n  }\n}\n", 0o644)
	writeTUITestFile(t, filepath.Join(f.agyRoot, "me-guard", "plugin.json"), `{"name": "me-guard", "version": "1.0.0"}`, 0o644)
	writeTUITestFile(t, filepath.Join(f.agyRoot, "me-guard", "hooks.json"), `{"me-guard": {"Stop": [{"command": "me stop"}]}}`, 0o644)
	writeTUITestFile(t, filepath.Join(f.piRoot, "existing.ts"), "export default () => {}\n", 0o644)

	// Managed 4-client bundle "guard".
	guardDir := filepath.Join(hooks.BundlesRoot(f.resources), "guard")
	writeTUITestFile(t, filepath.Join(guardDir, hooks.BundleFile), `id: guard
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
`, 0o644)
	writeTUITestFile(t, filepath.Join(guardDir, "claude.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict", "statusMessage": "Guarding"}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "./notify.sh", "async": true}]}]
}}`, 0o644)
	writeTUITestFile(t, filepath.Join(guardDir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./guard.sh --strict", "statusMessage": "Guarding"}]}],
  "SessionEnd": [{"hooks": [{"type": "command", "command": "./notify.sh"}]}]
}}`, 0o644)
	writeTUITestFile(t, filepath.Join(guardDir, "agy", "plugin.json"), `{"name": "skills-switch-guard", "version": "1.0.0"}`, 0o644)
	writeTUITestFile(t, filepath.Join(guardDir, "agy", "hooks.json"), `{
  "guard": {
    "PreToolUse": [{"matcher": "run_command", "hooks": [{"type": "command", "command": "./guard.sh --strict", "timeout": 20}]}],
    "Stop": [{"type": "command", "command": "./notify.sh"}]
  }
}`, 0o644)
	writeTUITestFile(t, filepath.Join(guardDir, "pi", "index.ts"), "export default () => {}\n", 0o644)

	// Claude-only subset bundle to verify incompatible client handling.
	claudeOnlyDir := filepath.Join(hooks.BundlesRoot(f.resources), "claude-only")
	writeTUITestFile(t, filepath.Join(claudeOnlyDir, hooks.BundleFile), `id: claude-only
description: Claude-only notification bundle
handlers:
  - id: ping
    argv: ["./ping.sh"]
    fallback: run
fragments:
  claude-json: claude.json
`, 0o644)
	writeTUITestFile(t, filepath.Join(claudeOnlyDir, "claude.json"), `{"hooks": {
  "Stop": [{"hooks": [{"type": "command", "command": "./ping.sh"}]}]
}}`, 0o644)

	return f
}

func (f hooksTUIFixture) newModel(t *testing.T, runnerProgram string) Model {
	t.Helper()
	loaded, err := catalog.Load(filepath.Join(f.resources, "skills"), client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	projectHooks, err := userresource.Discover(filepath.Join(f.resources, "hooks"), userresource.KindHook, loaded.Clients)
	if err != nil {
		t.Fatal(err)
	}
	bundles, bundlesErr := hooks.LoadBundles(f.resources)
	return NewModel(loaded, f.projectRoot, projection.NewWithUserHome(f.projectRoot, f.userHome, loaded), nil, i18n.New(i18n.English), Resources{
		UserResources: map[userresource.Kind]UserResourceSet{
			userresource.KindHook: {
				Catalog: projectHooks,
				Manager: userresource.NewManager(f.projectRoot, f.userHome, loaded.Clients),
			},
		},
		HookBundles: HookBundleSet{
			ResourcesRoot: f.resources,
			Bundles:       bundles,
			LoadErr:       bundlesErr,
			RunnerProgram: runnerProgram,
		},
		UserHome: f.userHome,
	})
}

func writeTUITestFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

func sendKey(model Model, msg tea.KeyPressMsg) Model {
	updated, _ := model.Update(msg)
	return updated.(Model)
}

func switchToHooksTab(model Model) Model {
	for model.tab != tabHooks {
		model = sendKey(model, tea.KeyPressMsg{Code: tea.KeyTab})
	}
	return model
}

// modalCompactText strips ANSI sequences, modal borders, and whitespace so
// assertions on wrapped paths/keys stay deterministic regardless of t.TempDir() length.
func modalCompactText(view string) string {
	var b strings.Builder
	for _, line := range strings.Split(ansi.Strip(view), "\n") {
		trimmed := strings.TrimSpace(line)
		trimmed = strings.TrimPrefix(trimmed, "│")
		trimmed = strings.TrimSuffix(trimmed, "│")
		b.WriteString(strings.ReplaceAll(trimmed, " ", ""))
	}
	return b.String()
}

// TestHooksBundleTabScopeToggleAndFourClientApply verifies that tabHooks keeps
// v0.20.0 project hooks as the default scope, pressing `s` switches to global
// hook bundles across all 4 clients (codex, claude, agy, pi), and `Space`/`a`
// drive the shared internal/hooks.BundleManager core.
func TestHooksBundleTabScopeToggleAndFourClientApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	model := switchToHooksTab(f.newModel(t, f.program))

	// Default scope stays project-local legacy hooks.
	if model.hookScope != projection.ScopeProject {
		t.Fatalf("default hookScope = %q, want %q", model.hookScope, projection.ScopeProject)
	}
	if !model.keys.Scope.Enabled() {
		t.Fatal("Scope key should be enabled on Hooks tab")
	}
	view := model.View().Content
	if !strings.Contains(view, "PROJECT") || !strings.Contains(view, "claude-only/audit.sh") {
		t.Fatalf("Hooks project view missing legacy hook or PROJECT badge:\n%s", view)
	}

	// Legacy project hook toggle still works unchanged.
	model = sendKey(model, tea.KeyPressMsg{Code: 'l', Text: "l"}) // select claude
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	if model.err != nil {
		t.Fatalf("legacy project hook toggle failed: %v", model.err)
	}
	if _, err := os.Readlink(filepath.Join(f.projectRoot, ".claude", "hooks", "audit.sh")); err != nil {
		t.Fatalf("legacy project hook not projected: %v", err)
	}

	// Press `s` to switch tabHooks to global hook bundles.
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	if model.hookScope != projection.ScopeGlobal {
		t.Fatalf("hookScope after s = %q, want %q", model.hookScope, projection.ScopeGlobal)
	}
	globalView := model.View().Content
	for _, want := range []string{"USER", "BUNDLE", "claude-only", "guard", "CODEX", "CLAUDE", "AGY", "PI"} {
		if !strings.Contains(globalView, want) {
			t.Fatalf("Hooks global view missing %q:\n%s", want, globalView)
		}
	}

	// Cursor 0 is "claude-only" (sorted ID order); move client to codex and confirm incompatible refusal.
	model = sendKey(model, tea.KeyPressMsg{Code: 'h', Text: "h"}) // claude -> codex
	if model.currentClient() != client.Codex {
		t.Fatalf("currentClient = %q, want codex", model.currentClient())
	}
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	if model.err == nil || !strings.Contains(model.err.Error(), "claude-only") {
		t.Fatalf("incompatible bundle toggle err = %v, want claude-only refusal", model.err)
	}

	// Move cursor down to "guard" and toggle on Codex with Space.
	model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"})
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	if model.err != nil {
		t.Fatalf("guard toggle on codex failed: %v", model.err)
	}
	codexData, err := os.ReadFile(f.codexPath)
	if err != nil {
		t.Fatal(err)
	}
	wantCodexCmd, err := hooks.RunnerCommand(f.program, client.Codex, "guard", "pre-bash")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(codexData), wantCodexCmd) || !strings.Contains(string(codexData), "/usr/local/bin/me hook pretooluse") {
		t.Fatalf("Codex hooks.json missing managed runner or dropped existing hook:\n%s", codexData)
	}

	// Press `a` to enable "guard" across all 4 compatible clients atomically.
	model = sendKey(model, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if model.err != nil {
		t.Fatalf("guard toggle all clients failed: %v", model.err)
	}
	claudeData, err := os.ReadFile(f.claudePath)
	if err != nil {
		t.Fatal(err)
	}
	wantClaudeCmd, err := hooks.RunnerCommand(f.program, client.Claude, "guard", "pre-bash")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(claudeData), wantClaudeCmd) || !strings.Contains(string(claudeData), "/usr/local/bin/lint") {
		t.Fatalf("Claude settings.json missing managed runner or dropped existing hook:\n%s", claudeData)
	}
	if _, err := os.Stat(filepath.Join(f.agyRoot, "skills-switch-guard", ".skills-switch-managed.json")); err != nil {
		t.Fatalf("agy generated plugin dir missing marker: %v", err)
	}
	if _, err := os.Readlink(filepath.Join(f.piRoot, "skills-switch-guard.ts")); err != nil {
		t.Fatalf("Pi extension link missing: %v", err)
	}

	// Verify BundleManager reports enabled across all 4 clients.
	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	for _, clientID := range []client.ID{client.Codex, client.Claude, client.Agy, client.Pi} {
		state, stateErr := manager.State("guard", clientID)
		if stateErr != nil || state != hooks.BundleEnabled {
			t.Fatalf("BundleManager.State(guard, %s) = (%q, %v), want enabled", clientID, state, stateErr)
		}
	}

	// Press `a` again to disable across all 4 clients atomically.
	model = sendKey(model, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if model.err != nil {
		t.Fatalf("guard disable all clients failed: %v", model.err)
	}
	for _, clientID := range []client.ID{client.Codex, client.Claude, client.Agy, client.Pi} {
		state, stateErr := manager.State("guard", clientID)
		if stateErr != nil || state != hooks.BundleDisabled {
			t.Fatalf("after disable, BundleManager.State(guard, %s) = (%q, %v), want disabled", clientID, state, stateErr)
		}
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !os.IsNotExist(err) {
		t.Fatalf("agy plugin dir still exists after disable: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !os.IsNotExist(err) {
		t.Fatalf("Pi extension link still exists after disable: %v", err)
	}

	// Press `s` to return to project scope; legacy hook remains visible and intact.
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	if model.hookScope != projection.ScopeProject {
		t.Fatalf("hookScope after second s = %q, want %q", model.hookScope, projection.ScopeProject)
	}
	backView := model.View().Content
	if !strings.Contains(backView, "PROJECT") || !strings.Contains(backView, "claude-only/audit.sh") {
		t.Fatalf("returning to Hooks project scope lost legacy hook view:\n%s", backView)
	}
}

// TestHooksBundleTabConflictRefusalAndErrorPanel verifies that a conflicting
// bundle entry renders as `!`, refuses both single-client (`Space`) and
// all-client (`a`) toggles with *hooks.ConflictError without changing any
// client config, and exposes conflict details in the error panel (`e`).
func TestHooksBundleTabConflictRefusalAndErrorPanel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply([]hooks.BundleOperation{{Bundle: "guard", Client: client.Claude, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	// Tamper with the managed Claude entry's statusMessage to create a BundleConflict.
	rawClaude, err := os.ReadFile(f.claudePath)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(rawClaude, &root); err != nil {
		t.Fatal(err)
	}
	hooksMap := root["hooks"].(map[string]any)
	preTool := hooksMap["PreToolUse"].([]any)
	managedGroup := preTool[1].(map[string]any)
	managedHandler := managedGroup["hooks"].([]any)[0].(map[string]any)
	managedHandler["statusMessage"] = "Locally edited"
	tampered, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTUITestFile(t, f.claudePath, string(tampered)+"\n", 0o644)

	claudeBefore, err := os.ReadFile(f.claudePath)
	if err != nil {
		t.Fatal(err)
	}
	codexBefore, err := os.ReadFile(f.codexPath)
	if err != nil {
		t.Fatal(err)
	}

	model := switchToHooksTab(f.newModel(t, f.program))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"}) // guard

	// Filter to issues (f -> enabled, f -> issues) and verify guard stays visible.
	model = sendKey(model, tea.KeyPressMsg{Code: 'f', Text: "f"})
	model = sendKey(model, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if model.filter != filterIssues {
		t.Fatalf("filter = %v, want filterIssues", model.filter)
	}
	if !strings.Contains(model.View().Content, "guard") || !strings.Contains(model.View().Content, "!") {
		t.Fatalf("issues view should show conflicting guard bundle with '!':\n%s", model.View().Content)
	}

	// Single-client Space on Claude refuses with *hooks.ConflictError.
	model = sendKey(model, tea.KeyPressMsg{Code: 'l', Text: "l"}) // codex -> claude
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	var conflictErr *hooks.ConflictError
	if !errors.As(model.err, &conflictErr) {
		t.Fatalf("Space on conflicted bundle err = %v, want *hooks.ConflictError", model.err)
	}

	// Pressing `e` opens the error panel with conflict details.
	model = sendKey(model, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !model.showErrorPanel {
		t.Fatal("pressing e did not open error panel")
	}
	panelView := model.View().Content
	compact := modalCompactText(panelView)
	if !strings.Contains(compact, "guardonclaude") || !strings.Contains(compact, "PreToolUse") {
		t.Fatalf("error panel missing conflict detail:\n%s", panelView)
	}
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeyEsc})

	// All-client `a` also refuses atomically and leaves Codex, agy, Pi, and Claude untouched.
	model = sendKey(model, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if !errors.As(model.err, &conflictErr) {
		t.Fatalf("all-client toggle with conflict err = %v, want *hooks.ConflictError", model.err)
	}
	if got, err := os.ReadFile(f.claudePath); err != nil || !bytes.Equal(got, claudeBefore) {
		t.Fatalf("Claude settings changed on refused conflict")
	}
	if got, err := os.ReadFile(f.codexPath); err != nil || !bytes.Equal(got, codexBefore) {
		t.Fatalf("Codex hooks.json changed on refused all-client conflict")
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !os.IsNotExist(err) {
		t.Fatalf("agy plugin created despite conflict: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !os.IsNotExist(err) {
		t.Fatalf("Pi symlink created despite conflict: %v", err)
	}
}

// TestHooksBundleTabDisableSurfacesCodexShiftsAndWarnings verifies that
// disabling a Codex bundle that shifts subsequent matcher groups succeeds with
// nil error, reports the shift count in the status bar, and lists each shifted
// [hooks.state] key (and any cleanup warnings) in the `e` detail panel.
func TestHooksBundleTabDisableSurfacesCodexShiftsAndWarnings(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)

	// Add a second Codex PreToolUse bundle "second" installed AFTER "guard".
	secondDir := filepath.Join(hooks.BundlesRoot(f.resources), "second")
	writeTUITestFile(t, filepath.Join(secondDir, hooks.BundleFile), `id: second
description: Second Codex bundle
handlers:
  - id: check
    argv: ["./check.sh"]
    fallback: run
fragments:
  codex-json: codex.json
`, 0o644)
	writeTUITestFile(t, filepath.Join(secondDir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./check.sh"}]}]
}}`, 0o644)

	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	// Enable "guard" first (index 1), then "second" (index 2).
	if _, err := manager.Apply([]hooks.BundleOperation{{Bundle: "guard", Client: client.Codex, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply([]hooks.BundleOperation{{Bundle: "second", Client: client.Codex, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	model := switchToHooksTab(f.newModel(t, f.program))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	// Bundles sorted: claude-only (0), guard (1), second (2). Select guard on codex (index 0).
	model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"})
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	if model.err != nil {
		t.Fatalf("disable guard with Codex shift returned error: %v", model.err)
	}
	if !strings.Contains(model.status, "1 Codex index shift") {
		t.Fatalf("status did not report Codex shift: %q", model.status)
	}
	if len(model.notices) != 1 || !strings.Contains(model.notices[0], "pre_tool_use:2 -> 1") {
		t.Fatalf("notices = %v, want pre_tool_use:2 -> 1", model.notices)
	}

	// Press `e` to open the notice panel and inspect the shifted key.
	model = sendKey(model, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !model.showErrorPanel {
		t.Fatal("pressing e did not open notice panel")
	}
	panelView := model.View().Content
	if !strings.Contains(ansi.Strip(panelView), "Notices") || !strings.Contains(modalCompactText(panelView), "pre_tool_use:2->1") {
		t.Fatalf("notice panel missing shift detail:\n%s", panelView)
	}

	// Verify cleanup warnings also flow into both status and notices.
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeyEsc})
	model.applyHookBundleResultNotices("Disabled guard for agy", hooks.ApplyResult{
		Warnings: []string{"retained backup dir /tmp/backup"},
	})
	if !strings.Contains(model.status, "1 cleanup warning") {
		t.Fatalf("status missing cleanup warning summary: %q", model.status)
	}
	if len(model.notices) != 1 || !strings.Contains(model.notices[0], "retained backup dir /tmp/backup") {
		t.Fatalf("notices missing cleanup warning detail: %v", model.notices)
	}
}

// TestHooksBundleTabLanguageToggleEnZh verifies English/Chinese localization on
// the global Hooks bundle view when toggling language with `L`.
func TestHooksBundleTabLanguageToggleEnZh(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	model := switchToHooksTab(f.newModel(t, f.program))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	if model.status != "Hook scope: global" {
		t.Fatalf("English scope status = %q, want Hook scope: global", model.status)
	}
	enView := model.View().Content
	if !strings.Contains(enView, "Handlers") || !strings.Contains(enView, "USER") {
		t.Fatalf("English global Hooks view missing Handlers/USER:\n%s", enView)
	}

	// Press `L` to switch to Simplified Chinese.
	model = sendKey(model, tea.KeyPressMsg{Code: 'L', Text: "L"})
	zhView := model.View().Content
	if !strings.Contains(zhView, "处理程序") || !strings.Contains(zhView, "用户") {
		t.Fatalf("Chinese global Hooks view missing localized labels:\n%s", zhView)
	}
	// Toggle scope in Chinese.
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	if model.status != "Hook 作用域：project" {
		t.Fatalf("Chinese project scope status = %q", model.status)
	}
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	if model.status != "Hook 作用域：global" {
		t.Fatalf("Chinese global scope status = %q", model.status)
	}
}

// TestHooksBundleTabInspectsWithoutPathAndFailsClosedOnMutate verifies that
// when RunnerProgram is not overridden and skills-switch is absent from PATH,
// read-only inspection still works while Space fails cleanly without mutating.
func TestHooksBundleTabInspectsWithoutPathAndFailsClosedOnMutate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	t.Setenv("PATH", t.TempDir())
	f := newHooksTUIFixture(t)
	model := switchToHooksTab(f.newModel(t, ""))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	view := model.View().Content
	if !strings.Contains(view, "guard") || !strings.Contains(view, "○") {
		t.Fatalf("read-only inspection without PATH failed to render disabled bundle:\n%s", view)
	}

	codexBefore, err := os.ReadFile(f.codexPath)
	if err != nil {
		t.Fatal(err)
	}
	model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"}) // guard
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	if model.err == nil {
		t.Fatal("mutating without skills-switch on PATH succeeded, want error")
	}
	if got, err := os.ReadFile(f.codexPath); err != nil || !bytes.Equal(got, codexBefore) {
		t.Fatal("Codex hooks.json changed despite missing runner program")
	}
}

// TestHooksBundleTabAllClientsRefusesStaleCachedEnabledCodexDrift is the S4-1
// regression test: when Codex was cached as enabled at TUI load time and then
// drifted into conflict on disk, pressing `a` must still submit Codex to
// BundleManager.Apply so the conflict aborts the whole transaction and writes
// nothing to Claude, agy, or Pi.
func TestHooksBundleTabAllClientsRefusesStaleCachedEnabledCodexDrift(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply([]hooks.BundleOperation{{Bundle: "guard", Client: client.Codex, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	// Open TUI while Codex is cleanly enabled (cached as BundleEnabled).
	model := switchToHooksTab(f.newModel(t, f.program))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"}) // guard

	// Drift Codex's projected PreToolUse entry on disk after the TUI built its cache.
	rawCodex, err := os.ReadFile(f.codexPath)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(rawCodex, &root); err != nil {
		t.Fatal(err)
	}
	hooksMap := root["hooks"].(map[string]any)
	preTool := hooksMap["PreToolUse"].([]any)
	managedGroup := preTool[1].(map[string]any)
	managedHandler := managedGroup["hooks"].([]any)[0].(map[string]any)
	managedHandler["statusMessage"] = "Drifted after TUI opened"
	drifted, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTUITestFile(t, f.codexPath, string(drifted)+"\n", 0o644)

	claudeBefore, err := os.ReadFile(f.claudePath)
	if err != nil {
		t.Fatal(err)
	}

	// Press `a`: must fail with *hooks.ConflictError and leave Claude/agy/Pi untouched.
	model = sendKey(model, tea.KeyPressMsg{Code: 'a', Text: "a"})
	var conflictErr *hooks.ConflictError
	if !errors.As(model.err, &conflictErr) {
		t.Fatalf("all-client toggle after Codex disk drift err = %v (status=%q), want *hooks.ConflictError", model.err, model.status)
	}
	if got, err := os.ReadFile(f.claudePath); err != nil || !bytes.Equal(got, claudeBefore) {
		t.Fatal("Claude settings changed despite drifted Codex conflict")
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !os.IsNotExist(err) {
		t.Fatalf("agy plugin created despite drifted Codex conflict: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !os.IsNotExist(err) {
		t.Fatalf("Pi extension link created despite drifted Codex conflict: %v", err)
	}
	if state, err := model.hookBundleState("guard", client.Codex); err != nil || state != hooks.BundleConflict {
		t.Fatalf("refreshed Codex cache state = (%q, %v), want conflict", state, err)
	}
}

// TestHooksBundleTabAllClientsIgnoresMalformedUnsupportedClientConfig is the
// S4-2 regression test: an unreadable native config on a client the bundle has
// no fragment for must not prevent `a` from enabling the bundle on its
// compatible clients (matching `hooks bundle enable` CLI).
func TestHooksBundleTabAllClientsIgnoresMalformedUnsupportedClientConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	writeTUITestFile(t, f.codexPath, "{ malformed\n", 0o644)

	model := switchToHooksTab(f.newModel(t, f.program))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	// Cursor 0 is "claude-only", which declares only claude-json (no codex-json).
	model = sendKey(model, tea.KeyPressMsg{Code: 'a', Text: "a"})
	if model.err != nil {
		t.Fatalf("all-client toggle of claude-only with malformed Codex config failed: %v", model.err)
	}
	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	state, err := manager.State("claude-only", client.Claude)
	if err != nil || state != hooks.BundleEnabled {
		t.Fatalf("BundleManager.State(claude-only, claude) = (%q, %v), want enabled", state, err)
	}
}

// TestHooksBundleTabEnabledFilterSurvivesEarlierClientReadError is the S4-3
// regression test: an inspection error on an earlier client column (Codex) must
// not hide a bundle that is enabled on a later client column (Claude) under
// filterEnabled, while still surfacing it under filterIssues.
func TestHooksBundleTabEnabledFilterSurvivesEarlierClientReadError(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply([]hooks.BundleOperation{{Bundle: "claude-only", Client: client.Claude, Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	writeTUITestFile(t, f.codexPath, "{ malformed\n", 0o644)

	model := switchToHooksTab(f.newModel(t, f.program))
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})

	// Cycle filter to filterEnabled.
	model = sendKey(model, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if model.filter != filterEnabled {
		t.Fatalf("filter = %v, want filterEnabled", model.filter)
	}
	if view := ansi.Strip(model.View().Content); !strings.Contains(view, "claude-only") {
		t.Fatalf("filterEnabled hid enabled Claude bundle due to malformed Codex column:\n%s", view)
	}

	// Cycle filter to filterIssues: malformed Codex column should also surface the row.
	model = sendKey(model, tea.KeyPressMsg{Code: 'f', Text: "f"})
	if model.filter != filterIssues {
		t.Fatalf("filter = %v, want filterIssues", model.filter)
	}
	if view := ansi.Strip(model.View().Content); !strings.Contains(view, "claude-only") {
		t.Fatalf("filterIssues missed malformed Codex column:\n%s", view)
	}
}

// TestHooksBundleTabNoticesPanelShowsAllElevenCodexShiftsWithoutDroppingFirst
// is the S4-5 regression test: disabling a Codex bundle that shifts 11 later
// groups must never silently drop shift `1 -> 0` in the `e` detail panel, both
// on a tall terminal (all 11 visible at once) and a short terminal (scrollable).
func TestHooksBundleTabNoticesPanelShowsAllElevenCodexShiftsWithoutDroppingFirst(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newHooksTUIFixture(t)
	// Start Codex hooks.json empty so enabling guard places its PreToolUse group at index 0.
	writeTUITestFile(t, f.codexPath, "{}\n", 0o644)
	manager, err := hooks.NewBundleManager(f.userHome, f.resources, client.DefaultRegistry(), f.program)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := manager.Apply([]hooks.BundleOperation{{Bundle: "guard", Client: client.Codex, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	// Append 11 unmanaged PreToolUse groups after index 0 (indices 1..11).
	rawCodex, err := os.ReadFile(f.codexPath)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(rawCodex, &root); err != nil {
		t.Fatal(err)
	}
	hooksMap := root["hooks"].(map[string]any)
	preTool := hooksMap["PreToolUse"].([]any)
	for index := 1; index <= 11; index++ {
		preTool = append(preTool, map[string]any{
			"matcher": "Bash",
			"hooks": []any{
				map[string]any{"type": "command", "command": "/usr/local/bin/unmanaged-" + string(rune('a'+index-1))},
			},
		})
	}
	hooksMap["PreToolUse"] = preTool
	encoded, err := json.MarshalIndent(root, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeTUITestFile(t, f.codexPath, string(encoded)+"\n", 0o644)

	model := switchToHooksTab(f.newModel(t, f.program))
	updated, _ := model.Update(tea.WindowSizeMsg{Width: 120, Height: 80})
	model = updated.(Model)
	model = sendKey(model, tea.KeyPressMsg{Code: 's', Text: "s"})
	model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"}) // guard on codex
	model = sendKey(model, tea.KeyPressMsg{Code: tea.KeySpace})
	if model.err != nil {
		t.Fatalf("disable guard failed: %v", model.err)
	}
	if len(model.notices) != 11 {
		t.Fatalf("len(notices) = %d, want 11 (%v)", len(model.notices), model.notices)
	}

	// Tall 80-row terminal: every shift from 1 -> 0 through 11 -> 10 renders without dropping 1 -> 0.
	model = sendKey(model, tea.KeyPressMsg{Code: 'e', Text: "e"})
	if !model.showErrorPanel {
		t.Fatal("e did not open notices panel")
	}
	tallCompact := modalCompactText(model.View().Content)
	for _, want := range []string{"pre_tool_use:1->0", "pre_tool_use:2->1", "pre_tool_use:11->10"} {
		if !strings.Contains(tallCompact, want) {
			t.Fatalf("80-row notices panel dropped %q:\n%s", want, ansi.Strip(model.View().Content))
		}
	}

	// Short 24-row terminal: first shift 1 -> 0 is visible at offset 0 with a
	// scroll hint, and scrolling down reaches the last shift 11 -> 10.
	updated, _ = model.Update(tea.WindowSizeMsg{Width: 100, Height: 24})
	model = updated.(Model)
	topCompact := modalCompactText(model.View().Content)
	if !strings.Contains(topCompact, "pre_tool_use:1->0") {
		t.Fatalf("short notices panel missing first shift 1 -> 0 at top:\n%s", ansi.Strip(model.View().Content))
	}
	for range 60 {
		model = sendKey(model, tea.KeyPressMsg{Code: 'j', Text: "j"})
	}
	bottomCompact := modalCompactText(model.View().Content)
	if !strings.Contains(bottomCompact, "pre_tool_use:11->10") {
		t.Fatalf("short notices panel did not scroll to last shift 11 -> 10:\n%s", ansi.Strip(model.View().Content))
	}
}
