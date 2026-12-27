package hooks

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

// The golden hashes below are what codex-cli 0.172.0 `codex app-server`
// hooks/list reported as currentHash for these declarations. The ones the
// trust scenario declares (goldenPreToolUseBash, goldenStopPlugin,
// goldenInlineStart, and goldenMCPHandler's) are checked again against the
// live oracle in TestCodexTrustParity/app-server; the rest are pinned here
// only.

// trustScenario lays out a scratch Codex home whose hooks cover every
// trust status the audit can compute without Codex writing anything: a
// trusted, an untrusted, and two modified plain hooks, an inline
// config.toml hook, an MCP hook with numeric input, a matcher only Rust's
// regex crate accepts, a modern-approved plugin hook, one whose plugin was
// edited after approval, and legacy plugin approvals with a matching and a
// mismatching .hook-trust baseline.
type trustScenario struct {
	fixture
	root       string
	codexHome  string
	userHooks  string
	userConfig string
	demo       string // plugin demo@mkt, approved with trusted_content_hash
	edited     string // plugin edited@mkt, approved with trusted_content_hash, then edited
	legacy     string // plugin legacy@mkt, approved through .hook-trust
	stale      string // plugin stale@mkt, legacy baseline that no longer matches
}

const (
	goldenPreToolUseBash  = "sha256:e858b0fa107866bd5702cb2dffd866040cad81f83f76ff7697d1c7fad904b5e5" // PreToolUse "Bash" `echo a`
	goldenSessionEndThree = "sha256:7fdcfde7cebf533caec0e61dd15d95edd097d182e378b222f3398ee015d76340" // SessionEnd `echo b` timeout 3
	goldenStopPlugin      = "sha256:c49762fb63c379325a1f0b4aeedcbfbd7e44cf176debce2ffa4b7d653b6b4ead" // Stop `echo plug`
	goldenInlineStart     = "sha256:98e1b49bbbf47d157984208e1911d51570b396ae3d327979f6c9c3682d2e924c" // SessionStart "startup" `inline` timeout 5
)

