package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/mcp"
	"github.com/est7/skills-switch-tui/internal/projection"
	"github.com/est7/skills-switch-tui/internal/systemprompt"
	"github.com/est7/skills-switch-tui/internal/userresource"
)

func switchToTab(model Model, target resourceTab) Model {
	for range len(tabDescriptors) {
		if model.tab == target {
			return model
		}
		updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeyTab})
		model = updated.(Model)
	}
	return model
}

func selectClient(model Model, target client.ID) Model {
	for range len(model.clientsForTab()) {
		if model.currentClient() == target {
			return model
		}
		updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeyRight})
		model = updated.(Model)
	}
	return model
}

func TestTUIMCPScopeToggleGlyphsDuplicateAndAllClients(t *testing.T) {
	sourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	loaded, err := catalog.Load(sourcesRoot, client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	mcpPath := filepath.Join(t.TempDir(), "mcp.json")
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"context7":{"type":"stdio","command":"npx"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	mcpCatalog, err := mcp.LoadCatalog(mcpPath)
	if err != nil {
		t.Fatal(err)
	}
	mcpManager := mcp.NewManagerWithUserHome(projectRoot, userHome, mcpCatalog, loaded.Clients)
	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		MCPCatalog: mcpCatalog,
		MCPManager: mcpManager,
		UserHome:   userHome,
	})
	model.width = 220
	model = switchToTab(model, tabMCP)

	if !model.keys.Scope.Enabled() {
		t.Fatal("s scope keybinding should be enabled on MCP tab")
	}
	if model.tabUsesUserHome() {
		t.Fatal("MCP tab should start in project scope")
	}

	// Toggle scope to global via 's': header switches to USER and detail shows global target path.
	updated, _ := model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	if model.mcpScope != mcp.ScopeGlobal || !model.tabUsesUserHome() {
		t.Fatalf("after 's': mcpScope=%q tabUsesUserHome=%v", model.mcpScope, model.tabUsesUserHome())
	}
	model = selectClient(model, client.Claude)
	rendered := ansi.Strip(model.View().Content)
	if !strings.Contains(rendered, "USER") || !strings.Contains(rendered, filepath.Join(userHome, ".claude.json")) {
		t.Fatalf("global MCP view missing USER badge or ~/.claude.json path:\n%s", rendered)
	}

	// Enable context7 globally for claude.
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("global MCP Space toggle failed: %v", model.err)
	}
	if data, err := os.ReadFile(filepath.Join(userHome, ".claude.json")); err != nil || !strings.Contains(string(data), "context7") {
		t.Fatalf("~/.claude.json missing context7: err=%v\n%s", err, data)
	}

	// Switch back to project scope: claude is StateGlobal and renders 'G'.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	if model.mcpScope != mcp.ScopeProject {
		t.Fatalf("mcpScope = %q, want project", model.mcpScope)
	}
	if state, err := model.mcpState("context7", client.Claude); err != nil || state != mcp.StateGlobal {
		t.Fatalf("project mcpState(claude) = %q, %v; want global", state, err)
	}
	if table := ansi.Strip(model.renderMCPTable()); !strings.Contains(table, "G") {
		t.Fatalf("project MCP table missing G glyph for globally-enabled server:\n%s", table)
	}

	// Pressing 'a' in project scope skips global claude and enables codex, agy, pi in project scope.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("toggleAllClientsMCP with global claude failed: %v", model.err)
	}
	if _, err := os.Stat(filepath.Join(projectRoot, ".mcp.json")); !os.IsNotExist(err) {
		t.Fatalf(".mcp.json should not be created when claude is globally enabled: %v", err)
	}
	for _, clientID := range []client.ID{client.Codex, client.Agy, client.Pi} {
		if state, _ := model.mcpState("context7", clientID); state != mcp.StateEnabled {
			t.Fatalf("client %s state = %q, want enabled", clientID, state)
		}
	}

	// Plant duplicate in .mcp.json -> renders '!', matches filterIssues, Space cleans only project copy.
	if err := os.WriteFile(filepath.Join(projectRoot, ".mcp.json"), []byte(`{"mcpServers":{"context7":{"type":"stdio","command":"npx"}}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	model.rebuildStateCache()
	if state, _ := model.mcpState("context7", client.Claude); state != mcp.StateDuplicate {
		t.Fatalf("duplicate claude state = %q, want duplicate", state)
	}
	if table := ansi.Strip(model.renderMCPTable()); !strings.Contains(table, "!") {
		t.Fatalf("duplicate MCP table missing ! glyph:\n%s", table)
	}
	model.filter = filterIssues
	if names := model.mcpNames(); !slices.Equal(names, []string{"context7"}) {
		t.Fatalf("filterIssues mcpNames = %v, want [context7]", names)
	}
	model.filter = filterAll
	model = selectClient(model, client.Claude)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("Space on duplicate MCP failed: %v", model.err)
	}
	if state, _ := model.mcpState("context7", client.Claude); state != mcp.StateGlobal {
		t.Fatalf("after cleaning duplicate, claude state = %q, want global", state)
	}
	if data, _ := os.ReadFile(filepath.Join(projectRoot, ".mcp.json")); strings.Contains(string(data), "context7") {
		t.Fatalf("project .mcp.json still has context7 after duplicate cleanup:\n%s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(userHome, ".claude.json")); !strings.Contains(string(data), "context7") {
		t.Fatalf("global ~/.claude.json lost context7 during duplicate cleanup:\n%s", data)
	}

	// Deleting context7 via 'd' + 'y' retires BOTH project (codex/agy/pi) and global (claude) projections.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'd', Text: "d"})
	model = updated.(Model)
	if model.pendingDelete == nil || model.pendingDelete.kind != deleteMCPServer {
		t.Fatalf("pendingDelete = %+v, want deleteMCPServer", model.pendingDelete)
	}
	updated, cmd := model.Update(tea.KeyPressMsg{Code: 'y', Text: "y"})
	model = updated.(Model)
	if cmd == nil {
		t.Fatal("confirming MCP delete returned nil command")
	}
	// Run the delete batch command and feed its deleteFinishedMsg back to Update.
	batchMsg := cmd()
	if batch, ok := batchMsg.(tea.BatchMsg); ok {
		for _, item := range batch {
			if item == nil {
				continue
			}
			if msg := item(); msg != nil {
				if finished, ok := msg.(deleteFinishedMsg); ok {
					updated, _ = model.Update(finished)
					model = updated.(Model)
				}
			}
		}
	}
	if model.err != nil {
		t.Fatalf("TUI MCP delete failed: %v", model.err)
	}
	if data, _ := os.ReadFile(filepath.Join(userHome, ".claude.json")); strings.Contains(string(data), "context7") {
		t.Fatalf("TUI MCP delete left global ~/.claude.json entry:\n%s", data)
	}
	if data, _ := os.ReadFile(filepath.Join(projectRoot, ".codex", "config.toml")); strings.Contains(string(data), "context7") {
		t.Fatalf("TUI MCP delete left project .codex/config.toml entry:\n%s", data)
	}
}

func TestTUICommandsAndAgentsScopeSymmetryAndSingleScopeNoOp(t *testing.T) {
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeFile := func(path, content string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	writeFile(filepath.Join(resourcesRoot, "commands", "shared", "build.md"), "# build\n")
	writeFile(filepath.Join(resourcesRoot, "agents", "shared", "reviewer.md"), "# reviewer\n")
	writeFile(filepath.Join(resourcesRoot, "output-styles", "claude-only", "concise.md"), "# concise\n")
	writeFile(filepath.Join(resourcesRoot, "system-prompts", "pi-prompt", "AGENTS.md"), "# pi\n")
	if err := os.MkdirAll(filepath.Join(resourcesRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}

	registry := client.DefaultRegistry()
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
			Manager: userresource.NewManagerWithBases(projectRoot, userHome, registry),
		}
	}
	prompts, err := systemprompt.Discover(filepath.Join(resourcesRoot, "system-prompts"), registry)
	if err != nil {
		t.Fatal(err)
	}

	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		UserResources: userResources,
		Prompts:       prompts,
		PromptManager: systemprompt.NewManager(userHome, registry),
		UserHome:      userHome,
	})

	// Commands tab: defaults to project, toggles to global with 's', projects independently for pi.
	model = switchToTab(model, tabCommands)
	if !model.keys.Scope.Enabled() || model.tabUsesUserHome() {
		t.Fatalf("commands initial scope wrong: enabled=%v userHome=%v", model.keys.Scope.Enabled(), model.tabUsesUserHome())
	}
	model = selectClient(model, client.Pi)
	updated, _ := model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	if !model.tabUsesUserHome() || model.userResourceScope(userresource.KindCommand) != userresource.ScopeGlobal {
		t.Fatalf("commands after 's' not global: scope=%q", model.userResourceScope(userresource.KindCommand))
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("commands global Space failed: %v", model.err)
	}
	if _, err := os.Readlink(filepath.Join(userHome, ".pi", "agent", "prompts", "build.md")); err != nil {
		t.Fatalf("missing ~/.pi/agent/prompts/build.md: %v", err)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("commands project Space failed: %v", model.err)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".pi", "prompts", "build.md")); err != nil {
		t.Fatalf("missing .pi/prompts/build.md: %v", err)
	}

	// Agents tab: defaults to global (codex, claude, agy), toggles to project (codex, claude only).
	model = switchToTab(model, tabAgents)
	if !model.keys.Scope.Enabled() || !model.tabUsesUserHome() {
		t.Fatalf("agents initial scope wrong: enabled=%v userHome=%v", model.keys.Scope.Enabled(), model.tabUsesUserHome())
	}
	if !slices.Equal(model.clientsForTab(), []client.ID{client.Codex, client.Claude, client.Agy}) {
		t.Fatalf("agents global clients = %v, want [codex claude agy]", model.clientsForTab())
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	if model.tabUsesUserHome() || !slices.Equal(model.clientsForTab(), []client.ID{client.Codex, client.Claude}) {
		t.Fatalf("agents project clients = %v, userHome=%v", model.clientsForTab(), model.tabUsesUserHome())
	}
	model = selectClient(model, client.Claude)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("agents project Space failed: %v", model.err)
	}
	if _, err := os.Readlink(filepath.Join(projectRoot, ".claude", "agents", "reviewer.md")); err != nil {
		t.Fatalf("missing .claude/agents/reviewer.md: %v", err)
	}

	// Output Styles & System Prompts: 's' is disabled and a no-op.
	for _, tab := range []resourceTab{tabOutputStyles, tabSystemPrompts} {
		model = switchToTab(model, tab)
		if model.keys.Scope.Enabled() {
			t.Fatalf("tab %d unexpectedly enabled 's' scope key", tab)
		}
		beforeStatus := model.status
		beforeUserHome := model.tabUsesUserHome()
		updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
		model = updated.(Model)
		if model.status != beforeStatus || model.tabUsesUserHome() != beforeUserHome {
			t.Fatalf("tab %d mutated on 's': status=%q userHome=%v", tab, model.status, model.tabUsesUserHome())
		}
	}
}

func TestTUIPiColumnsRenderAndToggleAcrossTabs(t *testing.T) {
	resourcesRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeSkill(t, filepath.Join(resourcesRoot, "skills", "local", "shared", "core", "alpha"), "alpha")
	mcpPath := filepath.Join(resourcesRoot, "mcp", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(mcpPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mcpPath, []byte(`{"mcpServers":{"docs":{"url":"https://mcp.example.com/mcp"}}}`), 0o644); err != nil {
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
	model := NewModel(loaded, projectRoot, projection.NewWithUserHome(projectRoot, userHome, loaded), nil, i18n.New(i18n.English), Resources{
		MCPCatalog: mcpCatalog,
		MCPManager: mcp.NewManagerWithUserHome(projectRoot, userHome, mcpCatalog, registry),
		UserHome:   userHome,
	})

	// Skills tab shows pi column and toggles .pi/skills/alpha and ~/.pi/agent/skills/alpha.
	if !slices.Contains(model.clientsForTab(), client.Pi) {
		t.Fatalf("skills project clients missing pi: %v", model.clientsForTab())
	}
	if rendered := ansi.Strip(model.View().Content); !strings.Contains(rendered, "PI") {
		t.Fatalf("skills view missing PI column header:\n%s", rendered)
	}
	model = selectClient(model, client.Pi)
	updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if _, err := os.Readlink(filepath.Join(projectRoot, ".pi", "skills", "alpha")); err != nil {
		t.Fatalf("pi project skill symlink missing: %v", err)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if _, err := os.Readlink(filepath.Join(userHome, ".pi", "agent", "skills", "alpha")); err != nil {
		t.Fatalf("pi global skill symlink missing: %v", err)
	}

	// MCP tab shows pi column and toggles .pi/mcp.json and ~/.pi/agent/mcp.json.
	model = switchToTab(model, tabMCP)
	if !slices.Contains(model.clientsForTab(), client.Pi) {
		t.Fatalf("mcp project clients missing pi: %v", model.clientsForTab())
	}
	model = selectClient(model, client.Pi)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if data, err := os.ReadFile(filepath.Join(projectRoot, ".pi", "mcp.json")); err != nil || !strings.Contains(string(data), "docs") {
		t.Fatalf(".pi/mcp.json missing docs: err=%v\n%s", err, data)
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 's', Text: "s"})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace})
	model = updated.(Model)
	if data, err := os.ReadFile(filepath.Join(userHome, ".pi", "agent", "mcp.json")); err != nil || !strings.Contains(string(data), "docs") {
		t.Fatalf("~/.pi/agent/mcp.json missing docs: err=%v\n%s", err, data)
	}

	// System Prompts tab includes pi; Agents & Output Styles do not.
	model = switchToTab(model, tabSystemPrompts)
	if !slices.Contains(model.clientsForTab(), client.Pi) {
		t.Fatalf("system prompts clients missing pi: %v", model.clientsForTab())
	}
	model = switchToTab(model, tabAgents)
	if slices.Contains(model.clientsForTab(), client.Pi) {
		t.Fatalf("agents unexpectedly includes pi: %v", model.clientsForTab())
	}
	model = switchToTab(model, tabOutputStyles)
	if slices.Contains(model.clientsForTab(), client.Pi) {
		t.Fatalf("output styles unexpectedly includes pi: %v", model.clientsForTab())
	}
}
