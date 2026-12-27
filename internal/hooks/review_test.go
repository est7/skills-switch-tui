package hooks

import (
	"maps"
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// The tests in this file pin round 1 review findings S1-S7 on the S1 audit.

func hasDiagnostic(report Report, code, path string) bool {
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == code && (path == "" || diagnostic.Path == path) {
			return true
		}
	}
	return false
}

// S1: a Codex hooks file in a shape Codex rejects (a Claude-only modules
// key) is a source error, never a panic or unpositioned row.
func TestAuditCodexRejectsNonNativeHooksFileShape(t *testing.T) {
	f := newCodexFixture(t)
	f.write(filepath.Join(f.home, ".claude", "settings.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "claude-stop"}]}]}}`)
	f.write(f.userHooks, `{"modules": ["./register.tsx"]}`)
	f.write(filepath.Join(f.bark, "hooks", "codex.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "bark"}]}]}, "modules": ["./x.tsx"]}`)
	report := f.audit(client.Claude, client.Codex)

	if report.Complete {
		t.Fatal("report complete despite Codex hooks files Codex rejects")
	}
	for _, path := range []string{f.userHooks, filepath.Join(f.bark, "hooks", "codex.json")} {
		if source := sourceState(t, report, path); source.State != SourceError || !strings.Contains(source.Error, `unknown field "modules"`) {
			t.Fatalf("%s source = %+v, want error naming the modules field", path, source)
		}
	}
	find(t, report, byCommand("claude-stop"), "surviving Claude hook")
	find(t, report, byCommand("project-stop"), "surviving Codex project hook")
	for _, item := range report.Items {
		if item.Client == client.Codex && (item.Position == nil || item.Type == TypeModule) {
			t.Fatalf("Codex item without a native position: %+v", item)
		}
	}
}

func TestAuditCodexRejectsHandlersCodexCannotParse(t *testing.T) {
	for name, handler := range map[string]string{
		"unknown type":      `{"type": "webhook", "url": "x"}`,
		"command missing":   `{"type": "command"}`,
		"mcp without tool":  `{"type": "mcp_tool", "server": "s"}`,
		"null mcp input":    `{"type": "mcp_tool", "server": "s", "tool": "t", "input": {"a": null}}`,
		"negative timeout":  `{"type": "command", "command": "x", "timeout": -1}`,
		"fraction timeout":  `{"type": "command", "command": "x", "timeout": 1.5}`,
		"missing type":      `{"command": "x"}`,
		"handler not obj":   `"x"`,
		"groups not a list": `__group__`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t)
			body := `{"hooks": {"Stop": [{"hooks": [` + handler + `]}]}}`
			if handler == "__group__" {
				body = `{"hooks": {"Stop": {"hooks": []}}}`
			}
			f.write(f.projectHooks, body)
			report := f.audit(client.Codex)
			if source := sourceState(t, report, f.projectHooks); source.State != SourceError || report.Complete {
				t.Fatalf("source = %+v complete = %v, want error", source, report.Complete)
			}
			find(t, report, byCommand("rtk hook codex"), "surviving user hook")
		})
	}
}

func TestAuditCodexIgnoresUnknownEventsWithADiagnostic(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.projectHooks, `{"description": "d", "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "project-stop"}]}], "Notification": [{"hooks": [{"type": "command", "command": "never"}]}]}}`)
	report := f.audit(client.Codex)

	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}
	find(t, report, byCommand("project-stop"), "known event hook")
	absent(t, report, byCommand("never"), "hook under an event Codex does not load")
	if !hasDiagnostic(report, "unknown-event", f.projectHooks) {
		t.Fatalf("diagnostics = %+v, want unknown-event", report.Diagnostics)
	}
}