// newTrustScenario builds the scenario in its own temp root. With
// linkedHome, HOME is a symlink to the real home directory, which Codex
// keys by as given.
func newTrustScenario(t *testing.T, linkedHome bool) trustScenario {
	t.Helper()
	f := fixture{t: t}
	root := canonical(t.TempDir())
	f.home, f.project, f.resources = filepath.Join(root, "home"), filepath.Join(root, "project"), filepath.Join(root, "resources")
	for _, dir := range []string{f.home, f.project, f.resources} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if linkedHome {
		f.link(f.home, filepath.Join(root, "linked-home"))
		f.home = filepath.Join(root, "linked-home")
	}
	s := trustScenario{fixture: f, root: root, codexHome: filepath.Join(f.home, ".codex")}
	s.userHooks = f.write(filepath.Join(s.codexHome, "hooks.json"), `{"hooks": {
  "PreToolUse": [
    {"matcher": "Bash", "hooks": [{"type": "command", "command": "echo a"}]},
    {"matcher": "Bash", "hooks": [{"type": "command", "command": "echo untrusted"}]},
    {"matcher": "(", "hooks": [{"type": "command", "command": "invalid matcher"}]},
    {"matcher": "(?i-u:^bash$)", "hooks": [{"type": "command", "command": "rust-only flags"}]},
    {"matcher": "\\p{Alphabetic}", "hooks": [{"type": "command", "command": "unsure matcher"}]}
  ],
  "SessionEnd": [{"hooks": [{"type": "command", "command": "echo b", "timeout": 3}]}],
  "Stop": [
    {"hooks": [{"type": "prompt"}, {"type": "command", "command": "  "}, {"type": "command", "command": "edited"}]},
    {"hooks": [`+goldenMCPHandler+`]}
  ]
}}`)
	s.demo = s.plugin("demo", "echo plug")
	s.edited = s.plugin("edited", "echo plug")
	s.legacy = s.plugin("legacy", "echo plug")
	s.stale = s.plugin("stale", "echo plug")
	demoContent := s.content(s.demo)
	editedContent := s.content(s.edited)
	s.write(filepath.Join(s.edited, "README.md"), "edited after approval\n")
	s.userConfig = filepath.Join(s.codexHome, "config.toml")
	s.writeBaseline("legacy@mkt", s.content(s.legacy))
	s.writeBaseline("stale@mkt", "sha256:0000")
	f.write(s.userConfig, fmt.Sprintf(`
[[hooks.SessionStart]]
matcher = "startup"
[[hooks.SessionStart.hooks]]
type = "command"
command = "inline"
timeout = 5

[plugins."demo@mkt"]
enabled = true
[plugins."edited@mkt"]
enabled = true
[plugins."legacy@mkt"]
enabled = true
[plugins."stale@mkt"]
enabled = true

[hooks.state."%[1]s:pre_tool_use:0:0"]
trusted_hash = "%[2]s"
[hooks.state."%[1]s:session_end:0:0"]
trusted_hash = "sha256:approved-before-edit"
[hooks.state."%[1]s:stop:0:2"]
trusted_hash = "sha256:approved-before-edit"
[hooks.state."%[3]s:session_start:0:0"]
trusted_hash = "%[4]s"
[hooks.state."demo@mkt:hooks/hooks.json:stop:0:0"]
trusted_hash = "%[5]s"
trusted_content_hash = "%[6]s"
[hooks.state."edited@mkt:hooks/hooks.json:stop:0:0"]
trusted_hash = "%[5]s"
trusted_content_hash = "%[7]s"
[hooks.state."legacy@mkt:hooks/hooks.json:stop:0:0"]
trusted_hash = "%[5]s"
[hooks.state."stale@mkt:hooks/hooks.json:stop:0:0"]
trusted_hash = "%[5]s"
[hooks.state."%[1]s:pre_tool_use:9:0"]
trusted_hash = "sha256:gone"
[hooks.state."demo@mkt:hooks/hooks.json:stop:3:0"]
enabled = false
[hooks.state."not-a-hook-key"]
enabled = false
[hooks.state."<managed-requirements>/requirements.toml:stop:0:0"]
enabled = false
[hooks.state."gone@mkt:hooks/hooks.json:stop:0:0"]
trusted_hash = "sha256:gone"
`, s.userHooks, goldenPreToolUseBash, s.userConfig, goldenInlineStart, goldenStopPlugin, demoContent, editedContent))
	return s
}

// plugin installs <name>@mkt with one Stop hook running command.
func (s trustScenario) plugin(name, command string) string {
	root := filepath.Join(s.codexHome, "plugins", "cache", "mkt", name, "1.0.0")
	s.write(filepath.Join(root, ".codex-plugin", "plugin.json"), fmt.Sprintf(`{"name": %q, "version": "1.0.0"}`, name))
	s.write(filepath.Join(root, "hooks", "hooks.json"), fmt.Sprintf(`{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": %q}]}]}}`, command))
	return root
}

func (s trustScenario) content(root string) string {
	s.t.Helper()
	hash, err := codexPluginContentHash(root)
	if err != nil {
		s.t.Fatal(err)
	}
	return hash
}

func (s trustScenario) writeBaseline(pluginID, hash string) {
	s.write(codexLegacyTrustPath(filepath.Join(s.codexHome, "config.toml"), pluginID), hash)
}

func (s trustScenario) audit() Report {
	s.t.Helper()
	report, err := Audit(Options{UserHome: s.home, ProjectRoot: s.project, Clients: client.DefaultRegistry(), Only: []client.ID{client.Codex}})
	if err != nil {
		s.t.Fatal(err)
	}
	return report
}

// statuses maps every Codex item's key to its trust status.
func statuses(report Report) map[string]TrustStatus {
	out := map[string]TrustStatus{}
	for _, item := range report.Items {
		if item.Trust != nil {
			out[item.Trust.Key] = item.Trust.Status
		}
	}
	return out
}

