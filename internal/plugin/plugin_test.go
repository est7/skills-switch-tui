package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/resource"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

type testFixture struct {
	t           *testing.T
	root        string
	resources   string
	project     string
	home        string
	runnerPath  string
	layout      resource.Layout
	clients     client.Registry
	skills      catalog.Catalog
	mcpCatalog  mcp.Catalog
	hookBundles []hooks.Bundle
	userRes     map[userresource.Kind]userresource.Catalog
}

func newTestFixture(t *testing.T) *testFixture {
	t.Helper()
	root := t.TempDir()
	resourcesDir := filepath.Join(root, "resources")
	projectDir := filepath.Join(root, "project")
	homeDir := filepath.Join(root, "home")
	binDir := filepath.Join(root, "bin")
	for _, dir := range []string{resourcesDir, projectDir, homeDir, binDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	runnerPath := filepath.Join(binDir, "skills-switch")
	if err := os.WriteFile(runnerPath, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake runner: %v", err)
	}
	layout, err := resource.NewLayout(resourcesDir)
	if err != nil {
		t.Fatalf("new layout: %v", err)
	}
	f := &testFixture{
		t:          t,
		root:       root,
		resources:  resourcesDir,
		project:    projectDir,
		home:       homeDir,
		runnerPath: runnerPath,
		layout:     layout,
		clients:    client.DefaultRegistry(),
	}
	f.seedResources()
	f.reload()
	return f
}

func (f *testFixture) writeFile(path, content string, mode os.FileMode) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatalf("mkdir parent %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), mode); err != nil {
		f.t.Fatalf("write %s: %v", path, err)
	}
}

func (f *testFixture) seedResources() {
	f.t.Helper()
	// Skills: shared global-friendly, shared project-friendly, claude-only, common shared.
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "catalog.yaml"), "version: 1\nsources: {}\n", 0o644)
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "shared", "rtk", "SKILL.md"), "---\nname: rtk\ndescription: RTK global skill\n---\n# RTK\n", 0o644)
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "shared", "review", "SKILL.md"), "---\nname: review\ndescription: Project review skill\n---\n# Review\n", 0o644)
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "shared", "common", "SKILL.md"), "---\nname: common\ndescription: Common shared skill\n---\n# Common\n", 0o644)
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "claude", "claude-helper", "SKILL.md"), "---\nname: claude-helper\ndescription: Claude only skill\n---\n# Claude\n", 0o644)

	// MCP catalog: global stdio server, project HTTP server, shared server, and Codex-incompatible server.
	mcpJSON := `{
  "version": 1,
  "mcpServers": {
    "rtk-mcp": {
      "transport": "stdio",
      "command": "npx",
      "args": ["-y", "@example/rtk-mcp"]
    },
    "proj-mcp": {
      "transport": "http",
      "url": "https://example.invalid/mcp"
    },
    "common-mcp": {
      "transport": "stdio",
      "command": "node",
      "args": ["common.js"]
    },
    "codex-incompat": {
      "transport": "http",
      "url": "https://example.invalid/custom",
      "headers": {
        "X-Custom": "prefix-${API_TOKEN}"
      }
    }
  }
}
`
	f.writeFile(f.layout.MCPCatalogFile(), mcpJSON, 0o644)

	// Hook bundle supporting all 4 adapters: claude-json, codex-json, agy-plugin-dir, pi-extension.
	guardDir := filepath.Join(hooks.BundlesRoot(f.resources), "guard")
	f.writeFile(filepath.Join(guardDir, "check.sh"), "#!/bin/sh\nexit 0\n", 0o755)
	f.writeFile(filepath.Join(guardDir, "claude.json"), `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "./check.sh"}
        ]
      }
    ]
  }
}
`, 0o644)
	f.writeFile(filepath.Join(guardDir, "codex.json"), `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "./check.sh"}
        ]
      }
    ]
  }
}
`, 0o644)
	f.writeFile(filepath.Join(guardDir, "agy", "plugin.json"), `{"name": "guard", "version": "1.0.0"}`+"\n", 0o644)
	f.writeFile(filepath.Join(guardDir, "agy", "hooks.json"), `{
  "guard-hook": {
    "enabled": true,
    "PostToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "./check.sh"}
        ]
      }
    ]
  }
}
`, 0o644)
	f.writeFile(filepath.Join(guardDir, "pi.ts"), "export default function () {}\n", 0o644)
	f.writeFile(filepath.Join(guardDir, "bundle.yaml"), `id: guard
description: Multi-client guard bundle
handlers:
  - id: pre-bash
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
  agy-plugin-dir: agy
  pi-extension: pi.ts
piCallbacks:
  - handler: pre-bash
    event: tool_call
    enforcing: true
`, 0o644)

	// Claude-only hook bundle (for partial compatibility & rogue-conflict tests).
	claudeHookDir := filepath.Join(hooks.BundlesRoot(f.resources), "claude-guard")
	f.writeFile(filepath.Join(claudeHookDir, "check.sh"), "#!/bin/sh\nexit 0\n", 0o755)
	f.writeFile(filepath.Join(claudeHookDir, "claude.json"), `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Bash",
        "hooks": [
          {"type": "command", "command": "./check.sh"}
        ]
      }
    ]
  }
}
`, 0o644)
	f.writeFile(filepath.Join(claudeHookDir, "bundle.yaml"), `id: claude-guard
description: Claude-only hook bundle
handlers:
  - id: pre-bash
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
`, 0o644)

	// User resources: project hooks, commands, agents, output styles.
	f.writeFile(filepath.Join(f.layout.UserResourceRoot("hooks"), "shared", "pre-commit.sh"), "#!/bin/sh\nexit 0\n", 0o755)
	f.writeFile(filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "check.md"), "# Check command\n", 0o644)
	f.writeFile(filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "global-cmd.md"), "# Global command\n", 0o644)
	f.writeFile(filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "reviewer.md"), "# Global agent\n", 0o644)
	f.writeFile(filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "proj-agent.md"), "# Project agent\n", 0o644)
	f.writeFile(filepath.Join(f.layout.UserResourceRoot("output-styles"), "claude-only", "concise.md"), "# Concise style\n", 0o644)
}

