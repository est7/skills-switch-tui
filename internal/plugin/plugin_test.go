package plugin

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/est7/skills-switch-tui/internal/atomicfile"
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
	// When agy participates in hook inspection (via guard) and another member
	// (claude-guard) has no agy fragment, a rogue on-disk agy plugin directory
	// for claude-guard must still be reported as conflict and refuse Apply.
	f.writePlugin("mixed-bundles", `version: 1
id: mixed-bundles
resources:
  hookBundles:
    - guard
    - claude-guard
`)
	rogueDir := filepath.Join(f.home, ".gemini", "config", "plugins", "skills-switch-claude-guard")
	f.writeFile(filepath.Join(rogueDir, "plugin.json"), "{}\n", 0o644)

	mgr := f.manager()
	insp, err := mgr.Inspect("mixed-bundles")
	if err != nil {
		t.Fatalf("Inspect error = %v", err)
	}
	if insp.Clients[client.Agy] != StateConflict {
		t.Fatalf("agy state with rogue plugin dir = %q, want conflict", insp.Clients[client.Agy])
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "mixed-bundles", Enabled: true}); err == nil {
		t.Fatal("expected Apply to refuse when an incompatible hook bundle has a rogue on-disk projection")
	}

	// Incompatible skills with rogue on-disk projections must also report conflict.
	f.writePlugin("claude-skill-only", `version: 1
id: claude-skill-only
resources:
  skills:
    - id: local-claude-only/claude-helper/claude-helper
      scope: project
`)
	rogueSkill := filepath.Join(f.project, ".agents", "skills", "claude-helper")
	f.writeFile(filepath.Join(rogueSkill, "SKILL.md"), "# rogue\n", 0o644)
	skillInsp, err := mgr.Inspect("claude-skill-only")
	if err != nil {
		t.Fatalf("Inspect skill plugin error = %v", err)
	}
	if skillInsp.Clients[client.Codex] != StateConflict {
		t.Fatalf("codex state with rogue incompatible skill = %q, want conflict", skillInsp.Clients[client.Codex])
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "claude-skill-only", Enabled: true}); err == nil {
		t.Fatal("expected Apply to refuse when an incompatible skill has a rogue on-disk projection")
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

func isCaseInsensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "CaseProbeFile")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(probe)
	_, err := os.Stat(filepath.Join(dir, "caseprobefile"))
	return err == nil
}

func TestCrossStepConfigFileOverlapAliases(t *testing.T) {
	t.Run("symlink alias", func(t *testing.T) {
		f := newTestFixture(t)
		realDir := filepath.Join(f.home, ".custom-real")
		if err := os.MkdirAll(realDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realDir, filepath.Join(f.home, ".custom-link")); err != nil {
			t.Fatal(err)
		}
		customReg, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserMCPFile:      ".custom-link/settings.json",
				UserMCPFormat:    client.MCPClaudeJSON,
				UserHooksTarget:  ".custom-real/settings.json",
				UserHooksAdapter: client.UserHooksClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		f.writePlugin("overlap-sym", `version: 1
id: overlap-sym
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  hookBundles:
    - guard
`)
		mgr := f.managerWith(func(c *Config) { c.Clients = customReg })
		_, err = mgr.Apply(ApplyRequest{PluginID: "overlap-sym", Clients: []client.ID{"custom"}, Enabled: true})
		if err == nil || !strings.Contains(err.Error(), "cross-resource config file conflict") {
			t.Fatalf("expected cross-resource config file conflict via symlink alias, got %v", err)
		}
		assertNotExists(t, filepath.Join(realDir, "settings.json"))
	})

	t.Run("case-insensitive alias", func(t *testing.T) {
		f := newTestFixture(t)
		if !isCaseInsensitiveDir(t, f.home) {
			t.Skip("temp directory is on a case-sensitive filesystem")
		}
		customReg, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserMCPFile:      ".Custom/Settings.JSON",
				UserMCPFormat:    client.MCPClaudeJSON,
				UserHooksTarget:  ".custom/settings.json",
				UserHooksAdapter: client.UserHooksClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		f.writePlugin("overlap-case", `version: 1
id: overlap-case
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  hookBundles:
    - guard
`)
		mgr := f.managerWith(func(c *Config) { c.Clients = customReg })
		_, err = mgr.Apply(ApplyRequest{PluginID: "overlap-case", Clients: []client.ID{"custom"}, Enabled: true})
		if err == nil || !strings.Contains(err.Error(), "cross-resource config file conflict") {
			t.Fatalf("expected cross-resource config file conflict via case alias, got %v", err)
		}
		assertNotExists(t, filepath.Join(f.home, ".custom", "settings.json"))
	})
}

func TestMCPAutoPromotionAndDuplicateDisableReportChanged(t *testing.T) {
	t.Run("global MCP auto-promotion reports changed=true", func(t *testing.T) {
		f := newTestFixture(t)
		mcpMgr := mcp.NewManagerWithUserHome(f.project, f.home, f.mcpCatalog, f.clients)
		// Seed identical catalog-managed entry in both global and project scope
		// (e.g., promoted from another project), so global StateAt is already enabled.
		if err := mcpMgr.Apply([]mcp.Operation{{Server: "rtk-mcp", Client: client.Claude, Enabled: true, Scope: mcp.ScopeProject}}); err != nil {
			t.Fatalf("enable project mcp: %v", err)
		}
		// Copy into ~/.claude.json without removing project entry to simulate historical duplicate.
		projData, err := os.ReadFile(filepath.Join(f.project, ".mcp.json"))
		if err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(f.home, ".claude.json"), string(projData), 0o600)

		f.writePlugin("global-mcp", `version: 1
id: global-mcp
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)
		mgr := f.manager()
		res, err := mgr.Apply(ApplyRequest{PluginID: "global-mcp", Clients: []client.ID{client.Claude}, Enabled: true})
		if err != nil {
			t.Fatalf("enable global-mcp: %v", err)
		}
		if !res.Changed {
			t.Fatalf("expected Changed=true when auto-promoting duplicate project MCP, got %+v", res)
		}
		if len(res.Operations) != 1 || !res.Operations[0].Changed {
			t.Fatalf("expected operation Changed=true, got %+v", res.Operations)
		}
		// Project entry must have been retired while global stays enabled.
		projState, err := mcpMgr.StateAt("rtk-mcp", client.Claude, mcp.ScopeProject)
		if err != nil || projState != mcp.StateGlobal {
			t.Fatalf("project state after auto-promotion = %q, err=%v, want global", projState, err)
		}
		// Re-running is now a true no-op.
		noop, err := mgr.Apply(ApplyRequest{PluginID: "global-mcp", Clients: []client.ID{client.Claude}, Enabled: true})
		if err != nil {
			t.Fatalf("second enable global-mcp: %v", err)
		}
		if noop.Changed {
			t.Fatalf("expected Changed=false on idempotent re-enable, got %+v", noop)
		}
	})

	t.Run("project MCP in StateDuplicate disables cleanly with changed=true", func(t *testing.T) {
		f := newTestFixture(t)
		mcpMgr := mcp.NewManagerWithUserHome(f.project, f.home, f.mcpCatalog, f.clients)
		if err := mcpMgr.Apply([]mcp.Operation{{Server: "proj-mcp", Client: client.Claude, Enabled: true, Scope: mcp.ScopeProject}}); err != nil {
			t.Fatalf("enable project mcp: %v", err)
		}
		projData, err := os.ReadFile(filepath.Join(f.project, ".mcp.json"))
		if err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(f.home, ".claude.json"), string(projData), 0o600)

		state, err := mcpMgr.StateAt("proj-mcp", client.Claude, mcp.ScopeProject)
		if err != nil || state != mcp.StateDuplicate {
			t.Fatalf("precondition project state = %q, err=%v, want duplicate", state, err)
		}

		f.writePlugin("proj-mcp-plugin", `version: 1
id: proj-mcp-plugin
resources:
  mcp:
    - server: proj-mcp
      scope: project
`)
		mgr := f.manager()

		// Enable MUST still refuse because global is active.
		if _, err := mgr.Apply(ApplyRequest{PluginID: "proj-mcp-plugin", Clients: []client.ID{client.Claude}, Enabled: true}); err == nil {
			t.Fatal("expected enable on project MCP while globally active to fail with conflict")
		}

		// Disable MUST succeed, remove only the duplicate project entry, and report changed=true.
		res, err := mgr.Apply(ApplyRequest{PluginID: "proj-mcp-plugin", Clients: []client.ID{client.Claude}, Enabled: false})
		if err != nil {
			t.Fatalf("disable proj-mcp-plugin in StateDuplicate: %v", err)
		}
		if !res.Changed {
			t.Fatalf("expected Changed=true when disabling StateDuplicate project MCP, got %+v", res)
		}
		if len(res.Operations) != 1 || !res.Operations[0].Changed {
			t.Fatalf("expected operation Changed=true, got %+v", res.Operations)
		}
		globalState, err := mcpMgr.StateAt("proj-mcp", client.Claude, mcp.ScopeGlobal)
		if err != nil || globalState != mcp.StateEnabled {
			t.Fatalf("global state after project disable = %q, err=%v, want enabled", globalState, err)
		}
		projState, err := mcpMgr.StateAt("proj-mcp", client.Claude, mcp.ScopeProject)
		if err != nil || projState != mcp.StateGlobal {
			t.Fatalf("project state after duplicate disable = %q, err=%v, want global", projState, err)
		}

		// Disabling again is a no-op with changed=false.
		noop, err := mgr.Apply(ApplyRequest{PluginID: "proj-mcp-plugin", Clients: []client.ID{client.Claude}, Enabled: false})
		if err != nil {
			t.Fatalf("second disable proj-mcp-plugin: %v", err)
		}
		if noop.Changed {
			t.Fatalf("expected Changed=false on second disable, got %+v", noop)
		}
	})
}

func TestIncompatibleHookBundleIgnoresUnparseableClientConfig(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("claude-hook-codex-skill", `version: 1
id: claude-hook-codex-skill
resources:
  hookBundles:
    - claude-guard
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)
	// Corrupt Codex's hooks.json; claude-guard has NO codex-json fragment, so
	// inspecting/enabling Codex must not open or parse ~/.codex/hooks.json.
	corruptCodexHooks := filepath.Join(f.home, ".codex", "hooks.json")
	f.writeFile(corruptCodexHooks, "{not valid json\n", 0o600)

	mgr := f.manager()
	insp, err := mgr.Inspect("claude-hook-codex-skill")
	if err != nil {
		t.Fatalf("Inspect failed despite claude-guard being incompatible with codex: %v", err)
	}
	foundHookBundle := false
	for _, mi := range insp.Resources {
		if mi.Kind == KindHookBundle && mi.ID == "claude-guard" {
			foundHookBundle = true
			if mi.Clients[client.Codex].State != StateIncompatible {
				t.Fatalf("claude-guard codex state = %q, want incompatible", mi.Clients[client.Codex].State)
			}
		}
	}
	if !foundHookBundle {
		t.Fatalf("missing claude-guard member in inspection: %+v", insp.Resources)
	}

	res, err := mgr.Apply(ApplyRequest{
		PluginID: "claude-hook-codex-skill",
		Clients:  []client.ID{client.Codex},
		Enabled:  true,
	})
	if err != nil {
		t.Fatalf("Apply for codex failed due to unrelated corrupt hooks.json: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true enabling codex skill, got %+v", res)
	}
	assertExists(t, filepath.Join(f.home, ".agents", "skills", "rtk"))

	// Corrupt file must remain completely untouched.
	data, err := os.ReadFile(corruptCodexHooks)
	if err != nil || string(data) != "{not valid json\n" {
		t.Fatalf("corrupt codex hooks.json was modified: %q, err=%v", string(data), err)
	}
}

func TestDisableSkipsRemovedSSOTResourceWithWarning(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("removable-member", `version: 1
id: removable-member
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  commands:
    - id: shared/check.md
      scope: project
  hookBundles:
    - guard
`)
	f.writePlugin("only-removed", `version: 1
id: only-removed
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)

	mgr := f.manager()
	if _, err := mgr.Apply(ApplyRequest{PluginID: "removable-member", Clients: []client.ID{client.Claude}, Enabled: true}); err != nil {
		t.Fatalf("enable removable-member: %v", err)
	}
	assertExists(t, filepath.Join(f.home, ".claude", "skills", "rtk"))
	assertExists(t, filepath.Join(f.project, ".claude", "commands", "check.md"))

	// Remove rtk-mcp via the real MCP lifecycle path (retires MCP projections and deletes from catalog).
	mcpMgr := mcp.NewManagerWithUserHome(f.project, f.home, f.mcpCatalog, f.clients)
	if err := mcp.RemoveWithProjections(mcpMgr, f.layout.MCPCatalogFile(), "rtk-mcp", f.clients.IDsFor(client.CapabilityMCP)); err != nil {
		t.Fatalf("RemoveWithProjections: %v", err)
	}
	f.reload()
	mgr = f.manager()

	// Enable MUST still strictly reject missing SSOT references.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "removable-member", Clients: []client.ID{client.Claude}, Enabled: true}); err == nil || !strings.Contains(err.Error(), "missing SSOT resources") {
		t.Fatalf("expected strict missing SSOT error on enable, got %v", err)
	}

	// Disable MUST skip the removed MCP with a clear warning and cleanly disable remaining members.
	res, err := mgr.Apply(ApplyRequest{PluginID: "removable-member", Clients: []client.ID{client.Claude}, Enabled: false})
	if err != nil {
		t.Fatalf("disable removable-member after mcp remove: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true when disabling remaining members, got %+v", res)
	}
	foundWarning := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "mcp") && strings.Contains(w, "rtk-mcp") {
			foundWarning = true
			break
		}
	}
	if !foundWarning {
		t.Fatalf("expected warning naming missing mcp rtk-mcp, got %+v", res.Warnings)
	}
	assertNotExists(t, filepath.Join(f.home, ".claude", "skills", "rtk"))
	assertNotExists(t, filepath.Join(f.project, ".claude", "commands", "check.md"))
	insp, err := mgr.Inspect("removable-member")
	if err != nil {
		t.Fatalf("Inspect after disable: %v", err)
	}
	for _, mi := range insp.Resources {
		if mi.Kind == KindMCP && mi.ID == "rtk-mcp" {
			continue
		}
		if mi.Clients[client.Claude].State != StateDisabled {
			t.Errorf("remaining member %s claude state = %q, want disabled", mi.Key(), mi.Clients[client.Claude].State)
		}
	}

	// When ZERO members remain disableable, disable must still return a hard error.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "only-removed", Clients: []client.ID{client.Claude}, Enabled: false}); err == nil {
		t.Fatal("expected hard error when disabling plugin with zero remaining SSOT members")
	}
}

func TestDryRunCreatesNoLockFiles(t *testing.T) {
	f := newTestFixture(t)
	tmpDir := t.TempDir()
	t.Setenv("TMPDIR", tmpDir)
	t.Setenv("TEMP", tmpDir)
	t.Setenv("TMP", tmpDir)

	f.writePlugin("dry-lock-check", `version: 1
id: dry-lock-check
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
  mcp:
    - server: rtk-mcp
      scope: global
  hookBundles:
    - guard
`)
	mgr := f.manager()
	lockDir := filepath.Join(tmpDir, "skills-switch-locks")

	res, err := mgr.Apply(ApplyRequest{
		PluginID: "dry-lock-check",
		Clients:  []client.ID{client.Claude},
		Enabled:  true,
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("enable --dry-run: %v", err)
	}
	if !res.DryRun || !res.Changed {
		t.Fatalf("unexpected enable dry-run result: %+v", res)
	}
	if entries, err := os.ReadDir(lockDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("enable --dry-run created lock dir %s (entries=%v, err=%v)", lockDir, entries, err)
	}

	// Enable for real, then wipe lockDir and confirm disable --dry-run creates no lock files either.
	if _, err := mgr.Apply(ApplyRequest{PluginID: "dry-lock-check", Clients: []client.ID{client.Claude}, Enabled: true}); err != nil {
		t.Fatalf("real enable: %v", err)
	}
	if err := os.RemoveAll(lockDir); err != nil {
		t.Fatal(err)
	}
	res, err = mgr.Apply(ApplyRequest{
		PluginID: "dry-lock-check",
		Clients:  []client.ID{client.Claude},
		Enabled:  false,
		DryRun:   true,
	})
	if err != nil {
		t.Fatalf("disable --dry-run: %v", err)
	}
	if !res.DryRun || !res.Changed {
		t.Fatalf("unexpected disable dry-run result: %+v", res)
	}
	if entries, err := os.ReadDir(lockDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("disable --dry-run created lock dir %s (entries=%v, err=%v)", lockDir, entries, err)
	}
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

func TestUserResourceRootHandlesClosedAcrossExits(t *testing.T) {
	if _, err := os.Stat("/dev/fd"); err != nil {
		t.Skip("/dev/fd unavailable on this platform")
	}
	f := newTestFixture(t)
	f.writePlugin("ur-cleanup", `version: 1
id: ur-cleanup
resources:
  commands:
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/reviewer.md
      scope: project
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)
	countFDs := func() int {
		f, err := os.Open("/dev/fd")
		if err != nil {
			t.Fatalf("open /dev/fd: %v", err)
		}
		defer f.Close()
		names, err := f.Readdirnames(-1)
		if err != nil {
			t.Fatalf("read /dev/fd: %v", err)
		}
		return len(names)
	}
	// Warm up one cycle first so runtime/test caches stabilize.
	mgr := f.manager()
	if _, err := mgr.Apply(ApplyRequest{PluginID: "ur-cleanup", Clients: []client.ID{client.Claude}, Enabled: true, DryRun: true}); err != nil {
		t.Fatalf("warmup dry-run: %v", err)
	}
	before := countFDs()

	sentinel := errors.New("abort before commit")
	rollbackMgr := f.manager()
	rollbackMgr.beforeStepApply = func(step string) error {
		if step == "agents" {
			return errors.New("injected step failure")
		}
		return nil
	}

	for range 12 {
		if _, err := mgr.Apply(ApplyRequest{PluginID: "ur-cleanup", Clients: []client.ID{client.Claude}, Enabled: true, DryRun: true}); err != nil {
			t.Fatalf("dry-run: %v", err)
		}
		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "ur-cleanup",
			Clients:  []client.ID{client.Claude},
			Enabled:  true,
			BeforeCommit: func(ApplyResult) error {
				return sentinel
			},
		}); !errors.Is(err, sentinel) {
			t.Fatalf("BeforeCommit err = %v, want sentinel", err)
		}
		if _, err := rollbackMgr.Apply(ApplyRequest{PluginID: "ur-cleanup", Clients: []client.ID{client.Claude}, Enabled: true}); err == nil {
			t.Fatal("expected rollbackMgr.Apply to fail")
		}
		if _, err := mgr.Apply(ApplyRequest{PluginID: "ur-cleanup", Clients: []client.ID{client.Claude}, Enabled: true}); err != nil {
			t.Fatalf("apply enable: %v", err)
		}
		if _, err := mgr.Apply(ApplyRequest{PluginID: "ur-cleanup", Clients: []client.ID{client.Claude}, Enabled: false}); err != nil {
			t.Fatalf("apply disable: %v", err)
		}
	}

	after := countFDs()
	// 12 iterations * 2 prepared userresource handles per iteration = 24+ FDs if leaked.
	if after > before+3 {
		t.Fatalf("file descriptor leak across plugin tx exits: before=%d after=%d", before, after)
	}
}