func TestAuditCodexMalformedInlineConfigHooksKeepTheRestOfTheConfig(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.userConfig, `
[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "webhook"

[hooks.state."`+f.userHooks+`:session_end:0:0"]
enabled = false
`)
	report := f.audit(client.Codex)

	if report.Complete {
		t.Fatal("report complete despite inline hooks Codex rejects")
	}
	var inlineErr bool
	for _, source := range report.Sources {
		if source.Kind == "config-hooks" && source.Path == f.userConfig && source.State == SourceError {
			inlineErr = true
		}
	}
	if !inlineErr {
		t.Fatalf("sources = %+v, want a config-hooks error", report.Sources)
	}
	assertState(t, find(t, report, byCommand("user-session-end"), "hook the config still disables"), StateDisabled,
		Cause{Setting: `hooks.state."` + f.userHooks + `:session_end:0:0".enabled`, Value: "false", Path: f.userConfig})
}

// S2: a Claude manifest's inline event map and mixed path/object arrays
// load together with the default hooks/hooks.json.
func TestAuditClaudeLoadsInlineAndMixedManifestHooks(t *testing.T) {
	f := newClaudeFixture(t)
	bark := filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")
	manifest := filepath.Join(bark, ".claude-plugin", "plugin.json")
	f.write(filepath.Join(bark, "hooks", "hooks.json"), `{"hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "bark default"}]}]}}`)

	f.write(manifest, `{"name": "bark-notify", "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "inline-object"}]}]}}`)
	report := f.audit(client.Claude)
	inline := find(t, report, byCommand("inline-object"), "inline event-map hook")
	if inline.Source.Kind != "plugin-manifest" || inline.Source.Path != manifest || inline.Event != "Stop" || *inline.Position != (Position{}) {
		t.Fatalf("inline item = %+v", inline)
	}
	find(t, report, byCommand("bark default"), "default hooks file beside an inline object")
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}

	f.write(manifest, `{"name": "bark-notify", "hooks": ["./hooks/claude.json", {"PostToolUse": [{"matcher": "Write", "hooks": [{"type": "command", "command": "mixed-inline"}]}]}]}`)
	report = f.audit(client.Claude)
	if !report.Complete {
		t.Fatalf("mixed array made the report incomplete: %+v", report.Sources)
	}
	find(t, report, byCommand("bark permission"), "file entry of the mixed array")
	mixed := find(t, report, byCommand("mixed-inline"), "inline entry of the mixed array")
	if *mixed.Matcher != "Write" || mixed.Source.Kind != "plugin-manifest" {
		t.Fatalf("mixed inline item = %+v", mixed)
	}
	find(t, report, byCommand("bark default"), "default hooks file beside a mixed array")
}

func TestAuditClaudeReportsInvalidManifestHooksEntries(t *testing.T) {
	f := newClaudeFixture(t)
	bark := filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")
	manifest := f.write(filepath.Join(bark, ".claude-plugin", "plugin.json"), `{"name": "bark-notify", "hooks": ["./hooks/claude.json", 7, "../escape.json"]}`)
	report := f.audit(client.Claude)

	if source := sourceState(t, report, manifest); source.State != SourceError || report.Complete {
		t.Fatalf("manifest source = %+v complete = %v, want error", source, report.Complete)
	}
	find(t, report, byCommand("bark permission"), "valid entry beside invalid ones")
}

// S3: Codex loads `local`, else the highest version by its comparator,
// whatever a `latest` link says; covered with the comparator in
// codex_test.go TestAuditCodexSelectsActivePluginVersionLikeCodex.

// S4: Codex inline manifest lists keep each block's index in the native
// key, so [hooks.state] preferences resolve.
func TestAuditCodexInlineManifestListsUseBlockKeys(t *testing.T) {
	f := newCodexFixture(t)
	f.write(filepath.Join(f.browser, ".codex-plugin", "plugin.json"), `{
  "name": "browser",
  "hooks": [
    {"hooks": {"Stop": [{"hooks": [{"type": "mcp_tool", "server": "node_repl", "tool": "first"}]}]}},
    {"description": "second", "hooks": {"Stop": [{"hooks": [{"type": "mcp_tool", "server": "node_repl", "tool": "second"}]}]}}
  ]
}`)
	f.write(f.userConfig, `
[plugins."browser@openai-bundled"]
enabled = true

[hooks.state."browser@openai-bundled:plugin.json#hooks[1]:stop:0:0"]
enabled = false
`)
	report := f.audit(client.Codex)
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}

	first := find(t, report, func(item Item) bool { return item.Tool == "first" }, "first inline block")
	if want := (Trust{Key: "browser@openai-bundled:plugin.json#hooks[0]:stop:0:0", Status: TrustUntrusted}); *first.Trust != want {
		t.Fatalf("first block trust = %+v, want %+v", *first.Trust, want)
	}
	assertState(t, first, StateEnabled)
	second := find(t, report, func(item Item) bool { return item.Tool == "second" }, "second inline block")
	key := "browser@openai-bundled:plugin.json#hooks[1]:stop:0:0"
	if want := (Trust{Key: key, Status: TrustUntrusted}); *second.Trust != want {
		t.Fatalf("second block trust = %+v, want %+v", *second.Trust, want)
	}
	assertState(t, second, StateDisabled, Cause{Setting: `hooks.state."` + key + `".enabled`, Value: "false", Path: f.userConfig})
}

