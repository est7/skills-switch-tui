package tui

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/plugin"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

func writePluginFixtureFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTUIPluginsTabShiftTabRenderDetailCrossTabSyncAndNotices(t *testing.T) {
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	writeSkill(t, filepath.Join(resourcesRoot, "skills", "local", "shared", "core", "alpha"), "alpha")
	mcpPath := filepath.Join(resourcesRoot, "mcp", "mcp.json")
	writePluginFixtureFile(t, mcpPath, `{"mcpServers":{"docs":{"type":"http","url":"https://mcp.example.com/mcp"}}}`)
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "commands", "shared", "build.md"), "# build\n")
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "output-styles", "claude-only", "concise.md"), "# concise\n")

	bundleDir := filepath.Join(resourcesRoot, "hooks", ".bundles", "guard")
	writePluginFixtureFile(t, filepath.Join(bundleDir, "check.sh"), "#!/bin/sh\nexit 0\n")
	if err := os.Chmod(filepath.Join(bundleDir, "check.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePluginFixtureFile(t, filepath.Join(bundleDir, "bundle.yaml"), `id: guard
description: Guard hook bundle
handlers:
  - id: pre-bash
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
  codex-json: codex.json
`)
	frag := `{"hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"./check.sh"}]}]}}`
	writePluginFixtureFile(t, filepath.Join(bundleDir, "claude.json"), frag)
	writePluginFixtureFile(t, filepath.Join(bundleDir, "codex.json"), frag)

	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "plugins", "dev-kit.yaml"), `version: 1
id: dev-kit
description: Developer bundle
resources:
  skills:
    - id: local-shared/core/alpha
      scope: global
  mcp:
    - server: docs
      scope: global
  hookBundles:
    - guard
  commands:
    - id: shared/build.md
      scope: project
  outputStyles:
    - claude-only/concise.md
`)
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "plugins", "shared-kit.yaml"), `version: 1
id: shared-kit
description: Shares alpha skill
resources:
  skills:
    - id: local-shared/core/alpha
      scope: global
`)

	fakeRunner := filepath.Join(t.TempDir(), "skills-switch")
	if err := os.WriteFile(fakeRunner, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	registry := client.DefaultRegistry()
	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), registry)
	if err != nil {
		t.Fatal(err)
	}
	mcpCatalog, err := mcp.LoadCatalog(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	userResources := make(map[userresource.Kind]UserResourceSet)
	for _, descriptor := range userresource.Descriptors() {
		cat, err := userresource.Discover(filepath.Join(resourcesRoot, descriptor.Directory), descriptor.Kind, registry)
		if err != nil {
			t.Fatal(err)
		}
		userResources[descriptor.Kind] = UserResourceSet{
			Catalog: cat,
			Manager: userresource.NewManager(projectRoot, userHome, registry),
		}
	}
	bundles, err := hooks.LoadBundles(resourcesRoot)
	if err != nil {
		t.Fatal(err)
	}

	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		MCPCatalog:    mcpCatalog,
		MCPManager:    mcp.NewManagerWithUserHome(projectRoot, userHome, mcpCatalog, registry),
		UserResources: userResources,
		HookBundles: HookBundleSet{
			ResourcesRoot: resourcesRoot,
			Bundles:       bundles,
			RunnerProgram: fakeRunner,
		},
		Plugins: PluginSet{
			ResourcesRoot: resourcesRoot,
			PluginsRoot:   filepath.Join(resourcesRoot, "plugins"),
			RunnerProgram: fakeRunner,
		},
		UserHome: userHome,
	})
	model.width = 160

	// Shift+Tab from tabSkills lands on tabPlugins in 1 keypress.
	updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	model = updated.(Model)
	if model.tab != tabPlugins {
		t.Fatalf("Shift+Tab from tabSkills landed on tab %d, want tabPlugins (%d)", model.tab, tabPlugins)
	}
	if model.keys.Scope.Enabled() {
		t.Fatal("s scope key should be disabled on Plugins tab")
	}
	if !slices.Equal(model.clientsForTab(), registry.IDs()) {
		t.Fatalf("Plugins tab clients = %v, want %v", model.clientsForTab(), registry.IDs())
	}

	// Render check: table + detail pane show plugin id, description, members with scopes, client counts, and manifest path.
	model = selectClient(model, client.Claude)
	rendered := ansi.Strip(model.View().Content)
	for _, fragment := range []string{"PLUGIN", "dev-kit", "Developer bundle", "skill:local-shared/core/alpha(global)", "claude 0/5", filepath.Join(resourcesRoot, "plugins", "dev-kit.yaml")} {
		if !strings.Contains(rendered, fragment) {
			t.Fatalf("Plugins view missing %q:\n%s", fragment, rendered)
		}
	}

	// Space toggles dev-kit atomically for claude and updates ALL cross-tab caches.
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("plugin Space enable failed: %v", model.err)
	}
	if summary, err := model.pluginSummary("dev-kit", client.Claude); err != nil || summary.State != plugin.StateEnabled {
		t.Fatalf("dev-kit claude summary = %+v, %v; want enabled", summary, err)
	}

	// Verify cross-tab cache sync WITHOUT calling reloadCatalog.
	model = switchToTab(model, tabSkills)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"}) // global skill scope
	model = updated.(Model)
	skill := loaded.Sources[0].Skills[0]
	if state, err := model.skillState(skill, client.Claude); err != nil || state != projection.StateEnabled {
		t.Fatalf("cross-tab skill cache not updated after plugin enable: %q, %v", state, err)
	}
	model = switchToTab(model, tabMCP)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"}) // global mcp scope
	model = updated.(Model)
	if state, err := model.mcpState("docs", client.Claude); err != nil || state != mcp.StateEnabled {
		t.Fatalf("cross-tab mcp cache not updated after plugin enable: %q, %v", state, err)
	}

	// Reverse cross-tab sync: disable the skill individually on tabSkills -> tabPlugins immediately shows partial (4/5)!
	model = switchToTab(model, tabSkills)
	model = selectClient(model, client.Claude)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("skill disable failed: %v", model.err)
	}
	model = switchToTab(model, tabPlugins)
	summary, err := model.pluginSummary("dev-kit", client.Claude)
	if err != nil || summary.State != plugin.StatePartial || summary.Enabled != 4 || summary.Applicable != 5 {
		t.Fatalf("reverse cross-tab plugin summary = %+v, %v; want partial 4/5", summary, err)
	}
	if table := ansi.Strip(model.renderPluginTable()); !strings.Contains(table, "4/5") {
		t.Fatalf("partial plugin table missing 4/5 cell:\n%s", table)
	}
	model.filter = filterIssues
	if items := model.filteredPlugins(); len(items) != 1 || items[0].ID != "dev-kit" {
		t.Fatalf("filterIssues on partial plugin = %+v, want [dev-kit]", items)
	}
	model.filter = filterAll

	// Search by member ID filters plugins.
	model.search.SetValue("concise.md")
	if items := model.filteredPlugins(); len(items) != 1 || items[0].ID != "dev-kit" {
		t.Fatalf("member search filteredPlugins = %+v, want [dev-kit]", items)
	}
	model.search.SetValue("")

	// 'a' enables all compatible clients atomically.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("plugin 'a' enable all failed: %v", model.err)
	}
	for _, cid := range registry.IDs() {
		if s, err := model.pluginSummary("dev-kit", cid); err != nil || s.State != plugin.StateEnabled {
			t.Fatalf("after 'a', %s summary = %+v, %v; want enabled", cid, s, err)
		}
	}

	// Append a trailing Codex hook group so disabling dev-kit emits a Codex IndexShift AND sharedWith warning.
	codexHooksPath := filepath.Join(userHome, ".codex", "hooks.json")
	codexBytes, err := os.ReadFile(codexHooksPath)
	if err != nil {
		t.Fatal(err)
	}
	patchedCodex := strings.Replace(string(codexBytes), "]\n  }\n}", `,{"hooks":[{"type":"command","command":"/bin/true"}]}]`+"\n  }\n}", 1)
	if patchedCodex == string(codexBytes) {
		t.Fatalf("unexpected codex hooks.json layout:\n%s", codexBytes)
	}
	if err := os.WriteFile(codexHooksPath, []byte(patchedCodex), 0o600); err != nil {
		t.Fatal(err)
	}

	// 'a' disables dev-kit across all clients and populates m.notices with shift + sharedWith warning.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("plugin 'a' disable all failed: %v", model.err)
	}
	joinedNotices := strings.Join(model.notices, "\n")
	if !strings.Contains(joinedNotices, "1 -> 0") || !strings.Contains(joinedNotices, "shared-kit") {
		t.Fatalf("expected Codex shift and shared-kit warning in notices, got:\n%s", joinedNotices)
	}

	// Pressing 'e' opens the notice panel displaying both notices.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'e', Text: "e"})
	model = updated.(Model)
	panel := ansi.Strip(model.View().Content)
	if !model.showErrorPanel || !strings.Contains(panel, "1 -> 0") || !strings.Contains(panel, "shared-kit") {
		t.Fatalf("notice panel missing shift or shared-kit warning:\n%s", panel)
	}
}

