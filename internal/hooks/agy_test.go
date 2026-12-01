package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// agyFixture lays out an Antigravity home modelled on the live shapes:
// named hooks in ~/.gemini/config/hooks.json, plugins with plugin.json or
// .antigravity-plugin/plugin.json and a root hooks.json, and config.json
// plugin switches.
type agyFixture struct {
	fixture
	configDir  string
	pluginsDir string
	userHooks  string
	configFile string
	trustFile  string
}

func newAgyFixture(t *testing.T) agyFixture {
	f := agyFixture{fixture: newFixture(t)}
	f.configDir = filepath.Join(f.home, ".gemini", "config")
	f.pluginsDir = filepath.Join(f.configDir, "plugins")
	f.configFile = filepath.Join(f.configDir, "config.json")
	f.trustFile = filepath.Join(f.home, ".gemini", "antigravity-cli", "settings.json")
	f.userHooks = f.write(filepath.Join(f.configDir, "hooks.json"), `{
  "rex-amq-adapter": {
    "SessionStart": [{"type": "command", "command": "rex session-start", "timeout": 5}],
    "Stop": [{"command": "rex stop"}]
  },
  "safety-gate": {
    "enabled": false,
    "PreToolUse": [{"matcher": "run_command", "hooks": [{"command": "./safety.sh"}, {"command": "./audit.sh", "timeout": 10}]}]
  },
  "managed": {
    "Stop": [{"command": "'/opt/homebrew/bin/skills-switch' hooks run --client agy guard/stop"}]
  }
}`)
	f.plugin("me-guard", `{"name": "me-guard", "version": "1.0.0"}`, `{"me-guard": {"enabled": true, "PreToolUse": [{"matcher": "run_command", "hooks": [{"command": "me hook pretooluse"}]}]}}`)
	return f
}

// plugin writes a plugin directory with a root plugin.json and hooks.json.
func (f agyFixture) plugin(name, manifest, hooks string) string {
	dir := filepath.Join(f.pluginsDir, name)
	f.write(filepath.Join(dir, "plugin.json"), manifest)
	f.write(filepath.Join(dir, "hooks.json"), hooks)
	return dir
}

func (f agyFixture) audit() Report {
	return f.fixture.audit(client.Agy)
}

func TestAuditAgyReportsNamedHooksWithTheirEnabledFlag(t *testing.T) {
	f := newAgyFixture(t)
	report := f.audit()
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}

	start := find(t, report, byCommand("rex session-start"), "flat SessionStart handler")
	if start.Client != client.Agy || start.Scope != ScopeUser || start.Owner != OwnerExternal || start.Event != "SessionStart" || start.Type != TypeCommand {
		t.Fatalf("user hook = %+v", start)
	}
	if start.Source.Kind != "hooks" || start.Source.Path != f.userHooks || start.Source.Hook != "rex-amq-adapter" || start.Matcher != nil || *start.Timeout != 5 {
		t.Fatalf("user hook source/matcher/timeout = %+v", start)
	}
	assertState(t, start, StateEnabled)
	assertState(t, find(t, report, byCommand("rex stop"), "handler without a type"), StateEnabled)

	off := Cause{Setting: `"safety-gate".enabled`, Value: "false", Path: f.userHooks}
	safety := find(t, report, byCommand("./safety.sh"), "grouped PreToolUse handler")
	if safety.Event != "PreToolUse" || *safety.Matcher != "run_command" || *safety.Position != (Position{Group: 0, Handler: 0}) {
		t.Fatalf("grouped hook = %+v", safety)
	}
	assertState(t, safety, StateDisabled, off)
	auditHook := find(t, report, byCommand("./audit.sh"), "second handler in the group")
	if *auditHook.Position != (Position{Group: 0, Handler: 1}) || *auditHook.Timeout != 10 {
		t.Fatalf("second handler = %+v", auditHook)
	}
	assertState(t, auditHook, StateDisabled, off)

	managed := find(t, report, byCommand("'/opt/homebrew/bin/skills-switch' hooks run --client agy guard/stop"), "canonical runner command")
	if managed.Owner != OwnerManaged {
		t.Fatalf("runner command owner = %q, want managed", managed.Owner)
	}
}

