package hooks

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// claudeFixture lays out a Claude Code home modelled on the live shapes:
// settings layers, installed_plugins.json, a plugin whose hooks come from
// its manifest, a module-only plugin, and an extra cached version.
type claudeFixture struct {
	fixture
	userSettings    string
	projectSettings string
	localSettings   string
	cache           string
}

func newClaudeFixture(t *testing.T) claudeFixture {
	f := claudeFixture{fixture: newFixture(t)}
	claudeDir := filepath.Join(f.home, ".claude")
	f.cache = filepath.Join(claudeDir, "plugins", "cache")
	f.userSettings = f.write(filepath.Join(claudeDir, "settings.json"), `{
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "rtk hook claude"}]},
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "me hook pretooluse"}, {"type": "http", "url": "https://hooks.invalid/pre"}]}
    ],
    "Stop": [{"hooks": [{"type": "command", "command": "user-stop", "timeout": 3}]}]
  },
  "enabledPlugins": {
    "bark-notify@1st-cc-plugin": true,
    "tidy-chat@1st-cc-plugin": true,
    "clarify@1st-cc-plugin": false
  }
}`)
	f.write(filepath.Join(f.home, ".claude.json"), `{"projects": {"`+canonical(f.project)+`": {"hasTrustDialogAccepted": true}}}`)
	f.projectSettings = f.write(filepath.Join(f.project, ".claude", "settings.json"), `{
  "hooks": {"SessionStart": [{"matcher": "startup", "hooks": [{"type": "command", "command": "project-start"}]}]}
}`)
	f.localSettings = f.write(filepath.Join(f.project, ".claude", "settings.local.json"), `{
  "hooks": {"UserPromptSubmit": [{"hooks": [{"type": "prompt", "command": "local-prompt"}]}]}
}`)
	bark := filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")
	f.write(filepath.Join(bark, ".claude-plugin", "plugin.json"), `{"name": "bark-notify", "version": "0.3.0", "hooks": "./hooks/claude.json"}`)
	f.write(filepath.Join(bark, "hooks", "claude.json"), `{"hooks": {"PermissionRequest": [{"hooks": [{"type": "command", "command": "bark permission", "timeout": 8}]}]}}`)
	tidy := filepath.Join(f.cache, "1st-cc-plugin", "tidy-chat", "0.6.0")
	f.write(filepath.Join(tidy, "hooks", "hooks.json"), `{ "modules": ["./register.tsx"] }`)
	f.write(filepath.Join(f.cache, "1st-cc-plugin", "tidy-chat", "0.5.0", "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "stale-tidy"}]}]}}`)
	clarify := filepath.Join(f.cache, "1st-cc-plugin", "clarify", "1.0.0")
	f.write(filepath.Join(clarify, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "clarify-stop"}]}]}}`)
	elsewhere := filepath.Join(f.cache, "1st-cc-plugin", "elsewhere", "1.0.0")
	f.write(filepath.Join(elsewhere, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "other-project"}]}]}}`)
	unnamed := filepath.Join(f.cache, "1st-cc-plugin", "unnamed", "1.0.0")
	f.write(filepath.Join(unnamed, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "unnamed-stop"}]}]}}`)
	f.write(filepath.Join(claudeDir, "plugins", "installed_plugins.json"), `{
  "version": 2,
  "plugins": {
    "bark-notify@1st-cc-plugin": [{"scope": "user", "installPath": "`+bark+`", "version": "0.3.0"}],
    "tidy-chat@1st-cc-plugin": [{"scope": "user", "installPath": "`+tidy+`", "version": "0.6.0"}],
    "clarify@1st-cc-plugin": [{"scope": "user", "installPath": "`+clarify+`", "version": "1.0.0"}],
    "elsewhere@1st-cc-plugin": [{"scope": "project", "projectPath": "/somewhere/else", "installPath": "`+elsewhere+`", "version": "1.0.0"}],
    "unnamed@1st-cc-plugin": [{"scope": "user", "installPath": "`+unnamed+`", "version": "1.0.0"}]
  }
}`)
	return f
}

func TestAuditClaudeReportsSettingsLayersWithPositions(t *testing.T) {
	f := newClaudeFixture(t)
	report := f.audit(client.Claude)
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}

	me := find(t, report, byCommand("me hook pretooluse"), "second PreToolUse group")
	if me.Scope != ScopeUser || me.Event != "PreToolUse" || *me.Matcher != "Bash" || *me.Position != (Position{Group: 1, Handler: 0}) || me.Owner != OwnerExternal || me.Type != TypeCommand {
		t.Fatalf("user PreToolUse item = %+v", me)
	}
	assertState(t, me, StateEnabled)
	http := find(t, report, func(item Item) bool { return item.URL == "https://hooks.invalid/pre" }, "http handler")
	if http.Type != TypeHTTP || *http.Position != (Position{Group: 1, Handler: 1}) {
		t.Fatalf("http item = %+v", http)
	}
	stop := find(t, report, byCommand("user-stop"), "user Stop")
	if stop.Timeout == nil || *stop.Timeout != 3 || stop.Matcher != nil {
		t.Fatalf("user Stop item = %+v", stop)
	}
	project := find(t, report, byCommand("project-start"), "project SessionStart")
	if project.Scope != ScopeProject || project.Source.Path != f.projectSettings {
		t.Fatalf("project item = %+v", project)
	}
	local := find(t, report, byCommand("local-prompt"), "local UserPromptSubmit")
	if local.Scope != ScopeLocal || local.Source.Path != f.localSettings || local.Type != TypePrompt {
		t.Fatalf("local item = %+v", local)
	}
}

func TestAuditClaudeReportsActivePluginHooksAndModules(t *testing.T) {
	f := newClaudeFixture(t)
	report := f.audit(client.Claude)

	bark := find(t, report, byCommand("bark permission"), "manifest-declared plugin hook")
	if bark.Scope != ScopePlugin || bark.Owner != OwnerNativePlugin || bark.Source.Plugin != "bark-notify@1st-cc-plugin" || bark.Source.Version != "0.3.0" || bark.Event != "PermissionRequest" {
		t.Fatalf("plugin item = %+v", bark)
	}
	if !strings.HasSuffix(bark.Source.Path, filepath.Join("hooks", "claude.json")) {
		t.Fatalf("plugin item source = %q, want the manifest's hooks file", bark.Source.Path)
	}
	assertState(t, bark, StateEnabled)

	module := find(t, report, byCommand("./register.tsx"), "module entry")
	if module.Type != TypeModule || module.Event != EventUnknown || module.Position != nil || module.Source.Version != "0.6.0" {
		t.Fatalf("module item = %+v", module)
	}
	assertState(t, module, StateEnabled)
}

func TestAuditClaudeDisablesPluginsOffOrMissingInEnabledPlugins(t *testing.T) {
	f := newClaudeFixture(t)
	report := f.audit(client.Claude)

	assertState(t, find(t, report, byCommand("clarify-stop"), "plugin set false"), StateDisabled,
		Cause{Setting: `enabledPlugins["clarify@1st-cc-plugin"]`, Value: "false", Path: f.userSettings})
	assertState(t, find(t, report, byCommand("unnamed-stop"), "plugin no layer names"), StateDisabled,
		Cause{Setting: `enabledPlugins["unnamed@1st-cc-plugin"]`, Value: "unset", Path: f.userSettings})
	absent(t, report, byCommand("other-project"), "plugin installed for another project")
}

func TestAuditClaudeMoreSpecificEnabledPluginsLayerWins(t *testing.T) {
	f := newClaudeFixture(t)
	f.write(f.localSettings, `{"enabledPlugins": {"bark-notify@1st-cc-plugin": false, "clarify@1st-cc-plugin": true}}`)
	report := f.audit(client.Claude)

	assertState(t, find(t, report, byCommand("bark permission"), "plugin the local layer turns off"), StateDisabled,
		Cause{Setting: `enabledPlugins["bark-notify@1st-cc-plugin"]`, Value: "false", Path: f.localSettings})
	assertState(t, find(t, report, byCommand("clarify-stop"), "plugin the local layer turns on"), StateEnabled)
}

func TestAuditClaudeReportsCacheOnlyVersionsAsDiagnostics(t *testing.T) {
	f := newClaudeFixture(t)
	report := f.audit(client.Claude)

	absent(t, report, byCommand("stale-tidy"), "hook from a cache-only version")
	stale := filepath.Join(f.cache, "1st-cc-plugin", "tidy-chat", "0.5.0")
	var found bool
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "cache-only-version" && diagnostic.Path == stale {
			found = true
		}
		if diagnostic.Path == filepath.Join(f.cache, "1st-cc-plugin", "tidy-chat", "0.6.0") {
			t.Fatalf("active version reported as cache-only: %+v", diagnostic)
		}
	}
	if !found {
		t.Fatalf("diagnostics = %+v, want cache-only-version for %s", report.Diagnostics, stale)
	}
}

func TestAuditClaudeDisableAllHooksTurnsEveryHookOff(t *testing.T) {
	f := newClaudeFixture(t)
	f.write(f.projectSettings, `{"disableAllHooks": true, "hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "project-start"}]}]}}`)
	report := f.audit(client.Claude)

	kill := Cause{Setting: "disableAllHooks", Value: "true", Path: f.projectSettings}
	for _, command := range []string{"rtk hook claude", "project-start", "local-prompt", "bark permission", "./register.tsx"} {
		assertState(t, find(t, report, byCommand(command), command), StateDisabled, kill)
	}

	f.write(f.localSettings, `{"disableAllHooks": false}`)
	report = f.audit(client.Claude)
	assertState(t, find(t, report, byCommand("rtk hook claude"), "hook after local override"), StateEnabled)
}

func TestAuditClaudeMalformedSettingsKeepsSurvivingRows(t *testing.T) {
	f := newClaudeFixture(t)
	f.write(f.projectSettings, `{"hooks": {"SessionStart": [`)
	report := f.audit(client.Claude)

	if report.Complete {
		t.Fatal("report complete despite a malformed settings file")
	}
	if source := sourceState(t, report, f.projectSettings); source.State != SourceError || source.Error == "" {
		t.Fatalf("malformed source = %+v, want error state with a message", source)
	}
	find(t, report, byCommand("rtk hook claude"), "surviving user hook")
	find(t, report, byCommand("local-prompt"), "surviving local hook")
	find(t, report, byCommand("bark permission"), "surviving plugin hook")
	absent(t, report, byCommand("project-start"), "row from the malformed file")
}
