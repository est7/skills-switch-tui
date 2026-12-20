package hooks

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

const invarianceHandlerScript = `#!/bin/sh
cat >/dev/null
case "$POLICY_INVARIANCE_MODE" in
  sleep)
    printf 'partial-stdout-must-not-leak'
    sleep 30
    ;;
  crash)
    kill -9 $$
    ;;
  *)
    printf 'ran:%s\n' "$1"
    ;;
esac
`

type invarianceSnapshot struct {
	claudeBytes      []byte
	claudeMode       os.FileMode
	codexBytes       []byte
	codexMode        os.FileMode
	codexConfigBytes []byte
	codexConfigMode  os.FileMode
	agyDigest        string
	piDigest         string
	homeDigest       string
	codexHashes      map[string]string
	codexAudit       map[string]codexAuditBaseline
}

type codexAuditBaseline struct {
	Event       string
	Group       int
	Handler     int
	Owner       Owner
	Command     string
	TrustStatus TrustStatus
}

type policyInvarianceFixture struct {
	t           *testing.T
	root        string
	home        string
	resources   string
	claude      string
	codex       string
	codexConfig string
	agyRoot     string
	piRoot      string
	clients     client.Registry
	workApp     string
	workOther   string
	workBlocked string
	outsideRepo string
}

