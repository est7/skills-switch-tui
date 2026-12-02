package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// bundleSpec describes one bundle a test lays out: its handlers' argv and
// fallbacks, and the events each adapter's fragment binds them to.
type bundleSpec struct {
	id       string
	handlers []Handler
	// events maps each adapter to the events its fragment lists every
	// handler under; a Pi adapter lists them as piCallbacks instead.
	events      map[client.UserHooksAdapter][]string
	piEnforcing bool
}

// writeBundle writes spec under resources and returns the bundle dir.
func writeBundle(t *testing.T, resources string, spec bundleSpec) string {
	t.Helper()
	dir := filepath.Join(BundlesRoot(resources), spec.id)
	var manifest strings.Builder
	manifest.WriteString("id: " + spec.id + "\ndescription: test bundle\nhandlers:\n")
	for _, handler := range spec.handlers {
		argv, err := json.Marshal(handler.Argv)
		if err != nil {
			t.Fatal(err)
		}
		manifest.WriteString("  - id: " + handler.ID + "\n    argv: " + string(argv) + "\n    fallback: " + string(handler.Fallback) + "\n")
	}
	if len(spec.events) > 0 {
		manifest.WriteString("fragments:\n")
	}
	for adapter, events := range spec.events {
		switch adapter {
		case client.UserHooksClaudeJSON:
			manifest.WriteString("  claude-json: claude/hooks.json\n")
			writeJSONFile(t, filepath.Join(dir, "claude", "hooks.json"), map[string]any{"hooks": commandGroups(spec.handlers, events)})
		case client.UserHooksCodexJSON:
			manifest.WriteString("  codex-json: codex/hooks.json\n")
			writeJSONFile(t, filepath.Join(dir, "codex", "hooks.json"), map[string]any{"hooks": commandGroups(spec.handlers, events)})
		case client.UserHooksAgyPluginDir:
			manifest.WriteString("  agy-plugin-dir: agy\n")
			writeJSONFile(t, filepath.Join(dir, "agy", "plugin.json"), map[string]any{"name": spec.id})
			named := map[string]any{}
			for _, event := range events {
				var entries []any
				for _, handler := range spec.handlers {
					entries = append(entries, map[string]any{"command": handler.NativeCommand()})
				}
				if agyEvents[event] {
					entries = []any{map[string]any{"matcher": "*", "hooks": entries}}
				}
				named[event] = entries
			}
			writeJSONFile(t, filepath.Join(dir, "agy", "hooks.json"), map[string]any{spec.id: named})
		case client.UserHooksPiExtension:
			manifest.WriteString("  pi-extension: pi/index.ts\n")
			writeFile(t, filepath.Join(dir, "pi", "index.ts"), "export default function () {}\n")
		}
	}
	if events := spec.events[client.UserHooksPiExtension]; len(events) > 0 {
		manifest.WriteString("piCallbacks:\n")
		for _, handler := range spec.handlers {
			for _, event := range events {
				manifest.WriteString("  - {handler: " + handler.ID + ", event: " + event + ", enforcing: " + map[bool]string{true: "true", false: "false"}[spec.piEnforcing] + "}\n")
			}
		}
	}
	writeFile(t, filepath.Join(dir, BundleFile), manifest.String())
	return dir
}

// commandGroups is a Claude or Codex event map listing every handler in
// one matcher group per event.
func commandGroups(handlers []Handler, events []string) map[string]any {
	groups := map[string]any{}
	for _, event := range events {
		var hooks []any
		for _, handler := range handlers {
			hooks = append(hooks, map[string]any{"type": "command", "command": handler.NativeCommand()})
		}
		groups[event] = []any{map[string]any{"hooks": hooks}}
	}
	return groups
}

