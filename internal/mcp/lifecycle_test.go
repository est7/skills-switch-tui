package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

func TestRemoveWithProjectionsRestoresEnabledClientsWhenCatalogRemovalFails(t *testing.T) {
	projectRoot := t.TempDir()
	server := Server{Name: "context7", Transport: TransportStdio, Command: "npx"}
	catalog := Catalog{Servers: map[string]Server{server.Name: server}}
	manager := NewManager(projectRoot, catalog, client.DefaultRegistry())
	if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Codex, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	// A directory cannot be parsed/replaced as an MCP catalog file, forcing the
	// shared-provider deletion to fail after projection retirement.
	invalidCatalogPath := filepath.Join(t.TempDir(), "catalog-directory")
	if err := os.Mkdir(invalidCatalogPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWithProjections(manager, invalidCatalogPath, server.Name, []client.ID{client.Codex}); err == nil {
		t.Fatal("RemoveWithProjections unexpectedly succeeded")
	}
	state, err := manager.State(server.Name, client.Codex)
	if err != nil {
		t.Fatal(err)
	}
	if state != StateEnabled {
		t.Fatalf("state after rollback = %s, want enabled", state)
	}
}

func TestRemoveWithProjectionsRetiresAndRestoresBothProjectAndGlobalScopes(t *testing.T) {
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	server := Server{Name: "context7", Transport: TransportStdio, Command: "npx"}
	catalogPath := filepath.Join(t.TempDir(), "mcp.json")
	if err := AddServer(catalogPath, server); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCatalog(catalogPath)
	if err != nil {
		t.Fatal(err)
	}

	manager := NewManagerWithUserHome(projectRoot, userHome, loaded, client.DefaultRegistry())
	// Plant context7 in BOTH global claude (~/.claude.json) and project claude (.mcp.json)
	// as well as global codex (~/.codex/config.toml) to exercise duplicate + multi-scope retirement.
	if err := manager.Apply([]Operation{
		{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		{Server: server.Name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
	}); err != nil {
		t.Fatal(err)
	}
	projectClaudePath := filepath.Join(projectRoot, ".mcp.json")
	projectOrig := "{\n  \"mcpServers\": {\n    \"context7\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\"\n    }\n  }\n}\n"
	writeTestFile(t, projectClaudePath, projectOrig)

	// 1. Failing catalog removal must restore BOTH project and global projections (even duplicates!).
	invalidCatalogPath := filepath.Join(t.TempDir(), "catalog-dir")
	if err := os.Mkdir(invalidCatalogPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := RemoveWithProjections(manager, invalidCatalogPath, server.Name, []client.ID{client.Claude, client.Codex}); err == nil {
		t.Fatal("RemoveWithProjections unexpectedly succeeded with directory catalog")
	}
	if state, err := manager.StateAt(server.Name, client.Claude, ScopeProject); err != nil || state != StateDuplicate {
		t.Fatalf("claude project state after rollback = %q, %v; want duplicate", state, err)
	}
	if state, err := manager.StateAt(server.Name, client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("codex global state after rollback = %q, %v; want enabled", state, err)
	}

	// 2. Successful catalog removal retires BOTH project and global projections cleanly.
	if err := RemoveWithProjections(manager, catalogPath, server.Name, []client.ID{client.Claude, client.Codex}); err != nil {
		t.Fatalf("RemoveWithProjections: %v", err)
	}
	if state, err := manager.StateAt(server.Name, client.Claude, ScopeGlobal); err != nil || state != StateDisabled {
		t.Fatalf("claude global state after removal = %q, %v; want disabled", state, err)
	}
	if state, err := manager.StateAt(server.Name, client.Claude, ScopeProject); err != nil || state != StateDisabled {
		t.Fatalf("claude project state after removal = %q, %v; want disabled", state, err)
	}
	if state, err := manager.StateAt(server.Name, client.Codex, ScopeGlobal); err != nil || state != StateDisabled {
		t.Fatalf("codex global state after removal = %q, %v; want disabled", state, err)
	}
}