// wantStatuses is the trust the oracle reports. The audit reports the
// unsure-matcher hook as unknown; Codex lists it as untrusted.
func (s trustScenario) wantStatuses() map[string]TrustStatus {
	return map[string]TrustStatus{
		s.userHooks + ":pre_tool_use:0:0":      TrustTrusted,
		s.userHooks + ":pre_tool_use:1:0":      TrustUntrusted,
		s.userHooks + ":pre_tool_use:3:0":      TrustUntrusted,
		s.userHooks + ":pre_tool_use:4:0":      TrustUntrusted,
		s.userHooks + ":stop:1:0":              TrustUntrusted,
		s.userHooks + ":session_end:0:0":       TrustModified,
		s.userHooks + ":stop:0:2":              TrustModified,
		s.userConfig + ":session_start:0:0":    TrustTrusted,
		"demo@mkt:hooks/hooks.json:stop:0:0":   TrustTrusted,
		"edited@mkt:hooks/hooks.json:stop:0:0": TrustModified,
		"legacy@mkt:hooks/hooks.json:stop:0:0": TrustTrusted,
		"stale@mkt:hooks/hooks.json:stop:0:0":  TrustModified,
	}
}

func TestCodexTrustParity(t *testing.T) {
	t.Run("golden", func(t *testing.T) {
		for name, golden := range map[string]struct {
			event   string
			matcher *string
			handler string
			want    string
		}{
			"matcher and default timeout":                   {"PreToolUse", ptr("Bash"), `{"type": "command", "command": "echo a"}`, goldenPreToolUseBash},
			"SessionEnd timeout 3":                          {"SessionEnd", nil, `{"type": "command", "command": "echo b", "timeout": 3}`, goldenSessionEndThree},
			"Stop drops nothing":                            {"Stop", nil, `{"type": "command", "command": "echo plug"}`, goldenStopPlugin},
			"inline with timeout":                           {"SessionStart", ptr("startup"), `{"type": "command", "command": "inline", "timeout": 5}`, goldenInlineStart},
			"command_windows alias":                         {"PreToolUse", ptr("Bash"), `{"type": "command", "command": "echo a", "command_windows": "x"}`, goldenPreToolUseBash},
			"serde escapes only controls":                   {"Stop", nil, `{"type": "command", "command": "ok", "async": true, "statusMessage": "<&>\u2028é"}`, "sha256:634aca5d9c5c0cbf05f210183de343556639a4c53187be0813c891b6fccea6d1"},
			"Interrupt clamps and drops matcher":            {"Interrupt", ptr("ignored"), `{"type": "command", "command": "intr", "timeout": 9, "async": true}`, "sha256:5fe0ebc8baaf8a74da9cb6641a9503da7022b893732ceb3a285c0e6eb2797fc4"},
			"UserPromptSubmit drops matcher, keeps limit 0": {"UserPromptSubmit", ptr("("), `{"type": "command", "command": "ups", "additionalContextLimit": 0}`, "sha256:c4681a6a1baaa771cc6c30e8692c746704aeb3cd73cf055b0a79ef79e8bd8b93"},
			"default limit and timeout 0":                   {"PreToolUse", ptr("^Bash$"), `{"type": "command", "command": "ptu", "additionalContextLimit": 2500, "timeout": 0}`, "sha256:3292d735580ab31e4b16011121c1d54c704dcf98049840f4c4af49e08a5073a9"},
			"custom limit":                                  {"PreToolUse", ptr("^Bash$"), `{"type": "command", "command": "ptu2", "additionalContextLimit": 100}`, "sha256:29f36f6637c644f8e5d889ed2e7927a045fc83f7496ce155e135262270a218c0"},
			"limit on non-context event":                    {"PermissionRequest", nil, `{"type": "command", "command": "pr", "additionalContextLimit": 100}`, "sha256:4d15388a339eaf824046d8852ef32b82f318cfe51c6271cc0775e158e5f3cce1"},
			"mcp_tool input numbers":                        {"Stop", nil, goldenMCPHandler, "sha256:15094bfecd3ba05b4b11bec93f33356ad2982734e36003908002e1ead21f54f5"},
		} {
			t.Run(name, func(t *testing.T) {
				handler, err := decodeCodexHandler(json.RawMessage(golden.handler))
				if err != nil {
					t.Fatal(err)
				}
				got, err := codexDeclaration(golden.event, golden.matcher, handler)
				if err != nil || got != golden.want {
					t.Fatalf("hash = %q, %v; want %q", got, err, golden.want)
				}
			})
		}
	})

	t.Run("audit", func(t *testing.T) {
		s := newTrustScenario(t, false)
		report := s.audit()
		if !report.Complete {
			t.Fatalf("report incomplete: %+v", report.Sources)
		}
		assertStatuses(t, statuses(report), s.auditStatuses())
	})

	for name, linkedHome := range map[string]bool{"app-server": false, "app-server symlinked HOME": true} {
		t.Run(name, func(t *testing.T) {
			codex := requireCodex(t)
			// The audit and the oracle each get their own scratch copy:
			// Codex writes SQLite state and missing .hook-trust files.
			audited, oracle := newTrustScenario(t, linkedHome), newTrustScenario(t, linkedHome)
			report := audited.audit()
			if !report.Complete {
				t.Fatalf("report incomplete: %+v", report.Sources)
			}
			listed := codexHooksList(t, codex, oracle)
			got := map[string]TrustStatus{}
			hashes := map[string]string{}
			for key, hook := range listed {
				got[oracle.relative(key)] = hook.TrustStatus
				hashes[oracle.relative(key)] = oracle.relative(hook.CurrentHash)
			}
			assertStatuses(t, got, oracle.relativeStatuses(oracle.wantStatuses()))
			assertStatuses(t, audited.relativeStatuses(statuses(report)), oracle.relativeStatuses(oracle.auditStatuses()))
			for _, item := range report.Items {
				key := audited.relative(item.Trust.Key)
				if want := codexCurrentHash(item); hashes[key] != want {
					t.Fatalf("%s currentHash = %s, audit computed %s", key, hashes[key], want)
				}
			}
		})
	}
}