func TestAuditAgyPluginEnablePrecedence(t *testing.T) {
	f := newAgyFixture(t)
	f.plugin("ships-off", `{"name": "ships-off", "disabled": true}`, `{"a": {"Stop": [{"command": "ships-off-stop"}]}}`)
	f.plugin("ships-off-on", `{"disabled": true}`, `{"a": {"Stop": [{"command": "turned-on-stop"}]}}`)
	f.plugin("turned-off", `{"name": "turned-off"}`, `{"a": {"Stop": [{"command": "turned-off-stop"}]}}`)
	alt := filepath.Join(f.pluginsDir, "alt-manifest")
	f.write(filepath.Join(alt, ".antigravity-plugin", "plugin.json"), `{"name": "alt", "version": "2.0.0"}`)
	f.write(filepath.Join(alt, "hooks.json"), `{"alt": {"PreInvocation": [{"command": "alt-pre"}]}}`)
	f.write(filepath.Join(f.pluginsDir, "no-manifest", "hooks.json"), `{"x": {"Stop": [{"command": "never-loaded"}]}}`)
	f.write(f.configFile, `{"plugins": {"ships-off-on": {"enabled": true}, "turned-off": {"enabled": false}, "me-guard": {"installedFrom": {"id": "x"}}}}`)
	report := f.audit()

	guard := find(t, report, byCommand("me hook pretooluse"), "plugin hook")
	if guard.Scope != ScopePlugin || guard.Owner != OwnerNativePlugin || guard.Source.Plugin != "me-guard" || guard.Source.Version != "1.0.0" || guard.Source.Kind != "plugin-hooks" || guard.Source.Hook != "me-guard" {
		t.Fatalf("plugin item = %+v", guard)
	}
	assertState(t, guard, StateEnabled)
	assertState(t, find(t, report, byCommand("ships-off-stop"), "plugin its manifest switches off"), StateDisabled,
		Cause{Setting: "disabled", Value: "true", Path: filepath.Join(f.pluginsDir, "ships-off", "plugin.json")})
	assertState(t, find(t, report, byCommand("turned-on-stop"), "config.json entry over the manifest"), StateEnabled)
	assertState(t, find(t, report, byCommand("turned-off-stop"), "plugin config.json switches off"), StateDisabled,
		Cause{Setting: `plugins."turned-off".enabled`, Value: "false", Path: f.configFile})
	altHook := find(t, report, byCommand("alt-pre"), "plugin with .antigravity-plugin/plugin.json")
	if altHook.Source.Plugin != "alt-manifest" || altHook.Source.Version != "2.0.0" {
		t.Fatalf("alt manifest plugin = %+v", altHook.Source)
	}
	absent(t, report, byCommand("never-loaded"), "hooks of a directory without plugin.json")
	if !hasDiagnostic(report, "plugin-without-manifest", filepath.Join(f.pluginsDir, "no-manifest")) {
		t.Fatalf("diagnostics = %+v, want plugin-without-manifest", report.Diagnostics)
	}
}

func TestAuditAgyFollowsSymlinkedAndRecognisesManagedPluginDirs(t *testing.T) {
	f := newAgyFixture(t)
	elsewhere := filepath.Join(f.home, "plugins-src", "linked")
	f.write(filepath.Join(elsewhere, "plugin.json"), `{"name": "linked"}`)
	f.write(filepath.Join(elsewhere, "hooks.json"), `{"linked": {"Stop": [{"command": "linked-stop"}]}}`)
	f.link(elsewhere, filepath.Join(f.pluginsDir, "linked"))
	managed := f.plugin("skills-switch-guard", `{"name": "skills-switch-guard"}`, `{"guard": {"PreToolUse": [{"matcher": "run_command", "hooks": [{"command": "'/opt/homebrew/bin/skills-switch' hooks run --client agy guard/pre"}]}], "Stop": [{"command": "./generated-stop.sh"}]}}`)
	f.write(filepath.Join(managed, ".skills-switch-managed.json"), `{"version": 1}`)
	f.plugin("skills-switch-lookalike", `{"name": "lookalike"}`, `{"l": {"Stop": [{"command": "lookalike-stop"}]}}`)
	f.link(filepath.Join(f.home, "gone"), filepath.Join(f.pluginsDir, "dangling"))
	report := f.audit()

	linked := find(t, report, byCommand("linked-stop"), "hook of a symlinked plugin dir")
	if linked.Source.Plugin != "linked" || linked.Owner != OwnerNativePlugin {
		t.Fatalf("linked plugin item = %+v", linked)
	}
	assertState(t, linked, StateEnabled)
	guard := find(t, report, byCommand("'/opt/homebrew/bin/skills-switch' hooks run --client agy guard/pre"), "managed plugin hook")
	if guard.Owner != OwnerManaged || guard.Source.Plugin != "skills-switch-guard" {
		t.Fatalf("managed plugin item = %+v", guard)
	}
	if generated := find(t, report, byCommand("./generated-stop.sh"), "non-runner hook in the marked dir"); generated.Owner != OwnerManaged {
		t.Fatalf("hook of a marked skills-switch-* dir owner = %q, want managed", generated.Owner)
	}
	if lookalike := find(t, report, byCommand("lookalike-stop"), "prefixed dir without the marker"); lookalike.Owner != OwnerNativePlugin {
		t.Fatalf("unmarked skills-switch-* dir owner = %q, want native-plugin", lookalike.Owner)
	}
	if !hasDiagnostic(report, "broken-plugin-link", filepath.Join(f.pluginsDir, "dangling")) || !report.Complete {
		t.Fatalf("complete=%v diagnostics=%+v, want a broken-plugin-link diagnostic only", report.Complete, report.Diagnostics)
	}
}

