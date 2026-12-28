package hooks

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

func TestItemGateKeepsAnExplicitDisable(t *testing.T) {
	off := Cause{Setting: "enabled", Value: "false", Path: "/a"}
	trust := Cause{Setting: "trust", Value: "unset", Path: "/b"}

	enabled := Item{State: StateEnabled}
	enabled.gate(trust)
	assertState(t, enabled, StateGated, trust)

	disabled := Item{State: StateEnabled}
	disabled.disable(off)
	disabled.gate(trust)
	assertState(t, disabled, StateDisabled, off, trust)

	gated := Item{State: StateEnabled}
	gated.gate(trust)
	gated.disable(off)
	assertState(t, gated, StateDisabled, trust, off)

	gated.markUnknown()
	if gated.State != StateDisabled {
		t.Fatalf("markUnknown changed a known state to %q", gated.State)
	}
}

func TestAuditClaudeGatesProjectHooksInAnUntrustedWorkspace(t *testing.T) {
	f := newClaudeFixture(t)
	global := filepath.Join(f.home, ".claude.json")
	project := canonical(f.project)
	f.write(global, `{"projects": {"`+project+`": {"hasTrustDialogAccepted": false}}}`)
	f.write(f.projectSettings, `{"enabledPlugins": {"clarify@1st-cc-plugin": false}, "hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "project-start"}]}]}}`)
	local := filepath.Join(f.cache, "1st-cc-plugin", "local-only", "1.0.0")
	f.write(filepath.Join(local, "hooks", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "local-plugin-stop"}]}]}}`)
	f.write(filepath.Join(f.home, ".claude", "plugins", "installed_plugins.json"), `{"version": 2, "plugins": {
  "bark-notify@1st-cc-plugin": [{"scope": "user", "installPath": "`+filepath.Join(f.cache, "1st-cc-plugin", "bark-notify", "0.3.0")+`", "version": "0.3.0"}],
  "local-only@1st-cc-plugin": [{"scope": "local", "projectPath": "`+f.project+`", "installPath": "`+local+`", "version": "1.0.0"}]
}}`)
	f.write(f.localSettings, `{"enabledPlugins": {"local-only@1st-cc-plugin": true}, "hooks": {"UserPromptSubmit": [{"hooks": [{"type": "prompt", "command": "local-prompt"}]}]}}`)
	report := f.audit(client.Claude)

	gate := Cause{Setting: fmt.Sprintf("projects[%q].hasTrustDialogAccepted", project), Value: "false", Path: global}
	assertState(t, find(t, report, byCommand("project-start"), "project settings hook"), StateGated, gate)
	assertState(t, find(t, report, byCommand("local-prompt"), "local settings hook"), StateGated, gate)
	assertState(t, find(t, report, byCommand("local-plugin-stop"), "plugin installed for the project"), StateGated, gate)
	assertState(t, find(t, report, byCommand("rtk hook claude"), "user settings hook"), StateEnabled)
	assertState(t, find(t, report, byCommand("bark permission"), "user-scope plugin"), StateEnabled)

	f.write(f.projectSettings, `{"disableAllHooks": true, "hooks": {"SessionStart": [{"hooks": [{"type": "command", "command": "project-start"}]}]}}`)
	report = f.audit(client.Claude)
	kill := Cause{Setting: "disableAllHooks", Value: "true", Path: f.projectSettings}
	assertState(t, find(t, report, byCommand("project-start"), "killed and gated project hook"), StateDisabled, kill, gate)
}

func TestAuditClaudeWorkspaceTrustLookup(t *testing.T) {
	f := newClaudeFixture(t)
	global := filepath.Join(f.home, ".claude.json")
	repo := canonical(f.project)
	if err := os.MkdirAll(filepath.Join(f.project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(f.project, "app")
	f.write(filepath.Join(sub, ".claude", "settings.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sub-stop"}]}]}}`)
	auditSub := func() Report {
		report, err := Audit(Options{UserHome: f.home, ProjectRoot: sub, Clients: client.DefaultRegistry(), Only: []client.ID{client.Claude}})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}

	f.write(global, `{"projects": {"`+repo+`": {"hasTrustDialogAccepted": true}}}`)
	assertState(t, find(t, auditSub(), byCommand("sub-stop"), "hook below a trusted repository root"), StateEnabled)

	f.write(global, `{"projects": {"`+filepath.Dir(repo)+`": {"hasTrustDialogAccepted": true}}}`)
	assertState(t, find(t, auditSub(), byCommand("sub-stop"), "hook whose trust is recorded above the Git root"), StateGated,
		Cause{Setting: fmt.Sprintf("projects[%q].hasTrustDialogAccepted", canonical(sub)), Value: "unset", Path: global})

	legacy := f.write(filepath.Join(f.home, ".claude", ".config.json"), `{"projects": {"`+canonical(sub)+`": {"hasTrustDialogAccepted": true}}}`)
	assertState(t, find(t, auditSub(), byCommand("sub-stop"), "hook trusted in the legacy global config"), StateEnabled)
	if err := os.Remove(legacy); err != nil {
		t.Fatal(err)
	}

	f.write(global, `{"projects": `)
	report := auditSub()
	if item := find(t, report, byCommand("sub-stop"), "hook with unreadable trust"); item.State != StateUnknown || report.Complete {
		t.Fatalf("state = %q complete=%v, want unknown and incomplete", item.State, report.Complete)
	}
	assertState(t, find(t, report, byCommand("rtk hook claude"), "user hook with unreadable trust"), StateEnabled)
}