func TestPluginSkillApplyCoordinatesLocksWithSkillDelete(t *testing.T) {
	for range 8 {
		f := newTestFixture(t)
		f.writePlugin("skill-kit", `version: 1
id: skill-kit
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)
		skill, ok := f.skills.Skill("local-shared/rtk/rtk")
		if !ok {
			t.Fatal("missing rtk skill")
		}
		projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
		pluginMgr := f.manager()

		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_, _ = pluginMgr.Apply(ApplyRequest{
				PluginID: "skill-kit",
				Clients:  []client.ID{client.Claude},
				Enabled:  true,
			})
		}()
		go func() {
			defer wg.Done()
			_, _ = projMgr.RetireAndRemove(projMgr.DisableEverywhere([]catalog.Skill{skill}), skill.Path, func() (func() error, error) {
				return catalog.StageRemoveLocalResource(f.skills.Root, skill.Path)
			})
		}()
		wg.Wait()

		// After RetireAndRemove finishes deleting SSOT, no dangling/orphaned projection may remain.
		assertNotExists(t, filepath.Join(f.home, ".claude", "skills", "rtk"))
		assertNotExists(t, skill.Path)
	}
}

func TestRogueOnDiskHookProjectionWithoutAnyApplicableBundleSurfacesConflict(t *testing.T) {
	f := newTestFixture(t)
	// claude-guard has ONLY a claude-json fragment (no agy-plugin-dir fragment).
	// Even with no agy-applicable hook bundle in the plugin, a rogue agy
	// directory for claude-guard must be surfaced as Conflict and refuse Apply.
	f.writePlugin("claude-guard-only", `version: 1
id: claude-guard-only
resources:
  hookBundles:
    - claude-guard
`)
	rogueDir := filepath.Join(f.home, ".gemini", "config", "plugins", "skills-switch-claude-guard")
	f.writeFile(filepath.Join(rogueDir, "plugin.json"), "{}\n", 0o644)

	mgr := f.manager()
	insp, err := mgr.Inspect("claude-guard-only")
	if err != nil {
		t.Fatalf("Inspect error = %v", err)
	}
	if insp.Clients[client.Agy] != StateConflict {
		t.Fatalf("agy state with rogue claude-guard plugin dir = %q, want conflict", insp.Clients[client.Agy])
	}
	if _, err := mgr.Apply(ApplyRequest{PluginID: "claude-guard-only", Enabled: true}); err == nil {
		t.Fatal("expected Apply to refuse when an incompatible hook bundle has a rogue on-disk projection")
	}
}

func TestDisableBrokenCopySkillReportsOpChangedAndSharedWarning(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("agy-copy-a", `version: 1
id: agy-copy-a
resources:
  skills:
    - id: local-shared/review/review
      scope: project
`)
	f.writePlugin("agy-copy-b", `version: 1
id: agy-copy-b
resources:
  skills:
    - id: local-shared/review/review
      scope: project
`)

	mgr := f.manager()
	if _, err := mgr.Apply(ApplyRequest{PluginID: "agy-copy-a", Clients: []client.ID{client.Agy}, Enabled: true}); err != nil {
		t.Fatalf("enable agy-copy-a: %v", err)
	}

	// Break the SSOT skill directory with a dangling sub-symlink so HealthAt
	// reports StateBroken, while the intact managed copy on Agy can still be
	// cleanly removed by disable.
	skill, ok := f.skills.Skill("local-shared/review/review")
	if !ok {
		t.Fatal("missing review skill")
	}
	if err := os.Symlink(filepath.Join(f.root, "missing-target"), filepath.Join(skill.Path, "broken-ref")); err != nil {
		t.Fatal(err)
	}
	if st, err := projection.NewWithUserHome(f.project, f.home, f.skills).StateAt(skill, client.Agy, projection.ScopeProject); err != nil || st != projection.StateBroken {
		t.Fatalf("precondition skill state = %q (err=%v), want broken", st, err)
	}

	res, err := mgr.Apply(ApplyRequest{PluginID: "agy-copy-a", Clients: []client.ID{client.Agy}, Enabled: false})
	if err != nil {
		t.Fatalf("disable broken copy skill: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true disabling broken copy skill, got %+v", res)
	}
	if len(res.Operations) != 1 || !res.Operations[0].Changed {
		t.Fatalf("expected skill operation Changed=true, got %+v", res.Operations)
	}
	foundShared := false
	for _, warning := range res.Warnings {
		if strings.Contains(warning, "agy-copy-b") {
			foundShared = true
			break
		}
	}
	if !foundShared {
		t.Fatalf("expected sharedDisableWarnings mentioning agy-copy-b, got %+v", res.Warnings)
	}
	assertNotExists(t, filepath.Join(f.project, ".agents", "skills", "review"))
}

func TestDisableExplicitClientsContinuesWhenOneClientsOnlyMemberWasRemoved(t *testing.T) {
	f := newTestFixture(t)
	// Add a custom client that has NO resources in the plugin at all to ensure
	// genuinely incompatible explicit clients are still rejected.
	customRegistry, err := client.NewRegistry(map[client.ID]client.Definition{
		"cursor": {ProjectSkillsDir: ".cursor/skills"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clients = customRegistry
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "claude", "claude-helper", "SKILL.md"), "---\nname: claude-helper\n---\n", 0o644)
	f.reload()

	// Plugin has rtk-mcp (pi + agy) and reviewer agent (agy only; pi has no agents capability).
	f.writePlugin("multi-client-partial-remove", `version: 1
id: multi-client-partial-remove
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  agents:
    - id: shared/reviewer.md
      scope: global
`)
	mgr := f.manager()
	if _, err := mgr.Apply(ApplyRequest{
		PluginID: "multi-client-partial-remove",
		Clients:  []client.ID{client.Pi, client.Agy},
		Enabled:  true,
	}); err != nil {
		t.Fatalf("enable multi-client-partial-remove: %v", err)
	}
	assertExists(t, filepath.Join(f.home, ".gemini", "config", "agents", "reviewer.md"))

	// Remove rtk-mcp from SSOT so pi's only member in this plugin is now missing.
	mcpMgr := mcp.NewManagerWithUserHome(f.project, f.home, f.mcpCatalog, f.clients)
	if err := mcp.RemoveWithProjections(mcpMgr, f.layout.MCPCatalogFile(), "rtk-mcp", f.clients.IDsFor(client.CapabilityMCP)); err != nil {
		t.Fatalf("RemoveWithProjections: %v", err)
	}
	f.reload()
	mgr = f.manager()

	// Disabling with explicit --client pi --client agy MUST still disable agy's
	// remaining member and warn about pi's missing rtk-mcp instead of aborting!
	res, err := mgr.Apply(ApplyRequest{
		PluginID: "multi-client-partial-remove",
		Clients:  []client.ID{client.Pi, client.Agy},
		Enabled:  false,
	})
	if err != nil {
		t.Fatalf("disable with explicit clients after partial SSOT removal failed: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true disabling agy, got %+v", res)
	}
	if len(res.Clients) != 1 || res.Clients[0] != client.Agy {
		t.Fatalf("active clients = %v, want [agy]", res.Clients)
	}
	assertNotExists(t, filepath.Join(f.home, ".gemini", "config", "agents", "reviewer.md"))
	foundMissingWarn := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "rtk-mcp") {
			foundMissingWarn = true
			break
		}
	}
	if !foundMissingWarn {
		t.Fatalf("expected missing SSOT warning for rtk-mcp, got %+v", res.Warnings)
	}

	// Passing an explicit client that was never compatible with the plugin must still fail.
	if _, err := mgr.Apply(ApplyRequest{
		PluginID: "multi-client-partial-remove",
		Clients:  []client.ID{"cursor", client.Agy},
		Enabled:  false,
	}); err == nil || !strings.Contains(err.Error(), "cursor") {
		t.Fatalf("expected incompatible explicit client error for cursor, got %v", err)
	}
}

func TestExplicitClientReportsRogueConflictInsteadOfNoCompatibleResources(t *testing.T) {
	f := newTestFixture(t)
	// claude-guard has ONLY a claude-json fragment (no agy-plugin-dir fragment).
	// A rogue on-disk agy plugin directory for claude-guard must surface as a
	// StateConflict error even when Apply explicitly targets --client agy.
	f.writePlugin("claude-guard-only", `version: 1
id: claude-guard-only
resources:
  hookBundles:
    - claude-guard
`)
	rogueDir := filepath.Join(f.home, ".gemini", "config", "plugins", "skills-switch-claude-guard")
	f.writeFile(filepath.Join(rogueDir, "plugin.json"), "{}\n", 0o644)

	mgr := f.manager()
	_, err := mgr.Apply(ApplyRequest{
		PluginID: "claude-guard-only",
		Clients:  []client.ID{client.Agy},
		Enabled:  true,
	})
	if err == nil {
		t.Fatal("expected Apply --client agy to fail on rogue hook projection")
	}
	if !strings.Contains(err.Error(), "conflicts on incompatible targets") {
		t.Fatalf("Apply --client agy error = %v, want conflicts on incompatible targets", err)
	}
}

func TestDisableDuplicateProjectSkillEmitsSharedWithWarning(t *testing.T) {
	f := newTestFixture(t)
	f.writePlugin("dup-skill-a", `version: 1
id: dup-skill-a
resources:
  skills:
    - id: local-shared/common/common
      scope: project
`)
	f.writePlugin("dup-skill-b", `version: 1
id: dup-skill-b
resources:
  skills:
    - id: local-shared/common/common
      scope: project
`)
	// Unrelated sibling whose only member on claude is a non-duplicate StateConflict override.
	f.writePlugin("unrelated-conflict", `version: 1
id: unrelated-conflict
resources:
  skills:
    - id: local-shared/rtk/rtk
      scope: project
`)
	skillCommon, ok := f.skills.Skill("local-shared/common/common")
	if !ok {
		t.Fatal("missing local-shared/common/common")
	}
	proj := projection.NewWithUserHome(f.project, f.home, f.skills)
	if err := proj.Apply([]projection.Operation{
		{Skills: []catalog.Skill{skillCommon}, Client: client.Claude, Enabled: true, Scope: projection.ScopeGlobal},
	}); err != nil {
		t.Fatalf("enable global common skill: %v", err)
	}
	projectSkillTarget := filepath.Join(f.project, ".claude", "skills", "common")
	if err := os.MkdirAll(filepath.Dir(projectSkillTarget), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(skillCommon.Path, projectSkillTarget); err != nil {
		t.Fatal(err)
	}
	// Manually place an unrelated handwritten override for rtk on claude project scope.
	f.writeFile(filepath.Join(f.project, ".claude", "skills", "rtk", "SKILL.md"), "# manual override\n", 0o644)

	if state, err := proj.StateAt(skillCommon, client.Claude, projection.ScopeProject); err != nil || state != projection.StateDuplicate {
		t.Fatalf("precondition project skill state = %q (err=%v), want duplicate", state, err)
	}

	mgr := f.manager()
	inspB, err := mgr.Inspect("dup-skill-b")
	if err != nil {
		t.Fatalf("Inspect dup-skill-b: %v", err)
	}
	if inspB.Clients[client.Claude] != StateConflict {
		t.Fatalf("dup-skill-b claude state = %q, want conflict", inspB.Clients[client.Claude])
	}

	res, err := mgr.Apply(ApplyRequest{
		PluginID: "dup-skill-a",
		Clients:  []client.ID{client.Claude},
		Enabled:  false,
	})
	if err != nil {
		t.Fatalf("disable dup-skill-a: %v", err)
	}
	if !res.Changed {
		t.Fatalf("expected Changed=true when disabling duplicate project skill, got %+v", res)
	}
	foundB := false
	for _, w := range res.Warnings {
		if strings.Contains(w, "dup-skill-b") {
			foundB = true
		}
		if strings.Contains(w, "unrelated-conflict") {
			t.Fatalf("unexpected shared warning for unrelated conflict plugin: %+v", res.Warnings)
		}
	}
	if !foundB {
		t.Fatalf("expected sharedWith warning naming dup-skill-b, got %+v", res.Warnings)
	}
}

func TestPreflightRejectsCrossKindUserResourceSlotCollision(t *testing.T) {
	t.Run("shared directory between command and agent", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectCommandsDir: ".custom/items",
				ProjectAgentsDir:   ".custom/items",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.writeFile(filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "check.md"), "# Agent check\n", 0o644)
		f.reload()

		f.writePlugin("slot-collide", `version: 1
id: slot-collide
resources:
  commands:
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/check.md
      scope: project
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "slot-collide",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dry-run err = %v, want cross-resource target slot conflict", err)
		}
		assertNotExists(t, filepath.Join(f.project, ".custom", "items"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "slot-collide",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("enable err = %v, want cross-resource target slot conflict", err)
		}
		if applyEntered {
			t.Fatal("expected preflight to reject collision before Phase 2 step.Apply")
		}
		assertNotExists(t, filepath.Join(f.project, ".custom", "items"))
	})

	t.Run("symlinked parent directory", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectCommandsDir: ".custom/commands",
				ProjectAgentsDir:   ".custom/agents-link",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		commandsDir := filepath.Join(f.project, ".custom", "commands")
		if err := os.MkdirAll(commandsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("commands", filepath.Join(f.project, ".custom", "agents-link")); err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "check.md"), "# Agent check\n", 0o644)
		f.reload()

		f.writePlugin("symlink-collide-exact", `version: 1
id: symlink-collide-exact
resources:
  commands:
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/check.md
      scope: project
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "symlink-collide-exact",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dry-run err = %v, want cross-resource target slot conflict", err)
		}
		assertNotExists(t, filepath.Join(commandsDir, "check.md"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "symlink-collide-exact",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("enable err = %v, want cross-resource target slot conflict", err)
		}
		if applyEntered {
			t.Fatal("expected preflight to reject symlinked slot collision before Phase 2 step.Apply")
		}
		assertNotExists(t, filepath.Join(commandsDir, "check.md"))
	})

	t.Run("symlinked parent directory and case-insensitive base", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectCommandsDir: ".custom/commands",
				ProjectAgentsDir:   ".custom/agents-link",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		commandsDir := filepath.Join(f.project, ".custom", "commands")
		if err := os.MkdirAll(commandsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if !isCaseInsensitiveDir(t, commandsDir) {
			t.Skip("temp directory is on a case-sensitive filesystem")
		}
		if err := os.Symlink("commands", filepath.Join(f.project, ".custom", "agents-link")); err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "CHECK.md"), "# Agent CHECK\n", 0o644)
		f.reload()

		f.writePlugin("symlink-collide", `version: 1
id: symlink-collide
resources:
  commands:
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/CHECK.md
      scope: project
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "symlink-collide",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dry-run err = %v, want cross-resource target slot conflict", err)
		}
		assertNotExists(t, filepath.Join(commandsDir, "check.md"))
		assertNotExists(t, filepath.Join(commandsDir, "CHECK.md"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "symlink-collide",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("enable err = %v, want cross-resource target slot conflict", err)
		}
		if applyEntered {
			t.Fatal("expected preflight to reject symlinked slot collision before Phase 2 step.Apply")
		}
		assertNotExists(t, filepath.Join(commandsDir, "check.md"))
		assertNotExists(t, filepath.Join(commandsDir, "CHECK.md"))
	})

	t.Run("distinct-case filenames allowed in case-sensitive directory", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectCommandsDir: ".custom/commands",
				ProjectAgentsDir:   ".custom/agents-link",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		commandsDir := filepath.Join(f.project, ".custom", "commands")
		if err := os.MkdirAll(commandsDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if isCaseInsensitiveDir(t, commandsDir) {
			t.Skip("temp directory is on a case-insensitive filesystem")
		}
		if err := os.Symlink("commands", filepath.Join(f.project, ".custom", "agents-link")); err != nil {
			t.Fatal(err)
		}
		f.writeFile(filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "CHECK.md"), "# Agent CHECK\n", 0o644)
		f.reload()

		f.writePlugin("case-sensitive-ok", `version: 1
id: case-sensitive-ok
resources:
  commands:
    - id: shared/check.md
      scope: project
  agents:
    - id: shared/CHECK.md
      scope: project
`)

		mgr := f.manager()
		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "case-sensitive-ok",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err != nil {
			t.Fatalf("enable distinct-case files on CS dir: %v", err)
		}
		assertExists(t, filepath.Join(commandsDir, "check.md"))
		assertExists(t, filepath.Join(commandsDir, "CHECK.md"))
	})

	t.Run("same resource projected across clients sharing a directory still succeeds", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"alpha": {ProjectCommandsDir: ".shared/commands"},
			"beta":  {ProjectCommandsDir: ".shared/commands"},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		f.writePlugin("shared-cmd", `version: 1
id: shared-cmd
resources:
  commands:
    - id: shared/check.md
      scope: project
`)

		mgr := f.manager()
		dry, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-cmd",
			Clients:  []client.ID{"alpha", "beta"},
			Enabled:  true,
			DryRun:   true,
		})
		if err != nil || !dry.Changed {
			t.Fatalf("dry-run err=%v res=%+v", err, dry)
		}
		res, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-cmd",
			Clients:  []client.ID{"alpha", "beta"},
			Enabled:  true,
		})
		if err != nil || !res.Changed {
			t.Fatalf("enable err=%v res=%+v", err, res)
		}
		assertExists(t, filepath.Join(f.project, ".shared", "commands", "check.md"))
	})
}