// auditStatuses is the trust the audit reports: the oracle's, except that
// it cannot tell whether Codex compiles the unsure matcher.
func (s trustScenario) auditStatuses() map[string]TrustStatus {
	want := s.wantStatuses()
	want[s.userHooks+":pre_tool_use:4:0"] = TrustUnknown
	return want
}

// relative replaces the scenario's scratch root in a key with <root>, so
// two scenarios' keys compare.
func (s trustScenario) relative(key string) string {
	return strings.ReplaceAll(key, s.root, "<root>")
}

func (s trustScenario) relativeStatuses(statuses map[string]TrustStatus) map[string]TrustStatus {
	out := make(map[string]TrustStatus, len(statuses))
	for key, status := range statuses {
		out[s.relative(key)] = status
	}
	return out
}

// requireCodex finds codex-cli 0.172.0 for the oracle. Only a -short run and
// CI without codex skip; a full local run without it fails.
func requireCodex(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("the oracle needs codex-cli 0.172.0; the golden subtest pins its hashes")
	}
	codex, err := exec.LookPath("codex")
	if err != nil {
		if os.Getenv("CI") == "true" {
			t.Skip("codex is not installed on CI; the golden subtest pins its hashes")
		}
		t.Fatalf("the Codex trust oracle needs codex-cli 0.172.0 on PATH: %v", err)
	}
	version, err := exec.Command(codex, "--version").Output()
	if err != nil {
		t.Fatalf("codex --version: %v", err)
	}
	t.Logf("oracle: %s", strings.TrimSpace(string(version)))
	if !strings.Contains(string(version), "0.172.0") {
		t.Fatalf("the oracle is pinned to codex-cli 0.172.0, found %s", strings.TrimSpace(string(version)))
	}
	return codex
}

const goldenMCPHandler = `{"type": "mcp_tool", "server": "s", "tool": "t", "statusMessage": "hi", "input": {
  "f": 1.5, "g": 1e21, "h": -0, "i": 1000000000000000000000, "j": -9223372036854775809, "k": 100.0,
  "l": 0.000001, "m": 1.0e-7, "n": 123456789012345678,
  "o": [true, "<\u2028\n\u0001\u007f\"\\/>", {"b": 2, "a": 1}], "é": "\u00e9"}}`

func ptr(value string) *string { return &value }

func assertStatuses(t *testing.T, got, want map[string]TrustStatus) {
	t.Helper()
	if fmt.Sprint(sortedStatuses(got)) != fmt.Sprint(sortedStatuses(want)) {
		t.Fatalf("trust statuses\n got %v\nwant %v", sortedStatuses(got), sortedStatuses(want))
	}
}

func sortedStatuses(statuses map[string]TrustStatus) []string {
	out := make([]string, 0, len(statuses))
	for key, status := range statuses {
		out = append(out, key+"="+string(status))
	}
	sort.Strings(out)
	return out
}