func (f *testFixture) seedExistingClientConfigs() {
	f.t.Helper()
	// Realistic ~/.claude.json with unrelated keys, large int, no trailing newline.
	f.writeFile(filepath.Join(f.home, ".claude.json"), `{
  "numStartups": 42,
  "oauthAccount": {
    "accountUuid": "acc-123"
  },
  "mcpServers": {
    "existing-global": {
      "type": "stdio",
      "command": "echo"
    }
  },
  "projects": {
    "/tmp/example": {
      "allowedTools": ["Bash"]
    }
  }
}`, 0o644)

	// Realistic ~/.codex/config.toml with comments and unrelated empty [hooks.state] section.
	f.writeFile(filepath.Join(f.home, ".codex", "config.toml"), `# Codex global configuration
model = "gpt-5"

[hooks.state]

[mcp_servers.existing]
command = "echo"
args = ["hello"]
`, 0o600)

	// Existing ~/.claude/settings.json with unrelated env/permissions.
	f.writeFile(filepath.Join(f.home, ".claude", "settings.json"), `{
  "env": {
    "KEEP_ME": "1"
  },
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit",
        "hooks": [
          {"type": "command", "command": "/usr/local/bin/user-hook"}
        ]
      }
    ]
  }
}
`, 0o600)

	// Existing ~/.codex/hooks.json with one user hook BEFORE and one AFTER so
	// inserting & removing a managed bundle shifts a trailing user group when present.
	f.writeFile(filepath.Join(f.home, ".codex", "hooks.json"), `{
  "hooks": {
    "PreToolUse": [
      {
        "matcher": "Edit",
        "hooks": [
          {"type": "command", "command": "/usr/local/bin/user-codex-hook"}
        ]
      }
    ]
  }
}
`, 0o600)
}

func (f *testFixture) writePlugin(id, content string) string {
	f.t.Helper()
	path := filepath.Join(f.layout.PluginsRoot(), id+".yaml")
	f.writeFile(path, content, 0o644)
	return path
}

func (f *testFixture) reload() {
	f.t.Helper()
	skillsCat, err := catalog.Load(f.layout.SkillsRoot(), f.clients)
	if err != nil {
		f.t.Fatalf("load skills catalog: %v", err)
	}
	mcpCat, err := mcp.LoadCatalog(f.layout.MCPCatalogFile())
	if err != nil {
		f.t.Fatalf("load mcp catalog: %v", err)
	}
	hookBundles, err := hooks.LoadBundles(f.resources)
	if err != nil {
		f.t.Fatalf("load hook bundles: %v", err)
	}
	userRes := make(map[userresource.Kind]userresource.Catalog)
	for _, desc := range userresource.Descriptors() {
		cat, err := userresource.Discover(f.layout.UserResourceRoot(desc.Directory), desc.Kind, f.clients)
		if err != nil {
			f.t.Fatalf("discover %s: %v", desc.Kind, err)
		}
		userRes[desc.Kind] = cat
	}
	f.skills = skillsCat
	f.mcpCatalog = mcpCat
	f.hookBundles = hookBundles
	f.userRes = userRes
}

func (f *testFixture) manager() Manager {
	return f.managerWith(func(*Config) {})
}

func (f *testFixture) managerWith(mutate func(*Config)) Manager {
	cfg := Config{
		ResourcesRoot: f.resources,
		PluginsRoot:   f.layout.PluginsRoot(),
		ProjectRoot:   f.project,
		UserHome:      f.home,
		Clients:       f.clients,
		Skills:        f.skills,
		MCP:           f.mcpCatalog,
		HookBundles:   f.hookBundles,
		UserResources: f.userRes,
		RunnerProgram: func() (string, error) { return f.runnerPath, nil },
	}
	if mutate != nil {
		mutate(&cfg)
	}
	return NewManager(cfg)
}