func TestTUIUserResourceToggleRefreshesSharedTargetDirPeers(t *testing.T) {
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	if err := os.MkdirAll(filepath.Join(resourcesRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "commands", "shared", "build.md"), "# build\n")
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "agents", "shared", "reviewer.md"), "# reviewer\n")
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "plugins", "shared-kit.yaml"), `version: 1
id: shared-kit
description: Shared directory test plugin
resources:
  commands:
    - id: shared/build.md
      scope: project
  agents:
    - id: shared/reviewer.md
      scope: global
`)

	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"alpha": {
			ProjectSkillsDir:   ".alpha/skills",
			ProjectCommandsDir: ".shared/commands",
			UserAgentsDir:      ".shared/agents",
		},
		"beta": {
			ProjectSkillsDir:   ".beta/skills",
			ProjectCommandsDir: ".shared/commands",
			UserAgentsDir:      ".shared/agents",
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), registry)
	if err != nil {
		t.Fatal(err)
	}
	userResources := make(map[userresource.Kind]UserResourceSet)
	for _, descriptor := range userresource.Descriptors() {
		cat, err := userresource.Discover(filepath.Join(resourcesRoot, descriptor.Directory), descriptor.Kind, registry)
		if err != nil {
			t.Fatal(err)
		}
		userResources[descriptor.Kind] = UserResourceSet{
			Catalog: cat,
			Manager: userresource.NewManager(projectRoot, userHome, registry),
		}
	}

	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		UserResources: userResources,
		Plugins: PluginSet{
			ResourcesRoot: resourcesRoot,
			PluginsRoot:   filepath.Join(resourcesRoot, "plugins"),
		},
		UserHome: userHome,
	})

	cmdRes, ok := userResources[userresource.KindCommand].Catalog.Resource("shared/build.md")
	if !ok {
		t.Fatal("missing shared/build.md command resource")
	}
	agentRes, ok := userResources[userresource.KindAgent].Catalog.Resource("shared/reviewer.md")
	if !ok {
		t.Fatal("missing shared/reviewer.md agent resource")
	}

	// Switch to Commands tab, toggle single client "alpha"; peer "beta" shares
	// .shared/commands and must refresh in lockstep with Plugins tab.
	model = switchToTab(model, tabCommands)
	model = selectClient(model, "alpha")
	if model.currentClient() != "alpha" {
		t.Fatalf("currentClient = %q, want alpha", model.currentClient())
	}
	model.cursor = 0
	model.toggleUserResourceSelection()
	if model.err != nil {
		t.Fatalf("toggle command on alpha failed: %v", model.err)
	}
	for _, cid := range []client.ID{"alpha", "beta"} {
		st, err := model.userResourceState(cmdRes, cid)
		if err != nil || st != userresource.StateEnabled {
			t.Fatalf("command state for %s = %q (err=%v), want enabled", cid, st, err)
		}
		sum, err := model.pluginSummary("shared-kit", cid)
		if err != nil || sum.State != plugin.StatePartial {
			t.Fatalf("plugin summary for %s = %+v (err=%v), want partial", cid, sum, err)
		}
	}

	// Switch to Agents tab (default global scope), toggle single client "alpha";
	// peer "beta" shares ~/.shared/agents and must also become enabled.
	model = switchToTab(model, tabAgents)
	model = selectClient(model, "alpha")
	if model.currentClient() != "alpha" {
		t.Fatalf("currentClient on Agents = %q, want alpha", model.currentClient())
	}
	model.cursor = 0
	model.toggleUserResourceSelection()
	if model.err != nil {
		t.Fatalf("toggle agent on alpha failed: %v", model.err)
	}
	for _, cid := range []client.ID{"alpha", "beta"} {
		st, err := model.userResourceState(agentRes, cid)
		if err != nil || st != userresource.StateEnabled {
			t.Fatalf("agent state for %s = %q (err=%v), want enabled", cid, st, err)
		}
		sum, err := model.pluginSummary("shared-kit", cid)
		if err != nil || sum.State != plugin.StateEnabled {
			t.Fatalf("plugin summary for %s = %+v (err=%v), want enabled", cid, sum, err)
		}
	}

	// Disabling command on "alpha" must refresh "beta" back to disabled as well.
	model = switchToTab(model, tabCommands)
	model = selectClient(model, "alpha")
	model.cursor = 0
	model.toggleUserResourceSelection()
	if model.err != nil {
		t.Fatalf("disable command on alpha failed: %v", model.err)
	}
	for _, cid := range []client.ID{"alpha", "beta"} {
		st, err := model.userResourceState(cmdRes, cid)
		if err != nil || st != userresource.StateDisabled {
			t.Fatalf("command state after disable for %s = %q (err=%v), want disabled", cid, st, err)
		}
	}
}