func TestAuditCodexGatesProjectLayerInAnUntrustedProject(t *testing.T) {
	f := newCodexFixture(t)
	project := canonical(f.project)
	untrusted := `
[projects."` + project + `"]
trust_level = "untrusted"
`
	f.write(f.userConfig, untrusted+`
[hooks.state."`+f.projectHooks+`:stop:0:0"]
enabled = false
`)
	f.write(f.projectConfig, `[features]
hooks = false

[[hooks.UserPromptSubmit]]
[[hooks.UserPromptSubmit.hooks]]
type = "command"
command = "project-inline"
`)
	report := f.audit(client.Codex)

	gate := Cause{Setting: fmt.Sprintf("projects.%q.trust_level", project), Value: "untrusted", Path: f.userConfig}
	assertState(t, find(t, report, byCommand("project-inline"), "project inline hook"), StateGated, gate)
	assertState(t, find(t, report, byCommand("project-stop"), "project hook switched off in hooks.state"), StateDisabled,
		Cause{Setting: `hooks.state."` + f.projectHooks + `:stop:0:0".enabled`, Value: "false", Path: f.userConfig}, gate)
	assertState(t, find(t, report, byCommand("rtk hook codex"), "user hook, untouched by the untrusted project's features.hooks"), StateEnabled)

	f.write(f.userConfig, "")
	assertState(t, find(t, f.audit(client.Codex), byCommand("project-inline"), "project with no trust entry"), StateGated,
		Cause{Setting: fmt.Sprintf("projects.%q.trust_level", project), Value: "unset", Path: f.userConfig})
}