func writeJSONFile(t *testing.T, path string, value any) {
	t.Helper()
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	writeFile(t, path, string(data))
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func tempResources(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func TestLoadBundlesReadsEveryAdapterFragment(t *testing.T) {
	resources := tempResources(t)
	dir := writeBundle(t, resources, bundleSpec{
		id:       "guard",
		handlers: []Handler{{ID: "pre-bash", Argv: []string{"./scripts/guard.sh", "--mode", "strict"}, Fallback: FallbackRun}},
		events: map[client.UserHooksAdapter][]string{
			client.UserHooksClaudeJSON:   {"PreToolUse"},
			client.UserHooksCodexJSON:    {"PostToolUse", "SessionEnd"},
			client.UserHooksAgyPluginDir: {"PreToolUse"},
			client.UserHooksPiExtension:  {"tool_call"},
		},
		piEnforcing: true,
	})
	// A hidden directory and policy.yaml beside the bundles are not bundles.
	writeFile(t, filepath.Join(BundlesRoot(resources), ".cache", "x"), "")
	writeFile(t, PolicyPath(resources), "enabled: true\n")
	bundles, err := LoadBundles(resources)
	if err != nil {
		t.Fatal(err)
	}
	if len(bundles) != 1 || bundles[0].ID != "guard" || bundles[0].Dir != dir {
		t.Fatalf("bundles = %+v", bundles)
	}
	var got []string
	for _, binding := range bundles[0].Bindings {
		got = append(got, string(binding.Adapter)+" "+binding.Event)
	}
	want := "agy-plugin-dir PreToolUse,claude-json PreToolUse,codex-json PostToolUse,codex-json SessionEnd,pi-extension tool_call"
	if strings.Join(got, ",") != want {
		t.Fatalf("bindings = %s, want %s", strings.Join(got, ","), want)
	}
	for adapter, path := range bundles[0].Fragments {
		if !within(path, dir) {
			t.Fatalf("%s fragment %s is outside %s", adapter, path, dir)
		}
	}
}

func TestLoadBundlesWithoutRootIsEmpty(t *testing.T) {
	bundles, err := LoadBundles(tempResources(t))
	if err != nil || len(bundles) != 0 {
		t.Fatalf("bundles = %v, err = %v", bundles, err)
	}
}

func TestLoadBundleRejectsInvalidBundles(t *testing.T) {
	handler := Handler{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}
	claude := map[client.UserHooksAdapter][]string{client.UserHooksClaudeJSON: {"PreToolUse"}}
	for _, tt := range []struct {
		name   string
		id     string
		mutate func(t *testing.T, dir string)
		want   string
	}{
		{name: "upper-case id", id: "Guard", want: "must match"},
		{name: "traversal id", id: "..", want: "must match"},
		{name: "id differs from directory", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, BundleFile), "id: guard", "id: other")
		}, want: `must equal the directory name`},
		{name: "unknown manifest key", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, BundleFile), "description:", "policy: x\ndescription:")
		}, want: "field policy not found"},
		{name: "fragment escapes the bundle", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, BundleFile), "claude/hooks.json", "../outside.json")
			writeFile(t, filepath.Join(filepath.Dir(dir), "outside.json"), `{"hooks":{}}`)
		}, want: "leaves the bundle directory"},
		{name: "fragment symlink escapes the bundle", mutate: func(t *testing.T, dir string) {
			outside := filepath.Join(t.TempDir(), "hooks.json")
			writeFile(t, outside, `{"hooks":{}}`)
			path := filepath.Join(dir, "claude", "hooks.json")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
		}, want: "leaves the bundle directory"},
		{name: "absolute fragment path", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, BundleFile), "claude/hooks.json", filepath.Join(dir, "claude", "hooks.json"))
		}, want: "must be relative"},
		{name: "fragment command no handler declares", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, "claude", "hooks.json"), "./check.sh", "./other.sh")
		}, want: `command "./other.sh" is no declared handler's argv`},
		{name: "fragment sets a native timeout", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, "claude", "hooks.json"), `"type": "command"`, `"type": "command", "timeout": 5`)
		}, want: "timeout is fixed by skills-switch"},
		{name: "unknown Claude event", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, "claude", "hooks.json"), "PreToolUse", "BeforeTool")
		}, want: `unknown Claude Code event "BeforeTool"`},
		{name: "unknown fallback", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, BundleFile), "fallback: run", "fallback: allow")
		}, want: `fallback must be "run" or "skip"`},
		{name: "unknown adapter", mutate: func(t *testing.T, dir string) {
			rewrite(t, filepath.Join(dir, BundleFile), "claude-json:", "cursor-json:")
		}, want: `unknown hook adapter "cursor-json"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resources := tempResources(t)
			dir := writeBundle(t, resources, bundleSpec{id: "guard", handlers: []Handler{handler}, events: claude})
			if tt.mutate != nil {
				tt.mutate(t, dir)
			}
			id := tt.id
			if id == "" {
				id = "guard"
			}
			_, err := LoadBundle(resources, id)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("LoadBundle error = %v, want %q", err, tt.want)
			}
			if tt.id == "" {
				if _, err := LoadBundles(resources); err == nil {
					t.Fatal("LoadBundles accepted a catalog holding an invalid bundle")
				}
			}
		})
	}
}

func TestLoadBundleRejectsSkipFallbackWithoutAbstention(t *testing.T) {
	resources := tempResources(t)
	writeBundle(t, resources, bundleSpec{
		id:       "gate",
		handlers: []Handler{{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackSkip}},
		events:   map[client.UserHooksAdapter][]string{client.UserHooksAgyPluginDir: {"PreToolUse"}},
	})
	if _, err := LoadBundle(resources, "gate"); err == nil || !strings.Contains(err.Error(), "fallback skip on agy-plugin-dir PreToolUse has no native abstention") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadBundleKeepsTheAgyHandlerTimeout(t *testing.T) {
	resources := tempResources(t)
	dir := writeBundle(t, resources, bundleSpec{
		id:       "gate",
		handlers: []Handler{{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}},
		events:   map[client.UserHooksAdapter][]string{client.UserHooksAgyPluginDir: {"Stop"}},
	})
	rewrite(t, filepath.Join(dir, "agy", "hooks.json"), `"command": "./check.sh"`, `"command": "./check.sh", "timeout": 5`)
	bundle, err := LoadBundle(resources, "gate")
	if err != nil {
		t.Fatal(err)
	}
	pair := bundle.Bindings[0].Pair()
	if pair.NativeTimeout.Seconds() != 5 || pair.MaxTimeout().Milliseconds() != 4500 {
		t.Fatalf("native timeout %s, max %s", pair.NativeTimeout, pair.MaxTimeout())
	}
}

func TestHandlerNativeCommandQuotesOnlyWhatTheShellWouldSplit(t *testing.T) {
	handler := Handler{Argv: []string{"./guard.sh", "--name", "it's here", "a=b", ""}}
	if got, want := handler.NativeCommand(), `./guard.sh --name 'it'\''s here' a=b ''`; got != want {
		t.Fatalf("NativeCommand = %s, want %s", got, want)
	}
}