// codexCurrentHash is hooks/list currentHash for an audited item: the
// declaration hash, and for a plugin hook its content hash after a slash.
func codexCurrentHash(item Item) string {
	if plugin := item.codex.plugin; plugin != nil {
		return item.codex.declaration + "/" + plugin.content
	}
	return item.codex.declaration
}

type listedHook struct {
	TrustStatus TrustStatus `json:"trustStatus"`
	CurrentHash string      `json:"currentHash"`
}

// codexHooksList runs `codex app-server` hooks/list against the scenario's
// scratch CODEX_HOME and returns each listed hook by key.
func codexHooksList(t *testing.T, codex string, s trustScenario) map[string]listedHook {
	t.Helper()
	command := exec.Command(codex, "app-server")
	command.Dir = s.project
	// Codex resolves $HOME/.codex as the audit's UserHome does: without
	// CODEX_HOME, which Codex would canonicalize.
	var env []string
	for _, variable := range os.Environ() {
		if !strings.HasPrefix(variable, "CODEX_HOME=") && !strings.HasPrefix(variable, "HOME=") {
			env = append(env, variable)
		}
	}
	command.Env = append(env, "HOME="+s.home)
	stdin, err := command.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := command.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		_ = command.Process.Kill()
		_ = command.Wait()
	})
	for _, message := range []string{
		`{"id": 1, "method": "initialize", "params": {"clientInfo": {"name": "skills-switch-test", "version": "0"}}}`,
		`{"method": "initialized"}`,
		fmt.Sprintf(`{"id": 2, "method": "hooks/list", "params": {"cwds": [%q]}}`, s.project),
	} {
		if _, err := fmt.Fprintln(stdin, message); err != nil {
			t.Fatal(err)
		}
	}
	type response struct {
		ID     int `json:"id"`
		Result struct {
			Data []struct {
				Hooks []struct {
					Key string `json:"key"`
					listedHook
				} `json:"hooks"`
				Warnings []string `json:"warnings"`
				Errors   []any    `json:"errors"`
			} `json:"data"`
		} `json:"result"`
		Error any `json:"error"`
	}
	lines := make(chan response)
	go func() {
		scanner := bufio.NewScanner(stdout)
		scanner.Buffer(make([]byte, 1<<20), 1<<24)
		for scanner.Scan() {
			var message response
			if json.Unmarshal(scanner.Bytes(), &message) == nil && message.ID == 2 {
				lines <- message
				return
			}
		}
		close(lines)
	}()
	var message response
	select {
	case got, ok := <-lines:
		if !ok {
			t.Fatal("codex app-server exited before answering hooks/list")
		}
		message = got
	case <-time.After(60 * time.Second):
		t.Fatal("codex app-server did not answer hooks/list within 60s")
	}
	if message.Error != nil || len(message.Result.Data) != 1 {
		t.Fatalf("hooks/list = %+v", message)
	}
	entry := message.Result.Data[0]
	if len(entry.Errors) > 0 {
		t.Fatalf("hooks/list errors: %v", entry.Errors)
	}
	t.Logf("hooks/list warnings: %s", strings.Join(entry.Warnings, "; "))
	out := map[string]listedHook{}
	for _, hook := range entry.Hooks {
		out[hook.Key] = hook.listedHook
	}
	return out
}

func TestAuditCodexTrustDiagnosesSkippedAndStaleState(t *testing.T) {
	s := newTrustScenario(t, false)
	report := s.audit()
	codes := map[string][]string{}
	for _, diagnostic := range report.Diagnostics {
		codes[diagnostic.Code] = append(codes[diagnostic.Code], diagnostic.Message)
	}
	if len(codes["skipped-hook"]) != 3 {
		t.Fatalf("skipped-hook = %q, want the invalid matcher, the prompt, and the empty command", codes["skipped-hook"])
	}
	stale := strings.Join(codes["stale-hook-state"], "\n")
	for _, key := range []string{s.userHooks + ":pre_tool_use:9:0", "demo@mkt:hooks/hooks.json:stop:3:0", "not-a-hook-key", "gone@mkt:hooks/hooks.json:stop:0:0"} {
		if !strings.Contains(stale, fmt.Sprintf("%q", key)) {
			t.Fatalf("stale-hook-state = %q, want key %q", stale, key)
		}
	}
	if len(codes["stale-hook-state"]) != 4 {
		t.Fatalf("stale-hook-state = %q, want exactly four keys, not the managed requirements key", stale)
	}
}