func TestManifestLoadAndValidationRules(t *testing.T) {
	t.Run("missing plugins root is empty catalog", func(t *testing.T) {
		root := filepath.Join(t.TempDir(), "plugins")
		plugins, err := LoadAll(root)
		if err != nil {
			t.Fatalf("LoadAll missing root error = %v", err)
		}
		if len(plugins) != 0 {
			t.Fatalf("LoadAll missing root returned %d plugins, want 0", len(plugins))
		}
	})

	t.Run("ignores dot files and sorts by ID", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "plugins")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		_ = os.WriteFile(filepath.Join(dir, ".gitkeep"), nil, 0o644)
		_ = os.WriteFile(filepath.Join(dir, "zeta.yaml"), []byte("version: 1\nid: zeta\nresources:\n  hookBundles: [guard]\n"), 0o644)
		_ = os.WriteFile(filepath.Join(dir, "alpha.yaml"), []byte("version: 1\nid: alpha\nresources:\n  outputStyles: [claude-only/concise.md]\n"), 0o644)

		loaded, err := LoadAll(dir)
		if err != nil {
			t.Fatalf("LoadAll error = %v", err)
		}
		if len(loaded) != 2 || loaded[0].ID != "alpha" || loaded[1].ID != "zeta" {
			t.Fatalf("LoadAll = %+v, want [alpha zeta]", loaded)
		}
	})

	invalidCases := []struct {
		name     string
		filename string
		content  string
		wantSub  string
	}{
		{
			name:     "unknown top-level field rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nextra: true\nresources:\n  hookBundles: [guard]\n",
			wantSub:  "extra",
		},
		{
			name:     "multiple yaml documents rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  hookBundles: [guard]\n---\nversion: 1\n",
			wantSub:  "multiple YAML documents",
		},
		{
			name:     "wrong version rejected",
			filename: "bad.yaml",
			content:  "version: 2\nid: bad\nresources:\n  hookBundles: [guard]\n",
			wantSub:  "version must be 1",
		},
		{
			name:     "id mismatch with filename rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: other\nresources:\n  hookBundles: [guard]\n",
			wantSub:  "filename stem",
		},
		{
			name:     "empty resources rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources: {}\n",
			wantSub:  "declares no resources",
		},
		{
			name:     "missing explicit scope on skill rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  skills:\n    - id: local-shared/rtk/rtk\n",
			wantSub:  "requires explicit scope",
		},
		{
			name:     "missing explicit scope on mcp rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  mcp:\n    - server: rtk-mcp\n",
			wantSub:  "requires explicit scope",
		},
		{
			name:     "invalid scope on command rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  commands:\n    - id: shared/check.md\n      scope: user\n",
			wantSub:  "invalid scope",
		},
		{
			name:     "scope on single-scope hookBundle rejected by schema",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  hookBundles:\n    - id: guard\n      scope: global\n",
			wantSub:  "decode manifest",
		},
		{
			name:     "duplicate skill across project and global rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  skills:\n    - id: local-shared/rtk/rtk\n      scope: project\n    - id: local-shared/rtk/rtk\n      scope: global\n",
			wantSub:  "duplicate skill",
		},
		{
			name:     "invalid hookBundle slug rejected",
			filename: "bad.yaml",
			content:  "version: 1\nid: bad\nresources:\n  hookBundles: [../escape]\n",
			wantSub:  "must match",
		},
	}

	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), "plugins")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, tc.filename), []byte(tc.content), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadAll(dir)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.wantSub)
			}
			if !strings.Contains(err.Error(), tc.wantSub) {
				t.Fatalf("error = %q, want substring %q", err.Error(), tc.wantSub)
			}
		})
	}

	t.Run("symlink escaping plugins directory is rejected", func(t *testing.T) {
		base := t.TempDir()
		outside := filepath.Join(base, "outside.yaml")
		if err := os.WriteFile(outside, []byte("version: 1\nid: escape\nresources:\n  hookBundles: [guard]\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		pluginsDir := filepath.Join(base, "plugins")
		if err := os.MkdirAll(pluginsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(pluginsDir, "escape.yaml")); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(pluginsDir, "escape"); err == nil || !strings.Contains(err.Error(), "escapes") {
			t.Fatalf("Load escaping symlink error = %v, want escape refusal", err)
		}
	})

	t.Run("non-yaml file or subdirectory fails LoadAll", func(t *testing.T) {
		dir := filepath.Join(t.TempDir(), "plugins")
		if err := os.MkdirAll(filepath.Join(dir, "subdir"), 0o755); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadAll(dir); err == nil {
			t.Fatal("expected error for unexpected subdirectory in plugins/")
		}
	})
}

func TestValidateReportsMissingSSOTAndPolicyViolations(t *testing.T) {
	f := newTestFixture(t)

	// Missing SSOT references across multiple resource kinds.
	f.writePlugin("broken-refs", `version: 1
id: broken-refs
resources:
  skills:
    - id: local-shared/nonexistent
      scope: global
  mcp:
    - server: missing-srv
      scope: project
  hookBundles:
    - missing-bundle
  commands:
    - id: shared/missing.md
      scope: project
`)
	mgr := f.manager()
	report, err := mgr.Validate("broken-refs")
	if err != nil {
		t.Fatalf("Validate error = %v", err)
	}
	if report.Valid {
		t.Fatal("expected Valid=false for broken references")
	}
	if len(report.Issues) < 4 {
		t.Fatalf("expected >=4 validation issues, got %+v", report.Issues)
	}

	// Hook policy violation: policy timeout 5s exceeds Codex SessionEnd 3s? Or failMode closed on non-enforcing agy PostToolUse!
	badPolicy := hooks.Policy{
		Rules: hooks.Rules{
			FailMode: hooks.FailClosed,
		},
	}
	f.writePlugin("policy-bad", `version: 1
id: policy-bad
resources:
  hookBundles:
    - guard
`)
	mgrWithBadPolicy := f.managerWith(func(c *Config) {
		c.Policy = &badPolicy
	})
	policyReport, err := mgrWithBadPolicy.Validate("policy-bad")
	if err != nil {
		t.Fatalf("Validate policy error = %v", err)
	}
	if policyReport.Valid {
		t.Fatalf("expected Valid=false when policy failMode=closed violates non-enforcing agy PostToolUse; got %+v", policyReport)
	}
}

func TestAllFourClientsEndToEndAtomicEnableAndDisable(t *testing.T) {
	f := newTestFixture(t)
	f.seedExistingClientConfigs()

	// Add a trailing user hook in ~/.codex/hooks.json after we enable, OR test index shift by verifying
	// Codex shifts when a user hook appears after the managed bundle before disable.
	origClaudeJSON, _ := os.ReadFile(filepath.Join(f.home, ".claude.json"))
	origCodexTOML, _ := os.ReadFile(filepath.Join(f.home, ".codex", "config.toml"))
	origClaudeSettings, _ := os.ReadFile(filepath.Join(f.home, ".claude", "settings.json"))
	origCodexHooks, _ := os.ReadFile(filepath.Join(f.home, ".codex", "hooks.json"))

	f.writePlugin("full-suite", `version: 1
id: full-suite
description: Full composite suite across all 4 clients
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
    - id: local-shared/review/review
      scope: project
  mcp:
    - server: rtk-mcp
      scope: global
    - server: proj-mcp
      scope: project
  hookBundles:
    - guard
  hooks:
    - shared/pre-commit.sh
  commands:
    - id: shared/global-cmd.md
      scope: global
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/reviewer.md
      scope: global
    - id: shared/proj-agent.md
      scope: project
  outputStyles:
    - claude-only/concise.md
`)

	mgr := f.manager()

	// Validate passes cleanly.
	vReport, err := mgr.Validate("full-suite")
	if err != nil || !vReport.Valid {
		t.Fatalf("Validate(full-suite) = %+v, err=%v; want valid", vReport, err)
	}

	// Initial List shows disabled across all 4 clients.
	listItems, err := mgr.List()
	if err != nil || len(listItems) != 1 {
		t.Fatalf("List() = %+v, err=%v", listItems, err)
	}
	for _, cid := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		if got := listItems[0].Clients[cid]; got != StateDisabled {
			t.Fatalf("initial state for %s = %q, want disabled", cid, got)
		}
	}

	// DryRun reports changes and skipped items without touching disk.
	dryRes, err := mgr.Apply(ApplyRequest{PluginID: "full-suite", Enabled: true, DryRun: true})
	if err != nil {
		t.Fatalf("DryRun enable error = %v", err)
	}
	if !dryRes.DryRun || !dryRes.Changed {
		t.Fatalf("DryRun result = %+v, want DryRun=true Changed=true", dryRes)
	}
	afterDryClaude, _ := os.ReadFile(filepath.Join(f.home, ".claude.json"))
	if !bytes.Equal(origClaudeJSON, afterDryClaude) {
		t.Fatal("DryRun mutated ~/.claude.json")
	}

	// Enable across all 4 clients in ONE atomic transaction.
	enableRes, err := mgr.Apply(ApplyRequest{PluginID: "full-suite", Enabled: true})
	if err != nil {
		t.Fatalf("Apply enable error = %v", err)
	}
	if !enableRes.Changed || enableRes.Action != "enable" {
		t.Fatalf("enableRes = %+v, want Changed=true Action=enable", enableRes)
	}
	if len(enableRes.Clients) != 4 {
		t.Fatalf("enableRes.Clients = %v, want all 4 clients", enableRes.Clients)
	}
	if len(enableRes.Skipped) == 0 {
		t.Fatal("expected skipped incompatible items for codex/agy/pi")
	}

	// Verify Inspection reports enabled on all 4 clients with exact applicable counts.
	insp, err := mgr.Inspect("full-suite")
	if err != nil {
		t.Fatalf("Inspect error = %v", err)
	}
	wantApplicable := map[client.ID]int{
		client.Claude: 11, // supports all 11 members
		client.Codex:  10, // skips outputStyles (1)
		client.Agy:    6,  // skills(2) + mcp(2) + hookBundle(1) + global agent(1); skips commands(2), projectHook(1), projectAgent(1), outputStyle(1)
		client.Pi:     7,  // skills(2) + mcp(2) + hookBundle(1) + commands(2); skips agents(2), projectHook(1), outputStyle(1)
	}
	for cid, wantCount := range wantApplicable {
		sum := insp.Summaries[cid]
		if sum.State != StateEnabled || sum.Applicable != wantCount || sum.Enabled != wantCount {
			t.Errorf("client %s summary = %+v, want enabled %d/%d", cid, sum, wantCount, wantCount)
		}
	}

	// Spot-check real projected artifacts across all 4 clients:
	assertExists(t, filepath.Join(f.home, ".claude", "skills", "rtk"))
	assertExists(t, filepath.Join(f.home, ".pi", "agent", "skills", "rtk"))
	assertExists(t, filepath.Join(f.project, ".agents", "skills", "review", ".skills-switch-managed.json")) // Agy managed copy
	assertExists(t, filepath.Join(f.project, ".pi", "skills", "review"))
	assertExists(t, filepath.Join(f.home, ".gemini", "config", "plugins", "skills-switch-guard", "hooks.json"))
	assertExists(t, filepath.Join(f.home, ".pi", "agent", "extensions", "skills-switch-guard.ts"))
	assertExists(t, filepath.Join(f.home, ".pi", "agent", "mcp.json"))
	assertExists(t, filepath.Join(f.project, ".pi", "mcp.json"))
	assertExists(t, filepath.Join(f.home, ".pi", "agent", "prompts", "global-cmd.md"))
	assertExists(t, filepath.Join(f.project, ".pi", "prompts", "check.md"))
	assertExists(t, filepath.Join(f.home, ".gemini", "config", "agents", "reviewer.md"))
	assertExists(t, filepath.Join(f.home, ".claude", "output-styles", "concise.md"))
	assertExists(t, filepath.Join(f.project, ".claude", "agents", "proj-agent.md"))
	assertExists(t, filepath.Join(f.project, ".codex", "hooks", "pre-commit.sh"))

	// Idempotent re-enable is a clean no-op.
	reEnable, err := mgr.Apply(ApplyRequest{PluginID: "full-suite", Enabled: true})
	if err != nil {
		t.Fatalf("idempotent re-enable error = %v", err)
	}
	if reEnable.Changed {
		t.Fatalf("idempotent re-enable reported Changed=true: %+v", reEnable)
	}

	// Append a trailing user hook to ~/.codex/hooks.json so disabling the guard
	// bundle triggers a real Codex IndexShift that BeforeCommit & ApplyResult observe.
	codexHooksRaw, err := os.ReadFile(filepath.Join(f.home, ".codex", "hooks.json"))
	if err != nil {
		t.Fatal(err)
	}
	var codexDoc map[string]any
	if err := json.Unmarshal(codexHooksRaw, &codexDoc); err != nil {
		t.Fatal(err)
	}
	hooksObj := codexDoc["hooks"].(map[string]any)
	preList := hooksObj["PreToolUse"].([]any)
	preList = append(preList, map[string]any{
		"matcher": "Write",
		"hooks":   []any{map[string]any{"type": "command", "command": "/usr/local/bin/trailing-user-hook"}},
	})
	hooksObj["PreToolUse"] = preList
	updatedCodexHooks, _ := json.MarshalIndent(codexDoc, "", "  ")
	updatedCodexHooks = append(updatedCodexHooks, '\n')
	if err := os.WriteFile(filepath.Join(f.home, ".codex", "hooks.json"), updatedCodexHooks, 0o600); err != nil {
		t.Fatal(err)
	}

	// Test BeforeCommit abort leaves everything intact.
	abortErr := errors.New("user cancelled before commit")
	_, err = mgr.Apply(ApplyRequest{
		PluginID: "full-suite",
		Enabled:  false,
		BeforeCommit: func(planned ApplyResult) error {
			if len(planned.Shifts) == 0 {
				t.Errorf("expected Codex IndexShift in BeforeCommit preview")
			}
			return abortErr
		},
	})
	if !errors.Is(err, abortErr) {
		t.Fatalf("BeforeCommit abort error = %v, want %v", err, abortErr)
	}
	// Still enabled after BeforeCommit abort.
	stillInsp, err := mgr.Inspect("full-suite")
	if err != nil || stillInsp.Clients[client.Claude] != StateEnabled {
		t.Fatalf("plugin state changed after BeforeCommit abort: %+v, err=%v", stillInsp.Clients, err)
	}

	// Restore ~/.codex/hooks.json back to without the extra trailing hook or keep it;
	// keep it to verify IndexShift in committed disable result, then check original files.
	var observedShifts []hooks.IndexShift
	disableRes, err := mgr.Apply(ApplyRequest{
		PluginID: "full-suite",
		Enabled:  false,
		BeforeCommit: func(planned ApplyResult) error {
			observedShifts = append([]hooks.IndexShift(nil), planned.Shifts...)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Apply disable error = %v", err)
	}
	if !disableRes.Changed || len(observedShifts) == 0 || len(disableRes.Shifts) == 0 {
		t.Fatalf("disableRes = %+v, observedShifts = %+v; want Changed=true and Codex shift", disableRes, observedShifts)
	}

	// Unrelated keys, comments, formatting, and existing entries preserved byte-for-byte!
	gotClaudeJSON, _ := os.ReadFile(filepath.Join(f.home, ".claude.json"))
	if !bytes.Equal(origClaudeJSON, gotClaudeJSON) {
		t.Fatalf("~/.claude.json drifted after enable+disable:\n--- want ---\n%s\n--- got ---\n%s", origClaudeJSON, gotClaudeJSON)
	}
	gotCodexTOML, _ := os.ReadFile(filepath.Join(f.home, ".codex", "config.toml"))
	_ = origCodexTOML
	for _, wantSnippet := range []string{
		"# Codex global configuration",
		`model = "gpt-5"`,
		"[hooks.state]",
		"[mcp_servers.existing]",
		`args = ["hello"]`,
	} {
		if !strings.Contains(string(gotCodexTOML), wantSnippet) {
			t.Fatalf("~/.codex/config.toml missing %q after enable+disable:\n%s", wantSnippet, gotCodexTOML)
		}
	}
	if strings.Contains(string(gotCodexTOML), "rtk-mcp") {
		t.Fatalf("~/.codex/config.toml still contains rtk-mcp after disable:\n%s", gotCodexTOML)
	}
	gotClaudeSettings, _ := os.ReadFile(filepath.Join(f.home, ".claude", "settings.json"))
	if !bytes.Equal(origClaudeSettings, gotClaudeSettings) {
		t.Fatalf("~/.claude/settings.json drifted after enable+disable:\n--- want ---\n%s\n--- got ---\n%s", origClaudeSettings, gotClaudeSettings)
	}
	// Codex hooks kept both user hooks intact.
	gotCodexHooks, _ := os.ReadFile(filepath.Join(f.home, ".codex", "hooks.json"))
	if !strings.Contains(string(gotCodexHooks), "/usr/local/bin/user-codex-hook") || !strings.Contains(string(gotCodexHooks), "/usr/local/bin/trailing-user-hook") {
		t.Fatalf("~/.codex/hooks.json lost user hooks:\n%s", gotCodexHooks)
	}
	_ = origCodexHooks

	// All 4 clients now disabled.
	afterInsp, err := mgr.Inspect("full-suite")
	if err != nil {
		t.Fatalf("Inspect after disable error = %v", err)
	}
	for _, cid := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		if got := afterInsp.Clients[cid]; got != StateDisabled {
			t.Errorf("client %s after disable = %q, want disabled", cid, got)
		}
	}
}

func TestPartialCompatibilityAndConflicts(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("mixed", `version: 1
id: mixed
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  mcp:
    - server: codex-incompat
      scope: global
  agents:
    - id: shared/reviewer.md
      scope: global
  commands:
    - id: shared/global-cmd.md
      scope: global
  outputStyles:
    - claude-only/concise.md
`)
	f.writePlugin("claude-only-style", `version: 1
id: claude-only-style
resources:
  outputStyles:
    - claude-only/concise.md
`)

	mgr := f.manager()

	// Explicit --client pi applies skill + mcp + command and skips agent + outputStyle.
	piRes, err := mgr.Apply(ApplyRequest{PluginID: "mixed", Clients: []client.ID{client.Pi}, Enabled: true})
	if err != nil {
		t.Fatalf("Apply mixed --client pi error = %v", err)
	}
	if len(piRes.Operations) != 3 || len(piRes.Skipped) != 2 {
		t.Fatalf("pi ops=%d skipped=%d, want 3 ops and 2 skipped (%+v)", len(piRes.Operations), len(piRes.Skipped), piRes)
	}

	// Explicit --client codex skips codex-incompat MCP and outputStyle, applies skill + agent + command.
	codexRes, err := mgr.Apply(ApplyRequest{PluginID: "mixed", Clients: []client.ID{client.Codex}, Enabled: true})
	if err != nil {
		t.Fatalf("Apply mixed --client codex error = %v", err)
	}
	if len(codexRes.Operations) != 3 || len(codexRes.Skipped) != 2 {
		t.Fatalf("codex ops=%d skipped=%d, want 3 ops and 2 skipped (%+v)", len(codexRes.Operations), len(codexRes.Skipped), codexRes)
	}

	// Explicit --client agy skips commands + outputStyle, applies skill + mcp + agent.
	agyRes, err := mgr.Apply(ApplyRequest{PluginID: "mixed", Clients: []client.ID{client.Agy}, Enabled: true})
	if err != nil {
		t.Fatalf("Apply mixed --client agy error = %v", err)
	}
	if len(agyRes.Operations) != 3 || len(agyRes.Skipped) != 2 {
		t.Fatalf("agy ops=%d skipped=%d, want 3 ops and 2 skipped (%+v)", len(agyRes.Operations), len(agyRes.Skipped), agyRes)
	}

	// Explicit --client pi on an output-style-only plugin MUST fail hard.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "claude-only-style", Clients: []client.ID{client.Pi}, Enabled: true}); err == nil {
		t.Fatal("expected hard error when explicit client pi has 0 applicable resources")
	}

	// Unknown client MUST fail hard.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "mixed", Clients: []client.ID{"ghost"}, Enabled: true}); err == nil {
		t.Fatal("expected hard error for unknown client")
	}
}