func TestAuditCodexManifestHooksFallBackLikeCodex(t *testing.T) {
	f := newCodexFixture(t)
	manifest := filepath.Join(f.bark, ".codex-plugin", "plugin.json")
	f.write(filepath.Join(f.bark, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "bark default"}]}]}}`)

	f.write(manifest, `{"name": "bark-notify", "hooks": 7}`)
	report := f.audit(client.Codex)
	if source := sourceState(t, report, manifest); source.State != SourceError {
		t.Fatalf("manifest source = %+v, want error for a hooks value Codex ignores", source)
	}
	fallback := find(t, report, byCommand("bark default"), "default file Codex falls back to")
	if fallback.Trust.Key != "bark-notify@1st-cc-plugin:hooks/hooks.json:stop:0:0" {
		t.Fatalf("fallback trust key = %q", fallback.Trust.Key)
	}

	f.write(manifest, `{"name": "bark-notify", "hooks": "./hooks/codex.json"}`)
	report = f.audit(client.Codex)
	absent(t, report, byCommand("bark default"), "default file when the manifest names another")
	find(t, report, byCommand("bark codex"), "manifest-named file")
}

// S5: a hook file the manifest names is expected; missing, it is an error.
func TestAuditMissingExplicitPluginHookFileIsIncomplete(t *testing.T) {
	t.Run("claude", func(t *testing.T) {
		f := newClaudeFixture(t)
		bark := filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")
		f.write(filepath.Join(bark, ".claude-plugin", "plugin.json"), `{"name": "bark-notify", "hooks": "./hooks/missing.json"}`)
		f.write(filepath.Join(bark, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "bark default"}]}]}}`)
		report := f.audit(client.Claude)

		if source := sourceState(t, report, filepath.Join(bark, "hooks", "missing.json")); source.State != SourceError || report.Complete {
			t.Fatalf("missing explicit file = %+v complete = %v, want error", source, report.Complete)
		}
		find(t, report, byCommand("bark default"), "surviving default file hook")
		if source := sourceState(t, report, filepath.Join(f.cache, "1st-cc-plugin", "clarify", "1.0.0", ".claude-plugin", "plugin.json")); source.State != SourceAbsent {
			t.Fatalf("missing optional manifest = %+v, want absent", source)
		}
	})
	t.Run("codex", func(t *testing.T) {
		f := newCodexFixture(t)
		f.write(filepath.Join(f.bark, ".codex-plugin", "plugin.json"), `{"name": "bark-notify", "hooks": ["./hooks/missing.json", "./hooks/codex.json"]}`)
		report := f.audit(client.Codex)

		if source := sourceState(t, report, filepath.Join(f.bark, "hooks", "missing.json")); source.State != SourceError || report.Complete {
			t.Fatalf("missing explicit file = %+v complete = %v, want error", source, report.Complete)
		}
		find(t, report, byCommand("bark codex"), "surviving explicit file hook")
	})
}