func TestAuditCodexTrustModifiedPluginContent(t *testing.T) {
	s := newTrustScenario(t, false)
	s.write(filepath.Join(s.demo, "README.md"), "edited after approval\n")
	s.write(filepath.Join(s.legacy, "README.md"), "edited after approval\n")
	report := s.audit()
	got := statuses(report)
	for _, key := range []string{"demo@mkt:hooks/hooks.json:stop:0:0", "legacy@mkt:hooks/hooks.json:stop:0:0"} {
		if got[key] != TrustModified {
			t.Fatalf("%s = %q, want modified after the plugin's contents changed", key, got[key])
		}
	}
}

func TestAuditCodexTrustMissingLegacyBaselineIsUnknown(t *testing.T) {
	s := newTrustScenario(t, false)
	baseline := codexLegacyTrustPath(s.userConfig, "legacy@mkt")
	if err := os.Remove(baseline); err != nil {
		t.Fatal(err)
	}
	report := s.audit()
	key := "legacy@mkt:hooks/hooks.json:stop:0:0"
	if got := statuses(report)[key]; got != TrustUnknown {
		t.Fatalf("%s = %q, want unknown: Codex would write the baseline and trust the hook", key, got)
	}
	var diagnosed bool
	for _, diagnostic := range report.Diagnostics {
		diagnosed = diagnosed || (diagnostic.Code == "hook-trust-baseline-missing" && diagnostic.Path == baseline)
	}
	if !diagnosed || !report.Complete {
		t.Fatalf("complete=%v diagnostics=%+v, want hook-trust-baseline-missing", report.Complete, report.Diagnostics)
	}
	if _, err := os.Stat(baseline); !os.IsNotExist(err) {
		t.Fatalf("audit wrote the legacy baseline: %v", err)
	}
}

func TestAuditCodexTrustUnhashablePluginSkipsHooks(t *testing.T) {
	s := newTrustScenario(t, false)
	s.link(filepath.Join(s.demo, "hooks", "hooks.json"), filepath.Join(s.demo, "linked.json"))
	report := s.audit()
	absent(t, report, func(item Item) bool { return item.Source.Plugin == "demo@mkt" }, "hook of a plugin Codex cannot hash")
	if !report.Complete {
		t.Fatalf("a symlink Codex refuses to hash is not a read failure: %+v", report.Sources)
	}
	var diagnosed bool
	for _, diagnostic := range report.Diagnostics {
		diagnosed = diagnosed || (diagnostic.Code == "plugin-unhashable" && diagnostic.Path == s.demo)
	}
	if !diagnosed {
		t.Fatalf("diagnostics = %+v, want plugin-unhashable", report.Diagnostics)
	}
}

func TestAuditCodexTrustStaleKeysWaitForUnreadSources(t *testing.T) {
	s := newTrustScenario(t, false)
	s.write(s.userHooks, `{"hooks": `)
	s.write(filepath.Join(s.demo, "hooks", "hooks.json"), `{"hooks": `)
	report := s.audit()
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code != "stale-hook-state" {
			continue
		}
		if strings.Contains(diagnostic.Message, fmt.Sprintf("%q", s.userHooks+":pre_tool_use:9:0")) || strings.Contains(diagnostic.Message, "demo@mkt:") {
			t.Fatalf("stale key reported for a source that did not parse: %+v", diagnostic)
		}
	}
}

func TestAuditCodexTrustHooksStateKeysAreTrimmed(t *testing.T) {
	s := newTrustScenario(t, false)
	config, err := os.ReadFile(s.userConfig)
	if err != nil {
		t.Fatal(err)
	}
	padded := strings.Replace(string(config), `[hooks.state."`+s.userHooks+`:pre_tool_use:0:0"]`, `[hooks.state."  `+s.userHooks+`:pre_tool_use:0:0 "]`, 1)
	s.write(s.userConfig, padded)
	if got := statuses(s.audit())[s.userHooks+":pre_tool_use:0:0"]; got != TrustTrusted {
		t.Fatalf("approval under a padded key = %q, want trusted", got)
	}
}