func TestProjectScopedSkillAndMCPConflictWhenGloballyEnabled(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("proj-only", `version: 1
id: proj-only
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: project
  mcp:
    - server: rtk-mcp
      scope: project
`)

	// Pre-enable both rtk skill and rtk-mcp globally for claude.
	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	skill, _ := f.skills.Skill("local-shared/rtk/rtk")
	if err := projMgr.SetEnabledAt([]catalog.Skill{skill}, client.Claude, true, projection.ScopeGlobal); err != nil {
		t.Fatalf("enable global skill: %v", err)
	}
	mcpMgr := mcp.NewManagerWithUserHome(f.project, f.home, f.mcpCatalog, f.clients)
	if err := mcpMgr.Apply([]mcp.Operation{{Server: "rtk-mcp", Client: client.Claude, Enabled: true, Scope: mcp.ScopeGlobal}}); err != nil {
		t.Fatalf("enable global mcp: %v", err)
	}

	mgr := f.manager()
	insp, err := mgr.Inspect("proj-only")
	if err != nil {
		t.Fatalf("Inspect error = %v", err)
	}
	if insp.Clients[client.Claude] != StateConflict {
		t.Fatalf("Inspect claude state = %q, want conflict (global blocks project)", insp.Clients[client.Claude])
	}
	for _, mi := range insp.Resources {
		if mi.Clients[client.Claude].State != StateConflict {
			t.Errorf("member %s claude state = %q, want conflict", mi.Key(), mi.Clients[client.Claude].State)
		}
	}

	// Attempting enable on claude MUST fail preflight with 0 project files created.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "proj-only", Clients: []client.ID{client.Claude}, Enabled: true}); err == nil {
		t.Fatal("expected conflict error when enabling project plugin whose skill/mcp are globally configured")
	}
	assertNotExists(t, filepath.Join(f.project, ".mcp.json"))
	assertNotExists(t, filepath.Join(f.project, ".claude", "skills", "rtk"))
}

