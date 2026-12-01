package hooks

import (
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// codexFixture lays out a Codex home modelled on the live shapes: a user
// hooks.json, a config.toml with [features], inline hooks, [hooks.state],
// and [plugins], the bundled browser plugin's inline mcp_tool hooks, and a
// plugin whose manifest points at a hooks file.
type codexFixture struct {
	fixture
	userHooks     string
	userConfig    string
	projectHooks  string
	projectConfig string
	browser       string
	bark          string
}

func newCodexFixture(t *testing.T) codexFixture {
	f := codexFixture{fixture: newFixture(t)}
	codexHome := filepath.Join(f.home, ".codex")
	f.userHooks = f.write(filepath.Join(codexHome, "hooks.json"), `{
  "hooks": {
    "PreToolUse": [
      {"hooks": [{"command": "rtk hook codex", "type": "command"}], "matcher": "Bash"},
      {"hooks": [{"command": "me hook pretooluse", "type": "command"}], "matcher": "Bash"}
    ],
    "SessionEnd": [{"hooks": [{"type": "command", "command": "user-session-end", "timeout": 3}]}]
  }
}`)
	f.projectHooks = f.write(filepath.Join(f.project, ".codex", "hooks.json"), `{
  "hooks": {"Stop": [{"hooks": [{"type": "command", "command": "project-stop"}]}]}
}`)
	f.projectConfig = f.write(filepath.Join(f.project, ".codex", "config.toml"), `
[[hooks.UserPromptSubmit]]
[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = "project-inline"
`)
	f.browser = filepath.Join(codexHome, "plugins", "cache", "openai-bundled", "browser", "26.1027.61615")
	f.write(filepath.Join(f.browser, ".codex-plugin", "plugin.json"), `{
  "version": "26.1027.61615",
  "name": "browser",
  "hooks": {"hooks": {
    "Stop": [{"hooks": [{"type": "mcp_tool", "server": "node_repl", "tool": "turn_ended", "input": {"session_id": "${session_id}"}}]}],
    "SubagentStop": [{"hooks": [{"type": "mcp_tool", "server": "node_repl", "tool": "turn_ended"}]}]
  }}
}`)
	f.bark = filepath.Join(codexHome, "plugins", "cache", "1st-cc-plugin", "bark-notify", "0.3.0")
	f.write(filepath.Join(f.bark, ".codex-plugin", "plugin.json"), `{"name": "bark-notify", "version": "0.3.0", "hooks": "./hooks/codex.json"}`)
	f.write(filepath.Join(f.bark, "hooks", "codex.json"), `{
  "hooks": {"PermissionRequest": [{"hooks": [{"type": "command", "command": "bark codex", "timeout": 8}]}]}
}`)
	f.write(filepath.Join(f.bark, "hooks.json"), `{"bark-notify": {"Stop": [{"type": "command", "command": "agy-shaped"}]}}`)
	f.userConfig = f.write(filepath.Join(codexHome, "config.toml"), `
[features]
hooks = true

[[hooks.SessionStart]]
matcher = "startup"
[[hooks.SessionStart.hooks]]
type = "command"
command = "user-inline-start"
timeout = 5

[plugins."browser@openai-bundled"]
enabled = true

[plugins."bark-notify@1st-cc-plugin"]
enabled = true

[plugins."missing@nowhere"]
enabled = true

[hooks.state]

[hooks.state."`+f.userHooks+`:pre_tool_use:0:0"]
trusted_hash = "sha256:be6c"

[hooks.state."`+f.userHooks+`:session_end:0:0"]
trusted_hash = "sha256:1fa9"
enabled = false

[hooks.state."bark-notify@1st-cc-plugin:hooks/codex.json:permission_request:0:0"]
trusted_hash = "sha256:78e0"
trusted_content_hash = "sha256:e109"
`)
	return f
}

func TestAuditCodexReportsHooksJSONWithTrustKeys(t *testing.T) {
	f := newCodexFixture(t)
	report := f.audit(client.Codex)
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}

	rtk := find(t, report, byCommand("rtk hook codex"), "approved PreToolUse hook")
	if rtk.Scope != ScopeUser || rtk.Owner != OwnerExternal || *rtk.Position != (Position{Group: 0, Handler: 0}) || *rtk.Matcher != "Bash" {
		t.Fatalf("user hook = %+v", rtk)
	}
	if want := (Trust{Key: f.userHooks + ":pre_tool_use:0:0", Status: TrustUnknown}); *rtk.Trust != want {
		t.Fatalf("approved hook trust = %+v, want %+v", *rtk.Trust, want)
	}
	assertState(t, rtk, StateEnabled)

	me := find(t, report, byCommand("me hook pretooluse"), "unapproved PreToolUse hook")
	if want := (Trust{Key: f.userHooks + ":pre_tool_use:1:0", Status: TrustUntrusted}); *me.Trust != want {
		t.Fatalf("unapproved hook trust = %+v, want %+v", *me.Trust, want)
	}

	project := find(t, report, byCommand("project-stop"), "project hooks.json hook")
	if project.Scope != ScopeProject || project.Trust.Key != f.projectHooks+":stop:0:0" || project.Trust.Status != TrustUntrusted {
		t.Fatalf("project hook = %+v trust %+v", project, project.Trust)
	}
}