func TestAuditCodexTrustBuiltinCleanupHookIsTrusted(t *testing.T) {
	f := newCodexFixture(t)
	report := f.audit(client.Codex)
	for _, item := range report.Items {
		if item.Source.Plugin == "browser@openai-bundled" && item.Trust.Status != TrustTrusted {
			t.Fatalf("bundled cleanup hook %s = %q, want trusted", item.Trust.Key, item.Trust.Status)
		}
	}
}

func TestCodexDeclarationRejectsDuplicateCommandWindows(t *testing.T) {
	if _, err := decodeCodexHandler(json.RawMessage(`{"type": "command", "command": "x", "commandWindows": "a", "command_windows": "b"}`)); err == nil {
		t.Fatal("decoded a handler setting commandWindows twice")
	}
	if _, err := decodeCodexHandler(json.RawMessage(`{"type": "command", "command": "x", "command_windows": 5}`)); err == nil {
		t.Fatal("decoded a non-string command_windows")
	}
}

// TestRustFloatMatchesCodex pins how Codex 0.172.0 renders a TOML float in
// an inline hook's MCP input; each value came from hooks/list currentHash.
func TestRustFloatMatchesCodex(t *testing.T) {
	for value, want := range map[float64]string{
		1.5: "1.5", 1e21: "1e+21", 100: "100.0", 0.000001: "1e-6", 1e-7: "1e-7", 0.0001: "0.0001", 0.00001: "0.00001",
		12345678901234568: "1.2345678901234568e+16", 1e16: "1e+16", 1e15: "1000000000000000.0", 0.1: "0.1",
		1e300: "1e+300", 1.5e-10: "1.5e-10", 123.456: "123.456", 0.000123: "0.000123", 5: "5.0",
	} {
		if got := rustFloat(value); got != want {
			t.Fatalf("rustFloat(%v) = %q, want %q", value, got, want)
		}
	}
}

// TestCodexTrustInlineTOMLNumbers pins inline config.toml MCP inputs: a
// TOML float reaches Codex's hash as serde_json writes the f64, an integer
// stays an integer. Hashes from hooks/list on codex-cli 0.172.0.
func TestCodexTrustInlineTOMLNumbers(t *testing.T) {
	f := newFixture(t)
	config := filepath.Join(f.home, ".codex", "config.toml")
	var body strings.Builder
	values := []string{"1e21", "100.0", "5", "0x10", "9999999999999998.0", "-1.5e-7", "[1, 2.5]"}
	for _, value := range values {
		fmt.Fprintf(&body, "[[hooks.Stop]]\n[[hooks.Stop.hooks]]\ntype = \"mcp_tool\"\nserver = \"s\"\ntool = \"t\"\ninput = { x = %s }\n", value)
	}
	f.write(config, body.String())
	want := []string{
		"sha256:3b19a149dfe179a08dcd91f57de86086e3c3b7e3b50634135890c9301f076c8b",
		"sha256:b9db4995e67fee6ecdbbb3c7b9f3637854a02e483cdc5d3b5b8fd558d66ecb7b",
		"sha256:35ab83721fb5679fa6d70b8082d68c4c744dd8d38be00267a1f38a808c45547d",
		"sha256:2a187f1233d2100276993097c02c4e5476c6d57285d9f5184a2322e9df9a3803",
		"sha256:5240d3839aebd150bd0ab074667b391593ac2a8ec5cff0aa40c88f9eaa217bfa",
		"sha256:1148d5f550d9d3c0d58ccb38ca2ccb2e52e218505757376431296458400e3065",
		"sha256:68f68fd6099cde98a5a4243e517a99be4688f0565e3ebe54ee651507c69d4fec",
	}
	report := f.audit(client.Codex)
	for index, value := range values {
		item := find(t, report, func(item Item) bool { return item.Source.Path == config && item.Position.Group == index }, "inline MCP hook "+value)
		if item.codex.declaration != want[index] {
			t.Fatalf("input x = %s hashes %s, want %s", value, item.codex.declaration, want[index])
		}
	}
}

