package hooks

import (
	"cmp"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// The cases in this file name the hooks Codex loads from a layout. The audit
// must list the same ones, and TestCodexLoadsTheHooksTheCasesName asks the
// pinned Codex whether the cases are right.

func stopHook(command string) string {
	return fmt.Sprintf(`{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": %q}]}]}}`, command)
}

// agentManifest is an Agent Plugins manifest with more top-level fields.
func agentManifest(fields string) string {
	return `{"$schema": "https://agent-plugins.org/schemas/1.0.0/plugin.schema.json", "name": "demo"` + fields + `}`
}

type codexPluginCase struct {
	name  string
	files map[string]string // a value "-> x" makes a symlink to x
	want  []string          // hook keys without the plugin ID
}

const (
	defaultFileKey = "hooks/hooks.json:stop:0:0"
	namedFileKey   = "hooks/named.json:stop:0:0"
	inlineKey      = "plugin.json#hooks[0]:stop:0:0"
)

var codexPluginCases = []codexPluginCase{
	// Where the manifest is.
	{name: "codex-manifest", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo"}`}, want: []string{defaultFileKey}},
	{name: "claude-manifest", files: map[string]string{".claude-plugin/plugin.json": `{"name": "demo"}`}, want: []string{defaultFileKey}},
	{name: "claude-manifest-path", files: map[string]string{".claude-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/named.json"}`}, want: []string{namedFileKey}},
	{name: "claude-manifest-inline", files: map[string]string{".claude-plugin/plugin.json": `{"name": "demo", "hooks": ` + stopHook("inline") + `}`}, want: []string{inlineKey}},
	{name: "cursor-manifest", files: map[string]string{".cursor-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/named.json"}`}, want: []string{namedFileKey}},
	{name: "codex-before-claude", files: map[string]string{
		".codex-plugin/plugin.json":  `{"name": "demo", "hooks": "./hooks/named.json"}`,
		".claude-plugin/plugin.json": `{"name": "demo", "hooks": ` + stopHook("inline") + `}`,
	}, want: []string{namedFileKey}},
	{name: "claude-beside-empty-codex-folder", files: map[string]string{
		".codex-plugin/README.md":    "no manifest\n",
		".claude-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/named.json"}`,
	}, want: []string{namedFileKey}},
	{name: "no-manifest", files: map[string]string{}},
	{name: "codex-folder-is-a-file", files: map[string]string{".codex-plugin": "", ".claude-plugin/plugin.json": `{"name": "demo"}`}},
	{name: "codex-manifest-is-a-folder", files: map[string]string{".codex-plugin/plugin.json/x": "", ".claude-plugin/plugin.json": `{"name": "demo"}`}},

	// The Agent Plugins manifest in the plugin's root.
	{name: "agent-without-hooks", files: map[string]string{"plugin.json": agentManifest("")}},
	{name: "agent-top-level-hooks", files: map[string]string{"plugin.json": agentManifest(`, "hooks": "./hooks/named.json"`)}},
	{name: "agent-path", files: map[string]string{"plugin.json": agentManifest(`, "extensions": {"com.openai": {"hooks": "./hooks/named.json"}}`)}, want: []string{namedFileKey}},
	{name: "agent-inline", files: map[string]string{"plugin.json": agentManifest(`, "extensions": {"com.openai": {"hooks": ` + stopHook("inline") + `}}`)}, want: []string{inlineKey}},
	{name: "agent-useless-hooks", files: map[string]string{"plugin.json": agentManifest(`, "extensions": {"com.openai": {"hooks": 7}}`)}},
	{name: "agent-before-codex", files: map[string]string{
		"plugin.json":               agentManifest(`, "extensions": {"com.openai": {"hooks": "./hooks/named.json"}}`),
		".codex-plugin/plugin.json": `{"name": "demo", "hooks": ` + stopHook("inline") + `}`,
	}, want: []string{namedFileKey}},
	{name: "agent-ignores-codex-hooks", files: map[string]string{
		"plugin.json":               agentManifest(""),
		".codex-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/named.json"}`,
	}},
	{name: "agent-other-version", files: map[string]string{
		"plugin.json":               strings.Replace(agentManifest(""), "1.0.0", "9.0.0", 1),
		".codex-plugin/plugin.json": `{"name": "demo"}`,
	}},
	{name: "agent-bad-name", files: map[string]string{
		"plugin.json": strings.Replace(agentManifest(`, "extensions": {"com.openai": {"hooks": "./hooks/named.json"}}`), `"demo"`, `"Demo"`, 1),
	}},
	{name: "agent-null-version", files: map[string]string{
		"plugin.json": agentManifest(`, "version": null, "extensions": {"com.openai": {"hooks": "./hooks/named.json"}}`),
	}},
	{name: "agent-unknown-author-field", files: map[string]string{
		"plugin.json": agentManifest(`, "author": {"name": "a", "x": 1}, "extensions": {"com.openai": {"hooks": "./hooks/named.json"}}`),
	}},
	{name: "agent-mistyped-extension", files: map[string]string{
		"plugin.json": agentManifest(`, "extensions": {"com.openai": {"apps": 7, "hooks": "./hooks/named.json"}}`),
	}},
	{name: "agent-unknown-field", files: map[string]string{
		"plugin.json": agentManifest(`, "x": 1, "extensions": {"com.openai": {"hooks": "./hooks/named.json"}}`),
	}, want: []string{namedFileKey}},
	{name: "agent-path-is-a-link", files: map[string]string{
		"plugin.json":       agentManifest(`, "extensions": {"com.openai": {"hooks": "./hooks/linked.json"}}`),
		"hooks/linked.json": "-> named.json",
	}},
	{name: "other-root-manifest", files: map[string]string{
		"plugin.json":               `{"name": "demo", "version": "1.0.0"}`,
		".codex-plugin/plugin.json": `{"name": "demo"}`,
	}, want: []string{defaultFileKey}},
	{name: "root-manifest-is-a-folder", files: map[string]string{"plugin.json/x": "", ".codex-plugin/plugin.json": `{"name": "demo"}`}},

	// What the manifest says.
	{name: "not-json", files: map[string]string{".codex-plugin/plugin.json": `{"name": `}},
	{name: "mistyped-version", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "version": 1}`}},
	{name: "null-name", files: map[string]string{".codex-plugin/plugin.json": `{"name": null}`}},
	{name: "null-keyword", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "keywords": [null]}`}},
	{name: "mistyped-interface", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "interface": {"logo": 1}}`}},
	{name: "mistyped-skills", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "skills": 1, "mcpServers": 1, "interface": {"defaultPrompt": 1}}`}, want: []string{defaultFileKey}},
	{name: "other-case-key", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "Hooks": "./hooks/named.json", "Version": 1}`}, want: []string{defaultFileKey}},
	{name: "path-with-dot", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/./named.json"}`}, want: []string{namedFileKey}},
	{name: "path-with-empty-part", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks//named.json"}`}, want: []string{namedFileKey}},
	// Codex cannot fingerprint a plugin that holds a link, and skips its hooks.
	{name: "path-is-a-link", files: map[string]string{
		".codex-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/linked.json"}`,
		"hooks/linked.json":         "-> named.json",
	}},
	{name: "path-with-parent", files: map[string]string{".codex-plugin/plugin.json": `{"name": "demo", "hooks": "./hooks/../hooks/named.json"}`}, want: []string{defaultFileKey}},
}

// codexProjectCase is a project in a folder of its own, in which one folder is
// trusted.
type codexProjectCase struct {
	name    string
	files   map[string]string // relative to the case's folder
	project string
	trusted string   // "repo" when empty
	want    []string // commands of the project hooks that load
}

const gitHead = "ref: refs/heads/main\n"

// linkedWorktree is a repository in repo/ with a worktree in lane/ that was
// registered at registered.
func linkedWorktree(registered string) map[string]string {
	return map[string]string{
		"repo/.git/HEAD":                     gitHead,
		"repo/.git/worktrees/lane/HEAD":      gitHead,
		"repo/.git/worktrees/lane/commondir": "../..\n",
		"repo/.git/worktrees/lane/gitdir":    registered + "/.git\n",
		"repo/.codex/hooks.json":             stopHook("repo"),
		"lane/.git":                          "gitdir: ../repo/.git/worktrees/lane\n",
		"lane/.codex/hooks.json":             stopHook("lane"),
	}
}

var codexProjectCases = []codexProjectCase{
	{name: "git-folder", project: "repo/sub", files: map[string]string{
		"repo/.git/HEAD":             gitHead,
		"repo/.codex/hooks.json":     stopHook("repo"),
		"repo/sub/.codex/hooks.json": stopHook("sub"),
	}, want: []string{"repo", "sub"}},
	{name: "git-folder-without-head", project: "repo/sub", files: map[string]string{
		"repo/.git/HEAD":             gitHead,
		"repo/.codex/hooks.json":     stopHook("repo"),
		"repo/sub/.git/config":       "",
		"repo/sub/.codex/hooks.json": stopHook("sub"),
	}, want: []string{"repo", "sub"}},
	{name: "nested-repository", project: "repo/sub", files: map[string]string{
		"repo/.git/HEAD":             gitHead,
		"repo/.codex/hooks.json":     stopHook("repo"),
		"repo/sub/.git/HEAD":         gitHead,
		"repo/sub/.codex/hooks.json": stopHook("sub"),
	}},
	{name: "git-file-that-leads-nowhere", project: "repo/sub", files: map[string]string{
		"repo/.git/HEAD":             gitHead,
		"repo/.codex/hooks.json":     stopHook("repo"),
		"repo/sub/.git":              "gitdir: gone\n",
		"repo/sub/.codex/hooks.json": stopHook("sub"),
	}},
	{name: "dangling-git-link", project: "repo/sub", files: map[string]string{
		"repo/.git/HEAD":             gitHead,
		"repo/.codex/hooks.json":     stopHook("repo"),
		"repo/sub/.git":              "-> gone",
		"repo/sub/.codex/hooks.json": stopHook("sub"),
	}, want: []string{"repo", "sub"}},
	{name: "git-link-to-a-folder-without-head", project: "repo/sub", files: map[string]string{
		"repo/.git/HEAD":             gitHead,
		"repo/.codex/hooks.json":     stopHook("repo"),
		"repo/empty/x":               "",
		"repo/sub/.git":              "-> ../empty",
		"repo/sub/.codex/hooks.json": stopHook("sub"),
	}, want: []string{"repo", "sub"}},
	{name: "linked-worktree", project: "lane", files: linkedWorktree("../../../../lane"), want: []string{"repo"}},
	{name: "linked-worktree-trusted-itself", project: "lane", trusted: "lane", files: linkedWorktree("../../../../lane"), want: []string{"repo"}},
	{name: "linked-worktree-moved-by-hand", project: "lane", files: linkedWorktree("../../../../elsewhere")},
	{name: "linked-worktree-moved-by-hand-trusted-itself", project: "lane", trusted: "lane", files: linkedWorktree("../../../../elsewhere"), want: []string{"lane"}},
}

// codexSources is a home with every plugin case installed, and a folder with
// every project case.
type codexSources struct {
	fixture
	projects string
}

func newCodexSources(t *testing.T) codexSources {
	t.Helper()
	root := canonical(t.TempDir())
	s := codexSources{fixture: fixture{t: t, home: filepath.Join(root, "home")}, projects: filepath.Join(root, "projects")}
	put := func(root, relative, content string) {
		path := filepath.Join(root, filepath.FromSlash(relative))
		if target, isLink := strings.CutPrefix(content, "-> "); isLink {
			s.link(target, path)
			return
		}
		s.write(path, content)
	}
	var config strings.Builder
	for _, tt := range codexPluginCases {
		plugin := filepath.Join(s.home, ".codex", "plugins", "cache", "mkt", tt.name, "1.0.0")
		put(plugin, "hooks/hooks.json", stopHook("default file"))
		put(plugin, "hooks/named.json", stopHook("named file"))
		for relative, content := range tt.files {
			put(plugin, relative, content)
		}
		fmt.Fprintf(&config, "[plugins.\"%s@mkt\"]\nenabled = true\n", tt.name)
	}
	for _, tt := range codexProjectCases {
		for relative, content := range tt.files {
			put(filepath.Join(s.projects, tt.name), relative, content)
		}
		fmt.Fprintf(&config, "[projects.%q]\ntrust_level = \"trusted\"\n", filepath.Join(s.projects, tt.name, cmp.Or(tt.trusted, "repo")))
	}
	s.write(filepath.Join(s.home, ".codex", "config.toml"), config.String())
	return s
}

func (s codexSources) project(tt codexProjectCase) string {
	return filepath.Join(s.projects, tt.name, filepath.FromSlash(tt.project))
}

// loaded returns the hooks the audit reports as loaded for a project: plugin
// hooks by plugin and key, and the commands of project hooks.
func (s codexSources) loaded(project string) (map[string][]string, []string) {
	s.t.Helper()
	report, err := Audit(Options{UserHome: s.home, ProjectRoot: project, Clients: client.DefaultRegistry(), Only: []client.ID{client.Codex}})
	if err != nil {
		s.t.Fatal(err)
	}
	plugins, commands := map[string][]string{}, []string{}
	for _, item := range report.Items {
		switch {
		case item.State != StateEnabled:
		case item.Scope == ScopePlugin:
			plugin, key, _ := strings.Cut(item.Trust.Key, "@mkt:")
			plugins[plugin] = append(plugins[plugin], key)
		case item.Scope == ScopeProject:
			commands = append(commands, item.Command)
		}
	}
	sort.Strings(commands)
	return plugins, commands
}

func TestAuditCodexListsTheHooksCodexLoads(t *testing.T) {
	s := newCodexSources(t)
	plugins, _ := s.loaded("")
	for _, tt := range codexPluginCases {
		t.Run("plugin/"+tt.name, func(t *testing.T) {
			if got := plugins[tt.name]; !slices.Equal(got, tt.want) {
				t.Fatalf("audit lists %q, Codex loads %q", got, tt.want)
			}
		})
	}
	for _, tt := range codexProjectCases {
		t.Run("project/"+tt.name, func(t *testing.T) {
			if _, got := s.loaded(s.project(tt)); !slices.Equal(got, tt.want) {
				t.Fatalf("audit lists %q, Codex loads %q", got, tt.want)
			}
		})
	}
}

// TestCodexLoadsTheHooksTheCasesName checks the cases against the pinned
// Codex itself.
func TestCodexLoadsTheHooksTheCasesName(t *testing.T) {
	codex := requireCodex(t)
	s := newCodexSources(t)
	projects := make([]string, len(codexProjectCases))
	for index, tt := range codexProjectCases {
		projects[index] = s.project(tt)
	}
	listed := codexHooksLists(t, codex, s.home, projects)
	plugins := map[string][]string{}
	for key := range listed[projects[0]] {
		if plugin, rest, isPlugin := strings.Cut(key, "@mkt:"); isPlugin {
			plugins[plugin] = append(plugins[plugin], rest)
		}
	}
	for _, tt := range codexPluginCases {
		if got := plugins[tt.name]; !slices.Equal(got, tt.want) {
			t.Errorf("plugin %s: Codex loads %q, the case says %q", tt.name, got, tt.want)
		}
	}
	for index, tt := range codexProjectCases {
		var got []string
		for key, hook := range listed[projects[index]] {
			if !strings.Contains(key, "@mkt:") {
				got = append(got, hook.Command)
			}
		}
		sort.Strings(got)
		if !slices.Equal(got, tt.want) {
			t.Errorf("project %s: Codex loads %q, the case says %q", tt.name, got, tt.want)
		}
	}
}

// A plugin Codex loads nothing of is not left out in silence: without a usable
// manifest it is a diagnostic, and a manifest Codex refuses is an error.
func TestAuditCodexSaysWhyAPluginDoesNotLoad(t *testing.T) {
	f := newCodexFixture(t)
	if err := os.RemoveAll(filepath.Join(f.bark, ".codex-plugin")); err != nil {
		t.Fatal(err)
	}
	report := f.audit(client.Codex)
	if !report.Complete || !hasDiagnostic(report, "plugin-not-loaded", f.bark) {
		t.Fatalf("complete = %v, diagnostics = %+v, want plugin-not-loaded for %s", report.Complete, report.Diagnostics, f.bark)
	}
	if !hasDiagnostic(report, "stale-hook-state", f.userConfig) {
		t.Fatalf("diagnostics = %+v, want the approval of a hook that no longer loads called stale", report.Diagnostics)
	}

	manifest := f.write(filepath.Join(f.bark, "plugin.json"), agentManifest(`, "version": null`))
	report = f.audit(client.Codex)
	if source := sourceState(t, report, manifest); source.State != SourceError || report.Complete {
		t.Fatalf("refused manifest = %+v complete = %v, want an error", source, report.Complete)
	}
	if hasDiagnostic(report, "stale-hook-state", f.userConfig) {
		t.Fatal("an approval was called stale although its plugin's manifest has an error")
	}
}