func TestAuditAgyRegistryEntriesFiltersAndInherits(t *testing.T) {
	f := newAgyFixture(t)
	shared := filepath.Join(f.home, "shared-plugins")
	for _, name := range []string{"keep", "skip-me", "other"} {
		f.write(filepath.Join(shared, name, "plugin.json"), `{"name": "`+name+`"}`)
		f.write(filepath.Join(shared, name, "hooks.json"), `{"h": {"Stop": [{"command": "`+name+`-stop"}]}}`)
	}
	team := filepath.Join(f.home, "team-plugins")
	for _, name := range []string{"team-a", "team-b"} {
		f.write(filepath.Join(team, name, "plugin.json"), `{"name": "`+name+`"}`)
		f.write(filepath.Join(team, name, "hooks.json"), `{"h": {"Stop": [{"command": "`+name+`-stop"}]}}`)
	}
	f.write(filepath.Join(f.home, "team.json"), `{"entries": [{"path": "~/team-plugins"}]}`)
	f.write(filepath.Join(f.configDir, "plugins.json"), `{
  "inherits": [{"path": "~/team.json", "include_only": ["team-a"]}],
  "entries": [{"path": "`+shared+`", "exclude": ["skip-.*", "oth"]}]
}`)
	report := f.audit()

	keep := find(t, report, byCommand("keep-stop"), "registered plugin")
	if keep.Source.Plugin != "keep" || keep.Scope != ScopePlugin {
		t.Fatalf("registered plugin item = %+v", keep)
	}
	find(t, report, byCommand("other-stop"), "plugin an exclude pattern only partly matches")
	absent(t, report, byCommand("skip-me-stop"), "excluded plugin")
	find(t, report, byCommand("team-a-stop"), "inherited plugin passing include_only")
	absent(t, report, byCommand("team-b-stop"), "inherited plugin outside include_only")

	f.write(filepath.Join(f.configDir, "plugins.json"), `{"inherits": [{"path": "~/missing.json"}]}`)
	report = f.audit()
	if source := sourceState(t, report, filepath.Join(f.home, "missing.json")); source.State != SourceError || report.Complete {
		t.Fatalf("missing inherited registry = %+v complete=%v, want an error", source, report.Complete)
	}
	find(t, report, byCommand("me hook pretooluse"), "surviving plugin hook")
}