// TestCodexMatcherVerdictMatchesCodex replays testdata/codex-matchers.json:
// each PreToolUse matcher and whether codex-cli 0.172.0 hooks/list loaded
// a hook under it. The audit must never claim the opposite of Codex;
// matcherUnsure is allowed where Go's RE2 cannot stand in for Rust's regex
// crate.
func TestCodexMatcherVerdictMatchesCodex(t *testing.T) {
	data, err := os.ReadFile(filepath.Join("testdata", "codex-matchers.json"))
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Matcher    string `json:"matcher"`
		CodexLoads bool   `json:"codexLoads"`
	}
	if err := json.Unmarshal(data, &cases); err != nil {
		t.Fatal(err)
	}
	settled := 0
	for _, c := range cases {
		verdict, reason := codexMatcherVerdict(c.Matcher)
		if verdict == matcherUnsure {
			continue
		}
		settled++
		if (verdict == matcherLoads) != c.CodexLoads {
			t.Errorf("matcher %q: audit verdict %d (%s), Codex loads = %v", c.Matcher, verdict, reason, c.CodexLoads)
		}
	}
	for _, rustOnly := range []string{"(?i-u:^bash$)", "(?u:^Bash$)", "(?R)^Bash$", "(?P<a.b>x)", `\b{end}`, "x{ 2 }", "x{2, 3}", "x{2,3 }", "(?<α>foo)", "(?<名字>foo)"} {
		if verdict, reason := codexMatcherVerdict(rustOnly); verdict != matcherLoads {
			t.Errorf("Rust-valid matcher %q: verdict %d (%s), want loads", rustOnly, verdict, reason)
		}
	}
	if verdict, _ := codexMatcherVerdict("(?-u:[é])"); verdict == matcherLoads {
		t.Error(`matcher "(?-u:[é])" loads in the audit, but Codex rejects it`)
	}
	// Non-ASCII group names and {...} repeats: Unicode tables or whitespace
	// the ASCII scan does not model must never drop a hook Codex loads.
	for _, unicodeValid := range []string{"^(?<कि>Bash)$", "(?<Ⅳ>foo)", "^Bash{\u00a01}$", "x{\u20032}"} {
		if verdict, reason := codexMatcherVerdict(unicodeValid); verdict == matcherSkipped {
			t.Errorf("Rust-valid matcher %q: skipped (%s), want loads or unsure", unicodeValid, reason)
		}
	}
	if verdict, reason := codexMatcherVerdict("(?<1é>x)"); verdict != matcherSkipped {
		t.Errorf(`matcher "(?<1é>x)": verdict %d (%s), want skipped for its ASCII digit first`, verdict, reason)
	}
	t.Logf("%d of %d matchers settled", settled, len(cases))
}

func TestAuditCodexTrustUnsureMatcherKeepsRowUnknown(t *testing.T) {
	s := newTrustScenario(t, false)
	report := s.audit()
	item := find(t, report, byCommand("unsure matcher"), "hook under a matcher RE2 cannot check")
	if item.State != StateUnknown || item.Trust.Status != TrustUnknown {
		t.Fatalf("unsure matcher hook = state %q trust %q, want unknown", item.State, item.Trust.Status)
	}
	var diagnosed bool
	for _, diagnostic := range report.Diagnostics {
		diagnosed = diagnosed || (diagnostic.Code == "unverified-matcher" && strings.Contains(diagnostic.Message, item.Trust.Key))
	}
	if !diagnosed {
		t.Fatalf("diagnostics = %+v, want unverified-matcher", report.Diagnostics)
	}
}

func TestAuditCodexTrustUnreadablePluginFileIsSourceError(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads files regardless of permissions")
	}
	s := newTrustScenario(t, false)
	secret := s.write(filepath.Join(s.demo, "secret.txt"), "unreadable\n")
	if err := os.Chmod(secret, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(secret, 0o644) })
	report := s.audit()
	if report.Complete {
		t.Fatal("report complete although a plugin file could not be read")
	}
	if source := sourceState(t, report, s.demo); source.Kind != "plugin-content" || source.State != SourceError {
		t.Fatalf("plugin content source = %+v, want plugin-content error", source)
	}
	absent(t, report, func(item Item) bool { return item.Source.Plugin == "demo@mkt" }, "hook of a plugin the audit could not hash")
	find(t, report, byCommand("echo a"), "surviving user hook")
}