func TestTUISingleResourceCacheRefreshesAliasedSkillsMCPAndSameSlotUserResources(t *testing.T) {
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	writeSkill(t, filepath.Join(resourcesRoot, "skills", "local", "shared", "core", "alpha"), "alpha")
	mcpPath := filepath.Join(resourcesRoot, "mcp", "mcp.json")
	writePluginFixtureFile(t, mcpPath, `{"mcpServers":{"docs":{"type":"http","url":"https://mcp.example.com/mcp"}}}`)
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "commands", "shared", "build.md"), "# shared build\n")
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "commands", "alpha-only", "build.md"), "# alpha-only build\n")

	// Symlink beta's project skills and global MCP directory onto alpha's so
	// raw paths differ while canonical targets match.
	alphaSkillsDir := filepath.Join(projectRoot, ".alpha", "skills")
	betaDir := filepath.Join(projectRoot, ".beta")
	if err := os.MkdirAll(alphaSkillsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(betaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(alphaSkillsDir, filepath.Join(betaDir, "skills")); err != nil {
		t.Fatal(err)
	}
	sharedMCPDir := filepath.Join(userHome, ".shared-mcp")
	if err := os.MkdirAll(sharedMCPDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(sharedMCPDir, "mcp.json"), filepath.Join(userHome, ".alpha-mcp.json")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(sharedMCPDir, "mcp.json"), filepath.Join(userHome, ".beta-mcp.json")); err != nil {
		t.Fatal(err)
	}

	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"alpha": {
			ProjectSkillsDir:   ".alpha/skills",
			UserMCPFile:        ".alpha-mcp.json",
			UserMCPFormat:      client.MCPPiJSON,
			ProjectCommandsDir: ".alpha/commands",
		},
		"beta": {
			ProjectSkillsDir:   ".beta/skills",
			UserMCPFile:        ".beta-mcp.json",
			UserMCPFormat:      client.MCPPiJSON,
			ProjectCommandsDir: ".beta/commands",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), registry)
	if err != nil {
		t.Fatal(err)
	}
	mcpCatalog, err := mcp.LoadCatalog(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	userResources := make(map[userresource.Kind]UserResourceSet)
	for _, descriptor := range userresource.Descriptors() {
		cat, err := userresource.Discover(filepath.Join(resourcesRoot, descriptor.Directory), descriptor.Kind, registry)
		if err != nil {
			t.Fatal(err)
		}
		userResources[descriptor.Kind] = UserResourceSet{
			Catalog: cat,
			Manager: userresource.NewManager(projectRoot, userHome, registry),
		}
	}

	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		MCPCatalog:    mcpCatalog,
		MCPManager:    mcp.NewManagerWithUserHome(projectRoot, userHome, mcpCatalog, registry),
		UserResources: userResources,
		UserHome:      userHome,
	})

	skill, _ := loaded.Skill("local-shared/core/alpha")
	sharedCmd, _ := userResources[userresource.KindCommand].Catalog.Resource("shared/build.md")
	alphaCmd, _ := userResources[userresource.KindCommand].Catalog.Resource("alpha-only/build.md")

	// 1. Symlinked Skill peer refresh.
	model = switchToTab(model, tabSkills)
	model = selectClient(model, "alpha")
	model.cursor = 0 // source row ("local-shared/core")
	model.toggleSelection()
	if model.err != nil {
		t.Fatalf("toggle skill on alpha: %v", model.err)
	}
	if st, err := model.skillState(skill, "beta"); err != nil || st != projection.StateEnabled {
		t.Fatalf("symlinked skill peer beta = %q (err=%v), want enabled", st, err)
	}
	model.toggleSelection()
	if st, err := model.skillState(skill, "beta"); err != nil || st != projection.StateDisabled {
		t.Fatalf("symlinked skill peer beta after disable = %q (err=%v), want disabled", st, err)
	}

	// 2. Symlink-aliased MCP peer refresh.
	model = switchToTab(model, tabMCP)
	model.mcpScope = mcp.ScopeGlobal
	model = selectClient(model, "alpha")
	model.cursor = 0
	model.toggleMCPSelection()
	if model.err != nil {
		t.Fatalf("toggle mcp on alpha: %v", model.err)
	}
	if st, err := model.mcpState("docs", "beta"); err != nil || st != mcp.StateEnabled {
		t.Fatalf("aliased MCP peer beta = %q (err=%v), want enabled", st, err)
	}
	model.toggleMCPSelection()
	if st, err := model.mcpState("docs", "beta"); err != nil || st != mcp.StateDisabled {
		t.Fatalf("aliased MCP peer beta after disable = %q (err=%v), want disabled", st, err)
	}

	// 3. Same-slot userresource conflict peer (alpha-only/build.md vs shared/build.md).
	model = switchToTab(model, tabCommands)
	model = selectClient(model, "alpha")
	resources := model.userResources()
	var sharedIndex int
	for idx, res := range resources {
		if res.ID == sharedCmd.ID {
			sharedIndex = idx
			break
		}
	}
	model.cursor = sharedIndex
	model.toggleUserResourceSelection()
	if model.err != nil {
		t.Fatalf("toggle shared command on alpha: %v", model.err)
	}
	if st, err := model.userResourceState(alphaCmd, "alpha"); err != nil || st != userresource.StateConflict {
		t.Fatalf("same-slot command alpha-only/build.md on alpha = %q (err=%v), want conflict", st, err)
	}
	model.toggleUserResourceSelection()
	if st, err := model.userResourceState(alphaCmd, "alpha"); err != nil || st != userresource.StateDisabled {
		t.Fatalf("same-slot command alpha-only/build.md on alpha after disable = %q (err=%v), want disabled", st, err)
	}
}