func TestAuditCodexHooksStateEnabledFalseDisables(t *testing.T) {
	f := newCodexFixture(t)
	report := f.audit(client.Codex)

	key := f.userHooks + ":session_end:0:0"
	assertState(t, find(t, report, byCommand("user-session-end"), "hook switched off in hooks.state"), StateDisabled,
		Cause{Setting: `hooks.state."` + key + `".enabled`, Value: "false", Path: f.userConfig})
}

func TestAuditCodexReportsInlineConfigHooks(t *testing.T) {
	f := newCodexFixture(t)
	report := f.audit(client.Codex)

	user := find(t, report, byCommand("user-inline-start"), "user inline hook")
	if user.Scope != ScopeUser || user.Source.Kind != "config" || user.Source.Path != f.userConfig || *user.Matcher != "startup" || *user.Timeout != 5 {
		t.Fatalf("user inline hook = %+v", user)
	}
	if want := (Trust{Key: f.userConfig + ":session_start:0:0", Status: TrustUntrusted}); *user.Trust != want {
		t.Fatalf("user inline trust = %+v, want %+v", *user.Trust, want)
	}
	project := find(t, report, byCommand("project-inline"), "project inline hook")
	if project.Scope != ScopeProject || project.Source.Path != f.projectConfig || project.Trust.Key != f.projectConfig+":user_prompt_submit:0:0" {
		t.Fatalf("project inline hook = %+v trust %+v", project, project.Trust)
	}
}

func TestAuditCodexReportsBundledInlineMCPToolPluginHooks(t *testing.T) {
	f := newCodexFixture(t)
	report := f.audit(client.Codex)

	stop := find(t, report, func(item Item) bool {
		return item.Source.Plugin == "browser@openai-bundled" && item.Event == "Stop"
	}, "browser Stop hook")
	if stop.Type != TypeMCPTool || stop.Server != "node_repl" || stop.Tool != "turn_ended" || stop.Scope != ScopePlugin || stop.Owner != OwnerNativePlugin {
		t.Fatalf("browser mcp_tool hook = %+v", stop)
	}
	if stop.Source.Version != "26.1027.61615" || stop.Source.Kind != "plugin-manifest" {
		t.Fatalf("browser hook source = %+v", stop.Source)
	}
	if stop.Trust == nil || stop.Trust.Status != TrustUnknown {
		t.Fatalf("browser hook trust = %+v, want unknown until plugin trust parity", stop.Trust)
	}
	assertState(t, stop, StateEnabled)
	find(t, report, func(item Item) bool {
		return item.Source.Plugin == "browser@openai-bundled" && item.Event == "SubagentStop"
	}, "browser SubagentStop hook")
}

func TestAuditCodexReportsPluginHookFileWithPluginTrustKey(t *testing.T) {
	f := newCodexFixture(t)
	report := f.audit(client.Codex)

	bark := find(t, report, byCommand("bark codex"), "plugin hook file")
	if bark.Source.Path != filepath.Join(f.bark, "hooks", "codex.json") || bark.Source.Version != "0.3.0" {
		t.Fatalf("bark hook source = %+v", bark.Source)
	}
	if want := (Trust{Key: "bark-notify@1st-cc-plugin:hooks/codex.json:permission_request:0:0", Status: TrustUnknown}); *bark.Trust != want {
		t.Fatalf("bark trust = %+v, want %+v", *bark.Trust, want)
	}
	absent(t, report, byCommand("agy-shaped"), "hook from a file the manifest does not name")

	var missing bool
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "plugin-missing" {
			missing = true
		}
	}
	if !missing {
		t.Fatalf("diagnostics = %+v, want plugin-missing for missing@nowhere", report.Diagnostics)
	}
}

func TestAuditCodexPluginDisabledInConfig(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.userConfig, `
[plugins."browser@openai-bundled"]
enabled = false
`)
	report := f.audit(client.Codex)

	for _, item := range report.Items {
		if item.Source.Plugin != "browser@openai-bundled" {
			continue
		}
		assertState(t, item, StateDisabled, Cause{Setting: `plugins."browser@openai-bundled".enabled`, Value: "false", Path: f.userConfig})
	}
}