func TestPreflightRejectsSkillAndHookBundleSlotCollisions(t *testing.T) {
	t.Run("global skill symlink ancestor of userCommandsDir rejected with zero SSOT writes", func(t *testing.T) {
		f := newTestFixture(t)
		skillSSOT := filepath.Join(f.layout.SkillsRoot(), "local", "shared", "tool")
		f.writeFile(filepath.Join(skillSSOT, "SKILL.md"), "---\nname: tool\ndescription: Tool skill\n---\n# Tool\n", 0o644)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserSkillsDir:   ".custom/skills",
				UserCommandsDir: ".custom/skills/tool",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		f.writePlugin("skill-cmd-ancestor", `version: 1
id: skill-cmd-ancestor
resources:
  skills:
    - id: local-shared/tool/tool
      scope: global
  commands:
    - id: shared/check.md
      scope: global
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "skill-cmd-ancestor",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dry-run err = %v, want cross-resource target slot conflict", err)
		}
		assertNotExists(t, filepath.Join(f.home, ".custom", "skills"))
		assertNotExists(t, filepath.Join(skillSSOT, "check.md"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "skill-cmd-ancestor",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("enable err = %v, want cross-resource target slot conflict", err)
		}
		if applyEntered {
			t.Fatal("expected preflight to reject skill/command ancestor collision before Phase 2 step.Apply")
		}
		assertNotExists(t, filepath.Join(f.home, ".custom", "skills"))
		assertNotExists(t, filepath.Join(skillSSOT, "check.md"))
	})

	t.Run("pre-existing skill symlink ancestor rejected before writing to SSOT", func(t *testing.T) {
		f := newTestFixture(t)
		skillSSOT := filepath.Join(f.layout.SkillsRoot(), "local", "shared", "tool")
		f.writeFile(filepath.Join(skillSSOT, "SKILL.md"), "---\nname: tool\ndescription: Tool skill\n---\n# Tool\n", 0o644)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserSkillsDir:   ".custom/skills",
				UserCommandsDir: ".custom/skills/tool",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		// Pre-enable the skill outside the plugin so .custom/skills/tool is already a symlink -> SSOT.
		skill, ok := f.skills.Skill("local-shared/tool/tool")
		if !ok {
			t.Fatal("expected local-shared/tool/tool in catalog")
		}
		projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
		if err := projMgr.Apply([]projection.Operation{{Skills: []catalog.Skill{skill}, Client: "custom", Enabled: true, Scope: projection.ScopeGlobal}}); err != nil {
			t.Fatalf("pre-enable skill: %v", err)
		}

		f.writePlugin("cmd-into-skill-ssot", `version: 1
id: cmd-into-skill-ssot
resources:
  commands:
    - id: shared/check.md
      scope: global
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "cmd-into-skill-ssot",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "SSOT") {
			t.Fatalf("dry-run err = %v, want SSOT symlink ancestor error", err)
		}
		assertNotExists(t, filepath.Join(skillSSOT, "check.md"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "cmd-into-skill-ssot",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "SSOT") {
			t.Fatalf("enable err = %v, want SSOT symlink ancestor error", err)
		}
		if applyEntered {
			t.Fatal("expected Verify to reject SSOT symlink ancestor before step.Apply")
		}
		assertNotExists(t, filepath.Join(skillSSOT, "check.md"))
	})

	t.Run("mid-transaction symlink ancestor into SSOT caught by Verify and rolls back", func(t *testing.T) {
		f := newTestFixture(t)
		skillSSOT := filepath.Join(f.layout.SkillsRoot(), "local", "shared", "tool")
		f.writeFile(filepath.Join(skillSSOT, "SKILL.md"), "---\nname: tool\ndescription: Tool skill\n---\n# Tool\n", 0o644)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserMCPFile:     ".custom/mcp.json",
				UserMCPFormat:   client.MCPClaudeJSON,
				UserCommandsDir: ".custom/skills/tool",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		f.writePlugin("mid-tx-symlink-race", `version: 1
id: mid-tx-symlink-race
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  commands:
    - id: shared/check.md
      scope: global
`)

		mgr := f.manager()
		mgr.beforeStepApply = func(step string) error {
			if step == "commands" {
				skillsDir := filepath.Join(f.home, ".custom", "skills")
				if err := os.MkdirAll(skillsDir, 0o755); err != nil {
					return err
				}
				return os.Symlink(skillSSOT, filepath.Join(skillsDir, "tool"))
			}
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "mid-tx-symlink-race",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "SSOT") {
			t.Fatalf("expected Verify error on mid-tx SSOT symlink ancestor, got %v", err)
		}
		assertNotExists(t, filepath.Join(skillSSOT, "check.md"))
		assertNotExists(t, filepath.Join(f.home, ".custom", "mcp.json"))
	})

	t.Run("pi-extension hook bundle slot collision with userresource rejected in preflight", func(t *testing.T) {
		f := newTestFixture(t)
		f.writeFile(filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "skills-switch-guard.ts"), "export default {}\n", 0o644)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			client.Pi: {
				UserHooksTarget:  ".pi/agent/extensions",
				UserHooksAdapter: client.UserHooksPiExtension,
			},
			"custom": {
				UserCommandsDir: ".pi/agent/extensions",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		f.writePlugin("pi-cmd-collide", `version: 1
id: pi-cmd-collide
resources:
  hookBundles:
    - guard
  commands:
    - id: shared/skills-switch-guard.ts
      scope: global
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "pi-cmd-collide",
			Clients:  []client.ID{client.Pi, "custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dry-run err = %v, want cross-resource target slot conflict", err)
		}
		assertNotExists(t, filepath.Join(f.home, ".pi", "agent", "extensions"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "pi-cmd-collide",
			Clients:  []client.ID{client.Pi, "custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("enable err = %v, want cross-resource target slot conflict", err)
		}
		if applyEntered {
			t.Fatal("expected preflight to reject pi-extension collision before Phase 2 step.Apply")
		}
		assertNotExists(t, filepath.Join(f.home, ".pi", "agent", "extensions"))
	})

	t.Run("agy-plugin-dir hook bundle ancestor collision with userresource rejected in preflight", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			client.Agy: {
				UserHooksTarget:  ".gemini/config/plugins",
				UserHooksAdapter: client.UserHooksAgyPluginDir,
			},
			"custom": {
				UserCommandsDir: ".gemini/config/plugins/skills-switch-guard",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		f.writePlugin("agy-cmd-collide", `version: 1
id: agy-cmd-collide
resources:
  hookBundles:
    - guard
  commands:
    - id: shared/check.md
      scope: global
`)

		mgr := f.manager()
		applyEntered := false
		mgr.beforeStepApply = func(step string) error {
			applyEntered = true
			return nil
		}

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "agy-cmd-collide",
			Clients:  []client.ID{client.Agy, "custom"},
			Enabled:  true,
			DryRun:   true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dry-run err = %v, want cross-resource target slot conflict", err)
		}
		assertNotExists(t, filepath.Join(f.home, ".gemini", "config", "plugins"))

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "agy-cmd-collide",
			Clients:  []client.ID{client.Agy, "custom"},
			Enabled:  true,
		}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("enable err = %v, want cross-resource target slot conflict", err)
		}
		if applyEntered {
			t.Fatal("expected preflight to reject agy-plugin-dir collision before Phase 2 step.Apply")
		}
		assertNotExists(t, filepath.Join(f.home, ".gemini", "config", "plugins"))
	})

	t.Run("same pi-extension bundle across symlinked extensions dir coalesces cleanly", func(t *testing.T) {
		f := newTestFixture(t)
		realExt := filepath.Join(f.home, ".pi", "agent", "extensions")
		if err := os.MkdirAll(realExt, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(realExt, filepath.Join(f.home, ".pi-ext-link")); err != nil {
			t.Fatal(err)
		}
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			client.Pi: {
				UserHooksTarget:  ".pi/agent/extensions",
				UserHooksAdapter: client.UserHooksPiExtension,
			},
			"pi-alias": {
				UserHooksTarget:  ".pi-ext-link",
				UserHooksAdapter: client.UserHooksPiExtension,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		f.writePlugin("pi-shared-bundle", `version: 1
id: pi-shared-bundle
resources:
  hookBundles:
    - guard
`)

		mgr := f.manager()
		res, err := mgr.Apply(ApplyRequest{
			PluginID: "pi-shared-bundle",
			Clients:  []client.ID{client.Pi, "pi-alias"},
			Enabled:  true,
		})
		if err != nil || !res.Changed {
			t.Fatalf("apply shared pi-extension err=%v res=%+v", err, res)
		}
		assertExists(t, filepath.Join(realExt, "skills-switch-guard.ts"))
	})
}

func TestCrossStepSlotKeyAndAncestorEdgeCases(t *testing.T) {
	if !isStrictAncestorPath("/tmp/skills/tool", "/tmp/skills/tool/check.md") {
		t.Fatal("expected /tmp/skills/tool to be strict ancestor of /tmp/skills/tool/check.md")
	}
	if isStrictAncestorPath("/tmp/skills/tool", "/tmp/skills/tool-extra/check.md") {
		t.Fatal("sibling prefix /tmp/skills/tool-extra must not match ancestor /tmp/skills/tool")
	}
	if isStrictAncestorPath("/tmp/skills/tool", "/tmp/skills/tool") {
		t.Fatal("identical path must not be a strict ancestor")
	}
	if isStrictAncestorPath("/tmp/Skills/tool", "/tmp/skills/tool/check.md") {
		t.Fatal("isStrictAncestorPath must preserve exact case of canonicalized paths")
	}

	// Distinct case slots (as produced by atomicfile.CanonicalPath on a case-sensitive
	// directory) must not collide, while identical canonical slots across distinct
	// resource kinds or IDs must collide.
	cmdLower := txSlotEntry{canonPath: "/cs/dir/check.md", category: slotUserResource, kind: KindCommand, id: "shared/check.md", client: "a"}
	agentUpper := txSlotEntry{canonPath: "/cs/dir/CHECK.md", category: slotUserResource, kind: KindAgent, id: "shared/CHECK.md", client: "a"}
	if cmdLower.canonPath == agentUpper.canonPath {
		t.Fatal("expected distinct canonical paths on CS dir")
	}
	cmdSame := txSlotEntry{canonPath: "/cs/dir/check.md", category: slotUserResource, kind: KindCommand, id: "shared/check.md", client: "b"}
	if !slotsCoalesce(cmdLower, cmdSame) {
		t.Fatal("expected identical resource across clients on same slot to coalesce")
	}
	agentSame := txSlotEntry{canonPath: "/cs/dir/check.md", category: slotUserResource, kind: KindAgent, id: "shared/check.md", client: "b"}
	if slotsCoalesce(cmdLower, agentSame) {
		t.Fatal("expected distinct resource kinds on same slot not to coalesce")
	}
}

func TestDisableDistinctSlotsSharingSymlinkedSSOT(t *testing.T) {
	t.Run("command and agent sharing symlinked SSOT file", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectCommandsDir: ".custom/commands",
				ProjectAgentsDir:   ".custom/agents",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry

		sharedSSOT := filepath.Join(f.root, "shared-prompt.md")
		f.writeFile(sharedSSOT, "# Shared prompt\n", 0o644)

		cmdSSOT := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "alias-cmd.md")
		agentSSOT := filepath.Join(f.layout.UserResourceRoot("agents"), "shared", "alias-agent.md")
		for _, p := range []string{cmdSSOT, agentSSOT} {
			if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(sharedSSOT, p); err != nil {
				t.Fatal(err)
			}
		}
		f.reload()

		f.writePlugin("shared-ssot-target", `version: 1
id: shared-ssot-target
resources:
  commands:
    - id: shared/alias-cmd.md
      scope: project
  agents:
    - id: shared/alias-agent.md
      scope: project
`)

		mgr := f.manager()
		enableRes, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-ssot-target",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		})
		if err != nil || !enableRes.Changed {
			t.Fatalf("enable err=%v res=%+v", err, enableRes)
		}
		cmdTarget := filepath.Join(f.project, ".custom", "commands", "alias-cmd.md")
		agentTarget := filepath.Join(f.project, ".custom", "agents", "alias-agent.md")
		assertExists(t, cmdTarget)
		assertExists(t, agentTarget)

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-ssot-target",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
			DryRun:   true,
		}); err != nil {
			t.Fatalf("dry-run disable failed: %v", err)
		}

		disableRes, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-ssot-target",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
		})
		if err != nil || !disableRes.Changed {
			t.Fatalf("disable err=%v res=%+v", err, disableRes)
		}
		assertNotExists(t, cmdTarget)
		assertNotExists(t, agentTarget)
	})

	t.Run("skill and command sharing symlinked SSOT ancestor dir", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectSkillsDir:   ".custom/skills",
				ProjectCommandsDir: ".custom/commands",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry

		skillSSOT := filepath.Join(f.layout.SkillsRoot(), "local", "shared", "bundled")
		skillMD := filepath.Join(skillSSOT, "SKILL.md")
		f.writeFile(skillMD, "---\nname: bundled\ndescription: Shared bundle skill\n---\n# Bundled\n", 0o644)

		cmdSSOT := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "bundled-check.md")
		if err := os.MkdirAll(filepath.Dir(cmdSSOT), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skillMD, cmdSSOT); err != nil {
			t.Fatal(err)
		}
		f.reload()

		f.writePlugin("shared-bundle-ancestor", `version: 1
id: shared-bundle-ancestor
resources:
  skills:
    - id: local-shared/bundled/bundled
      scope: project
  commands:
    - id: shared/bundled-check.md
      scope: project
`)

		mgr := f.manager()
		enableRes, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-bundle-ancestor",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		})
		if err != nil || !enableRes.Changed {
			t.Fatalf("enable err=%v res=%+v", err, enableRes)
		}
		skillTarget := filepath.Join(f.project, ".custom", "skills", "bundled")
		cmdTarget := filepath.Join(f.project, ".custom", "commands", "bundled-check.md")
		assertExists(t, skillTarget)
		assertExists(t, cmdTarget)

		if _, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-bundle-ancestor",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
			DryRun:   true,
		}); err != nil {
			t.Fatalf("dry-run disable failed: %v", err)
		}
		disableRes, err := mgr.Apply(ApplyRequest{
			PluginID: "shared-bundle-ancestor",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
		})
		if err != nil || !disableRes.Changed {
			t.Fatalf("disable err=%v res=%+v", err, disableRes)
		}
		assertNotExists(t, skillTarget)
		assertNotExists(t, cmdTarget)
	})
}

func TestCanonicalSlotPathEdgeCases(t *testing.T) {
	if _, err := canonicalSlotPath(""); err == nil {
		t.Fatal("expected error for empty path")
	}

	root := t.TempDir()
	realDir := filepath.Join(root, "deep", "nested")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realDir, filepath.Join(root, "hop")); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(root, "shared-target.md")
	if err := os.WriteFile(targetFile, []byte("shared\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	slotLink := filepath.Join(root, "deep", "Check.md")
	if err := os.Symlink(targetFile, slotLink); err != nil {
		t.Fatal(err)
	}

	// hop/.. must expand hop (-> deep/nested) before popping .. (-> deep),
	// and the leaf symlink Check.md must not be dereferenced to shared-target.md.
	got, err := canonicalSlotPath(filepath.Join(root, "hop") + string(filepath.Separator) + ".." + string(filepath.Separator) + "Check.md")
	if err != nil {
		t.Fatalf("canonicalSlotPath(hop/../Check.md): %v", err)
	}
	canonDeep, err := atomicfile.CanonicalPath(filepath.Join(root, "deep"))
	if err != nil {
		t.Fatal(err)
	}
	wantLeaf := "Check.md"
	if isCaseInsensitiveDir(t, filepath.Join(root, "deep")) {
		wantLeaf = "check.md"
	}
	want := filepath.Join(canonDeep, wantLeaf)
	if got != want {
		t.Fatalf("canonicalSlotPath = %q, want %q", got, want)
	}

	// Regular file as parent must fail rather than silently resolving.
	if _, err := canonicalSlotPath(filepath.Join(targetFile, "child.md")); err == nil {
		t.Fatal("expected error when parent path is a regular file")
	}
}

func TestPreflightRejectsAutoPromotedSkillAncestorCollision(t *testing.T) {
	f := newTestFixture(t)
	// Custom copy-mode client whose ProjectCommandsDir sits underneath an
	// auto-promoted project skill slot (.custom/skills/tool/commands).
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"custom": {
			ProjectSkillsDir:   ".custom/skills",
			ProjectSkillsMode:  client.SkillModeCopy,
			UserSkillsDir:      ".custom-home/skills",
			ProjectCommandsDir: ".custom/skills/tool/commands",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clients = registry
	f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "shared", "tool", "SKILL.md"), "---\nname: tool\ndescription: Tool\n---\n# Tool\n", 0o644)
	f.reload()

	// Pre-install clean managed copy of tool at project .custom/skills/tool
	// (without commands/ inside it). Enabling global tool auto-promotes and
	// retires .custom/skills/tool, which must conflict with .custom/skills/tool/commands/check.md.
	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	toolSkill, ok := f.skills.Skill("local-shared/tool/tool")
	if !ok {
		t.Fatal("missing tool skill")
	}
	if err := projMgr.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{toolSkill},
		Client:  "custom",
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("seed project copy: %v", err)
	}
	projectToolDir := filepath.Join(f.project, ".custom", "skills", "tool")
	assertExists(t, projectToolDir)

	f.writePlugin("auto-promo-collision", `version: 1
id: auto-promo-collision
resources:
  skills:
    - id: local-shared/tool/tool
      scope: global
  commands:
    - id: shared/check.md
      scope: project
`)

	mgr := f.manager()
	for _, dryRun := range []bool{true, false} {
		_, err := mgr.Apply(ApplyRequest{
			PluginID: "auto-promo-collision",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
			DryRun:   dryRun,
		})
		if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dryRun=%v expected cross-resource target slot conflict on auto-promoted skill ancestor, got %v", dryRun, err)
		}
		// Zero mutations: project copy stays intact and neither global skill nor command is written.
		assertExists(t, projectToolDir)
		assertNotExists(t, filepath.Join(f.home, ".custom-home", "skills", "tool"))
		assertNotExists(t, filepath.Join(projectToolDir, "commands", "check.md"))
	}
}

func TestMixedCaseAncestorSameFileCollision(t *testing.T) {
	t.Run("preflight detects os.SameFile ancestor across mixed-case canonical paths", func(t *testing.T) {
		root := t.TempDir()
		skillDir := filepath.Join(root, "skills", "Tool")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		skillInfo, err := os.Lstat(skillDir)
		if err != nil {
			t.Fatal(err)
		}

		// Simulate Windows mixed CS/CI canonicalization divergence:
		// skillSlot folds "tool" under CI "skills", while cmdSlot preserves "Tool"
		// because existing "Tool" is CS. cmdSlot also sorts before skillSlot.
		skillCanon := filepath.Join(root, "skills", "tool")
		cmdRaw := filepath.Join(skillDir, "commands", "check.md")
		cmdCanon := filepath.Join(root, "skills", "Tool", "commands", "check.md")

		skillSlot := txSlotEntry{
			canonPath:     skillCanon,
			rawPath:       skillDir,
			lstatInfo:     skillInfo,
			ancestorInfos: collectSlotAncestors(skillDir, skillCanon),
			category:      slotSkill,
			kind:          KindSkill,
			id:            "local-shared/tool/tool",
			client:        "custom",
		}
		cmdSlot := txSlotEntry{
			canonPath:     cmdCanon,
			rawPath:       cmdRaw,
			ancestorInfos: collectSlotAncestors(cmdRaw, cmdCanon),
			category:      slotUserResource,
			kind:          KindCommand,
			id:            "shared/check.md",
			client:        "custom",
		}

		if err := checkSlotListOverlap([]txSlotEntry{cmdSlot, skillSlot}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("expected cross-resource target slot conflict via os.SameFile ancestor, got %v", err)
		}
	})

	t.Run("preflight detects os.SameFile ancestor across symlinked alias dir", func(t *testing.T) {
		root := t.TempDir()
		skillDir := filepath.Join(root, "skills", "Tool")
		if err := os.MkdirAll(skillDir, 0o755); err != nil {
			t.Fatal(err)
		}
		aliasDir := filepath.Join(root, "skills", "alias-tool")
		if err := os.Symlink(skillDir, aliasDir); err != nil {
			t.Fatal(err)
		}
		skillInfo, err := os.Lstat(skillDir)
		if err != nil {
			t.Fatal(err)
		}

		cmdRaw := filepath.Join(aliasDir, "commands", "check.md")
		cmdCanon, err := canonicalSlotPath(cmdRaw)
		if err != nil {
			t.Fatal(err)
		}

		skillSlot := txSlotEntry{
			canonPath:     filepath.Join(root, "skills", "tool"),
			rawPath:       skillDir,
			lstatInfo:     skillInfo,
			ancestorInfos: collectSlotAncestors(skillDir, skillDir),
			category:      slotSkill,
			kind:          KindSkill,
			id:            "local-shared/tool/tool",
			client:        "custom",
		}
		cmdSlot := txSlotEntry{
			canonPath:     cmdCanon,
			rawPath:       cmdRaw,
			ancestorInfos: collectSlotAncestors(cmdRaw, cmdCanon),
			category:      slotUserResource,
			kind:          KindCommand,
			id:            "shared/check.md",
			client:        "custom",
		}

		if err := checkSlotListOverlap([]txSlotEntry{skillSlot, cmdSlot}); err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("expected cross-resource target slot conflict via symlinked ancestor os.SameFile, got %v", err)
		}
	})

	t.Run("phase-2 ancestor verifier rejects real non-symlink protected slot dir", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectSkillsDir:   ".custom/skills",
				ProjectSkillsMode:  client.SkillModeCopy,
				ProjectCommandsDir: ".custom/skills/Tool/commands",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		realSkillDir := filepath.Join(f.project, ".custom", "skills", "Tool")
		if err := os.MkdirAll(realSkillDir, 0o755); err != nil {
			t.Fatal(err)
		}

		cmdRes, ok := f.userRes[userresource.KindCommand].Resource("shared/check.md")
		if !ok {
			t.Fatal("missing command resource")
		}
		mgr := f.manager()
		protected := protectedSlotSet{
			paths:    map[string]struct{}{filepath.Join(f.project, ".custom", "skills", "tool"): {}},
			rawPaths: []string{realSkillDir},
		}
		verify := mgr.newUserResourceAncestorVerifier(
			[]userresource.Operation{{Resource: cmdRes, Client: "custom", Enabled: true, Scope: userresource.ScopeProject}},
			mgr.canonicalSSOTRoots(),
			protected,
		)
		if err := verify(); err == nil || !strings.Contains(err.Error(), "managed slot ancestor") {
			t.Fatalf("expected phase-2 verifier to reject real directory protected slot, got %v", err)
		}
	})

	t.Run("integration rejects auto-promoted copy skill with mixed-case command path", func(t *testing.T) {
		f := newTestFixture(t)
		if !isCaseInsensitiveDir(t, f.project) {
			t.Skip("temp directory is on a case-sensitive filesystem")
		}
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectSkillsDir:   ".custom/skills",
				ProjectSkillsMode:  client.SkillModeCopy,
				UserSkillsDir:      ".custom-home/skills",
				ProjectCommandsDir: ".custom/skills/Tool/commands",
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "shared", "tool", "SKILL.md"), "---\nname: tool\ndescription: Tool\n---\n# Tool\n", 0o644)
		f.reload()

		// Seed a valid managed copy via projection.Manager, then rename its directory
		// to uppercase "Tool" so the on-disk directory casing differs from "tool".
		projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
		toolSkill, ok := f.skills.Skill("local-shared/tool/tool")
		if !ok {
			t.Fatal("missing tool skill")
		}
		if err := projMgr.Apply([]projection.Operation{{
			Skills:  []catalog.Skill{toolSkill},
			Client:  "custom",
			Enabled: true,
			Scope:   projection.ScopeProject,
		}}); err != nil {
			t.Fatalf("seed project copy: %v", err)
		}
		lowerToolDir := filepath.Join(f.project, ".custom", "skills", "tool")
		tmpToolDir := filepath.Join(f.project, ".custom", "skills", "tool-tmp")
		projectToolDir := filepath.Join(f.project, ".custom", "skills", "Tool")
		if err := os.Rename(lowerToolDir, tmpToolDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmpToolDir, projectToolDir); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("mixed-case-promo", `version: 1
id: mixed-case-promo
resources:
  skills:
    - id: local-shared/tool/tool
      scope: global
  commands:
    - id: shared/check.md
      scope: project
`)

		mgr := f.manager()
		for _, dryRun := range []bool{true, false} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mixed-case-promo",
				Clients:  []client.ID{"custom"},
				Enabled:  true,
				DryRun:   dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
				t.Fatalf("dryRun=%v expected cross-resource target slot conflict, got %v", dryRun, err)
			}
			assertExists(t, projectToolDir)
			assertNotExists(t, filepath.Join(f.home, ".custom-home", "skills", "tool"))
			assertNotExists(t, filepath.Join(projectToolDir, "commands", "check.md"))
		}
	})
}

func TestPreflightRejectsMCPAndHooksThroughManagedProjectionSymlink(t *testing.T) {
	t.Run("MCP inside UserCommandsDir rejected on both enable and disable", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserCommandsDir: ".custom/commands",
				UserMCPFile:     ".custom/commands/config.json",
				UserMCPFormat:   client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry

		ssotCmd := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "config.json")
		initialJSON := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(ssotCmd, initialJSON, 0o644)
		f.reload()

		f.writePlugin("mcp-cmd-ssot", `version: 1
id: mcp-cmd-ssot
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  commands:
    - id: shared/config.json
      scope: global
`)

		mgr := f.manager()
		cmdTarget := filepath.Join(f.home, ".custom", "commands", "config.json")
		for _, dryRun := range []bool{true, false} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-cmd-ssot",
				Clients:  []client.ID{"custom"},
				Enabled:  true,
				DryRun:   dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
				t.Fatalf("enable dryRun=%v expected cross-resource target slot conflict, got %v", dryRun, err)
			}
			assertNotExists(t, cmdTarget)
		}

		// Now pre-enable only the command so .custom/commands/config.json -> <SSOT>/commands/shared/config.json exists.
		urMgr := userresource.NewManager(f.project, f.home, f.clients)
		cmdRes, ok := f.userRes[userresource.KindCommand].Resource("shared/config.json")
		if !ok {
			t.Fatal("missing shared/config.json command")
		}
		if err := urMgr.Apply([]userresource.Operation{{Resource: cmdRes, Client: "custom", Enabled: true, Scope: userresource.ScopeGlobal}}); err != nil {
			t.Fatalf("seed command symlink: %v", err)
		}

		for _, dryRun := range []bool{true, false} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-cmd-ssot",
				Clients:  []client.ID{"custom"},
				Enabled:  false,
				DryRun:   dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
				t.Fatalf("disable dryRun=%v expected cross-resource target slot conflict, got %v", dryRun, err)
			}
			gotSSOT, readErr := os.ReadFile(ssotCmd)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(gotSSOT) != initialJSON {
				t.Fatalf("SSOT command file was mutated during rejected disable:\ngot:\n%s\nwant:\n%s", string(gotSSOT), initialJSON)
			}
			info, lstatErr := os.Lstat(cmdTarget)
			if lstatErr != nil || info.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("expected managed command symlink %s to stay intact, err=%v", cmdTarget, lstatErr)
			}
		}
	})

	t.Run("MCP symlink resolving inside SSOT root rejected even without command member", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserMCPFile:   ".custom/mcp.json",
				UserMCPFormat: client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry

		ssotTarget := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "config.json")
		initialJSON := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(ssotTarget, initialJSON, 0o644)
		f.reload()

		mcpLink := filepath.Join(f.home, ".custom", "mcp.json")
		if err := os.MkdirAll(filepath.Dir(mcpLink), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ssotTarget, mcpLink); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("mcp-only-ssot", `version: 1
id: mcp-only-ssot
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)

		mgr := f.manager()
		for _, enabled := range []bool{true, false} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-only-ssot",
				Clients:  []client.ID{"custom"},
				Enabled:  enabled,
			})
			if err == nil || !strings.Contains(err.Error(), "SSOT root") {
				t.Fatalf("enabled=%v expected SSOT root conflict, got %v", enabled, err)
			}
			gotSSOT, readErr := os.ReadFile(ssotTarget)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(gotSSOT) != initialJSON {
				t.Fatalf("enabled=%v mutated SSOT file: %s", enabled, string(gotSSOT))
			}
		}
	})

	t.Run("Hook bundle JSON inside UserCommandsDir rejected on enable and disable", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserCommandsDir:  ".custom/commands",
				UserHooksTarget:  ".custom/commands/settings.json",
				UserHooksAdapter: client.UserHooksClaudeJSON,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry

		ssotCmd := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "settings.json")
		initialJSON := "{}\n"
		f.writeFile(ssotCmd, initialJSON, 0o644)
		f.reload()

		f.writePlugin("hooks-cmd-ssot", `version: 1
id: hooks-cmd-ssot
resources:
  hookBundles:
    - guard
  commands:
    - id: shared/settings.json
      scope: global
`)

		mgr := f.manager()
		for _, dryRun := range []bool{true, false} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "hooks-cmd-ssot",
				Clients:  []client.ID{"custom"},
				Enabled:  true,
				DryRun:   dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
				t.Fatalf("enable dryRun=%v expected cross-resource target slot conflict, got %v", dryRun, err)
			}
		}

		// Seed command symlink so disable also exercises the live symlink.
		urMgr := userresource.NewManager(f.project, f.home, f.clients)
		cmdRes, ok := f.userRes[userresource.KindCommand].Resource("shared/settings.json")
		if !ok {
			t.Fatal("missing shared/settings.json command")
		}
		if err := urMgr.Apply([]userresource.Operation{{Resource: cmdRes, Client: "custom", Enabled: true, Scope: userresource.ScopeGlobal}}); err != nil {
			t.Fatalf("seed command symlink: %v", err)
		}
		_, err = mgr.Apply(ApplyRequest{
			PluginID: "hooks-cmd-ssot",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
		})
		if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("disable expected cross-resource target slot conflict, got %v", err)
		}
		gotSSOT, readErr := os.ReadFile(ssotCmd)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotSSOT) != initialJSON {
			t.Fatalf("SSOT command file mutated on hooks disable: %s", string(gotSSOT))
		}
	})

	t.Run("Auto-promoted project MCP inside ProjectCommandsDir rejected", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectCommandsDir: ".custom/commands",
				ProjectMCPFile:     ".custom/commands/proj-mcp.json",
				ProjectMCPFormat:   client.MCPClaudeJSON,
				UserMCPFile:        ".custom-home/mcp.json",
				UserMCPFormat:      client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry

		ssotCmd := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "proj-mcp.json")
		initialJSON := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(ssotCmd, initialJSON, 0o644)
		f.reload()

		urMgr := userresource.NewManager(f.project, f.home, f.clients)
		cmdRes, ok := f.userRes[userresource.KindCommand].Resource("shared/proj-mcp.json")
		if !ok {
			t.Fatal("missing shared/proj-mcp.json command")
		}
		if err := urMgr.Apply([]userresource.Operation{{Resource: cmdRes, Client: "custom", Enabled: true, Scope: userresource.ScopeProject}}); err != nil {
			t.Fatalf("seed project command symlink: %v", err)
		}

		f.writePlugin("mcp-autopromo-ssot", `version: 1
id: mcp-autopromo-ssot
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)
		mgr := f.manager()
		_, err = mgr.Apply(ApplyRequest{
			PluginID: "mcp-autopromo-ssot",
			Clients:  []client.ID{"custom"},
			Enabled:  true,
		})
		if err == nil || !strings.Contains(err.Error(), "SSOT root") {
			t.Fatalf("expected SSOT root conflict for auto-promoted project MCP symlink, got %v", err)
		}
		gotSSOT, readErr := os.ReadFile(ssotCmd)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotSSOT) != initialJSON {
			t.Fatalf("SSOT command file mutated on auto-promotion: %s", string(gotSSOT))
		}
		assertNotExists(t, filepath.Join(f.home, ".custom-home", "mcp.json"))
	})
}

func TestSSOTConfigTargetSameFileGuard(t *testing.T) {
	t.Run("unit detects os.SameFile ancestor across lexical divergence and non-existent leaf", func(t *testing.T) {
		root := t.TempDir()
		resourcesRoot := filepath.Join(root, "Resources")
		sensitiveSubdir := filepath.Join(resourcesRoot, "Sensitive")
		if err := os.MkdirAll(sensitiveSubdir, 0o755); err != nil {
			t.Fatal(err)
		}
		aliasRoot := filepath.Join(root, "alias-resources")
		if err := os.Symlink(resourcesRoot, aliasRoot); err != nil {
			t.Fatal(err)
		}
		resourcesRootInfo, err := os.Stat(resourcesRoot)
		if err != nil {
			t.Fatal(err)
		}

		// Simulate Windows mixed CI/CS canonicalization divergence where
		// canonResourcesRoot is lowercase (".../resources") while canonResolved
		// preserves mixed case (".../Resources/Sensitive/..."), so lexical
		// isSameOrAncestorPath would return false.
		divergedCanonRoot := filepath.Join(root, "resources")
		nonExistentLeaf := filepath.Join(aliasRoot, "Sensitive", "nested", "config.json")
		divergedCanonLeaf := filepath.Join(root, "Resources", "Sensitive", "nested", "config.json")

		inside, err := pathInsideSSOTRoot(nonExistentLeaf, divergedCanonLeaf, resourcesRootInfo, divergedCanonRoot)
		if err != nil {
			t.Fatalf("pathInsideSSOTRoot failed: %v", err)
		}
		if !inside {
			t.Fatalf("expected os.SameFile ancestor containment for non-existent leaf %s inside %s", nonExistentLeaf, resourcesRoot)
		}

		existingLeaf := filepath.Join(sensitiveSubdir, "existing.json")
		if err := os.WriteFile(existingLeaf, []byte("{}\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		inside, err = pathInsideSSOTRoot(existingLeaf, filepath.Join(root, "Resources", "Sensitive", "existing.json"), resourcesRootInfo, divergedCanonRoot)
		if err != nil {
			t.Fatalf("pathInsideSSOTRoot failed on existing leaf: %v", err)
		}
		if !inside {
			t.Fatalf("expected os.SameFile ancestor containment for existing leaf %s inside %s", existingLeaf, resourcesRoot)
		}

		sibling := filepath.Join(root, "Resources-other", "config.json")
		inside, err = pathInsideSSOTRoot(sibling, sibling, resourcesRootInfo, divergedCanonRoot)
		if err != nil {
			t.Fatalf("pathInsideSSOTRoot failed on sibling: %v", err)
		}
		if inside {
			t.Fatalf("did not expect sibling %s to be inside %s", sibling, resourcesRoot)
		}
	})

	t.Run("unit falls back to lexical check when resourcesRoot does not exist yet", func(t *testing.T) {
		root := t.TempDir()
		missingRoot := filepath.Join(root, "missing-ssot")
		canonMissingRoot, err := atomicfile.CanonicalPath(missingRoot)
		if err != nil {
			t.Fatal(err)
		}
		targetInside := filepath.Join(missingRoot, "sub", "config.json")
		canonInside, err := atomicfile.CanonicalPath(targetInside)
		if err != nil {
			t.Fatal(err)
		}
		inside, err := pathInsideSSOTRoot(targetInside, canonInside, nil, canonMissingRoot)
		if err != nil {
			t.Fatalf("pathInsideSSOTRoot failed: %v", err)
		}
		if !inside {
			t.Fatalf("expected lexical fallback to catch %s inside %s", canonInside, canonMissingRoot)
		}

		sibling := filepath.Join(root, "missing-ssot-other", "config.json")
		canonSibling, err := atomicfile.CanonicalPath(sibling)
		if err != nil {
			t.Fatal(err)
		}
		inside, err = pathInsideSSOTRoot(sibling, canonSibling, nil, canonMissingRoot)
		if err != nil {
			t.Fatalf("pathInsideSSOTRoot failed: %v", err)
		}
		if inside {
			t.Fatalf("did not expect sibling %s inside %s", canonSibling, canonMissingRoot)
		}
	})

	t.Run("integration rejects non-existent leaf inside existing SSOT subdir", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				UserMCPFile:   ".custom/mcp-link/Sensitive/nonexistent/config.json",
				UserMCPFormat: client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		ssotSubdir := filepath.Join(f.layout.UserResourceRoot("commands"), "shared")
		if err := os.MkdirAll(ssotSubdir, 0o755); err != nil {
			t.Fatal(err)
		}
		linkParent := filepath.Join(f.home, ".custom", "mcp-link")
		if err := os.MkdirAll(filepath.Dir(linkParent), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ssotSubdir, linkParent); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("mcp-nonexistent-ssot-leaf", `version: 1
id: mcp-nonexistent-ssot-leaf
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)

		mgr := f.manager()
		for _, tc := range []struct {
			enabled bool
			dryRun  bool
		}{
			{enabled: true, dryRun: true},
			{enabled: true, dryRun: false},
			{enabled: false, dryRun: true},
			{enabled: false, dryRun: false},
		} {
			_, applyErr := mgr.Apply(ApplyRequest{
				PluginID: "mcp-nonexistent-ssot-leaf",
				Clients:  []client.ID{"custom"},
				Enabled:  tc.enabled,
				DryRun:   tc.dryRun,
			})
			if applyErr == nil || !strings.Contains(applyErr.Error(), "SSOT root") {
				t.Fatalf("enabled=%v dryRun=%v expected SSOT root conflict, got %v", tc.enabled, tc.dryRun, applyErr)
			}
			assertNotExists(t, filepath.Join(ssotSubdir, "Sensitive"))
		}
	})
}