func TestDeleteLocalSkillFailureRollsBackRetiredProjections(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("chmod read-only directory does not fail removal for root")
	}
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	groupDir := filepath.Join(resourcesRoot, "skills", "local", "shared", "demo")
	skillDir := filepath.Join(groupDir, "alpha")
	writeSkill(t, skillDir, "alpha")

	registry := client.DefaultRegistry()
	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), registry)
	if err != nil {
		t.Fatal(err)
	}
	skill, ok := loaded.Skill("local-shared/demo/alpha")
	if !ok {
		t.Fatal("missing local-shared/demo/alpha")
	}
	proj := projection.NewWithUserHome(projectRoot, userHome, loaded)
	if err := proj.Apply([]projection.Operation{{
		Skills:  []catalog.Skill{skill},
		Client:  client.Claude,
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("enable alpha: %v", err)
	}
	link, err := proj.TargetPathAt(skill, client.Claude, projection.ScopeProject)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Readlink(link); err != nil {
		t.Fatalf("expected projection symlink %s before delete: %v", link, err)
	}

	model := NewModel(loaded, projectRoot, proj, nil, i18n.New(i18n.English), Resources{UserHome: userHome})
	model = switchToTab(model, tabSkills)
	model = selectClient(model, client.Claude)
	model = selectFirstSkill(model)

	// Make skillDir and its parent read-only so RemoveLocalResource fails inside RetireAndRemove.
	if err := os.Chmod(skillDir, 0o555); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(groupDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chmod(groupDir, 0o755)
		_ = os.Chmod(skillDir, 0o755)
	})

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	model = updated.(Model)
	if model.pendingDelete == nil || model.pendingDelete.kind != deleteLocalSkill {
		t.Fatalf("pendingDelete = %+v, want deleteLocalSkill", model.pendingDelete)
	}
	updated, command := model.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	model = updated.(Model)
	if command == nil {
		t.Fatal("expected delete command on confirmation")
	}
	updated, _ = model.Update(runOperationCommand(t, command))
	model = updated.(Model)
	if model.err == nil {
		t.Fatal("expected TUI delete to fail when SSOT directories are read-only")
	}

	target, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("retired projection was not rolled back after failed SSOT delete: %v", err)
	}
	if target != skillDir {
		t.Fatalf("rolled-back projection target = %q, want %q", target, skillDir)
	}
	if st, err := model.skillState(skill, client.Claude); err != nil || st != projection.StateEnabled {
		t.Fatalf("cached skill state after rollback = %q (err=%v), want enabled", st, err)
	}
}