func TestAuditCodexProjectTrustLookup(t *testing.T) {
	f := newCodexFixture(t)
	f.write(filepath.Join(f.project, ".git", "HEAD"), "ref: refs/heads/main\n")
	sub := filepath.Join(f.project, "app")
	f.write(filepath.Join(sub, ".codex", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sub-stop"}]}]}}`)
	auditSub := func() Report {
		report, err := Audit(Options{UserHome: f.home, ProjectRoot: sub, Clients: client.DefaultRegistry(), Only: []client.ID{client.Codex}})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}

	f.write(f.userConfig, "[projects.\""+canonical(f.project)+"\"]\ntrust_level = \"trusted\"\n")
	assertState(t, find(t, auditSub(), byCommand("sub-stop"), "hook under a trusted project root"), StateEnabled)

	f.write(filepath.Join(sub, ".marker"), "")
	f.write(f.userConfig, "project_root_markers = [\".marker\"]\n[projects.\""+canonical(f.project)+"\"]\ntrust_level = \"trusted\"\n")
	assertState(t, find(t, auditSub(), byCommand("sub-stop"), "hook whose project root marker sits below the trusted repo"), StateEnabled)

	f.write(f.userConfig, "[projects.\""+canonical(sub)+"\"]\ntrust_level = \"untrusted\"\n[projects.\""+canonical(f.project)+"\"]\ntrust_level = \"trusted\"\n")
	assertState(t, find(t, auditSub(), byCommand("sub-stop"), "hook in an untrusted directory of a trusted repo"), StateGated,
		Cause{Setting: fmt.Sprintf("projects.%q.trust_level", canonical(sub)), Value: "untrusted", Path: f.userConfig})

	f.write(f.userConfig, "[projects.\""+canonical(f.project)+"\"]\ntrust_level = \"maybe\"\n")
	report := auditSub()
	if item := find(t, report, byCommand("sub-stop"), "hook with an invalid trust level"); item.State != StateUnknown || report.Complete {
		t.Fatalf("state = %q complete=%v, want unknown and incomplete", item.State, report.Complete)
	}
}

// TestAuditCodexLinkedWorktreeTakesHooksFromTheMainCheckout pins how
// Codex 0.180.0 loads a linked worktree's project layer: trust and
// [features] from the worktree's own .codex, hook declarations (hooks.json
// and inline config.toml hooks) from the main checkout's matching folder.
func TestAuditCodexLinkedWorktreeTakesHooksFromTheMainCheckout(t *testing.T) {
	f := newCodexFixture(t)
	main := filepath.Join(f.home, "repo")
	f.write(filepath.Join(main, ".git", "worktrees", "lane", "commondir"), "../..\n")
	mainHooks := f.write(filepath.Join(main, ".codex", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "main-stop"}]}]}}`)
	mainConfig := f.write(filepath.Join(main, ".codex", "config.toml"), "[features]\nhooks = false\n\n[[hooks.SessionStart]]\n[[hooks.SessionStart.hooks]]\ntype = \"command\"\ncommand = \"main-inline-start\"\n")
	worktree := filepath.Join(f.home, "repo-lane")
	f.write(filepath.Join(worktree, ".git"), "gitdir: "+filepath.Join(main, ".git", "worktrees", "lane")+"\n")
	f.write(filepath.Join(main, ".git", "worktrees", "lane", "gitdir"), filepath.Join(worktree, ".git")+"\n")
	f.write(filepath.Join(worktree, ".codex", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "worktree-stop"}]}]}}`)
	worktreeConfig := f.write(filepath.Join(worktree, ".codex", "config.toml"), "[[hooks.Stop]]\n[[hooks.Stop.hooks]]\ntype = \"command\"\ncommand = \"worktree-inline\"\n")
	auditWorktree := func() Report {
		report, err := Audit(Options{UserHome: f.home, ProjectRoot: worktree, Clients: client.DefaultRegistry(), Only: []client.ID{client.Codex}})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}

	f.write(f.userConfig, "[projects.\""+canonical(main)+"\"]\ntrust_level = \"trusted\"\n")
	report := auditWorktree()
	stop := find(t, report, byCommand("main-stop"), "main checkout hooks.json hook")
	if stop.Scope != ScopeProject || stop.Source.Path != mainHooks || stop.Trust.Key != mainHooks+":stop:0:0" {
		t.Fatalf("mapped hook = %+v trust %+v", stop, stop.Trust)
	}
	assertState(t, stop, StateEnabled)
	inline := find(t, report, byCommand("main-inline-start"), "main checkout inline hook")
	if inline.Source.Path != mainConfig || inline.Trust.Key != mainConfig+":session_start:0:0" {
		t.Fatalf("mapped inline hook = %+v trust %+v", inline, inline.Trust)
	}
	assertState(t, inline, StateEnabled)
	absent(t, report, byCommand("worktree-stop"), "worktree-local hooks.json hook")
	absent(t, report, byCommand("worktree-inline"), "worktree-local inline hook")
	assertState(t, find(t, report, byCommand("rtk hook codex"), "user hook, untouched by the main checkout's features.hooks"), StateEnabled)

	f.write(worktreeConfig, "[features]\nhooks = false\n")
	kill := Cause{Setting: "features.hooks", Value: "false", Path: worktreeConfig}
	assertState(t, find(t, auditWorktree(), byCommand("main-stop"), "mapped hook under the worktree's features.hooks"), StateDisabled, kill)

	f.write(f.userConfig, "[projects.\""+canonical(worktree)+"\"]\ntrust_level = \"untrusted\"\n[projects.\""+canonical(main)+"\"]\ntrust_level = \"trusted\"\n")
	gate := Cause{Setting: fmt.Sprintf("projects.%q.trust_level", canonical(worktree)), Value: "untrusted", Path: f.userConfig}
	report = auditWorktree()
	assertState(t, find(t, report, byCommand("main-stop"), "mapped hook of an untrusted worktree layer"), StateGated, gate)
	assertState(t, find(t, report, byCommand("main-inline-start"), "mapped inline hook of an untrusted worktree layer"), StateGated, gate)
}