func TestTraversedConfigSymlinkHopsCollideWithProjectionAndSSOT(t *testing.T) {
	t.Run("exact R8-B2 chain through command slot and SSOT into outside valid json", func(t *testing.T) {
		f := newTestFixture(t)
		outsidePath := filepath.Join(f.root, "outside", "valid.json")
		outsideInitial := "{\n  \"mcpServers\": {\n    \"proj-mcp\": {\n      \"type\": \"http\",\n      \"url\": \"https://example.invalid/mcp\"\n    }\n  }\n}\n"
		f.writeFile(outsidePath, outsideInitial, 0o644)

		// Chain: <project>/.mcp.json -> <home>/.claude/commands/config.json -> <resources>/commands/shared/config.json -> <outside>/valid.json
		ssotCmd := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "config.json")
		if err := os.MkdirAll(filepath.Dir(ssotCmd), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsidePath, ssotCmd); err != nil {
			t.Fatal(err)
		}
		f.reload()

		cmdTarget := filepath.Join(f.home, ".claude", "commands", "config.json")
		if err := os.MkdirAll(filepath.Dir(cmdTarget), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(ssotCmd, cmdTarget); err != nil {
			t.Fatal(err)
		}
		mcpLink := filepath.Join(f.project, ".mcp.json")
		if err := os.Symlink(cmdTarget, mcpLink); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("chained-mcp-cmd", `version: 1
id: chained-mcp-cmd
resources:
  mcp:
    - server: proj-mcp
      scope: project
  commands:
    - id: shared/config.json
      scope: global
`)

		mgr := f.manager()
		for _, tc := range []struct {
			enabled bool
			dryRun  bool
		}{
			{enabled: true, dryRun: true},
			{enabled: true, dryRun: false},
			{enabled: false, dryRun: true},
			{enabled: false, dryRun: false},
		} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "chained-mcp-cmd",
				Clients:  []client.ID{client.Claude},
				Enabled:  tc.enabled,
				DryRun:   tc.dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
				t.Fatalf("enabled=%v dryRun=%v expected cross-resource target slot conflict, got %v", tc.enabled, tc.dryRun, err)
			}
			gotOutside, readErr := os.ReadFile(outsidePath)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(gotOutside) != outsideInitial {
				t.Fatalf("enabled=%v dryRun=%v mutated /outside/valid.json:\ngot:\n%s\nwant:\n%s", tc.enabled, tc.dryRun, string(gotOutside), outsideInitial)
			}
			if target, readlinkErr := os.Readlink(cmdTarget); readlinkErr != nil || target != ssotCmd {
				t.Fatalf("enabled=%v dryRun=%v unlinked/altered %s: target=%q err=%v", tc.enabled, tc.dryRun, cmdTarget, target, readlinkErr)
			}
		}
	})

	t.Run("intermediate non-SSOT file and directory hops rejected against matching projection slots", func(t *testing.T) {
		dir := t.TempDir()
		canonCmdSlot, err := canonicalSlotPath(filepath.Join(dir, "commands", "check.md"))
		if err != nil {
			t.Fatal(err)
		}
		canonSkillSlot, err := canonicalSlotPath(filepath.Join(dir, "skills", "tool"))
		if err != nil {
			t.Fatal(err)
		}

		// File hop at commands/check.md collides with slotUserResource at commands/check.md.
		err = checkSlotListOverlap([]txSlotEntry{
			{canonPath: canonCmdSlot, category: slotMCPConfigFile, kind: KindMCP, client: client.Claude},
			{canonPath: canonCmdSlot, category: slotUserResource, kind: KindCommand, id: "shared/check.md", client: client.Claude},
		})
		if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("expected file hop collision with command slot, got %v", err)
		}

		// Directory hop at skills/tool collides with slotSkill at skills/tool,
		// whereas an OS ancestor directory hop (like /var) does NOT collide.
		err = checkSlotListOverlap([]txSlotEntry{
			{canonPath: canonSkillSlot, category: slotConfigDirHop, kind: KindMCP, client: client.Claude},
			{canonPath: canonSkillSlot, category: slotSkill, kind: KindSkill, id: "local-shared/tool/tool", client: client.Claude},
		})
		if err == nil || !strings.Contains(err.Error(), "cross-resource target slot conflict") {
			t.Fatalf("expected directory hop collision with skill slot, got %v", err)
		}

		parentAncestor := filepath.Dir(filepath.Dir(canonSkillSlot))
		if noErr := checkSlotListOverlap([]txSlotEntry{
			{canonPath: parentAncestor, category: slotConfigDirHop, kind: KindMCP, client: client.Claude},
			{canonPath: canonSkillSlot, category: slotSkill, kind: KindSkill, id: "local-shared/tool/tool", client: client.Claude},
		}); noErr != nil {
			t.Fatalf("ancestor directory hop %s must not falsely conflict with descendant skill slot %s: %v", parentAncestor, canonSkillSlot, noErr)
		}
	})

	t.Run("MCP intermediate symlink hop through SSOT rejected even without command member", func(t *testing.T) {
		f := newTestFixture(t)
		outsidePath := filepath.Join(f.root, "outside", "valid.json")
		outsideInitial := "{\n  \"mcpServers\": {\n    \"proj-mcp\": {\n      \"type\": \"http\",\n      \"url\": \"https://example.invalid/mcp\"\n    }\n  }\n}\n"
		f.writeFile(outsidePath, outsideInitial, 0o644)

		ssotHop := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "config.json")
		if err := os.MkdirAll(filepath.Dir(ssotHop), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsidePath, ssotHop); err != nil {
			t.Fatal(err)
		}
		f.reload()

		mcpLink := filepath.Join(f.project, ".mcp.json")
		if err := os.Symlink(ssotHop, mcpLink); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("mcp-only-ssot-hop", `version: 1
id: mcp-only-ssot-hop
resources:
  mcp:
    - server: proj-mcp
      scope: project
`)

		mgr := f.manager()
		for _, enabled := range []bool{true, false} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-only-ssot-hop",
				Clients:  []client.ID{client.Claude},
				Enabled:  enabled,
				DryRun:   true,
			})
			if err == nil || !strings.Contains(err.Error(), "SSOT root") {
				t.Fatalf("enabled=%v expected SSOT root conflict for intermediate hop, got %v", enabled, err)
			}
		}
	})
}