func rewrite(t *testing.T, path, old, replacement string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), old) {
		t.Fatalf("%s lacks %q:\n%s", path, old, data)
	}
	writeFile(t, path, strings.Replace(string(data), old, replacement, 1))
}

func TestLoadBundleRejectsACodexWindowsCommand(t *testing.T) {
	resources := tempResources(t)
	dir := writeBundle(t, resources, bundleSpec{
		id:       "gate",
		handlers: []Handler{{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}},
		events:   map[client.UserHooksAdapter][]string{client.UserHooksCodexJSON: {"Stop"}},
	})
	rewrite(t, filepath.Join(dir, "codex", "hooks.json"), `"type": "command"`, `"type": "command", "commandWindows": "check.cmd"`)
	if _, err := LoadBundle(resources, "gate"); err == nil || !strings.Contains(err.Error(), "commandWindows would bypass the runner") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadBundleConfinesEverySymlink(t *testing.T) {
	handler := Handler{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}
	agy := map[client.UserHooksAdapter][]string{client.UserHooksAgyPluginDir: {"Stop"}}
	for _, name := range []string{"hooks.json", "plugin.json"} {
		t.Run("agy "+name, func(t *testing.T) {
			resources := tempResources(t)
			dir := writeBundle(t, resources, bundleSpec{id: "gate", handlers: []Handler{handler}, events: agy})
			path := filepath.Join(dir, "agy", name)
			outside := filepath.Join(tempResources(t), name)
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, outside, string(data))
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(outside, path); err != nil {
				t.Fatal(err)
			}
			if _, err := LoadBundle(resources, "gate"); err == nil || !strings.Contains(err.Error(), name+`: path "`+name+`" leaves the bundle directory`) {
				t.Fatalf("err = %v", err)
			}
		})
	}
	t.Run("bundle directory", func(t *testing.T) {
		resources := tempResources(t)
		outside := writeBundle(t, tempResources(t), bundleSpec{id: "gate", handlers: []Handler{handler}, events: agy})
		if err := os.MkdirAll(BundlesRoot(resources), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(BundlesRoot(resources), "gate")); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadBundle(resources, "gate"); err == nil || !strings.Contains(err.Error(), "leaves the bundle directory") {
			t.Fatalf("LoadBundle err = %v", err)
		}
		if _, err := LoadBundles(resources); err == nil || !strings.Contains(err.Error(), "leaves the bundle directory") {
			t.Fatalf("LoadBundles err = %v", err)
		}
	})
	t.Run("bundle.yaml", func(t *testing.T) {
		resources := tempResources(t)
		dir := writeBundle(t, resources, bundleSpec{id: "gate", handlers: []Handler{handler}, events: agy})
		path := filepath.Join(dir, BundleFile)
		outside := filepath.Join(tempResources(t), BundleFile)
		if err := os.Rename(path, outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, path); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadBundle(resources, "gate"); err == nil || !strings.Contains(err.Error(), `bundle.yaml: path "bundle.yaml" leaves the bundle directory`) {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("a file is not a bundle", func(t *testing.T) {
		resources := tempResources(t)
		writeFile(t, filepath.Join(BundlesRoot(resources), "notes"), "x")
		if _, err := LoadBundles(resources); err == nil || !strings.Contains(err.Error(), "must be a directory") {
			t.Fatalf("LoadBundles err = %v", err)
		}
	})
}

func TestLoadBundleRejectsMalformedClaudeAndCodexFragments(t *testing.T) {
	handler := Handler{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}
	for _, tt := range []struct {
		name    string
		adapter client.UserHooksAdapter
		file    string
		old     string
		new     string
		want    string
	}{
		{name: "trailing JSON", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", old: "\n}", new: "\n}{}", want: "unexpected data after the JSON value"},
		{name: "null matcher group", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", old: `"PreToolUse": [`, new: `"PreToolUse": [null, `, want: "PreToolUse[0]: a matcher group must be an object"},
		{name: "group without hooks", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", old: `"PreToolUse": [`, new: `"PreToolUse": [{"matcher": "Bash"}, `, want: "PreToolUse[0]: a matcher group needs a hooks list"},
		{name: "null hooks", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", old: `"PreToolUse": [`, new: `"PreToolUse": [{"hooks": null}, `, want: "PreToolUse[0]: a matcher group needs a hooks list"},
		{name: "null handler", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", old: `"hooks": [`, new: `"hooks": [null, `, want: "a handler must be an object"},
		{name: "Claude handler listed twice", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", old: `"PreToolUse": [`, new: `"PreToolUse": [{"hooks": [{"type": "command", "command": "./check.sh"}]}, `, want: "claude-json PreToolUse: handler check is listed twice"},
		{name: "Codex handler listed twice", adapter: client.UserHooksCodexJSON, file: "codex/hooks.json", old: `"PreToolUse": [`, new: `"PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./check.sh"}]}, `, want: "codex-json PreToolUse: handler check is listed twice"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resources := tempResources(t)
			dir := writeBundle(t, resources, bundleSpec{id: "gate", handlers: []Handler{handler}, events: map[client.UserHooksAdapter][]string{tt.adapter: {"PreToolUse"}}})
			rewrite(t, filepath.Join(dir, filepath.FromSlash(tt.file)), tt.old, tt.new)
			if _, err := LoadBundle(resources, "gate"); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestCanonicalKeepsTheAliasOfARemovedDirectory(t *testing.T) {
	parent := t.TempDir() // on macOS /var/folders/..., which resolves under /private
	gone := filepath.Join(parent, "worktree", "sub")
	resolvedParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := canonical(gone), filepath.Join(resolvedParent, "worktree", "sub"); got != want {
		t.Fatalf("canonical(%s) = %s, want %s", gone, got, want)
	}
}

// TestLoadBundleRejectsAHandlerWithTwoNativeForms proves one handler cannot
// answer events whose outputs differ: with an unreadable payload the runner
// could not tell them apart and might, say, answer Claude PreToolUse with
// PermissionRequest JSON that does not block it.
func TestLoadBundleRejectsAHandlerWithTwoNativeForms(t *testing.T) {
	handler := Handler{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}
	for _, tt := range []struct {
		adapter client.UserHooksAdapter
		events  []string
		reject  bool
	}{
		{adapter: client.UserHooksClaudeJSON, events: []string{"PreToolUse", "PermissionRequest"}, reject: true},
		{adapter: client.UserHooksClaudeJSON, events: []string{"PreToolUse", "PostToolUse"}, reject: true},
		{adapter: client.UserHooksCodexJSON, events: []string{"PreToolUse", "SessionEnd"}, reject: true},
		{adapter: client.UserHooksAgyPluginDir, events: []string{"PreToolUse", "PreInvocation"}, reject: true},
		{adapter: client.UserHooksAgyPluginDir, events: []string{"PreToolUse", "Stop"}, reject: true},
		{adapter: client.UserHooksAgyPluginDir, events: []string{"PreInvocation", "PostInvocation"}},
		{adapter: client.UserHooksAgyPluginDir, events: []string{"PostToolUse", "Stop"}},
		{adapter: client.UserHooksClaudeJSON, events: []string{"PostToolUse", "Stop"}},
	} {
		t.Run(string(tt.adapter)+" "+strings.Join(tt.events, "+"), func(t *testing.T) {
			resources := tempResources(t)
			writeBundle(t, resources, bundleSpec{id: "gate", handlers: []Handler{handler}, events: map[client.UserHooksAdapter][]string{tt.adapter: tt.events}})
			_, err := LoadBundle(resources, "gate")
			if tt.reject && (err == nil || !strings.Contains(err.Error(), "answer in different native forms; declare a separate handler for each")) {
				t.Fatalf("err = %v, want a rejection", err)
			}
			if !tt.reject && err != nil {
				t.Fatalf("err = %v", err)
			}
		})
	}
	// The same argv under two handler IDs is how a bundle covers both.
	resources := tempResources(t)
	dir := writeBundle(t, resources, bundleSpec{id: "gate", handlers: []Handler{handler}, events: map[client.UserHooksAdapter][]string{client.UserHooksClaudeJSON: {"PreToolUse"}}})
	rewrite(t, filepath.Join(dir, BundleFile), "fragments:", "  - {id: check-permission, argv: [./check.sh, permission], fallback: run}\nfragments:")
	rewrite(t, filepath.Join(dir, "claude", "hooks.json"), `"PreToolUse": [`, `"PermissionRequest": [{"hooks": [{"type": "command", "command": "./check.sh permission"}]}], "PreToolUse": [`)
	if _, err := LoadBundle(resources, "gate"); err != nil {
		t.Fatalf("separate handlers rejected: %v", err)
	}
}

func TestLoadBundleReadsTheExecutionMode(t *testing.T) {
	handler := Handler{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}
	for _, tt := range []struct {
		name    string
		adapter client.UserHooksAdapter
		file    string
		field   string
		want    string
		async   bool
	}{
		{name: "Claude async", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"async": true`, async: true},
		{name: "Claude asyncRewake", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"asyncRewake": true`, async: true},
		{name: "Claude async false", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"async": false`},
		{name: "Codex async", adapter: client.UserHooksCodexJSON, file: "codex/hooks.json", field: `"async": true`, async: true},
		{name: "Claude async not a Boolean", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"async": "yes"`, want: "async"},
		{name: "Claude exec-form args", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"args": []`, want: "exec-form args would run the runner command as one executable"},
		{name: "Claude PowerShell", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"shell": "powershell"`, want: `shell "powershell" cannot run the POSIX-quoted runner command`},
		{name: "Claude bash", adapter: client.UserHooksClaudeJSON, file: "claude/hooks.json", field: `"shell": "bash"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			resources := tempResources(t)
			dir := writeBundle(t, resources, bundleSpec{id: "gate", handlers: []Handler{handler}, events: map[client.UserHooksAdapter][]string{tt.adapter: {"PreToolUse"}}})
			rewrite(t, filepath.Join(dir, filepath.FromSlash(tt.file)), `"type": "command"`, `"type": "command", `+tt.field)
			bundle, err := LoadBundle(resources, "gate")
			if tt.want != "" {
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Fatalf("err = %v, want %q", err, tt.want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			pair := bundle.Bindings[0].Pair()
			if bundle.Bindings[0].Async != tt.async || pair.Enforcing() == tt.async {
				t.Fatalf("async = %t enforcing = %t, want async %t", bundle.Bindings[0].Async, pair.Enforcing(), tt.async)
			}
		})
	}
}

// TestLoadBundleKeepsAgyDefaultTimeoutOfADuplicateEntry proves the omitted
// timeout of one registration (agy's 30 s default) still bounds a handler
// another registration gives 60 s.
func TestLoadBundleKeepsAgyDefaultTimeoutOfADuplicateEntry(t *testing.T) {
	resources := tempResources(t)
	dir := writeBundle(t, resources, bundleSpec{
		id:       "gate",
		handlers: []Handler{{ID: "check", Argv: []string{"./check.sh"}, Fallback: FallbackRun}},
		events:   map[client.UserHooksAdapter][]string{client.UserHooksAgyPluginDir: {"PreInvocation"}},
	})
	writeJSONFile(t, filepath.Join(dir, "agy", "hooks.json"), map[string]any{"gate": map[string]any{
		"PreInvocation": []any{map[string]any{"command": "./check.sh"}, map[string]any{"command": "./check.sh", "timeout": 60}},
	}})
	bundles, err := LoadBundles(resources)
	if err != nil {
		t.Fatal(err)
	}
	if got := bundles[0].Bindings[0].Pair().NativeTimeout; got != agyDefaultTimeout {
		t.Fatalf("native timeout = %s, want %s", got, agyDefaultTimeout)
	}
	policy, err := ParsePolicy([]byte("timeout: 40s\nfailMode: closed\n"))
	if err != nil {
		t.Fatal(err)
	}
	if err := ValidatePolicy(policy, bundles); err == nil || !strings.Contains(err.Error(), "does not fit inside the host's 30s timeout") {
		t.Fatalf("ValidatePolicy = %v", err)
	}
}