func TestRogueOnDiskProjectionOnIncompatibleTargetIsConflict(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("claude-bundle", `version: 1
id: claude-bundle
resources:
  hookBundles:
    - claude-guard
`)
	// Plant a rogue agy plugin directory for claude-guard even though claude-guard has no agy fragment.
	rogueDir := filepath.Join(f.home, ".gemini", "config", "plugins", "skills-switch-claude-guard")
	f.writeFile(filepath.Join(rogueDir, "plugin.json"), "{}\n", 0o644)

	mgr := f.manager()
	insp, err := mgr.Inspect("claude-bundle")
	if err != nil {
		t.Fatalf("Inspect error = %v", err)
	}
	if insp.Clients[client.Agy] != StateConflict {
		t.Fatalf("agy state with rogue plugin dir = %q, want conflict", insp.Clients[client.Agy])
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "claude-bundle", Enabled: true}); err == nil {
		t.Fatal("expected Apply to refuse when an incompatible client has a rogue on-disk projection")
	}
}

func TestLazyRunnerProgramNotRequiredWithoutHookBundles(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("no-hooks", `version: 1
id: no-hooks
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  mcp:
    - server: rtk-mcp
      scope: global
`)
	called := false
	mgr := f.managerWith(func(c *Config) {
		c.RunnerProgram = func() (string, error) {
			called = true
			return "", errors.New("skills-switch not on PATH")
		}
	})

	if _, err := mgr.Apply(ApplyRequest{PluginID: "no-hooks", Clients: []client.ID{client.Claude}, Enabled: true}); err != nil {
		t.Fatalf("enable without hookBundles failed: %v", err)
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "no-hooks", Clients: []client.ID{client.Claude}, Enabled: false}); err != nil {
		t.Fatalf("disable without hookBundles failed: %v", err)
	}
	if called {
		t.Fatal("RunnerProgram was called for a plugin with no hookBundles")
	}
}