func TestSSOTGuardCoversExternalSymlinkedCatalogAndNonBatchUserResource(t *testing.T) {
	t.Run("mcp.json and client config symlinked to same external file", func(t *testing.T) {
		f := newTestFixture(t)
		outsideMCP := filepath.Join(f.root, "outside", "shared-mcp.json")
		initialJSON := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(outsideMCP, initialJSON, 0o644)

		mcpCatalogPath := f.layout.MCPCatalogFile()
		if err := os.Remove(mcpCatalogPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideMCP, mcpCatalogPath); err != nil {
			t.Fatal(err)
		}
		f.reload()

		claudeCfg := filepath.Join(f.home, ".claude.json")
		if err := os.Symlink(outsideMCP, claudeCfg); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("mcp-shared-external", `version: 1
id: mcp-shared-external
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)

		mgr := f.manager()
		for _, tc := range []struct {
			enabled bool
			dryRun  bool
		}{
			{enabled: false, dryRun: true},
			{enabled: false, dryRun: false},
			{enabled: true, dryRun: true},
			{enabled: true, dryRun: false},
		} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-shared-external",
				Clients:  []client.ID{client.Claude},
				Enabled:  tc.enabled,
				DryRun:   tc.dryRun,
			})
			if err == nil || (!strings.Contains(err.Error(), "resolves inside SSOT") && !strings.Contains(err.Error(), "aliases MCP catalog")) {
				t.Fatalf("enabled=%v dryRun=%v expected SSOT conflict, got %v", tc.enabled, tc.dryRun, err)
			}
			got, readErr := os.ReadFile(outsideMCP)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != initialJSON {
				t.Fatalf("enabled=%v dryRun=%v mutated external MCP catalog:\ngot:\n%s\nwant:\n%s", tc.enabled, tc.dryRun, string(got), initialJSON)
			}
		}
	})

	t.Run("hook config and mcp.json symlinked to same external file without mcp member", func(t *testing.T) {
		f := newTestFixture(t)
		outsideHookCfg := filepath.Join(f.root, "outside", "shared-hook-settings.json")
		initialJSON := "{\n  \"hooks\": {}\n}\n"
		f.writeFile(outsideHookCfg, initialJSON, 0o644)

		mcpCatalogPath := f.layout.MCPCatalogFile()
		if err := os.Remove(mcpCatalogPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideHookCfg, mcpCatalogPath); err != nil {
			t.Fatal(err)
		}

		claudeSettings := filepath.Join(f.home, ".claude", "settings.json")
		if err := os.MkdirAll(filepath.Dir(claudeSettings), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideHookCfg, claudeSettings); err != nil {
			t.Fatal(err)
		}

		// Plugin has ONLY hookBundles (no mcp member) so plugin's checkConfigTargetSSOT
		// must reject the mcp.json alias directly.
		f.writePlugin("hook-only-shared-external", `version: 1
id: hook-only-shared-external
resources:
  hookBundles:
    - guard
`)

		mgr := f.manager()
		for _, tc := range []struct {
			enabled bool
			dryRun  bool
		}{
			{enabled: false, dryRun: true},
			{enabled: false, dryRun: false},
			{enabled: true, dryRun: true},
			{enabled: true, dryRun: false},
		} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "hook-only-shared-external",
				Clients:  []client.ID{client.Claude},
				Enabled:  tc.enabled,
				DryRun:   tc.dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "resolves inside SSOT") {
				t.Fatalf("enabled=%v dryRun=%v expected SSOT conflict, got %v", tc.enabled, tc.dryRun, err)
			}
			got, readErr := os.ReadFile(outsideHookCfg)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != initialJSON {
				t.Fatalf("enabled=%v dryRun=%v mutated external file:\ngot:\n%s\nwant:\n%s", tc.enabled, tc.dryRun, string(got), initialJSON)
			}
		}
	})

	t.Run("non-batch user_resource and client config symlinked to same external file", func(t *testing.T) {
		f := newTestFixture(t)
		outsideFile := filepath.Join(f.root, "outside", "shared-claude.json")
		initialJSON := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(outsideFile, initialJSON, 0o644)

		nonBatchCmd := filepath.Join(f.layout.UserResourceRoot("commands"), "shared", "external.md")
		if err := os.MkdirAll(filepath.Dir(nonBatchCmd), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outsideFile, nonBatchCmd); err != nil {
			t.Fatal(err)
		}
		f.reload()

		claudeCfg := filepath.Join(f.home, ".claude.json")
		if err := os.Symlink(outsideFile, claudeCfg); err != nil {
			t.Fatal(err)
		}

		// Plugin references ONLY MCP, NOT commands/shared/external.md.
		f.writePlugin("mcp-without-cmd", `version: 1
id: mcp-without-cmd
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)

		mgr := f.manager()
		for _, tc := range []struct {
			enabled bool
			dryRun  bool
		}{
			{enabled: false, dryRun: true},
			{enabled: false, dryRun: false},
			{enabled: true, dryRun: true},
			{enabled: true, dryRun: false},
		} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-without-cmd",
				Clients:  []client.ID{client.Claude},
				Enabled:  tc.enabled,
				DryRun:   tc.dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "resolves inside SSOT") {
				t.Fatalf("enabled=%v dryRun=%v expected SSOT conflict, got %v", tc.enabled, tc.dryRun, err)
			}
			got, readErr := os.ReadFile(outsideFile)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != initialJSON {
				t.Fatalf("enabled=%v dryRun=%v mutated external SSOT target:\ngot:\n%s\nwant:\n%s", tc.enabled, tc.dryRun, string(got), initialJSON)
			}
		}
	})

	t.Run("hook bundle dir, fragment, and handler paths outside resourcesRoot are protected SSOT targets", func(t *testing.T) {
		f := newTestFixture(t)
		outsideBundleDir := filepath.Join(f.root, "outside", "ext-guard")
		initialJSON := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		outsideFragment := filepath.Join(outsideBundleDir, "claude.json")
		outsideHandler := filepath.Join(outsideBundleDir, "check.sh")
		f.writeFile(outsideFragment, initialJSON, 0o644)
		f.writeFile(outsideHandler, "#!/bin/sh\nexit 0\n", 0o755)

		claudeCfg := filepath.Join(f.home, ".claude.json")
		if err := os.Symlink(outsideFragment, claudeCfg); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("mcp-near-external-bundle", `version: 1
id: mcp-near-external-bundle
resources:
  mcp:
    - server: rtk-mcp
      scope: global
`)

		mgr := f.managerWith(func(cfg *Config) {
			cfg.HookBundles = append(cfg.HookBundles, hooks.Bundle{
				ID:  "ext-guard",
				Dir: outsideBundleDir,
				Handlers: []hooks.Handler{{
					ID:       "pre-bash",
					Argv:     []string{"./check.sh"},
					Fallback: hooks.FallbackRun,
				}},
				Fragments: map[client.UserHooksAdapter]string{
					client.UserHooksClaudeJSON: outsideFragment,
				},
			})
		})

		for _, tc := range []struct {
			enabled bool
			dryRun  bool
		}{
			{enabled: true, dryRun: true},
			{enabled: true, dryRun: false},
			{enabled: false, dryRun: true},
			{enabled: false, dryRun: false},
		} {
			_, err := mgr.Apply(ApplyRequest{
				PluginID: "mcp-near-external-bundle",
				Clients:  []client.ID{client.Claude},
				Enabled:  tc.enabled,
				DryRun:   tc.dryRun,
			})
			if err == nil || !strings.Contains(err.Error(), "resolves inside SSOT") {
				t.Fatalf("enabled=%v dryRun=%v expected SSOT conflict, got %v", tc.enabled, tc.dryRun, err)
			}
			got, readErr := os.ReadFile(outsideFragment)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != initialJSON {
				t.Fatalf("enabled=%v dryRun=%v mutated external hook fragment:\ngot:\n%s\nwant:\n%s", tc.enabled, tc.dryRun, string(got), initialJSON)
			}
		}
	})
}