func TestDeleteLocalGroupSurfacesCleanupWarningsInTUI(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0o555 enforcement requires non-root POSIX")
	}
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	scopeRoot := filepath.Join(resourcesRoot, "skills", "local", "shared")
	groupDir := filepath.Join(scopeRoot, "demo")
	alphaDir := filepath.Join(groupDir, "alpha")
	betaDir := filepath.Join(groupDir, "beta")
	writeSkill(t, alphaDir, "alpha")
	writeSkill(t, betaDir, "beta")
	t.Cleanup(func() {
		_ = filepath.WalkDir(scopeRoot, func(path string, entry os.DirEntry, err error) error {
			if err == nil && entry.IsDir() {
				_ = os.Chmod(path, 0o755)
			}
			return nil
		})
	})

	registry := client.DefaultRegistry()
	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), registry)
	if err != nil {
		t.Fatal(err)
	}
	proj := projection.NewWithUserHome(projectRoot, userHome, loaded)
	if err := proj.Apply([]projection.Operation{{
		Skills:  loaded.Sources[0].Skills,
		Client:  client.Claude,
		Enabled: true,
		Scope:   projection.ScopeProject,
	}}); err != nil {
		t.Fatalf("enable group: %v", err)
	}

	model := NewModel(loaded, projectRoot, proj, nil, i18n.New(i18n.English), Resources{UserHome: userHome})
	model = switchToTab(model, tabSkills)
	model = selectClient(model, client.Claude)
	model.cursor = 0 // sourceRow (local-shared/demo)

	if err := os.Chmod(alphaDir, 0o555); err != nil {
		t.Fatal(err)
	}

	updated, _ := model.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	model = updated.(Model)
	if model.pendingDelete == nil || model.pendingDelete.kind != deleteLocalSource {
		t.Fatalf("pendingDelete = %+v, want deleteLocalSource", model.pendingDelete)
	}
	updated, command := model.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	model = updated.(Model)
	if command == nil {
		t.Fatal("expected delete command on confirmation")
	}
	updated, _ = model.Update(runOperationCommand(t, command))
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("expected group delete with cleanup warning to succeed without model.err, got %v", model.err)
	}
	if !strings.Contains(model.status, "cleanup warning") {
		t.Fatalf("status = %q, want cleanup warning indicator", model.status)
	}
	if len(model.notices) != 1 || !strings.Contains(model.notices[0], ".skills-switch-rm-") {
		t.Fatalf("notices = %v, want warning naming staging dir", model.notices)
	}
}