func newPolicyInvarianceFixture(t *testing.T) policyInvarianceFixture {
	t.Helper()
	root := tempResources(t)
	f := policyInvarianceFixture{
		t:           t,
		root:        root,
		home:        filepath.Join(root, "home"),
		resources:   filepath.Join(root, "resources"),
		clients:     client.DefaultRegistry(),
		workApp:     filepath.Join(root, "work", "app"),
		workOther:   filepath.Join(root, "work", "other"),
		workBlocked: filepath.Join(root, "work", "blocked"),
		outsideRepo: filepath.Join(root, "outside", "repo"),
	}
	f.claude = filepath.Join(f.home, ".claude", "settings.json")
	f.codex = filepath.Join(f.home, ".codex", "hooks.json")
	f.codexConfig = filepath.Join(f.home, ".codex", "config.toml")
	f.agyRoot = filepath.Join(f.home, ".gemini", "config", "plugins")
	f.piRoot = filepath.Join(f.home, ".pi", "agent", "extensions")

	for _, dir := range []string{f.workApp, f.workOther, f.workBlocked, f.outsideRepo} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	// Pre-existing unmanaged hooks in all four clients.
	writeFile(t, f.claude, `{
  "model": "opus",
  "env": {"A": "1"},
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit",
        "hooks": [{"type": "command", "command": "/usr/local/bin/lint", "timeout": 30}]
      }
    ],
    "PostToolUse": [
      {
        "matcher": "Write",
        "hooks": [{"type": "command", "command": "/usr/local/bin/fmt"}]
      }
    ]
  },
  "permissions": {"allow": ["Bash(ls:*)"]}
}
`)
	writeFile(t, f.codex, `{
  "description": "existing user hooks",
  "hooks": {
    "PreToolUse": [
      {"matcher": "Bash", "hooks": [{"type": "command", "command": "/usr/local/bin/me hook pretooluse"}]},
      {"hooks": [{"type": "command", "command": "rtk hook", "timeout": 5}]}
    ],
    "PostToolUse": [
      {"hooks": [{"type": "command", "command": "/usr/local/bin/post-existing"}]}
    ],
    "SessionEnd": [
      {"hooks": [{"type": "command", "command": "/usr/local/bin/session-end-existing", "timeout": 3}]}
    ],
    "Stop": [
      {"hooks": [{"type": "command", "command": "/bin/echo stop"}]}
    ]
  }
}
`)
	writeFile(t, filepath.Join(f.agyRoot, "me-guard", "plugin.json"), `{"name": "me-guard", "version": "1.0.0"}`)
	writeFile(t, filepath.Join(f.agyRoot, "me-guard", "hooks.json"), `{"me-guard": {"Stop": [{"command": "me stop"}]}}`)
	writeFile(t, filepath.Join(f.piRoot, "existing.ts"), "export default () => {}\n")

	// Primary four-client bundle: covers enforcing 600s PreToolUse + agy PreInvocation + Pi tool_call,
	// non-enforcing 600s PostToolUse, and short 3s Codex SessionEnd.
	guardDir := filepath.Join(BundlesRoot(f.resources), "guard")
	writeFile(t, filepath.Join(guardDir, BundleFile), `id: guard
description: policy invariance primary bundle
handlers:
  - id: pre-bash
    argv: ["./handler.sh", "guard/pre-bash"]
    fallback: run
  - id: audit-log
    argv: ["./handler.sh", "guard/audit-log"]
    fallback: run
  - id: notify
    argv: ["./handler.sh", "guard/notify"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
  agy-plugin-dir: agy
  pi-extension: pi/index.ts
piCallbacks:
  - handler: pre-bash
    event: tool_call
    enforcing: true
  - handler: notify
    event: session_start
    enforcing: false
`)
	if err := os.WriteFile(filepath.Join(guardDir, "handler.sh"), []byte(invarianceHandlerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(guardDir, "claude.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./handler.sh guard/pre-bash", "statusMessage": "Guarding"}]}],
  "PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./handler.sh guard/audit-log"}]}],
  "Stop": [{"hooks": [{"type": "command", "command": "./handler.sh guard/notify", "async": true}]}]
}}`)
	writeFile(t, filepath.Join(guardDir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./handler.sh guard/pre-bash", "statusMessage": "Guarding"}]}],
  "PostToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./handler.sh guard/audit-log"}]}],
  "SessionEnd": [{"hooks": [{"type": "command", "command": "./handler.sh guard/notify"}]}]
}}`)
	writeFile(t, filepath.Join(guardDir, "agy", "plugin.json"), `{"name": "skills-switch-guard", "version": "1.0.0"}`)
	writeFile(t, filepath.Join(guardDir, "agy", "hooks.json"), `{
  "guard": {
    "PreInvocation": [{"type": "command", "command": "./handler.sh guard/pre-bash", "timeout": 20}],
    "PostToolUse": [{"matcher": "*", "hooks": [{"type": "command", "command": "./handler.sh guard/audit-log", "timeout": 20}]}],
    "Stop": [{"type": "command", "command": "./handler.sh guard/notify"}]
  }
}`)
	writeFile(t, filepath.Join(guardDir, "pi", "index.ts"), "export default function guardExtension() { return { name: 'guard' } }\n")

	// Secondary four-client bundle so <bundle> overrides are verified independently of top-level rules.
	extraDir := filepath.Join(BundlesRoot(f.resources), "extra")
	writeFile(t, filepath.Join(extraDir, BundleFile), `id: extra
description: policy invariance secondary bundle
handlers:
  - id: ping
    argv: ["./handler.sh", "extra/ping"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
  agy-plugin-dir: agy
  pi-extension: pi/index.ts
piCallbacks:
  - handler: ping
    event: session_start
    enforcing: false
`)
	if err := os.WriteFile(filepath.Join(extraDir, "handler.sh"), []byte(invarianceHandlerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(extraDir, "claude.json"), `{"hooks": {
  "Stop": [{"hooks": [{"type": "command", "command": "./handler.sh extra/ping"}]}]
}}`)
	writeFile(t, filepath.Join(extraDir, "codex.json"), `{"hooks": {
  "PostToolUse": [{"hooks": [{"type": "command", "command": "./handler.sh extra/ping"}]}]
}}`)
	writeFile(t, filepath.Join(extraDir, "agy", "plugin.json"), `{"name": "skills-switch-extra", "version": "1.0.0"}`)
	writeFile(t, filepath.Join(extraDir, "agy", "hooks.json"), `{
  "extra": {
    "Stop": [{"type": "command", "command": "./handler.sh extra/ping"}]
  }
}`)
	writeFile(t, filepath.Join(extraDir, "pi", "index.ts"), "export default function extraExtension() { return { name: 'extra' } }\n")

	// Enforcing-only four-client bundle so bundle-level failMode: closed can be
	// tested cleanly without conflicting with non-enforcing sibling handlers.
	enforcerDir := filepath.Join(BundlesRoot(f.resources), "enforcer")
	writeFile(t, filepath.Join(enforcerDir, BundleFile), `id: enforcer
description: policy invariance enforcing-only bundle
handlers:
  - id: gate
    argv: ["./handler.sh", "enforcer/gate"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
  agy-plugin-dir: agy
  pi-extension: pi/index.ts
piCallbacks:
  - handler: gate
    event: tool_call
    enforcing: true
`)
	if err := os.WriteFile(filepath.Join(enforcerDir, "handler.sh"), []byte(invarianceHandlerScript), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(enforcerDir, "claude.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./handler.sh enforcer/gate"}]}]
}}`)
	writeFile(t, filepath.Join(enforcerDir, "codex.json"), `{"hooks": {
  "PreToolUse": [{"matcher": "Bash", "hooks": [{"type": "command", "command": "./handler.sh enforcer/gate"}]}]
}}`)
	writeFile(t, filepath.Join(enforcerDir, "agy", "plugin.json"), `{"name": "skills-switch-enforcer", "version": "1.0.0"}`)
	writeFile(t, filepath.Join(enforcerDir, "agy", "hooks.json"), `{
  "enforcer": {
    "PreInvocation": [{"type": "command", "command": "./handler.sh enforcer/gate", "timeout": 20}]
  }
}`)
	writeFile(t, filepath.Join(enforcerDir, "pi", "index.ts"), "export default function enforcerExtension() { return { name: 'enforcer' } }\n")

	return f
}

func (f policyInvarianceFixture) writeApprovedCodexConfig() {
	f.t.Helper()
	hashes := codexHashes(f.t, f.codex)
	keys := make([]string, 0, len(hashes))
	for key := range hashes {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "[hooks.state.%q]\ntrusted_hash = %q\n\n", key, hashes[key])
	}
	writeFile(f.t, f.codexConfig, b.String())
}

func (f policyInvarianceFixture) auditCodex() (Report, map[string]codexAuditBaseline) {
	f.t.Helper()
	report, err := Audit(Options{
		UserHome:      f.home,
		ResourcesRoot: f.resources,
		Clients:       f.clients,
		Only:          []client.ID{client.Codex},
		RunnerProgram: testProgram,
	})
	if err != nil {
		f.t.Fatalf("Audit(codex) error = %v", err)
	}
	if !report.Complete {
		f.t.Fatalf("Audit(codex) incomplete: sources=%+v diagnostics=%+v", report.Sources, report.Diagnostics)
	}
	if len(report.Diagnostics) > 0 {
		f.t.Fatalf("Audit(codex) reported unexpected diagnostics: %+v", report.Diagnostics)
	}
	got := make(map[string]codexAuditBaseline, len(report.Items))
	for _, item := range report.Items {
		if item.Trust == nil || item.Trust.Key == "" {
			f.t.Fatalf("Codex item missing trust key: %+v", item)
		}
		if item.Position == nil {
			f.t.Fatalf("Codex item missing position: %+v", item)
		}
		got[item.Trust.Key] = codexAuditBaseline{
			Event:       item.Event,
			Group:       item.Position.Group,
			Handler:     item.Position.Handler,
			Owner:       item.Owner,
			Command:     item.Command,
			TrustStatus: item.Trust.Status,
		}
	}
	return report, got
}

func (f policyInvarianceFixture) captureSnapshot(bundles ...string) invarianceSnapshot {
	f.t.Helper()
	statMode := func(path string) os.FileMode {
		info, err := os.Lstat(path)
		if err != nil {
			f.t.Fatalf("Lstat(%s): %v", path, err)
		}
		return info.Mode()
	}
	// Verify initial agy managed dirs (real dirs with exact 3 files) and Pi
	// extension symlinks once here; repeated per-edit checks rely on treeDigest,
	// which hashes every entry name, mode, file content, and raw symlink target.
	for _, id := range bundles {
		dir := filepath.Join(f.agyRoot, managedPrefix+id)
		info, err := os.Lstat(dir)
		if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			f.t.Fatalf("agy plugin dir %s = (%v, %v), want real directory", dir, info, err)
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			f.t.Fatalf("ReadDir(%s): %v", dir, err)
		}
		names := make([]string, 0, len(entries))
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		sort.Strings(names)
		if want := []string{managedMarkerFile, agyPluginHooksFile, agyPluginManifestFile}; !reflect.DeepEqual(names, want) {
			f.t.Fatalf("agy dir %s entries = %v, want %v", id, names, want)
		}

		linkPath := filepath.Join(f.piRoot, managedPrefix+id+".ts")
		linkInfo, err := os.Lstat(linkPath)
		if err != nil || linkInfo.Mode()&os.ModeSymlink == 0 {
			f.t.Fatalf("Pi extension %s = (%v, %v), want symlink", linkPath, linkInfo, err)
		}
		if _, err := os.Readlink(linkPath); err != nil {
			f.t.Fatalf("Readlink(%s): %v", linkPath, err)
		}
	}
	_, codexAudit := f.auditCodex()
	return invarianceSnapshot{
		claudeBytes:      readBytes(f.t, f.claude),
		claudeMode:       statMode(f.claude),
		codexBytes:       readBytes(f.t, f.codex),
		codexMode:        statMode(f.codex),
		codexConfigBytes: readBytes(f.t, f.codexConfig),
		codexConfigMode:  statMode(f.codexConfig),
		agyDigest:        treeDigest(f.t, f.agyRoot),
		piDigest:         treeDigest(f.t, f.piRoot),
		homeDigest:       treeDigest(f.t, f.home),
		codexHashes:      codexHashes(f.t, f.codex),
		codexAudit:       codexAudit,
	}
}

func (f policyInvarianceFixture) assertUnchanged(step string, want invarianceSnapshot) Report {
	f.t.Helper()
	checkFile := func(label, path string, wantBytes []byte, wantMode os.FileMode) {
		info, err := os.Lstat(path)
		if err != nil {
			f.t.Fatalf("[%s] Lstat(%s): %v", step, path, err)
		}
		if info.Mode() != wantMode {
			f.t.Fatalf("[%s] %s mode = %v, want %v", step, label, info.Mode(), wantMode)
		}
		gotBytes := readBytes(f.t, path)
		if !bytes.Equal(gotBytes, wantBytes) {
			f.t.Fatalf("[%s] %s bytes changed!\n--- before ---\n%s\n--- after ---\n%s", step, label, wantBytes, gotBytes)
		}
	}
	checkFile("Claude settings", f.claude, want.claudeBytes, want.claudeMode)
	checkFile("Codex hooks.json", f.codex, want.codexBytes, want.codexMode)
	checkFile("Codex config.toml", f.codexConfig, want.codexConfigBytes, want.codexConfigMode)

	if got := treeDigest(f.t, f.agyRoot); got != want.agyDigest {
		f.t.Fatalf("[%s] agy plugins tree changed:\n--- before ---\n%s\n--- after ---\n%s", step, want.agyDigest, got)
	}
	if got := treeDigest(f.t, f.piRoot); got != want.piDigest {
		f.t.Fatalf("[%s] Pi extensions tree changed:\n--- before ---\n%s\n--- after ---\n%s", step, want.piDigest, got)
	}
	if got := treeDigest(f.t, f.home); got != want.homeDigest {
		f.t.Fatalf("[%s] fixture HOME tree changed:\n--- before ---\n%s\n--- after ---\n%s", step, want.homeDigest, got)
	}
	if gotHashes := codexHashes(f.t, f.codex); !reflect.DeepEqual(gotHashes, want.codexHashes) {
		f.t.Fatalf("[%s] Codex trusted_hash map changed:\ngot:  %#v\nwant: %#v", step, gotHashes, want.codexHashes)
	}
	report, gotAudit := f.auditCodex()
	if !reflect.DeepEqual(gotAudit, want.codexAudit) {
		f.t.Fatalf("[%s] Codex audit trust/position snapshot changed:\ngot:  %#v\nwant: %#v", step, gotAudit, want.codexAudit)
	}
	return report
}

func (f policyInvarianceFixture) runHook(clientID client.ID, target, event, cwd string, extraEnv ...string) Outcome {
	f.t.Helper()
	eventKey := "hook_event_name"
	if clientID == client.Agy {
		eventKey = "hookEventName"
	}
	payloadMap := map[string]any{eventKey: event}
	if cwd != "" {
		payloadMap["cwd"] = cwd
	}
	payload, err := json.Marshal(payloadMap)
	if err != nil {
		f.t.Fatal(err)
	}
	env := append([]string{"PATH=" + os.Getenv("PATH")}, extraEnv...)
	outcome, err := Run(context.Background(), RunOptions{
		ResourcesRoot: f.resources,
		Clients:       f.clients,
		Client:        clientID,
		Target:        target,
		Stdin:         bytes.NewReader(payload),
		Environ:       env,
	})
	if err != nil {
		f.t.Fatalf("Run(%s, %s, %s) error = %v", clientID, target, event, err)
	}
	return outcome
}

func managedCodexItem(t *testing.T, report Report, event, bundle, handler string) Item {
	t.Helper()
	needle := bundle + "/" + handler
	for _, item := range report.Items {
		if item.Owner == OwnerManaged && item.Event == event && strings.Contains(item.Command, needle) {
			return item
		}
	}
	t.Fatalf("managed Codex item %s %s not found in %+v", event, needle, report.Items)
	return Item{}
}

// TestPolicyInvarianceFourClientMatrix proves spec §3.3 and §4 item 7:
// editing every policy axis (enabled, unattended, repos, timeout, failMode)
// across top-level, <bundle>, <bundle>/<handler>, and unset via UpdatePolicy
// and SavePolicy changes runtime `hooks run` behavior while leaving Claude
// settings, Codex hooks.json + config.toml, generated agy plugin dirs, Pi
// extension symlinks, and every Codex entry's [hooks.state] key, index,
// trusted_hash, and TrustTrusted audit status 100% unchanged.
func TestPolicyInvarianceFourClientMatrix(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks and POSIX shell handlers require Unix")
	}
	f := newPolicyInvarianceFixture(t)
	allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}

	manager, err := NewBundleManager(f.home, f.resources, f.clients, testProgram)
	if err != nil {
		t.Fatal(err)
	}
	var ops []BundleOperation
	for _, bundleID := range []string{"guard", "extra", "enforcer"} {
		for _, clientID := range allClients {
			ops = append(ops, BundleOperation{Bundle: bundleID, Client: clientID, Enabled: true})
		}
	}
	result, err := manager.Apply(ops)
	if err != nil || !result.Changed {
		t.Fatalf("initial Apply(enable guard+extra+enforcer) = (%+v, %v), want changed", result, err)
	}

	// Approve every unmanaged and newly projected managed Codex hook in config.toml.
	f.writeApprovedCodexConfig()
	baseline := f.captureSnapshot("guard", "extra", "enforcer")

	// Sanity-check that baseline covers unmanaged + managed hooks on regular 600s events and 3s SessionEnd, all TrustTrusted.
	managedCount := 0
	unmanagedCount := 0
	sawSessionEndManaged := false
	for key, entry := range baseline.codexAudit {
		if entry.TrustStatus != TrustTrusted {
			t.Fatalf("baseline Codex entry %s status = %q, want %q", key, entry.TrustStatus, TrustTrusted)
		}
		if entry.Owner == OwnerManaged {
			managedCount++
			if entry.Event == "SessionEnd" {
				sawSessionEndManaged = true
			}
		} else {
			unmanagedCount++
		}
	}
	if managedCount != 5 || unmanagedCount != 5 || !sawSessionEndManaged {
		t.Fatalf("unexpected baseline Codex audit breakdown: managed=%d unmanaged=%d sessionEndManaged=%t", managedCount, unmanagedCount, sawSessionEndManaged)
	}

	// Helpers for checking runtime outcomes.
	assertRan := func(step string, clientID client.ID, target, event, cwd string, env ...string) {
		t.Helper()
		outcome := f.runHook(clientID, target, event, cwd, env...)
		wantOut := "ran:" + target + "\n"
		if outcome.Code != 0 || string(outcome.Stdout) != wantOut {
			t.Fatalf("[%s] %s %s (%s) = code %d stdout %q stderr %q, want code 0 stdout %q",
				step, clientID, target, event, outcome.Code, outcome.Stdout, outcome.Stderr, wantOut)
		}
	}
	assertSkipped := func(step string, clientID client.ID, target, event, cwd string, env ...string) {
		t.Helper()
		outcome := f.runHook(clientID, target, event, cwd, env...)
		wantOut := ""
		if clientID == client.Agy {
			wantOut = "{}\n"
		}
		if outcome.Code != 0 || string(outcome.Stdout) != wantOut || len(outcome.Stderr) != 0 {
			f.t.Fatalf("[%s] %s %s (%s) skip = code %d stdout %q stderr %q, want code 0 stdout %q stderr empty",
				step, clientID, target, event, outcome.Code, outcome.Stdout, outcome.Stderr, wantOut)
		}
	}
	update := func(step string, mutate func(*Policy) error) Report {
		t.Helper()
		if _, _, err := UpdatePolicy(f.resources, mutate); err != nil {
			t.Fatalf("[%s] UpdatePolicy error = %v", step, err)
		}
		return f.assertUnchanged(step, baseline)
	}
	save := func(step string, policy Policy) Report {
		t.Helper()
		bundles, err := LoadBundles(f.resources)
		if err != nil {
			t.Fatalf("[%s] LoadBundles error = %v", step, err)
		}
		if _, err := SavePolicy(f.resources, policy, bundles); err != nil {
			t.Fatalf("[%s] SavePolicy error = %v", step, err)
		}
		return f.assertUnchanged(step, baseline)
	}

	// Verify baseline default runtime: every client runs its handler.
	assertRan("baseline", client.Claude, "guard/pre-bash", "PreToolUse", f.workApp)
	assertRan("baseline", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp)
	assertRan("baseline", client.Codex, "guard/notify", "SessionEnd", f.workApp)
	assertRan("baseline", client.Agy, "guard/pre-bash", "PreInvocation", f.workApp)
	assertRan("baseline", client.Pi, "guard/pre-bash", "tool_call", f.workApp)
	assertRan("baseline", client.Codex, "extra/ping", "PostToolUse", f.workApp)
	assertRan("baseline", client.Codex, "enforcer/gate", "PreToolUse", f.workApp)
	f.assertUnchanged("after baseline runs", baseline)

	// Axis 1: enabled (true -> false -> bundle override true -> handler override false -> true / unset).
	report := update("enabled: top-level false", func(p *Policy) error {
		p.Enabled = boolPtr(false)
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["enabled"]; got != "false" {
		t.Fatalf("audit policy enabled = %q, want false", got)
	}
	assertSkipped("enabled: top-level false", client.Claude, "guard/pre-bash", "PreToolUse", f.workApp)
	assertSkipped("enabled: top-level false", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp)
	assertSkipped("enabled: top-level false", client.Codex, "guard/notify", "SessionEnd", f.workApp)
	assertSkipped("enabled: top-level false", client.Agy, "guard/pre-bash", "PreInvocation", f.workApp)
	assertSkipped("enabled: top-level false", client.Pi, "guard/pre-bash", "tool_call", f.workApp)
	assertSkipped("enabled: top-level false", client.Codex, "extra/ping", "PostToolUse", f.workApp)

	report = update("enabled: bundle override guard true", func(p *Policy) error {
		if p.Overrides == nil {
			p.Overrides = map[string]Rules{}
		}
		p.Overrides["guard"] = Rules{Enabled: boolPtr(true)}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["enabled"]; got != "true" {
		t.Fatalf("audit policy guard enabled = %q, want true", got)
	}
	if got := managedCodexItem(t, report, "PostToolUse", "extra", "ping").Policy["enabled"]; got != "false" {
		t.Fatalf("audit policy extra enabled = %q, want false", got)
	}
	assertRan("enabled: bundle override guard true", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp)
	assertRan("enabled: bundle override guard true", client.Agy, "guard/pre-bash", "PreInvocation", f.workApp)
	assertSkipped("enabled: bundle override guard true", client.Codex, "extra/ping", "PostToolUse", f.workApp)

	report = update("enabled: handler override guard/notify false", func(p *Policy) error {
		p.Overrides["guard/notify"] = Rules{Enabled: boolPtr(false)}
		return nil
	})
	if got := managedCodexItem(t, report, "SessionEnd", "guard", "notify").Policy["enabled"]; got != "false" {
		t.Fatalf("audit policy guard/notify enabled = %q, want false", got)
	}
	assertRan("enabled: handler override", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp)
	assertSkipped("enabled: handler override", client.Codex, "guard/notify", "SessionEnd", f.workApp)
	assertSkipped("enabled: handler override", client.Claude, "guard/notify", "Stop", f.workApp)
	assertSkipped("enabled: handler override", client.Agy, "guard/notify", "Stop", f.workApp)
	assertSkipped("enabled: handler override", client.Pi, "guard/notify", "session_start", f.workApp)

	save("enabled: restore top-level true via SavePolicy", Policy{Rules: Rules{Enabled: boolPtr(true)}})
	assertRan("enabled: restored true", client.Codex, "guard/notify", "SessionEnd", f.workApp)
	assertRan("enabled: restored true", client.Codex, "extra/ping", "PostToolUse", f.workApp)

	// Axis 2: unattended (top-level skip -> bundle override skip -> handler override run -> run).
	report = update("unattended: top-level skip", func(p *Policy) error {
		p.Enabled = nil
		p.Unattended = UnattendedSkip
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["unattended"]; got != "skip" {
		t.Fatalf("audit policy unattended = %q, want skip", got)
	}
	assertSkipped("unattended: skip with ME_LANE=delegated", client.Claude, "guard/pre-bash", "PreToolUse", f.workApp, "ME_LANE=delegated")
	assertSkipped("unattended: skip with ME_LANE=delegated", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp, "ME_LANE=delegated")
	assertSkipped("unattended: skip with ME_LANE=delegated", client.Agy, "guard/pre-bash", "PreInvocation", f.workApp, "ME_LANE=delegated")
	assertSkipped("unattended: skip with ME_LANE=delegated", client.Pi, "guard/pre-bash", "tool_call", f.workApp, "ME_LANE=delegated")
	assertRan("unattended: interactive still runs", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp)

	report = update("unattended: bundle override guard skip", func(p *Policy) error {
		p.Unattended = ""
		p.Overrides = map[string]Rules{
			"guard": {Unattended: UnattendedSkip},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["unattended"]; got != "skip" {
		t.Fatalf("audit policy guard bundle unattended = %q, want skip", got)
	}
	if got := managedCodexItem(t, report, "PostToolUse", "extra", "ping").Policy["unattended"]; got != "run" {
		t.Fatalf("audit policy extra unattended = %q, want run", got)
	}
	assertSkipped("unattended: bundle override skips guard", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp, "ME_LANE=delegated")
	assertSkipped("unattended: bundle override skips guard agy", client.Agy, "guard/pre-bash", "PreInvocation", f.workApp, "ME_LANE=delegated")
	assertRan("unattended: bundle override leaves extra running", client.Codex, "extra/ping", "PostToolUse", f.workApp, "ME_LANE=delegated")

	update("unattended: handler override guard/pre-bash run", func(p *Policy) error {
		p.Overrides["guard/pre-bash"] = Rules{Unattended: UnattendedRun}
		return nil
	})
	assertRan("unattended: handler override runs under ME_LANE=delegated", client.Codex, "guard/pre-bash", "PreToolUse", f.workApp, "ME_LANE=delegated")
	assertSkipped("unattended: bundle override still skips guard/audit-log under ME_LANE=delegated", client.Codex, "guard/audit-log", "PostToolUse", f.workApp, "ME_LANE=delegated")

	update("unattended: restore top-level run", func(p *Policy) error {
		p.Unattended = UnattendedRun
		p.Overrides = nil
		return nil
	})
	assertRan("unattended: restored run", client.Codex, "guard/audit-log", "PostToolUse", f.workApp, "ME_LANE=delegated")

	// Axis 3: repos (include + exclude -> narrowed bundle override -> widened handler override -> cleared).
	workGlob := filepath.Join(f.root, "work", "*")
	report = update("repos: top-level include + exclude", func(p *Policy) error {
		p.Unattended = ""
		p.Repos = &RepoScope{
			Include: []string{workGlob},
			Exclude: []string{f.workBlocked},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["repos"]; !strings.Contains(got, "include") || !strings.Contains(got, "exclude") {
		t.Fatalf("audit policy repos = %q, want include + exclude", got)
	}
	assertRan("repos: included work/app", client.Claude, "guard/pre-bash", "PreToolUse", f.workApp)
	assertRan("repos: included work/other", client.Codex, "guard/pre-bash", "PreToolUse", f.workOther)
	assertSkipped("repos: excluded work/blocked", client.Codex, "guard/pre-bash", "PreToolUse", f.workBlocked)
	assertSkipped("repos: outside repo", client.Agy, "guard/pre-bash", "PreInvocation", f.outsideRepo)
	assertSkipped("repos: outside repo pi", client.Pi, "guard/pre-bash", "tool_call", f.outsideRepo)

	update("repos: narrowed bundle override guard", func(p *Policy) error {
		if p.Overrides == nil {
			p.Overrides = map[string]Rules{}
		}
		p.Overrides["guard"] = Rules{Repos: &RepoScope{Include: []string{f.workApp}}}
		return nil
	})
	assertRan("repos: guard narrowed work/app", client.Codex, "guard/audit-log", "PostToolUse", f.workApp)
	assertSkipped("repos: guard narrowed work/other", client.Codex, "guard/audit-log", "PostToolUse", f.workOther)
	assertRan("repos: extra still inherits top-level work/other", client.Codex, "extra/ping", "PostToolUse", f.workOther)

	save("repos: widened handler override guard/pre-bash empty scope via SavePolicy", Policy{
		Rules: Rules{
			Repos: &RepoScope{Include: []string{workGlob}, Exclude: []string{f.workBlocked}},
		},
		Overrides: map[string]Rules{
			"guard":          {Repos: &RepoScope{Include: []string{f.workApp}}},
			"guard/pre-bash": {Repos: &RepoScope{}},
		},
	})
	assertRan("repos: widened guard/pre-bash runs outside", client.Codex, "guard/pre-bash", "PreToolUse", f.outsideRepo)
	assertSkipped("repos: guard/audit-log stays narrowed", client.Codex, "guard/audit-log", "PostToolUse", f.outsideRepo)

	report = update("repos: cleared", func(p *Policy) error {
		p.Repos = nil
		p.Overrides = nil
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["repos"]; got != "any" {
		t.Fatalf("audit policy repos after clear = %q, want any", got)
	}
	assertRan("repos: cleared runs outside", client.Codex, "guard/audit-log", "PostToolUse", f.outsideRepo)

	// Axis 4: timeout (bundle overrides -> handler override -> 2s top-level across 3s SessionEnd -> 150ms runtime kill -> unset).
	report = update("timeout: bundle overrides guard=2s and extra=15s", func(p *Policy) error {
		p.Overrides = map[string]Rules{
			"guard": {Timeout: &Timeout{Duration: 2 * time.Second}},
			"extra": {Timeout: &Timeout{Duration: 15 * time.Second}},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["timeout"]; got != "2s" {
		t.Fatalf("audit policy guard bundle PreToolUse timeout = %q, want 2s", got)
	}
	if got := managedCodexItem(t, report, "SessionEnd", "guard", "notify").Policy["timeout"]; got != "2s" {
		t.Fatalf("audit policy guard bundle SessionEnd timeout = %q, want 2s", got)
	}
	if got := managedCodexItem(t, report, "PostToolUse", "extra", "ping").Policy["timeout"]; got != "15s" {
		t.Fatalf("audit policy extra bundle timeout = %q, want 15s", got)
	}
	if got := managedCodexItem(t, report, "PreToolUse", "enforcer", "gate").Policy["timeout"]; got != "9m59s" {
		t.Fatalf("audit policy enforcer default timeout = %q, want 9m59s", got)
	}

	report = update("timeout: handler override 15s on guard/pre-bash and guard/audit-log", func(p *Policy) error {
		p.Overrides = map[string]Rules{
			"guard/pre-bash":  {Timeout: &Timeout{Duration: 15 * time.Second}},
			"guard/audit-log": {Timeout: &Timeout{Duration: 15 * time.Second}},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["timeout"]; got != "15s" {
		t.Fatalf("audit policy guard/pre-bash timeout = %q, want 15s", got)
	}
	if got := managedCodexItem(t, report, "SessionEnd", "guard", "notify").Policy["timeout"]; got != "2.7s" {
		t.Fatalf("audit policy guard/notify default timeout = %q, want 2.7s", got)
	}

	report = update("timeout: 2s top-level covering 3s SessionEnd", func(p *Policy) error {
		p.Timeout = &Timeout{Duration: 2 * time.Second}
		p.Overrides = nil
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["timeout"]; got != "2s" {
		t.Fatalf("audit policy pre-bash timeout = %q, want 2s", got)
	}
	if got := managedCodexItem(t, report, "SessionEnd", "guard", "notify").Policy["timeout"]; got != "2s" {
		t.Fatalf("audit policy SessionEnd timeout = %q, want 2s", got)
	}

	update("timeout: 150ms bundle override on enforcer and handler override on guard/pre-bash trigger runtime timeout", func(p *Policy) error {
		p.Overrides = map[string]Rules{
			"enforcer":       {Timeout: &Timeout{Duration: 150 * time.Millisecond}},
			"guard/pre-bash": {Timeout: &Timeout{Duration: 150 * time.Millisecond}},
		}
		return nil
	})
	for _, tc := range []struct {
		clientID client.ID
		target   string
		event    string
		wantOut  string
	}{
		{client.Claude, "guard/pre-bash", "PreToolUse", ""},
		{client.Codex, "guard/pre-bash", "PreToolUse", ""},
		{client.Agy, "guard/pre-bash", "PreInvocation", "{}\n"},
		{client.Pi, "guard/pre-bash", "tool_call", ""},
		{client.Codex, "enforcer/gate", "PreToolUse", ""},
	} {
		outcome := f.runHook(tc.clientID, tc.target, tc.event, f.workApp, "POLICY_INVARIANCE_MODE=sleep")
		if outcome.Code != 0 || string(outcome.Stdout) != tc.wantOut || !strings.Contains(string(outcome.Stderr), "timed out after 150ms") {
			t.Fatalf("[timeout 150ms %s %s] = code %d stdout %q stderr %q, want abstention + timeout notice",
				tc.clientID, tc.target, outcome.Code, outcome.Stdout, outcome.Stderr)
		}
	}

	report = update("timeout: unset returns to native defaults", func(p *Policy) error {
		p.Timeout = nil
		p.Overrides = nil
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["timeout"]; got != "9m59s" {
		t.Fatalf("audit policy default PreToolUse timeout = %q, want 9m59s", got)
	}
	if got := managedCodexItem(t, report, "SessionEnd", "guard", "notify").Policy["timeout"]; got != "2.7s" {
		t.Fatalf("audit policy default SessionEnd timeout = %q, want 2.7s", got)
	}

	// Axis 5: failMode (bundle override closed/open on enforcer + handler override closed/open on guard/pre-bash -> unset).
	report = update("failMode: bundle override closed on enforcing bundle enforcer", func(p *Policy) error {
		p.Overrides = map[string]Rules{
			"enforcer": {FailMode: FailClosed},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "enforcer", "gate").Policy["failMode"]; got != "closed" {
		t.Fatalf("audit policy enforcer bundle failMode = %q, want closed", got)
	}
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["failMode"]; got != "open" {
		t.Fatalf("audit policy guard/pre-bash failMode = %q, want open", got)
	}
	for _, tc := range []struct {
		clientID client.ID
		event    string
	}{
		{client.Claude, "PreToolUse"},
		{client.Codex, "PreToolUse"},
		{client.Pi, "tool_call"},
	} {
		outcome := f.runHook(tc.clientID, "enforcer/gate", tc.event, f.workApp, "POLICY_INVARIANCE_MODE=crash")
		if outcome.Code != 2 || len(outcome.Stdout) != 0 || !strings.Contains(string(outcome.Stderr), "failMode closed denies") {
			t.Fatalf("[failMode bundle closed %s] = code %d stdout %q stderr %q, want exit 2 denial",
				tc.clientID, outcome.Code, outcome.Stdout, outcome.Stderr)
		}
	}
	agyEnforcerDeny := f.runHook(client.Agy, "enforcer/gate", "PreInvocation", f.workApp, "POLICY_INVARIANCE_MODE=crash")
	if agyEnforcerDeny.Code != 0 || !strings.Contains(string(agyEnforcerDeny.Stdout), `"terminationBehavior":"terminate"`) {
		t.Fatalf("[failMode bundle closed agy PreInvocation] = code %d stdout %q stderr %q, want terminate JSON denial",
			agyEnforcerDeny.Code, agyEnforcerDeny.Stdout, agyEnforcerDeny.Stderr)
	}
	guardStillOpen := f.runHook(client.Codex, "guard/pre-bash", "PreToolUse", f.workApp, "POLICY_INVARIANCE_MODE=crash")
	if guardStillOpen.Code != 0 || !strings.Contains(string(guardStillOpen.Stderr), "failMode open continues") {
		t.Fatalf("[failMode bundle closed isolation] guard/pre-bash = code %d stderr %q, want failMode open",
			guardStillOpen.Code, guardStillOpen.Stderr)
	}

	save("failMode: bundle override back to open via SavePolicy", Policy{
		Overrides: map[string]Rules{
			"enforcer": {FailMode: FailOpen},
		},
	})
	enforcerOpen := f.runHook(client.Codex, "enforcer/gate", "PreToolUse", f.workApp, "POLICY_INVARIANCE_MODE=crash")
	if enforcerOpen.Code != 0 || !strings.Contains(string(enforcerOpen.Stderr), "failMode open continues") {
		t.Fatalf("[failMode bundle open] = code %d stderr %q, want failMode open", enforcerOpen.Code, enforcerOpen.Stderr)
	}

	report = update("failMode: explicit open on guard/pre-bash", func(p *Policy) error {
		p.Overrides = map[string]Rules{
			"guard/pre-bash": {FailMode: FailOpen},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["failMode"]; got != "open" {
		t.Fatalf("audit policy failMode = %q, want open", got)
	}
	for _, tc := range []struct {
		clientID client.ID
		event    string
		wantOut  string
	}{
		{client.Claude, "PreToolUse", ""},
		{client.Codex, "PreToolUse", ""},
		{client.Agy, "PreInvocation", "{}\n"},
		{client.Pi, "tool_call", ""},
	} {
		outcome := f.runHook(tc.clientID, "guard/pre-bash", tc.event, f.workApp, "POLICY_INVARIANCE_MODE=crash")
		if outcome.Code != 0 || string(outcome.Stdout) != tc.wantOut || !strings.Contains(string(outcome.Stderr), "failMode open continues") {
			t.Fatalf("[failMode open %s] = code %d stdout %q stderr %q, want abstention + open notice",
				tc.clientID, outcome.Code, outcome.Stdout, outcome.Stderr)
		}
	}

	report = update("failMode: closed on enforcing guard/pre-bash", func(p *Policy) error {
		p.Overrides = map[string]Rules{
			"guard/pre-bash": {FailMode: FailClosed},
		}
		return nil
	})
	if got := managedCodexItem(t, report, "PreToolUse", "guard", "pre-bash").Policy["failMode"]; got != "closed" {
		t.Fatalf("audit policy failMode = %q, want closed", got)
	}
	for _, tc := range []struct {
		clientID client.ID
		event    string
	}{
		{client.Claude, "PreToolUse"},
		{client.Codex, "PreToolUse"},
		{client.Pi, "tool_call"},
	} {
		outcome := f.runHook(tc.clientID, "guard/pre-bash", tc.event, f.workApp, "POLICY_INVARIANCE_MODE=crash")
		if outcome.Code != 2 || len(outcome.Stdout) != 0 || !strings.Contains(string(outcome.Stderr), "failMode closed denies") {
			t.Fatalf("[failMode closed %s] = code %d stdout %q stderr %q, want exit 2 denial",
				tc.clientID, outcome.Code, outcome.Stdout, outcome.Stderr)
		}
	}
	agyDeny := f.runHook(client.Agy, "guard/pre-bash", "PreInvocation", f.workApp, "POLICY_INVARIANCE_MODE=crash")
	if agyDeny.Code != 0 || !strings.Contains(string(agyDeny.Stdout), `"terminationBehavior":"terminate"`) {
		t.Fatalf("[failMode closed agy PreInvocation] = code %d stdout %q stderr %q, want terminate JSON denial",
			agyDeny.Code, agyDeny.Stdout, agyDeny.Stderr)
	}

	save("failMode: back to open via SavePolicy", Policy{
		Overrides: map[string]Rules{
			"guard/pre-bash": {FailMode: FailOpen},
		},
	})
	openAgain := f.runHook(client.Codex, "guard/pre-bash", "PreToolUse", f.workApp, "POLICY_INVARIANCE_MODE=crash")
	if openAgain.Code != 0 || len(openAgain.Stdout) != 0 || !strings.Contains(string(openAgain.Stderr), "failMode open continues") {
		t.Fatalf("[failMode open again] = code %d stdout %q stderr %q, want open abstention",
			openAgain.Code, openAgain.Stdout, openAgain.Stderr)
	}

	update("final unset: empty policy", func(p *Policy) error {
		*p = Policy{}
		return nil
	})
	f.assertUnchanged("after full matrix + runtime runs", baseline)
}

// TestPolicyInvarianceAgyPreToolUseOverridePreservesAllClientFiles confirms
// that even when an installed bundle binds agy PreToolUse (which requires an
// explicit override keeping enabled/unattended/repos/failMode compatible at
// plan time), editing top-level and sibling handler policy leaves all four
// client targets and Codex trusted_hash values byte-identical.
func TestPolicyInvarianceAgyPreToolUseOverridePreservesAllClientFiles(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	f := newFourClientFixture(t)
	allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}
	f.mustApply("guard", true, allClients...)

	codexConfig := filepath.Join(f.home, ".codex", "config.toml")
	hashesBefore := codexHashes(t, f.codex)
	keys := make([]string, 0, len(hashesBefore))
	for key := range hashesBefore {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	var b strings.Builder
	for _, key := range keys {
		fmt.Fprintf(&b, "[hooks.state.%q]\ntrusted_hash = %q\n\n", key, hashesBefore[key])
	}
	writeFile(t, codexConfig, b.String())

	homeBefore := treeDigest(t, f.home)
	claudeBefore := readBytes(t, f.claude)
	codexBefore := readBytes(t, f.codex)
	configBefore := readBytes(t, codexConfig)

	bundles, err := LoadBundles(f.resources)
	if err != nil {
		t.Fatal(err)
	}
	for index, policy := range []Policy{
		{
			Rules: Rules{
				Enabled:    boolPtr(false),
				Unattended: UnattendedSkip,
				Repos:      &RepoScope{Include: []string{"/work/*"}, Exclude: []string{"/work/vendor"}},
				Timeout:    &Timeout{Duration: 2 * time.Second},
				FailMode:   FailOpen,
			},
			Overrides: map[string]Rules{
				"guard/pre-bash": {
					Enabled:    boolPtr(true),
					Unattended: UnattendedRun,
					Repos:      &RepoScope{},
					Timeout:    &Timeout{Duration: 15 * time.Second},
					FailMode:   FailClosed,
				},
			},
		},
		{
			Overrides: map[string]Rules{
				"guard/pre-bash": {Timeout: &Timeout{Duration: 10 * time.Second}, FailMode: FailClosed},
				"guard/notify":   {Enabled: boolPtr(false)},
			},
		},
		{},
	} {
		if _, err := SavePolicy(f.resources, policy, bundles); err != nil {
			t.Fatalf("step %d SavePolicy error = %v", index, err)
		}
		if after := treeDigest(t, f.home); after != homeBefore {
			t.Fatalf("step %d HOME changed:\nbefore:\n%s\nafter:\n%s", index, homeBefore, after)
		}
		if !bytes.Equal(readBytes(t, f.claude), claudeBefore) {
			t.Fatalf("step %d Claude settings bytes changed", index)
		}
		if !bytes.Equal(readBytes(t, f.codex), codexBefore) {
			t.Fatalf("step %d Codex hooks.json bytes changed", index)
		}
		if !bytes.Equal(readBytes(t, codexConfig), configBefore) {
			t.Fatalf("step %d Codex config.toml bytes changed", index)
		}
		if afterHashes := codexHashes(t, f.codex); !reflect.DeepEqual(afterHashes, hashesBefore) {
			t.Fatalf("step %d Codex hashes changed: got %#v, want %#v", index, afterHashes, hashesBefore)
		}
		report, err := Audit(Options{
			UserHome:      f.home,
			ResourcesRoot: f.resources,
			Clients:       client.DefaultRegistry(),
			Only:          []client.ID{client.Codex},
			RunnerProgram: testProgram,
		})
		if err != nil || !report.Complete || len(report.Diagnostics) > 0 {
			t.Fatalf("step %d Audit(codex) = complete:%t diag:%+v err:%v", index, report.Complete, report.Diagnostics, err)
		}
		for _, item := range report.Items {
			if item.Trust == nil || item.Trust.Status != TrustTrusted {
				t.Fatalf("step %d Codex item trust degraded: %+v", index, item)
			}
		}
	}
}