func TestBeforeCommitConfigHopRetargetingAbortsBeforeUnlink(t *testing.T) {
	t.Run("disable aborts cleanly when BeforeCommit retargets symlink chain through skill slot", func(t *testing.T) {
		f := newTestFixture(t)
		outsideCfg := filepath.Join(f.root, "outside", "claude.json")
		outsideInitial := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(outsideCfg, outsideInitial, 0o644)

		claudeCfg := filepath.Join(f.home, ".claude.json")
		if err := os.Symlink(outsideCfg, claudeCfg); err != nil {
			t.Fatal(err)
		}

		// Pre-enable skill rtk via projection.Manager so ~/.claude/skills/rtk -> <resources>/skills/local/shared/rtk.
		projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
		rtkSkill, ok := f.skills.Skill("local-shared/rtk/rtk")
		if !ok {
			t.Fatal("missing rtk skill")
		}
		if err := projMgr.Apply([]projection.Operation{{
			Skills:  []catalog.Skill{rtkSkill},
			Client:  client.Claude,
			Enabled: true,
			Scope:   projection.ScopeGlobal,
		}}); err != nil {
			t.Fatalf("seed global skill: %v", err)
		}
		skillSlot := filepath.Join(f.home, ".claude", "skills", "rtk")
		assertExists(t, skillSlot)

		f.writePlugin("mcp-and-skill", `version: 1
id: mcp-and-skill
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)

		// Retarget ~/.claude.json via <skillSlot>/../../../../../outside/claude.json
		// (raw string concatenation so filepath.Clean does not collapse ".." before
		// os.Symlink), which resolves through the skill symlink (<resources>/skills/local/shared/rtk)
		// to the exact same canonical outsideCfg.
		retargetedTarget := skillSlot + filepath.FromSlash("/../../../../../outside/claude.json")
		if resolved, err := atomicfile.Resolve(retargetedTarget); err != nil {
			t.Fatalf("resolve sanity check %s: %v", retargetedTarget, err)
		} else if canonA, _ := atomicfile.CanonicalPath(resolved); canonA != func() string { c, _ := atomicfile.CanonicalPath(outsideCfg); return c }() {
			t.Fatalf("test setup mismatch: retargeted %s != outsideCfg %s", resolved, outsideCfg)
		}

		mgr := f.manager()
		_, err := mgr.Apply(ApplyRequest{
			PluginID: "mcp-and-skill",
			Clients:  []client.ID{client.Claude},
			Enabled:  false,
			BeforeCommit: func(ApplyResult) error {
				if err := os.Remove(claudeCfg); err != nil {
					return err
				}
				return os.Symlink(retargetedTarget, claudeCfg)
			},
		})
		if err == nil {
			t.Fatal("expected disable to fail when BeforeCommit retargeted config symlink chain through skill slot")
		}

		// Zero unlinks and zero config mutations.
		info, lstatErr := os.Lstat(skillSlot)
		if lstatErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected skill symlink %s to remain intact after abort, err=%v", skillSlot, lstatErr)
		}
		gotOutside, readErr := os.ReadFile(outsideCfg)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotOutside) != outsideInitial {
			t.Fatalf("expected %s to remain untouched after abort:\ngot:\n%s\nwant:\n%s", outsideCfg, string(gotOutside), outsideInitial)
		}
	})

	t.Run("disable aborts cleanly when BeforeCommit retargets symlink through copy-mode skill dir", func(t *testing.T) {
		f := newTestFixture(t)
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"custom": {
				ProjectSkillsDir:  ".custom/skills",
				ProjectSkillsMode: client.SkillModeCopy,
				ProjectMCPFile:    ".custom/mcp.json",
				ProjectMCPFormat:  client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.clients = registry
		f.reload()

		outsideCfg := filepath.Join(f.root, "outside", "custom-mcp.json")
		outsideInitial := "{\n  \"mcpServers\": {\n    \"proj-mcp\": {\n      \"type\": \"http\",\n      \"url\": \"https://example.invalid/mcp\"\n    }\n  }\n}\n"
		f.writeFile(outsideCfg, outsideInitial, 0o644)

		projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
		reviewSkill, ok := f.skills.Skill("local-shared/review/review")
		if !ok {
			t.Fatal("missing review skill")
		}
		if err := projMgr.Apply([]projection.Operation{{
			Skills:  []catalog.Skill{reviewSkill},
			Client:  "custom",
			Enabled: true,
			Scope:   projection.ScopeProject,
		}}); err != nil {
			t.Fatalf("seed copy skill: %v", err)
		}
		skillSlot := filepath.Join(f.project, ".custom", "skills", "review")
		assertExists(t, skillSlot)

		customCfg := filepath.Join(f.project, ".custom", "mcp.json")
		if err := os.Symlink(outsideCfg, customCfg); err != nil {
			t.Fatal(err)
		}

		f.writePlugin("custom-mcp-skill", `version: 1
id: custom-mcp-skill
resources:
  mcp:
    - server: proj-mcp
      scope: project
  skills:
    - id: local-shared/review/review
      scope: project
`)

		// In copy mode, skillSlot is a real directory: project/.custom/skills/review (depth 4 under f.root).
		retargetedTarget := skillSlot + filepath.FromSlash("/../../../../outside/custom-mcp.json")
		mgr := f.manager()
		_, err = mgr.Apply(ApplyRequest{
			PluginID: "custom-mcp-skill",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
			BeforeCommit: func(ApplyResult) error {
				if err := os.Remove(customCfg); err != nil {
					return err
				}
				return os.Symlink(retargetedTarget, customCfg)
			},
		})
		if err == nil {
			t.Fatal("expected disable to fail when BeforeCommit retargeted config symlink through copy-mode skill dir")
		}
		assertExists(t, skillSlot)
		gotOutside, readErr := os.ReadFile(outsideCfg)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotOutside) != outsideInitial {
			t.Fatalf("expected %s to remain untouched after abort:\ngot:\n%s\nwant:\n%s", outsideCfg, string(gotOutside), outsideInitial)
		}
	})

	t.Run("enable aborts cleanly when BeforeCommit retargets config symlink hops", func(t *testing.T) {
		f := newTestFixture(t)
		outsideCfg := filepath.Join(f.root, "outside", "claude.json")
		outsideInitial := "{}\n"
		f.writeFile(outsideCfg, outsideInitial, 0o644)

		claudeCfg := filepath.Join(f.home, ".claude.json")
		if err := os.Symlink(outsideCfg, claudeCfg); err != nil {
			t.Fatal(err)
		}
		hopDir := filepath.Join(f.root, "alt-hop")
		if err := os.Symlink(filepath.Join(f.root, "outside"), hopDir); err != nil {
			t.Fatal(err)
		}
		retargeted := filepath.Join(hopDir, "claude.json")

		f.writePlugin("mcp-and-skill-enable", `version: 1
id: mcp-and-skill-enable
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)

		mgr := f.manager()
		_, err := mgr.Apply(ApplyRequest{
			PluginID: "mcp-and-skill-enable",
			Clients:  []client.ID{client.Claude},
			Enabled:  true,
			BeforeCommit: func(ApplyResult) error {
				if err := os.Remove(claudeCfg); err != nil {
					return err
				}
				return os.Symlink(retargeted, claudeCfg)
			},
		})
		if err == nil {
			t.Fatal("expected enable to fail when BeforeCommit retargeted config symlink hops")
		}
		assertNotExists(t, filepath.Join(f.home, ".claude", "skills", "rtk"))
		gotOutside, readErr := os.ReadFile(outsideCfg)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotOutside) != outsideInitial {
			t.Fatalf("expected %s to remain untouched after abort:\ngot:\n%s\nwant:\n%s", outsideCfg, string(gotOutside), outsideInitial)
		}
	})

	t.Run("mid-transaction hop retarget before skills step aborts and rolls back mcp", func(t *testing.T) {
		f := newTestFixture(t)
		outsideCfg := filepath.Join(f.root, "outside", "claude.json")
		outsideInitial := "{\n  \"mcpServers\": {\n    \"rtk-mcp\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\",\n      \"args\": [\"-y\", \"@example/rtk-mcp\"]\n    }\n  }\n}\n"
		f.writeFile(outsideCfg, outsideInitial, 0o644)

		claudeCfg := filepath.Join(f.home, ".claude.json")
		if err := os.Symlink(outsideCfg, claudeCfg); err != nil {
			t.Fatal(err)
		}

		projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
		rtkSkill, ok := f.skills.Skill("local-shared/rtk/rtk")
		if !ok {
			t.Fatal("missing rtk skill")
		}
		if err := projMgr.Apply([]projection.Operation{{
			Skills:  []catalog.Skill{rtkSkill},
			Client:  client.Claude,
			Enabled: true,
			Scope:   projection.ScopeGlobal,
		}}); err != nil {
			t.Fatalf("seed global skill: %v", err)
		}
		skillSlot := filepath.Join(f.home, ".claude", "skills", "rtk")
		retargetedTarget := skillSlot + filepath.FromSlash("/../../../../../outside/claude.json")

		f.writePlugin("mcp-and-skill-midtx", `version: 1
id: mcp-and-skill-midtx
resources:
  mcp:
    - server: rtk-mcp
      scope: global
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)

		mgr := f.manager()
		mgr.beforeStepApply = func(stepName string) error {
			if stepName != "skills" {
				return nil
			}
			if err := os.Remove(claudeCfg); err != nil {
				return err
			}
			return os.Symlink(retargetedTarget, claudeCfg)
		}
		_, err := mgr.Apply(ApplyRequest{
			PluginID: "mcp-and-skill-midtx",
			Clients:  []client.ID{client.Claude},
			Enabled:  false,
		})
		if err == nil {
			t.Fatal("expected mid-transaction retargeting before skills step to fail and roll back")
		}
		info, lstatErr := os.Lstat(skillSlot)
		if lstatErr != nil || info.Mode()&os.ModeSymlink == 0 {
			t.Fatalf("expected skill symlink %s to remain intact after rollback, err=%v", skillSlot, lstatErr)
		}
		gotOutside, readErr := os.ReadFile(outsideCfg)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotOutside) != outsideInitial {
			t.Fatalf("expected %s to be rolled back:\ngot:\n%s\nwant:\n%s", outsideCfg, string(gotOutside), outsideInitial)
		}
	})
}

func TestPreExistingClientRootSymlinkAllowsHookBundleAndUserResource(t *testing.T) {
	f := newTestFixture(t)
	dotfilesClaude := filepath.Join(f.root, "dotfiles", "claude")
	if err := os.MkdirAll(dotfilesClaude, 0o755); err != nil {
		t.Fatal(err)
	}
	claudeRoot := filepath.Join(f.home, ".claude")
	if err := os.Symlink(dotfilesClaude, claudeRoot); err != nil {
		t.Fatal(err)
	}

	f.writePlugin("bundle-and-resources", `version: 1
id: bundle-and-resources
resources:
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

	mgr := f.manager()
	if _, err := mgr.Apply(ApplyRequest{
		PluginID: "bundle-and-resources",
		Clients:  []client.ID{client.Claude},
		Enabled:  true,
		DryRun:   true,
	}); err != nil {
		t.Fatalf("dry-run enable failed with symlinked ~/.claude root: %v", err)
	}

	enableRes, err := mgr.Apply(ApplyRequest{
		PluginID: "bundle-and-resources",
		Clients:  []client.ID{client.Claude},
		Enabled:  true,
	})
	if err != nil || !enableRes.Changed {
		t.Fatalf("enable failed with symlinked ~/.claude root: err=%v res=%+v", err, enableRes)
	}
	assertExists(t, filepath.Join(dotfilesClaude, "settings.json"))
	assertExists(t, filepath.Join(dotfilesClaude, "commands", "global-cmd.md"))
	assertExists(t, filepath.Join(dotfilesClaude, "agents", "reviewer.md"))
	assertExists(t, filepath.Join(dotfilesClaude, "output-styles", "concise.md"))

	disableRes, err := mgr.Apply(ApplyRequest{
		PluginID: "bundle-and-resources",
		Clients:  []client.ID{client.Claude},
		Enabled:  false,
	})
	if err != nil || !disableRes.Changed {
		t.Fatalf("disable failed with symlinked ~/.claude root: err=%v res=%+v", err, disableRes)
	}
	assertNotExists(t, filepath.Join(dotfilesClaude, "commands", "global-cmd.md"))
	assertNotExists(t, filepath.Join(dotfilesClaude, "agents", "reviewer.md"))
	assertNotExists(t, filepath.Join(dotfilesClaude, "output-styles", "concise.md"))
}

func TestReadOnlyOppositeScopeSentinelHopRetargetingAbortsBeforeUnlinkR10B1(t *testing.T) {
	f := newTestFixture(t)
	outsideClaude := filepath.Join(f.root, "outside", "claude.json")
	outsideInitial := "{\n  \"mcpServers\": {}\n}\n"
	f.writeFile(outsideClaude, outsideInitial, 0o644)

	claudeGlobalCfg := filepath.Join(f.home, ".claude.json")
	if err := os.Symlink(outsideClaude, claudeGlobalCfg); err != nil {
		t.Fatal(err)
	}

	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	rtkSkill, ok := f.skills.Skill("local-shared/rtk/rtk")
	if !ok {
		t.Fatal("missing rtk skill")
	}
	if err := projMgr.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{rtkSkill},
		Client:  client.Claude,
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("seed project skill: %v", err)
	}
	projectSkillSlot := filepath.Join(f.project, ".claude", "skills", "rtk")
	if info, err := os.Lstat(projectSkillSlot); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected seeded project skill symlink at %s, err=%v", projectSkillSlot, err)
	}

	// Project MCP treats global ~/.claude.json as a read-only sentinel, while
	// Global Skill auto-promotes and retires projectSkillSlot.
	f.writePlugin("proj-mcp-global-skill", `version: 1
id: proj-mcp-global-skill
resources:
  mcp:
    - server: rtk-mcp
      scope: project
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)

	retargeted := projectSkillSlot + filepath.FromSlash("/../../../../../outside/claude.json")
	wantResolved, err := atomicfile.Resolve(outsideClaude)
	if err != nil {
		t.Fatal(err)
	}
	gotResolved, err := atomicfile.Resolve(retargeted)
	if err != nil {
		t.Fatal(err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("retargeted path resolved to %q, want %q", gotResolved, wantResolved)
	}

	mgr := f.manager()
	_, err = mgr.Apply(ApplyRequest{
		PluginID: "proj-mcp-global-skill",
		Clients:  []client.ID{client.Claude},
		Enabled:  true,
		BeforeCommit: func(ApplyResult) error {
			if err := os.Remove(claudeGlobalCfg); err != nil {
				return err
			}
			return os.Symlink(retargeted, claudeGlobalCfg)
		},
	})
	if err == nil || !strings.Contains(err.Error(), "config symlink hops drifted after preflight") {
		t.Fatalf("expected config symlink hop drift error when BeforeCommit retargets read-only opposite-scope sentinel through auto-promoted skill slot, got %v", err)
	}

	info, lstatErr := os.Lstat(projectSkillSlot)
	if lstatErr != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("expected project skill symlink %s to remain intact after abort, err=%v", projectSkillSlot, lstatErr)
	}
	assertNotExists(t, filepath.Join(f.home, ".claude", "skills", "rtk"))
	assertNotExists(t, filepath.Join(f.project, ".mcp.json"))

	gotOutside, readErr := os.ReadFile(outsideClaude)
	if readErr != nil {
		t.Fatal(readErr)
	}
	if string(gotOutside) != outsideInitial {
		t.Fatalf("expected %s to remain untouched after abort:\ngot:\n%s\nwant:\n%s", outsideClaude, string(gotOutside), outsideInitial)
	}
}

func TestPreExistingConfigDotDotTraversingCopyModeSkillSlotFailsPreflightR10B2(t *testing.T) {
	f := newTestFixture(t)
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"custom": {
			ProjectSkillsDir:  ".custom/skills",
			ProjectSkillsMode: client.SkillModeCopy,
			ProjectMCPFile:    ".custom/mcp.json",
			ProjectMCPFormat:  client.MCPClaudeJSON,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clients = registry
	f.reload()

	// Seed a real copy-mode skill directory inside the project via projection.
	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	reviewSkill, ok := f.skills.Skill("local-shared/review/review")
	if !ok {
		t.Fatal("missing review skill")
	}
	if err := projMgr.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{reviewSkill},
		Client:  "custom",
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("seed copy skill: %v", err)
	}
	skillSlot := filepath.Join(f.project, ".custom", "skills", "review")
	skillMD := filepath.Join(skillSlot, "SKILL.md")
	info, err := os.Lstat(skillSlot)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected real copy-mode skill directory at %s, info=%v err=%v", skillSlot, info, err)
	}

	outsideCfg := filepath.Join(f.root, "outside", "custom-mcp.json")
	outsideInitial := "{\n  \"mcpServers\": {\n    \"proj-mcp\": {\n      \"type\": \"http\",\n      \"url\": \"https://example.invalid/mcp\"\n    }\n  }\n}\n"
	f.writeFile(outsideCfg, outsideInitial, 0o644)

	// Pre-existing config symlink enters copy-mode skillSlot then pops back out via "..".
	customCfg := filepath.Join(f.project, ".custom", "mcp.json")
	if err := os.Symlink(skillSlot+filepath.FromSlash("/../../../../outside/custom-mcp.json"), customCfg); err != nil {
		t.Fatal(err)
	}

	f.writePlugin("custom-mcp-skill-preexisting", `version: 1
id: custom-mcp-skill-preexisting
resources:
  mcp:
    - server: proj-mcp
      scope: project
  skills:
    - id: local-shared/review/review
      scope: project
`)

	mgr := f.manager()
	for _, dryRun := range []bool{true, false} {
		_, applyErr := mgr.Apply(ApplyRequest{
			PluginID: "custom-mcp-skill-preexisting",
			Clients:  []client.ID{"custom"},
			Enabled:  false,
			DryRun:   dryRun,
		})
		if applyErr == nil || !strings.Contains(applyErr.Error(), "cross-resource target slot conflict") {
			t.Fatalf("dryRun=%v expected preflight cross-resource target slot conflict, got %v", dryRun, applyErr)
		}
		assertExists(t, skillMD)
		gotOutside, readErr := os.ReadFile(outsideCfg)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotOutside) != outsideInitial {
			t.Fatalf("dryRun=%v mutated external config:\ngot:\n%s\nwant:\n%s", dryRun, string(gotOutside), outsideInitial)
		}
	}
}

func TestAliasedMCPConfigThroughAutoPromotedSkillSlotRejectedR11B1(t *testing.T) {
	f := newTestFixture(t)
	projMCP := filepath.Join(f.project, ".agents", "mcp_config.json")
	initialProjMCP := "{\n  \"mcpServers\": {}\n}\n"
	f.writeFile(projMCP, initialProjMCP, 0o644)

	// Agy uses copy mode for project skills, so .agents/skills/rtk is an ordinary
	// directory outside SSOT resources/ — isolating slot-overlap rejection from SSOT checks.
	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	rtkSkill, ok := f.skills.Skill("local-shared/rtk/rtk")
	if !ok {
		t.Fatal("missing rtk skill")
	}
	if err := projMgr.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{rtkSkill},
		Client:  client.Agy,
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("seed project skill: %v", err)
	}
	projectSkillSlot := filepath.Join(f.project, ".agents", "skills", "rtk")
	if info, err := os.Lstat(projectSkillSlot); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected copy-mode project skill directory at %s, info=%v err=%v", projectSkillSlot, info, err)
	}

	agyGlobalCfg := filepath.Join(f.home, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(agyGlobalCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(projectSkillSlot+filepath.FromSlash("/../../../.agents/mcp_config.json"), agyGlobalCfg); err != nil {
		t.Fatal(err)
	}
	wantResolved, err := atomicfile.Resolve(projMCP)
	if err != nil {
		t.Fatal(err)
	}
	gotResolved, err := atomicfile.Resolve(agyGlobalCfg)
	if err != nil {
		t.Fatal(err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("aliased global config resolved to %q, want %q", gotResolved, wantResolved)
	}

	f.writePlugin("aliased-proj-mcp-global-skill", `version: 1
id: aliased-proj-mcp-global-skill
resources:
  mcp:
    - server: rtk-mcp
      scope: project
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)

	mgr := f.manager()
	for _, dryRun := range []bool{true, false} {
		_, applyErr := mgr.Apply(ApplyRequest{
			PluginID: "aliased-proj-mcp-global-skill",
			Clients:  []client.ID{client.Agy},
			Enabled:  true,
			DryRun:   dryRun,
		})
		if applyErr == nil || !strings.Contains(applyErr.Error(), "is targeted by both") || strings.Contains(applyErr.Error(), "SSOT") {
			t.Fatalf("dryRun=%v expected preflight slot-overlap conflict (non-SSOT), got %v", dryRun, applyErr)
		}
		assertExists(t, filepath.Join(projectSkillSlot, "SKILL.md"))
		assertNotExists(t, filepath.Join(f.home, ".gemini", "config", "skills", "rtk"))
		gotMCP, readErr := os.ReadFile(projMCP)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotMCP) != initialProjMCP {
			t.Fatalf("dryRun=%v mutated %s:\ngot:\n%s\nwant:\n%s", dryRun, projMCP, string(gotMCP), initialProjMCP)
		}
	}
}