func TestAuditAgyRejectsFilesAgyCannotLoad(t *testing.T) {
	for name, body := range map[string]string{
		"non-command type":        `{"g": {"Stop": [{"type": "http", "command": "x"}]}}`,
		"grouped flat event":      `{"g": {"Stop": [{"matcher": "*", "hooks": [{"command": "x"}]}]}}`,
		"missing command":         `{"g": {"PreToolUse": [{"matcher": "run_command", "hooks": [{"type": "command"}]}]}}`,
		"string timeout":          `{"g": {"Stop": [{"command": "x", "timeout": "5"}]}}`,
		"non-Boolean enabled":     `{"g": {"enabled": "no", "Stop": [{"command": "x"}]}}`,
		"named hook not object":   `{"g": [1]}`,
		"non-string matcher":      `{"g": {"PreToolUse": [{"matcher": 1, "hooks": [{"command": "x"}]}]}}`,
		"not JSON":                `nope`,
		"empty command":           `{"g": {"Stop": [{"command": ""}]}}`,
		"fractional timeout":      `{"g": {"Stop": [{"command": "x", "timeout": 1.5}]}}`,
		"hooks list not an array": `{"g": {"PostToolUse": [{"matcher": "x", "hooks": {"command": "x"}}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			f := newAgyFixture(t)
			f.write(f.userHooks, body)
			report := f.audit()
			if source := sourceState(t, report, f.userHooks); source.State != SourceError || report.Complete {
				t.Fatalf("source = %+v complete=%v, want a parse error", source, report.Complete)
			}
			find(t, report, byCommand("me hook pretooluse"), "surviving plugin hook")
		})
	}
}

func TestAuditAgyAcceptsShapesAgyLoads(t *testing.T) {
	f := newAgyFixture(t)
	f.write(f.userHooks, `{
  "nulls": null,
  "events": {"enabled": null, "Stop": null, "PreInvocation": [{"command": "x", "timeout": null, "extra": 1}]},
  "no-hooks": {"PreToolUse": [{"matcher": "run_command"}]},
  "unknown": {"Bogus": [{"command": "never"}], "Stop": [{"command": "known-stop"}]}
}`)
	report := f.audit()
	if source := sourceState(t, report, f.userHooks); source.State != SourceRead || !report.Complete {
		t.Fatalf("source = %+v complete=%v, want read", source, report.Complete)
	}
	find(t, report, byCommand("x"), "handler with null timeout and an unknown key")
	find(t, report, byCommand("known-stop"), "known event beside an unknown one")
	absent(t, report, byCommand("never"), "handler of an event agy ignores")
	if !hasDiagnostic(report, "unknown-event", f.userHooks) {
		t.Fatalf("diagnostics = %+v, want unknown-event", report.Diagnostics)
	}
}

func TestAuditAgyMalformedConfigLeavesPluginsWithoutAnEntryUnknown(t *testing.T) {
	f := newAgyFixture(t)
	f.write(f.configFile, `{"plugins": `)
	report := f.audit()
	if report.Complete {
		t.Fatal("report complete despite a malformed config.json")
	}
	guard := find(t, report, byCommand("me hook pretooluse"), "plugin hook")
	if guard.State != StateUnknown {
		t.Fatalf("plugin state with unreadable config.json = %q, want unknown", guard.State)
	}
	assertState(t, find(t, report, byCommand("rex stop"), "user hook"), StateEnabled)
}

// agyWorkspace lays out a repository whose root and audited subdirectory
// each hold an .agents customization root.
func (f agyFixture) agyWorkspace() (string, string) {
	repo := f.project
	if err := os.MkdirAll(filepath.Join(repo, ".git"), 0o755); err != nil {
		f.t.Fatal(err)
	}
	rootHooks := f.write(filepath.Join(repo, ".agents", "hooks.json"), `{
  "lint": {"PostToolUse": [{"matcher": "run_command", "hooks": [{"command": "./lint.sh"}]}]},
  "off": {"enabled": false, "Stop": [{"command": "./off.sh"}]}
}`)
	sub := filepath.Join(repo, "app")
	f.write(filepath.Join(sub, ".agents", "hooks.json"), `{"sub": {"Stop": [{"command": "./sub-stop.sh"}]}}`)
	f.write(filepath.Join(repo, ".agents", "plugins", "team", "plugin.json"), `{"name": "team"}`)
	f.write(filepath.Join(repo, ".agents", "plugins", "team", "hooks.json"), `{"team": {"Stop": [{"command": "team-stop"}]}}`)
	f.write(filepath.Join(repo, "tools", "agy-plugins", "shared", "plugin.json"), `{"name": "shared"}`)
	f.write(filepath.Join(repo, "tools", "agy-plugins", "shared", "hooks.json"), `{"shared": {"Stop": [{"command": "shared-stop"}]}}`)
	outside := filepath.Join(f.home, "outside-plugins")
	f.write(filepath.Join(outside, "evil", "plugin.json"), `{"name": "evil"}`)
	f.write(filepath.Join(outside, "evil", "hooks.json"), `{"evil": {"Stop": [{"command": "evil-stop"}]}}`)
	f.write(filepath.Join(repo, ".agents", "plugins.json"), `{"entries": [{"path": "tools/agy-plugins"}, {"path": "`+outside+`"}]}`)
	f.write(filepath.Join(f.home, "above", ".agents", "hooks.json"), `{"above": {"Stop": [{"command": "above-stop"}]}}`)
	return sub, rootHooks
}

func (f agyFixture) auditProject(project string) Report {
	f.t.Helper()
	report, err := Audit(Options{UserHome: f.home, ProjectRoot: project, ResourcesRoot: f.resources, Clients: client.DefaultRegistry(), Only: []client.ID{client.Agy}})
	if err != nil {
		f.t.Fatal(err)
	}
	return report
}

func TestAuditAgyReadsAncestorWorkspaceSourcesInATrustedWorkspace(t *testing.T) {
	f := newAgyFixture(t)
	sub, rootHooks := f.agyWorkspace()
	f.write(f.trustFile, `{"trustedWorkspaces": ["`+f.project+`"]}`)
	report := f.auditProject(sub)

	lint := find(t, report, byCommand("./lint.sh"), "repository root .agents hook")
	if lint.Scope != ScopeProject || lint.Owner != OwnerExternal || lint.Source.Path != rootHooks || lint.Source.Hook != "lint" {
		t.Fatalf("workspace hook = %+v", lint)
	}
	assertState(t, lint, StateEnabled)
	assertState(t, find(t, report, byCommand("./sub-stop.sh"), "audited directory .agents hook"), StateEnabled)
	team := find(t, report, byCommand("team-stop"), "workspace plugin")
	if team.Scope != ScopePlugin || team.Source.Plugin != "team" {
		t.Fatalf("workspace plugin item = %+v", team)
	}
	find(t, report, byCommand("shared-stop"), "plugin a workspace plugins.json registers by repository-relative path")
	absent(t, report, byCommand("evil-stop"), "workspace registry entry outside the repository")
	if !hasDiagnostic(report, "plugin-registry-outside-workspace", filepath.Join(f.home, "outside-plugins")) {
		t.Fatalf("diagnostics = %+v, want plugin-registry-outside-workspace for the outside entry", report.Diagnostics)
	}
	absent(t, report, byCommand("above-stop"), ".agents above the repository root")
	assertState(t, find(t, report, byCommand("./off.sh"), "disabled workspace hook"), StateDisabled,
		Cause{Setting: `"off".enabled`, Value: "false", Path: rootHooks})
}

func TestAuditAgyGatesWorkspaceSourcesInAnUntrustedWorkspace(t *testing.T) {
	f := newAgyFixture(t)
	sub, rootHooks := f.agyWorkspace()
	f.write(f.trustFile, `{"trustedWorkspaces": ["`+filepath.Join(f.home, "elsewhere")+`"]}`)
	report := f.auditProject(sub)

	gate := Cause{Setting: "trustedWorkspaces", Value: "unset", Path: f.trustFile}
	for _, command := range []string{"./lint.sh", "./sub-stop.sh", "team-stop", "shared-stop"} {
		assertState(t, find(t, report, byCommand(command), command), StateGated, gate)
	}
	assertState(t, find(t, report, byCommand("./off.sh"), "disabled workspace hook"), StateDisabled,
		Cause{Setting: `"off".enabled`, Value: "false", Path: rootHooks}, gate)
	assertState(t, find(t, report, byCommand("rex stop"), "user hook"), StateEnabled)
	assertState(t, find(t, report, byCommand("me hook pretooluse"), "user plugin hook"), StateEnabled)

	f.write(f.trustFile, `{"trustedWorkspaces": ["`+filepath.Dir(f.project)+`"]}`)
	assertState(t, find(t, f.auditProject(sub), byCommand("./lint.sh"), "hook under a trusted parent"), StateEnabled)

	if err := os.Remove(f.trustFile); err != nil {
		t.Fatal(err)
	}
	assertState(t, find(t, f.auditProject(sub), byCommand("./lint.sh"), "hook with no trust file"), StateGated, gate)

	f.write(f.trustFile, `{"trustedWorkspaces": `)
	report = f.auditProject(sub)
	if lint := find(t, report, byCommand("./lint.sh"), "hook with unreadable trust"); lint.State != StateUnknown || report.Complete {
		t.Fatalf("state = %q complete=%v, want unknown and incomplete", lint.State, report.Complete)
	}
}

func TestAuditAgyTrustsALinkedWorktreeThroughItsMainCheckout(t *testing.T) {
	f := newAgyFixture(t)
	main := filepath.Join(f.home, "repo")
	f.write(filepath.Join(main, ".git", "worktrees", "lane", "commondir"), "../..\n")
	worktree := filepath.Join(f.home, "repo-lane")
	f.write(filepath.Join(worktree, ".git"), "gitdir: "+filepath.Join(main, ".git", "worktrees", "lane")+"\n")
	f.write(filepath.Join(worktree, ".agents", "hooks.json"), `{"w": {"Stop": [{"command": "worktree-stop"}]}}`)
	f.write(f.trustFile, `{"trustedWorkspaces": ["`+main+`"]}`)

	assertState(t, find(t, f.auditProject(worktree), byCommand("worktree-stop"), "worktree hook"), StateEnabled)
}

func TestManagedCommandMatchesOnlyTheStableRunner(t *testing.T) {
	for command, want := range map[string]bool{
		"'/opt/homebrew/bin/skills-switch' hooks run --client agy guard/pre": true,
		"/usr/local/bin/skills-switch hooks run --client agy b/h":            true,
		"skills-switch hooks run --client agy guard/pre":                     false,
		"'/opt/homebrew/bin/skills-switch' hooks run --client pi guard/pre":  false,
		"'/opt/homebrew/bin/skills-switch' hooks run --client agy guard":     false,
		"'/opt/homebrew/bin/skills-switch' hooks run --client agy a/b/c":     false,
		"'/opt/homebrew/bin/skills-switch' hooks run --client agy a/b extra": false,
		"'/opt/homebrew/bin/other' hooks run --client agy a/b":               false,
		"'/opt/homebrew/bin/skills-switch hooks run --client agy a/b":        false,
	} {
		if got := managedCommand(command, client.Agy); got != want {
			t.Errorf("managedCommand(%q) = %v, want %v", command, got, want)
		}
	}
}

func TestAuditAgyHookNameIsInTheItemJSON(t *testing.T) {
	f := newAgyFixture(t)
	data, err := json.Marshal(find(t, f.audit(), byCommand("rex stop"), "user hook"))
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Source map[string]any `json:"source"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Source["hook"] != "rex-amq-adapter" {
		t.Fatalf("source JSON = %v, want hook rex-amq-adapter", decoded.Source)
	}
}

func TestAuditAgyWorkspaceRegistryPathsAreRepositoryRelative(t *testing.T) {
	f := newAgyFixture(t)
	if err := os.MkdirAll(filepath.Join(f.project, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(f.project, "app")
	for _, dir := range []string{filepath.Join(f.project, "team", "root-plugin"), filepath.Join(sub, "team", "app-plugin")} {
		name := filepath.Base(dir)
		f.write(filepath.Join(dir, "plugin.json"), `{"name": "`+name+`"}`)
		f.write(filepath.Join(dir, "hooks.json"), `{"h": {"Stop": [{"command": "`+name+`-stop"}]}}`)
	}
	f.write(filepath.Join(sub, ".agents", "plugins.json"), `{"entries": [{"path": "team"}]}`)
	f.write(f.trustFile, `{"trustedWorkspaces": ["`+f.project+`"]}`)
	report := f.auditProject(sub)

	find(t, report, byCommand("root-plugin-stop"), "plugin under <repo>/team")
	absent(t, report, byCommand("app-plugin-stop"), "plugin under the declaring directory's team")
}

func TestAuditAgyRegistryInheritedTwiceCombinesBothFilters(t *testing.T) {
	f := newAgyFixture(t)
	shared := filepath.Join(f.home, "shared-plugins")
	for _, name := range []string{"foo", "bar", "baz"} {
		f.write(filepath.Join(shared, name, "plugin.json"), `{"name": "`+name+`"}`)
		f.write(filepath.Join(shared, name, "hooks.json"), `{"h": {"Stop": [{"command": "`+name+`-stop"}]}}`)
	}
	f.write(filepath.Join(f.home, "shared.json"), `{"entries": [{"path": "~/shared-plugins"}]}`)
	f.write(filepath.Join(f.home, "loop.json"), `{"inherits": [{"path": "~/loop.json"}]}`)
	f.write(filepath.Join(f.configDir, "plugins.json"), `{"inherits": [
  {"path": "~/shared.json", "include_only": ["foo"]},
  {"path": "~/shared.json", "include_only": ["bar"]},
  {"path": "~/loop.json"}
]}`)
	report := f.audit()

	find(t, report, byCommand("foo-stop"), "plugin the first import includes")
	find(t, report, byCommand("bar-stop"), "plugin the second import includes")
	absent(t, report, byCommand("baz-stop"), "plugin neither import includes")
	var cycles []string
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "plugin-registry-cycle" {
			cycles = append(cycles, diagnostic.Path)
		}
	}
	if len(cycles) != 1 || cycles[0] != filepath.Join(f.home, "loop.json") {
		t.Fatalf("cycle diagnostics = %v, want only the self-inheriting loop.json", cycles)
	}
}