// TestAuditUntrustedProjectGatesProjectSourcesAcrossClients holds every
// client's project sources in one untrusted project and checks that each
// reports them gated with its own trust setting, while user sources run.
func TestAuditUntrustedProjectGatesProjectSourcesAcrossClients(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.project, ".claude", "settings.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "claude-project"}]}]}}`)
	f.write(filepath.Join(f.project, ".codex", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "codex-project"}]}]}}`)
	f.write(filepath.Join(f.project, ".agents", "hooks.json"), `{"p": {"Stop": [{"command": "agy-project"}]}}`)
	f.write(filepath.Join(f.project, ".pi", "extensions", "pi-project.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.home, ".claude", "settings.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "claude-user"}]}]}}`)
	f.write(filepath.Join(f.home, ".gemini", "config", "hooks.json"), `{"u": {"Stop": [{"command": "agy-user"}]}}`)
	f.write(filepath.Join(f.home, ".pi", "agent", "extensions", "pi-user.ts"), "export default () => {}\n")
	report := f.audit()

	project := canonical(f.project)
	for command, cause := range map[string]Cause{
		"claude-project": {Setting: fmt.Sprintf("projects[%q].hasTrustDialogAccepted", project), Value: "unset", Path: filepath.Join(f.home, ".claude.json")},
		"codex-project":  {Setting: fmt.Sprintf("projects.%q.trust_level", project), Value: "unset", Path: filepath.Join(f.home, ".codex", "config.toml")},
		"agy-project":    {Setting: "trustedWorkspaces", Value: "unset", Path: filepath.Join(f.home, ".gemini", "antigravity-cli", "settings.json")},
	} {
		assertState(t, find(t, report, byCommand(command), command), StateGated, cause)
	}
	pi := find(t, report, byPath(filepath.Join(f.project, ".pi", "extensions", "pi-project.ts")), "Pi project extension")
	assertState(t, pi, StateGated, Cause{Setting: fmt.Sprintf("%q", project), Value: "unset", Path: filepath.Join(f.home, ".pi", "agent", "trust.json")})
	for _, command := range []string{"claude-user", "agy-user"} {
		assertState(t, find(t, report, byCommand(command), command), StateEnabled)
	}
	assertState(t, find(t, report, byPath(filepath.Join(f.home, ".pi", "agent", "extensions", "pi-user.ts")), "Pi user extension"), StateEnabled)
	if !report.Complete {
		t.Fatalf("missing trust stores made the report incomplete: %+v", report.Sources)
	}
}

func TestAuditCodexReadsEveryProjectLayerFromTheProjectRoot(t *testing.T) {
	f := newCodexFixture(t)
	f.write(filepath.Join(f.project, ".git", "HEAD"), "ref: refs/heads/main\n")
	sub := filepath.Join(f.project, "app")
	rootConfig := f.write(filepath.Join(f.project, ".codex", "config.toml"), "[features]\nhooks = false\n")
	f.write(filepath.Join(filepath.Dir(f.project), ".codex", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "above-root"}]}]}}`)
	subHooks := f.write(filepath.Join(sub, ".codex", "hooks.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "sub-stop"}]}]}}`)
	f.write(f.userConfig, "[projects.\""+canonical(f.project)+"\"]\ntrust_level = \"trusted\"\n")
	auditSub := func() Report {
		report, err := Audit(Options{UserHome: f.home, ProjectRoot: sub, Clients: client.DefaultRegistry(), Only: []client.ID{client.Codex}})
		if err != nil {
			t.Fatal(err)
		}
		return report
	}

	kill := Cause{Setting: "features.hooks", Value: "false", Path: rootConfig}
	report := auditSub()
	root := find(t, report, byCommand("project-stop"), "trusted root layer hook")
	if root.Scope != ScopeProject || root.Source.Path != f.projectHooks {
		t.Fatalf("root layer hook = %+v", root)
	}
	assertState(t, root, StateDisabled, kill)
	assertState(t, find(t, report, byCommand("sub-stop"), "nested layer hook"), StateDisabled, kill)
	assertState(t, find(t, report, byCommand("rtk hook codex"), "user hook under the root layer's features.hooks"), StateDisabled, kill)

	f.write(filepath.Join(sub, ".codex", "config.toml"), "[features]\nhooks = true\n")
	report = auditSub()
	assertState(t, find(t, report, byCommand("rtk hook codex"), "user hook after the closer layer re-enables hooks"), StateEnabled)
	if item := find(t, report, byCommand("sub-stop"), "nested hook"); item.Source.Path != subHooks {
		t.Fatalf("nested hook source = %q", item.Source.Path)
	}

	f.write(f.userConfig, "[projects.\""+canonical(f.project)+"\"]\ntrust_level = \"trusted\"\n[projects.\""+canonical(sub)+"\"]\ntrust_level = \"untrusted\"\n")
	report = auditSub()
	gate := Cause{Setting: fmt.Sprintf("projects.%q.trust_level", canonical(sub)), Value: "untrusted", Path: f.userConfig}
	assertState(t, find(t, report, byCommand("sub-stop"), "hook of an untrusted nested layer"), StateDisabled, kill, gate)
	assertState(t, find(t, report, byCommand("project-stop"), "hook of the trusted root layer"), StateDisabled, kill)
	absent(t, report, byCommand("above-root"), "layer above the project root")
}