func TestPluginDisableRejectsAliasedMCPConfigThroughProjectSkillR12B2(t *testing.T) {
	f := newTestFixture(t)
	projMCP := filepath.Join(f.project, ".agents", "mcp_config.json")
	initialProjMCP := `{
  "mcpServers": {
    "keep-unrelated": {
      "command": "echo",
      "args": ["keep"]
    },
    "rtk-mcp": {
      "command": "npx",
      "args": ["-y", "@example/rtk-mcp"]
    }
  }
}
`
	f.writeFile(projMCP, initialProjMCP, 0o644)

	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	rtkSkill, ok := f.skills.Skill("local-shared/rtk/rtk")
	if !ok {
		t.Fatal("missing rtk skill")
	}
	if err := projMgr.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{rtkSkill},
		Client:  client.Agy,
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("seed project skill: %v", err)
	}
	projectSkillSlot := filepath.Join(f.project, ".agents", "skills", "rtk")
	if info, err := os.Lstat(projectSkillSlot); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected copy-mode project skill directory at %s, info=%v err=%v", projectSkillSlot, info, err)
	}

	agyGlobalCfg := filepath.Join(f.home, ".gemini", "config", "mcp_config.json")
	if err := os.MkdirAll(filepath.Dir(agyGlobalCfg), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(projectSkillSlot+filepath.FromSlash("/../../../.agents/mcp_config.json"), agyGlobalCfg); err != nil {
		t.Fatal(err)
	}
	wantResolved, err := atomicfile.Resolve(projMCP)
	if err != nil {
		t.Fatal(err)
	}
	gotResolved, err := atomicfile.Resolve(agyGlobalCfg)
	if err != nil {
		t.Fatal(err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("aliased global config resolved to %q, want %q", gotResolved, wantResolved)
	}

	f.writePlugin("aliased-disable-proj-mcp-skill", `version: 1
id: aliased-disable-proj-mcp-skill
resources:
  mcp:
    - server: rtk-mcp
      scope: project
  skills:
    - id: local-shared/rtk/rtk
      scope: project
`)

	mgr := f.manager()
	for _, dryRun := range []bool{true, false} {
		_, applyErr := mgr.Apply(ApplyRequest{
			PluginID: "aliased-disable-proj-mcp-skill",
			Clients:  []client.ID{client.Agy},
			Enabled:  false,
			DryRun:   dryRun,
		})
		if applyErr == nil || !strings.Contains(applyErr.Error(), "is targeted by both") || strings.Contains(applyErr.Error(), "SSOT") {
			t.Fatalf("dryRun=%v expected preflight slot-overlap conflict (non-SSOT) on disable, got %v", dryRun, applyErr)
		}
		assertExists(t, filepath.Join(projectSkillSlot, "SKILL.md"))
		gotMCP, readErr := os.ReadFile(projMCP)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotMCP) != initialProjMCP {
			t.Fatalf("dryRun=%v mutated %s:\ngot:\n%s\nwant:\n%s", dryRun, projMCP, string(gotMCP), initialProjMCP)
		}
	}
}