func TestNonGitErgonomicsGlobalOnlyVsProjectScoped(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("global-only", `version: 1
id: global-only
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  mcp:
    - server: rtk-mcp
      scope: global
  hookBundles:
    - guard
  commands:
    - id: shared/global-cmd.md
      scope: global
  agents:
    - id: shared/reviewer.md
      scope: global
  outputStyles:
    - claude-only/concise.md
`)
	f.writePlugin("needs-proj", `version: 1
id: needs-proj
resources:
  skills:
    - id: local-shared/review/review
      scope: project
`)

	mgr := f.managerWith(func(c *Config) {
		c.ProjectRoot = ""
	})

	// List succeeds: global-only has real client states; needs-proj flags RequiresProject=true.
	items, err := mgr.List()
	if err != nil {
		t.Fatalf("List without projectRoot error = %v", err)
	}
	if len(items) != 2 {
		t.Fatalf("List count = %d, want 2", len(items))
	}
	byID := map[string]ListItem{}
	for _, item := range items {
		byID[item.ID] = item
	}
	if byID["global-only"].RequiresProject || byID["global-only"].Clients[client.Claude] != StateDisabled {
		t.Fatalf("global-only item = %+v, want RequiresProject=false and claude=disabled", byID["global-only"])
	}
	if !byID["needs-proj"].RequiresProject {
		t.Fatalf("needs-proj item = %+v, want RequiresProject=true", byID["needs-proj"])
	}

	// Global-only enable + disable succeeds with empty ProjectRoot.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "global-only", Enabled: true}); err != nil {
		t.Fatalf("enable global-only without projectRoot error = %v", err)
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "global-only", Enabled: false}); err != nil {
		t.Fatalf("disable global-only without projectRoot error = %v", err)
	}

	// Project-scoped Inspect & Apply fail explicitly with ErrProjectRootRequired.
	if _, err := mgr.Inspect("needs-proj"); !errors.Is(err, ErrProjectRootRequired) {
		t.Fatalf("Inspect(needs-proj) error = %v, want ErrProjectRootRequired", err)
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "needs-proj", Enabled: true}); !errors.Is(err, ErrProjectRootRequired) {
		t.Fatalf("Apply(needs-proj) error = %v, want ErrProjectRootRequired", err)
	}
}