// S6: cached Claude plugins with no install record get diagnostics too.
func TestAuditClaudeReportsCachedPluginsWithoutInstallRecord(t *testing.T) {
	f := newClaudeFixture(t)
	orphan := filepath.Join(f.cache, "market", "orphan", "2.0.0")
	f.write(filepath.Join(orphan, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "orphan-stop"}]}]}}`)
	elsewhere := filepath.Join(f.cache, "1st-cc-plugin", "elsewhere", "1.0.0")
	report := f.audit(client.Claude)

	absent(t, report, byCommand("orphan-stop"), "hook from a plugin with no install record")
	if !hasDiagnostic(report, "cache-only-version", orphan) {
		t.Fatalf("diagnostics = %+v, want cache-only-version for %s", report.Diagnostics, orphan)
	}
	if hasDiagnostic(report, "cache-only-version", elsewhere) {
		t.Fatal("a version installed for another project is not cache-only")
	}
}

func TestAuditClaudeReportsCacheWithEmptyInstallList(t *testing.T) {
	f := newClaudeFixture(t)
	installed := filepath.Join(f.home, ".claude", "plugins", "installed_plugins.json")
	f.write(installed, `{"version": 2, "plugins": {}}`)
	report := f.audit(client.Claude)
	if !hasDiagnostic(report, "cache-only-version", filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")) {
		t.Fatalf("diagnostics = %+v, want every cached version reported", report.Diagnostics)
	}
	absent(t, report, byCommand("bark permission"), "plugin hook without an install record")
}

// S7: enabledPlugins values are Booleans; anything else is malformed.
func TestAuditClaudeRejectsNonBooleanEnabledPlugins(t *testing.T) {
	f := newClaudeFixture(t)
	f.write(f.localSettings, `{"enabledPlugins": {"clarify@1st-cc-plugin": "true"}}`)
	report := f.audit(client.Claude)

	if source := sourceState(t, report, f.localSettings); source.State != SourceError || report.Complete {
		t.Fatalf("settings with a string enabledPlugins value = %+v complete = %v, want error", source, report.Complete)
	}
	assertState(t, find(t, report, byCommand("clarify-stop"), "plugin the malformed layer named"), StateDisabled,
		Cause{Setting: `enabledPlugins["clarify@1st-cc-plugin"]`, Value: "false", Path: f.userSettings})
}

// Round 2 S1: handler fields decode as Codex's per-variant types.
func TestAuditCodexRejectsMistypedNativeHandlerFields(t *testing.T) {
	handlers := map[string]string{
		"async string":             `{"type": "command", "command": "x", "async": "true"}`,
		"async null":               `{"type": "command", "command": "x", "async": null}`,
		"timeout string":           `{"type": "command", "command": "x", "timeout": "3"}`,
		"context limit string":     `{"type": "command", "command": "x", "additionalContextLimit": "1"}`,
		"status message number":    `{"type": "command", "command": "x", "statusMessage": 1}`,
		"command null":             `{"type": "command", "command": null}`,
		"mcp input null":           `{"type": "mcp_tool", "server": "s", "tool": "t", "input": null}`,
		"mcp input list":           `{"type": "mcp_tool", "server": "s", "tool": "t", "input": []}`,
		"mcp timeout string":       `{"type": "mcp_tool", "server": "s", "tool": "t", "timeout": "3"}`,
		"type null":                `{"type": null, "command": "x"}`,
		"group hooks null":         `__hooks_null__`,
		"hooks file hooks null":    `__file_hooks_null__`,
		"group matcher non-string": `__matcher_number__`,
	}
	maps.Copy(handlers, codexRefusedHandlers)
	for name, handler := range handlers {
		t.Run(name, func(t *testing.T) {
			f := newCodexFixture(t)
			body := `{"hooks": {"Stop": [{"hooks": [` + handler + `]}]}}`
			switch handler {
			case "__hooks_null__":
				body = `{"hooks": {"Stop": [{"hooks": null}]}}`
			case "__file_hooks_null__":
				body = `{"hooks": null}`
			case "__matcher_number__":
				body = `{"hooks": {"Stop": [{"matcher": 1, "hooks": []}]}}`
			}
			f.write(f.userHooks, body)
			report := f.audit(client.Codex)
			if source := sourceState(t, report, f.userHooks); source.State != SourceError || report.Complete {
				t.Fatalf("source = %+v complete = %v, want error", source, report.Complete)
			}
			find(t, report, byCommand("project-stop"), "surviving project hook")
		})
	}
}

func TestAuditCodexAcceptsEveryNativeHandlerField(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.userHooks, `{"hooks": {
  "PreToolUse": [{"matcher": null, "hooks": [
    {"type": "command", "command": "full", "commandWindows": "full.exe", "timeout": 5, "async": true, "statusMessage": "s", "onFailure": "continue", "includeWorkspaceRoots": true, "additionalContextLimit": 0, "server": "ignored by command"},
    {"type": "command", "command": "nulls", "commandWindows": null, "timeout": null, "statusMessage": null, "onFailure": null, "additionalContextLimit": null}
  ]}],
  "Stop": [{"hooks": [
    {"type": "mcp_tool", "server": "s", "tool": "t", "input": {"k": [1, "a", {"n": 1.5}]}, "timeout": 2, "statusMessage": "m", "onFailure": "block", "includeWorkspaceRoots": true, "additionalContextLimit": 1, "command": "ignored by mcp_tool"},
    {"type": "mcp_tool", "server": "s", "tool": "no-input"},
    {"type": "prompt", "prompt": "anything"},
    {"type": "agent"}
  ]}],
  "SessionStart": [{}]
}}`)
	report := f.audit(client.Codex)
	if source := sourceState(t, report, f.userHooks); source.State != SourceRead || !report.Complete {
		t.Fatalf("source = %+v complete = %v, want every native field accepted", source, report.Complete)
	}
	if full := find(t, report, byCommand("full"), "command with every field"); full.Timeout == nil || *full.Timeout != 5 {
		t.Fatalf("full item = %+v", full)
	}
	if nulls := find(t, report, byCommand("nulls"), "command with null optionals"); nulls.Timeout != nil {
		t.Fatalf("null timeout kept as %v", *nulls.Timeout)
	}
	find(t, report, func(item Item) bool { return item.Tool == "no-input" }, "mcp_tool without input")
	// Codex parses prompt and agent handlers but skips them at load.
	absent(t, report, func(item Item) bool { return item.Type == TypePrompt || item.Type == TypeAgent }, "prompt or agent handler Codex never loads")
	skipped := 0
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "skipped-hook" && diagnostic.Path == f.userHooks {
			skipped++
		}
	}
	if skipped != 2 {
		t.Fatalf("diagnostics = %+v, want skipped-hook for the prompt and agent handlers", report.Diagnostics)
	}
}

// Round 2 S5: a manifest that names the default file makes it required.
func TestAuditClaudeExplicitDefaultHookFileIsRequired(t *testing.T) {
	f := newClaudeFixture(t)
	bark := filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")
	f.write(filepath.Join(bark, ".claude-plugin", "plugin.json"), `{"name": "bark-notify", "hooks": ["./hooks/hooks.json", "./hooks/claude.json"]}`)
	report := f.audit(client.Claude)

	defaultFile := filepath.Join(bark, "hooks", "hooks.json")
	if source := sourceState(t, report, defaultFile); source.State != SourceError || report.Complete {
		t.Fatalf("missing named default file = %+v complete = %v, want error", source, report.Complete)
	}
	find(t, report, byCommand("bark permission"), "surviving sibling hook file")
	reads := 0
	for _, source := range report.Sources {
		if source.Path == defaultFile {
			reads++
		}
	}
	if reads != 1 {
		t.Fatalf("default file recorded %d times, want once", reads)
	}

	f.write(defaultFile, `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "bark default"}]}]}}`)
	report = f.audit(client.Claude)
	find(t, report, byCommand("bark default"), "named default file read once")
}

// Round 2 S7: a null enabledPlugins entry is malformed, not false.
func TestAuditClaudeRejectsNullEnabledPlugins(t *testing.T) {
	f := newClaudeFixture(t)
	f.write(f.localSettings, `{"enabledPlugins": {"bark-notify@1st-cc-plugin": null}}`)
	report := f.audit(client.Claude)

	if source := sourceState(t, report, f.localSettings); source.State != SourceError || report.Complete {
		t.Fatalf("settings with a null enabledPlugins value = %+v complete = %v, want error", source, report.Complete)
	}
	assertState(t, find(t, report, byCommand("bark permission"), "plugin the user layer enables"), StateEnabled)
}