func TestAuditCodexFeaturesHooksFalseDisablesEverything(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.projectConfig, "[features]\nhooks = false\n")
	report := f.audit(client.Codex)

	kill := Cause{Setting: "features.hooks", Value: "false", Path: f.projectConfig}
	for _, command := range []string{"rtk hook codex", "project-stop", "user-inline-start", "bark codex"} {
		assertState(t, find(t, report, byCommand(command), command), StateDisabled, kill)
	}
}

func TestAuditCodexReportsLegacyProjection(t *testing.T) {
	f := newCodexFixture(t)
	ssot := f.write(filepath.Join(f.resources, "hooks", "codex-only", "notify.sh"), "#!/bin/sh\n")
	link := filepath.Join(f.project, ".codex", "hooks", "notify.sh")
	f.link(ssot, link)
	report := f.audit(client.Codex)

	item := find(t, report, func(item Item) bool { return item.Source.Path == link }, "Codex legacy projection")
	if item.Owner != OwnerLegacyProjection || item.Client != client.Codex {
		t.Fatalf("legacy projection = %+v", item)
	}
}

func TestAuditCodexMalformedTOMLKeepsSurvivingRows(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.projectConfig, "[[hooks.Stop]\ncommand = ")
	report := f.audit(client.Codex)

	if report.Complete {
		t.Fatal("report complete despite a malformed project config.toml")
	}
	if source := sourceState(t, report, f.projectConfig); source.State != SourceError || source.Error == "" {
		t.Fatalf("malformed source = %+v, want error with a message", source)
	}
	find(t, report, byCommand("rtk hook codex"), "surviving user hook")
	find(t, report, byCommand("project-stop"), "surviving project hooks.json hook")
	find(t, report, byCommand("user-inline-start"), "surviving user inline hook")
	absent(t, report, byCommand("project-inline"), "row from the malformed file")
}

func TestAuditCodexMalformedUserConfigLeavesStateUnknown(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.userConfig, "[features\n")
	report := f.audit(client.Codex)

	if report.Complete {
		t.Fatal("report complete despite a malformed user config.toml")
	}
	rtk := find(t, report, byCommand("rtk hook codex"), "surviving user hook")
	if rtk.State != StateUnknown || rtk.Trust.Status != TrustUnknown {
		t.Fatalf("hook with unreadable approvals = state %q trust %+v, want unknown", rtk.State, rtk.Trust)
	}
}

func TestAuditCodexMalformedHooksJSONKeepsSurvivingRows(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.userHooks, `{"hooks": `)
	report := f.audit(client.Codex)

	if report.Complete {
		t.Fatal("report complete despite a malformed hooks.json")
	}
	absent(t, report, byCommand("rtk hook codex"), "row from the malformed file")
	find(t, report, byCommand("project-stop"), "surviving project hook")
	find(t, report, byCommand("bark codex"), "surviving plugin hook")
}

func TestCodexPluginRootPrefersLatestLink(t *testing.T) {
	f := newCodexFixture(t)
	chrome := filepath.Join(f.home, ".codex", "plugins", "cache", "openai-bundled", "chrome")
	f.write(filepath.Join(chrome, "1.0.0", "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "old-chrome"}]}]}}`)
	f.write(filepath.Join(chrome, "2.0.0", "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "new-chrome"}]}]}}`)
	f.link(filepath.Join(chrome, "2.0.0"), filepath.Join(chrome, "latest"))
	f.write(f.userConfig, "[plugins.\"chrome@openai-bundled\"]\nenabled = true\n")
	report := f.audit(client.Codex)

	newest := find(t, report, byCommand("new-chrome"), "hook from the latest version")
	if newest.Source.Version != "2.0.0" {
		t.Fatalf("latest version = %q, want 2.0.0", newest.Source.Version)
	}
	absent(t, report, byCommand("old-chrome"), "hook from a superseded version")
}

func TestSnakeCaseMatchesCodexEventLabels(t *testing.T) {
	for event, label := range map[string]string{
		"PreToolUse":        "pre_tool_use",
		"PermissionRequest": "permission_request",
		"SessionStart":      "session_start",
		"UserPromptSubmit":  "user_prompt_submit",
		"SubagentStop":      "subagent_stop",
		"Stop":              "stop",
	} {
		if got := snakeCase(event); got != label {
			t.Fatalf("snakeCase(%q) = %q, want %q", event, got, label)
		}
	}
}