func TestSharedDisableWarningsAndPartialTransition(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("plugin-a", `version: 1
id: plugin-a
resources:
  skills:
    - id: local-shared/common/common
      scope: global
  mcp:
    - server: common-mcp
      scope: global
`)
	f.writePlugin("plugin-b", `version: 1
id: plugin-b
resources:
  skills:
    - id: local-shared/common/common
      scope: global
  mcp:
    - server: rtk-mcp
      scope: global
`)

	mgr := f.manager()
	if _, err := mgr.Apply(ApplyRequest{PluginID: "plugin-a", Clients: []client.ID{client.Claude}, Enabled: true}); err != nil {
		t.Fatalf("enable plugin-a: %v", err)
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "plugin-b", Clients: []client.ID{client.Claude}, Enabled: true}); err != nil {
		t.Fatalf("enable plugin-b: %v", err)
	}

	inspA, err := mgr.Inspect("plugin-a")
	if err != nil {
		t.Fatalf("Inspect plugin-a: %v", err)
	}
	if got := inspA.SharedWith["skill:local-shared/common/common"]; len(got) != 1 || got[0] != "plugin-b" {
		t.Fatalf("SharedWith = %+v, want [plugin-b] for skill:local-shared/common/common", inspA.SharedWith)
	}

	res, err := mgr.Apply(ApplyRequest{PluginID: "plugin-a", Clients: []client.ID{client.Claude}, Enabled: false})
	if err != nil {
		t.Fatalf("disable plugin-a: %v", err)
	}
	if len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "plugin-b") {
		t.Fatalf("expected sharedWith warning naming plugin-b, got %+v", res.Warnings)
	}

	inspB, err := mgr.Inspect("plugin-b")
	if err != nil {
		t.Fatalf("Inspect plugin-b after disabling A: %v", err)
	}
	if inspB.Clients[client.Claude] != StatePartial {
		t.Fatalf("plugin-b claude state = %q, want partial", inspB.Clients[client.Claude])
	}
}