func TestSharedUserResourceSlotRefreshesAcrossKinds(t *testing.T) {
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()

	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "commands", "shared", "check.md"), "# command check\n")
	writePluginFixtureFile(t, filepath.Join(resourcesRoot, "agents", "shared", "check.md"), "# agent check\n")

	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"custom": {
			ProjectCommandsDir: ".custom/items",
			ProjectAgentsDir:   ".custom/items",
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(resourcesRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), registry)
	if err != nil {
		t.Fatal(err)
	}
	userResources := make(map[userresource.Kind]UserResourceSet)
	for _, descriptor := range userresource.Descriptors() {
		cat, err := userresource.Discover(filepath.Join(resourcesRoot, descriptor.Directory), descriptor.Kind, registry)
		if err != nil {
			t.Fatal(err)
		}
		userResources[descriptor.Kind] = UserResourceSet{
			Catalog: cat,
			Manager: userresource.NewManager(projectRoot, userHome, registry),
		}
	}

	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		UserResources: userResources,
		UserHome:      userHome,
	})

	cmdRes, ok := userResources[userresource.KindCommand].Catalog.Resource("shared/check.md")
	if !ok {
		t.Fatal("missing shared/check.md command")
	}
	agentRes, ok := userResources[userresource.KindAgent].Catalog.Resource("shared/check.md")
	if !ok {
		t.Fatal("missing shared/check.md agent")
	}

	model.userResourceScopes[userresource.KindCommand] = userresource.ScopeProject
	model.userResourceScopes[userresource.KindAgent] = userresource.ScopeProject
	model = switchToTab(model, tabCommands)
	model = selectClient(model, "custom")
	model.cursor = 0
	model.toggleUserResourceSelection()
	if model.err != nil {
		t.Fatalf("enable command shared/check.md: %v", model.err)
	}
	if st, err := model.userResourceState(cmdRes, "custom"); err != nil || st != userresource.StateEnabled {
		t.Fatalf("command state after enable = %q (err=%v), want enabled", st, err)
	}
	if st, err := model.userResourceState(agentRes, "custom"); err != nil || st != userresource.StateConflict {
		t.Fatalf("cross-kind agent state after command enable = %q (err=%v), want conflict", st, err)
	}

	model.toggleUserResourceSelection()
	if model.err != nil {
		t.Fatalf("disable command shared/check.md: %v", model.err)
	}
	if st, err := model.userResourceState(agentRes, "custom"); err != nil || st != userresource.StateDisabled {
		t.Fatalf("cross-kind agent state after command disable = %q (err=%v), want disabled", st, err)
	}
}