func TestCrossClientAliasedMCPWritablePlanOverlapR13B1(t *testing.T) {
	f := newTestFixture(t)
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"agy-peer": {
			ProjectMCPFile:   ".agy-peer-mcp.json",
			ProjectMCPFormat: client.MCPAgyJSON,
			UserMCPFile:      ".agy-peer-global.json",
			UserMCPFormat:    client.MCPAgyJSON,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.clients = registry
	f.reload()

	projMCP := filepath.Join(f.project, ".agents", "mcp_config.json")
	initialProjMCP := "{\n  \"mcpServers\": {}\n}\n"
	f.writeFile(projMCP, initialProjMCP, 0o644)

	projMgr := projection.NewWithUserHome(f.project, f.home, f.skills)
	rtkSkill, ok := f.skills.Skill("local-shared/rtk/rtk")
	if !ok {
		t.Fatal("missing rtk skill")
	}
	if err := projMgr.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{rtkSkill},
		Client:  client.Agy,
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("seed project skill: %v", err)
	}
	projectSkillSlot := filepath.Join(f.project, ".agents", "skills", "rtk")
	if info, err := os.Lstat(projectSkillSlot); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected copy-mode project skill directory at %s, info=%v err=%v", projectSkillSlot, info, err)
	}

	// Unselected dual-scope peer client routes ~/.agy-peer-global.json through
	// <proj>/.agents/skills/rtk to <proj>/.agents/mcp_config.json.
	peerGlobalCfg := filepath.Join(f.home, ".agy-peer-global.json")
	if err := os.Symlink(projectSkillSlot+filepath.FromSlash("/../../../.agents/mcp_config.json"), peerGlobalCfg); err != nil {
		t.Fatal(err)
	}
	wantResolved, err := atomicfile.Resolve(projMCP)
	if err != nil {
		t.Fatal(err)
	}
	gotResolved, err := atomicfile.Resolve(peerGlobalCfg)
	if err != nil {
		t.Fatal(err)
	}
	if gotResolved != wantResolved {
		t.Fatalf("aliased peer global config resolved to %q, want %q", gotResolved, wantResolved)
	}

	f.writePlugin("cross-client-aliased-mcp-skill", `version: 1
id: cross-client-aliased-mcp-skill
resources:
  mcp:
    - server: rtk-mcp
      scope: project
  skills:
    - id: local-shared/rtk/rtk
      scope: global
`)

	mgr := f.manager()
	for _, dryRun := range []bool{true, false} {
		_, applyErr := mgr.Apply(ApplyRequest{
			PluginID: "cross-client-aliased-mcp-skill",
			Clients:  []client.ID{client.Agy},
			Enabled:  true,
			DryRun:   dryRun,
		})
		if applyErr == nil || !strings.Contains(applyErr.Error(), "is targeted by both") || strings.Contains(applyErr.Error(), "SSOT") {
			t.Fatalf("dryRun=%v expected preflight slot-overlap conflict (non-SSOT), got %v", dryRun, applyErr)
		}
		assertExists(t, filepath.Join(projectSkillSlot, "SKILL.md"))
		assertNotExists(t, filepath.Join(f.home, ".gemini", "config", "skills", "rtk"))
		gotMCP, readErr := os.ReadFile(projMCP)
		if readErr != nil {
			t.Fatal(readErr)
		}
		if string(gotMCP) != initialProjMCP {
			t.Fatalf("dryRun=%v mutated %s:\ngot:\n%s\nwant:\n%s", dryRun, projMCP, string(gotMCP), initialProjMCP)
		}
	}
}