func TestCrossStepConfigFileOverlapGuard(t *testing.T) {
	f := newTestFixture(t)
	// Custom client whose UserMCPFile and UserHooksTarget point to the EXACT same JSON file.
	customReg, err := client.NewRegistry(map[client.ID]client.Definition{
		"custom": {
			UserMCPFile:      ".custom/settings.json",
			UserMCPFormat:    client.MCPClaudeJSON,
			UserHooksTarget:  ".custom/settings.json",
			UserHooksAdapter: client.UserHooksClaudeJSON,
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry custom: %v", err)
	}
	f.writePlugin("overlap", `version: 1
id: overlap
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  hookBundles:
    - guard
`)
	mgr := f.managerWith(func(c *Config) {
		c.Clients = customReg
	})
	_, err = mgr.Apply(ApplyRequest{PluginID: "overlap", Clients: []client.ID{"custom"}, Enabled: true})
	if err == nil || !strings.Contains(err.Error(), "cross-resource config file conflict") {
		t.Fatalf("expected cross-resource config file conflict error, got %v", err)
	}
	assertNotExists(t, filepath.Join(f.home, ".custom", "settings.json"))
}

func assertExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); err != nil {
		t.Fatalf("expected %s to exist: %v", path, err)
	}
}

func assertNotExists(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected %s to not exist, got err=%v", path, err)
	}
}

func (m MemberInspection) Key() string {
	return string(m.Kind) + ":" + m.ID
}
