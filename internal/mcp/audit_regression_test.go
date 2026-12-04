package mcp

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"

	burnttoml "github.com/BurntSushi/toml"
	"github.com/est7/skills-switch-tui/internal/atomicfile"
	"github.com/est7/skills-switch-tui/internal/client"
)

// B1: parent-symlink alias (<project>/.codex -> ~/.codex) must deduplicate to
// one filePlan, skip auto-promotion, and avoid deleting the server from the
// shared config file.
func TestGlobalAutoPromotionSkipsParentSymlinkAlias(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()

	globalCodexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projectCodexLink := filepath.Join(project, ".codex")
	if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
		t.Fatal(err)
	}

	globalPath := filepath.Join(globalCodexDir, "config.toml")
	server := Server{Name: "context7", Transport: TransportStdio, Command: "npx"}
	manager := testDualScopeManager(project, home, map[string]Server{server.Name: server})

	// Enable globally when config does not exist yet: must write once and NOT
	// immediately auto-promote-delete from the aliased project path.
	if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("initial global enable on parent-symlink alias: %v", err)
	}
	if state, err := manager.StateAt(server.Name, client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("StateAt(global) = %q, %v; want enabled", state, err)
	}
	if state, err := manager.StateAt(server.Name, client.Codex, ScopeProject); err != nil || state != StateEnabled {
		t.Fatalf("StateAt(project) = %q, %v; want enabled (not duplicate)", state, err)
	}

	// Re-enabling globally when the server already exists and matches must be a
	// pure no-op (must NOT open a second filePlan and delete the server!).
	before := readTestFile(t, globalPath)
	prepared, err := manager.Prepare([]Operation{{Server: server.Name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true}})
	if err != nil {
		t.Fatalf("Prepare(re-enable global on alias): %v", err)
	}
	if len(prepared.TargetPaths()) != 1 {
		t.Fatalf("TargetPaths() = %v, want 1 deduplicated plan", prepared.TargetPaths())
	}
	if prepared.Changed() {
		t.Fatalf("prepared.Changed() = true on already-enabled aliased target, want false")
	}
	if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("re-enable global on parent-symlink alias: %v", err)
	}
	if got := readTestFile(t, globalPath); got != before {
		t.Fatalf("shared config mutated on aliased global re-enable:\ngot:\n%s\nwant:\n%s", got, before)
	}

	// Enabling in project scope on the same aliased file must not trigger a
	// false cross-scope mutual-exclusion conflict.
	if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Codex, Scope: ScopeProject, Enabled: true}}); err != nil {
		t.Fatalf("project enable on aliased file falsely conflicted: %v", err)
	}
	if state, err := manager.StateAt(server.Name, client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("StateAt(global) after project enable = %q, %v; want enabled", state, err)
	}
}

func isCaseInsensitiveDir(t *testing.T, dir string) bool {
	t.Helper()
	probe := filepath.Join(dir, "CaseProbeDir")
	if err := os.Mkdir(probe, 0o755); err != nil {
		t.Fatal(err)
	}
	_, err := os.Stat(filepath.Join(dir, "caseprobedir"))
	return err == nil
}

// B1: case-insensitive filesystem alias between project and global paths must
// deduplicate to one filePlan and skip auto-promotion.
func TestGlobalAutoPromotionAndPlanDedupCaseInsensitiveAlias(t *testing.T) {
	base := t.TempDir()
	if !isCaseInsensitiveDir(t, base) {
		t.Skip("filesystem is case-sensitive")
	}
	home := filepath.Join(base, "SharedRoot")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(base, "SHAREDROOT")

	servers := map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
		"beta":  {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
	}
	manager := testDualScopeManager(project, home, servers)

	if err := manager.Apply([]Operation{{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable alpha globally on case alias: %v", err)
	}
	// Re-enabling globally must not auto-promote-delete alpha via case-variant project path.
	if err := manager.Apply([]Operation{{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("re-enable alpha globally on case alias: %v", err)
	}
	if state, err := manager.StateAt("alpha", client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("alpha global state = %q, %v; want enabled", state, err)
	}
	// Enabling beta in project scope in the same batch as enabling alpha in
	// global scope must share one filePlan so neither server clobbers the other.
	prepared, err := manager.Prepare([]Operation{
		{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		{Server: "beta", Client: client.Codex, Scope: ScopeProject, Enabled: true},
	})
	if err != nil {
		t.Fatalf("Prepare mixed-scope on case alias: %v", err)
	}
	if len(prepared.TargetPaths()) != 1 {
		t.Fatalf("TargetPaths() = %v, want 1 deduplicated plan", prepared.TargetPaths())
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply mixed-scope on case alias: %v", err)
	}
	for _, name := range []string{"alpha", "beta"} {
		if state, err := manager.StateAt(name, client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
			t.Fatalf("%s state = %q, %v; want enabled", name, state, err)
		}
	}
}

// B2: Codex TOML with inline mcp_servers = {} or non-empty inline table must
// remain valid TOML after enable and disable.
func TestCodexTOMLInlineMCPServersForms(t *testing.T) {
	t.Run("empty inline table mcp_servers = {}", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		original := "model = \"gpt-5\"\nmcp_servers = {}\n\n[features]\nweb_search = true\n"
		writeTestFile(t, codexPath, original)

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {
				Name:      "context7",
				Transport: TransportStdio,
				Command:   "npx",
				Args:      []string{"-y", "@upstash/context7-mcp@latest"},
				Env:       map[string]string{"TOKEN": "static"},
			},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
			t.Fatalf("enable on mcp_servers = {}: %v", err)
		}
		enabled := readTestFile(t, codexPath)
		var decoded map[string]any
		if _, err := burnttoml.Decode(enabled, &decoded); err != nil {
			t.Fatalf("enabled TOML is invalid: %v\n%s", err, enabled)
		}
		if decoded["model"] != "gpt-5" {
			t.Fatalf("model = %v, want gpt-5", decoded["model"])
		}
		if state, err := manager.StateAt("context7", client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
			t.Fatalf("StateAt = %q, %v; want enabled", state, err)
		}

		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
			t.Fatalf("disable after mcp_servers = {}: %v", err)
		}
		disabled := readTestFile(t, codexPath)
		decoded = nil
		if _, err := burnttoml.Decode(disabled, &decoded); err != nil {
			t.Fatalf("disabled TOML is invalid: %v\n%s", err, disabled)
		}
		if decoded["model"] != "gpt-5" {
			t.Fatalf("model lost after disable: %v", decoded)
		}
		if state, err := manager.StateAt("context7", client.Codex, ScopeGlobal); err != nil || state != StateDisabled {
			t.Fatalf("StateAt after disable = %q, %v; want disabled", state, err)
		}
	})

	t.Run("non-empty inline table mcp_servers = { old = ... }", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		original := "model = \"gpt-5\"\nmcp_servers = { old = { command = \"demo\" } } # keep inline comment\n"
		writeTestFile(t, codexPath, original)

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
			t.Fatalf("enable on non-empty inline mcp_servers: %v", err)
		}
		enabled := readTestFile(t, codexPath)
		if !strings.Contains(enabled, "# keep inline comment") {
			t.Fatalf("inline comment lost:\n%s", enabled)
		}
		var decoded map[string]any
		if _, err := burnttoml.Decode(enabled, &decoded); err != nil {
			t.Fatalf("enabled TOML is invalid: %v\n%s", err, enabled)
		}
		servers := decoded["mcp_servers"].(map[string]any)
		if _, hasOld := servers["old"]; !hasOld {
			t.Fatalf("existing inline server old lost: %#v", servers)
		}
		if _, hasNew := servers["context7"]; !hasNew {
			t.Fatalf("new server context7 missing: %#v", servers)
		}

		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
			t.Fatalf("disable on non-empty inline mcp_servers: %v", err)
		}
		disabled := readTestFile(t, codexPath)
		decoded = nil
		if _, err := burnttoml.Decode(disabled, &decoded); err != nil {
			t.Fatalf("disabled TOML is invalid: %v\n%s", err, disabled)
		}
		servers = decoded["mcp_servers"].(map[string]any)
		if _, hasOld := servers["old"]; !hasOld {
			t.Fatalf("old lost on disable: %#v", servers)
		}
		if _, hasNew := servers["context7"]; hasNew {
			t.Fatalf("context7 still present after disable: %#v", servers)
		}
	})
}

// B2: Codex TOML with top-level dotted keys (mcp_servers.old.command = "demo")
// must not emit an illegal [mcp_servers] super-table header when adding a new
// server, and must remove dotted-key entries cleanly when disabling them.
func TestCodexTOMLTopLevelDottedKeys(t *testing.T) {
	home := t.TempDir()
	codexPath := filepath.Join(home, ".codex", "config.toml")
	original := "model = \"gpt-5\"\nmcp_servers.old.command = \"demo\"\nmcp_servers.old.args = [\"-y\", \"old-pkg\"]\n\n[features]\nweb_search = true\n"
	writeTestFile(t, codexPath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"old": {Name: "old", Transport: TransportStdio, Command: "demo", Args: []string{"-y", "old-pkg"}},
		"context7": {
			Name:      "context7",
			Transport: TransportStdio,
			Command:   "npx",
			Env:       map[string]string{"KEY": "val"},
		},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable on dotted-key TOML: %v", err)
	}
	enabled := readTestFile(t, codexPath)
	var decoded map[string]any
	if _, err := burnttoml.Decode(enabled, &decoded); err != nil {
		t.Fatalf("enabled TOML is invalid: %v\n%s", err, enabled)
	}
	servers := decoded["mcp_servers"].(map[string]any)
	if _, ok := servers["old"]; !ok {
		t.Fatalf("existing dotted-key server old lost: %#v", servers)
	}
	if _, ok := servers["context7"]; !ok {
		t.Fatalf("added server context7 missing: %#v", servers)
	}
	if state, err := manager.StateAt("old", client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("old state = %q, %v; want enabled", state, err)
	}
	if state, err := manager.StateAt("context7", client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("context7 state = %q, %v; want enabled", state, err)
	}

	// Disabling context7 leaves original dotted-key entry intact.
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable context7 on dotted-key TOML: %v", err)
	}
	if got := readTestFile(t, codexPath); got != original {
		t.Fatalf("disable did not restore original dotted-key TOML:\ngot:\n%s\nwant:\n%s", got, original)
	}

	// Disabling the dotted-key server old itself removes its dotted statements cleanly.
	if err := manager.Apply([]Operation{{Server: "old", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable dotted-key server old: %v", err)
	}
	afterOld := readTestFile(t, codexPath)
	decoded = nil
	if _, err := burnttoml.Decode(afterOld, &decoded); err != nil {
		t.Fatalf("TOML invalid after removing dotted-key server: %v\n%s", err, afterOld)
	}
	if _, exists := decoded["mcp_servers"]; exists {
		t.Fatalf("mcp_servers unexpectedly still present: %#v", decoded["mcp_servers"])
	}
	if decoded["model"] != "gpt-5" {
		t.Fatalf("model lost after dotted-key removal: %#v", decoded)
	}
}

// B2: strict TOML output validator must fail closed on invalid TOML,
// mismatched mcp_servers, or altered unrelated keys.
func TestTOMLVerifyFailsClosed(t *testing.T) {
	orig := map[string]any{"model": "gpt-5"}
	want := map[string]any{"new": map[string]any{"command": "npx"}}

	invalidTOML := []byte("mcp_servers.old.command = \"demo\"\n\n[mcp_servers]\n\n[mcp_servers.new]\ncommand = \"npx\"\n")
	if err := verifyTOMLMCPServers(invalidTOML, orig, want); err == nil {
		t.Fatal("verifyTOMLMCPServers accepted invalid duplicate [mcp_servers] TOML")
	}
	wrongServer := []byte("model = \"gpt-5\"\n\n[mcp_servers.new]\ncommand = \"wrong\"\n")
	if err := verifyTOMLMCPServers(wrongServer, orig, want); err == nil {
		t.Fatal("verifyTOMLMCPServers accepted mismatched mcp_servers entry")
	}
	alteredOther := []byte("model = \"gpt-4\"\n\n[mcp_servers.new]\ncommand = \"npx\"\n")
	if err := verifyTOMLMCPServers(alteredOther, orig, want); err == nil {
		t.Fatal("verifyTOMLMCPServers accepted altered unrelated top-level key")
	}
}

// B5: concurrent RemoveWithProjections + Apply(enable) must serialize under a
// single lock protocol and never delete the catalog entry while leaving an
// orphaned native projection in either project or global scope.
func TestConcurrentRemoveWithProjectionsAndApplyNeverOrphansProjections(t *testing.T) {
	clients := []client.ID{client.Claude, client.Codex}
	server := Server{Name: "context7", Transport: TransportStdio, Command: "npx"}

	for iter := 0; iter < 15; iter++ {
		project := t.TempDir()
		home := t.TempDir()
		catalogPath := filepath.Join(t.TempDir(), "mcp.json")
		if err := AddServer(catalogPath, server); err != nil {
			t.Fatal(err)
		}
		loaded, err := LoadCatalog(catalogPath)
		if err != nil {
			t.Fatal(err)
		}

		// Both actors start with a pre-race snapshot of the catalog containing context7.
		removerMgr := NewManagerWithUserHome(project, home, loaded, client.DefaultRegistry())
		enablerGlobalMgr := NewManagerWithUserHome(project, home, loaded, client.DefaultRegistry())
		enablerProjectMgr := NewManagerWithUserHome(project, home, loaded, client.DefaultRegistry())

		start := make(chan struct{})
		var wg sync.WaitGroup
		var removeErr error

		wg.Add(3)
		go func() {
			defer wg.Done()
			<-start
			removeErr = RemoveWithProjections(removerMgr, catalogPath, server.Name, clients)
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = enablerGlobalMgr.Apply([]Operation{
				{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
				{Server: server.Name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
			})
		}()
		go func() {
			defer wg.Done()
			<-start
			_ = enablerProjectMgr.Apply([]Operation{
				{Server: server.Name, Client: client.Claude, Scope: ScopeProject, Enabled: true},
				{Server: server.Name, Client: client.Codex, Scope: ScopeProject, Enabled: true},
			})
		}()
		close(start)
		wg.Wait()

		if removeErr != nil {
			t.Fatalf("iter %d: RemoveWithProjections failed: %v", iter, removeErr)
		}
		afterCatalog, err := LoadCatalog(catalogPath)
		if err != nil {
			t.Fatalf("iter %d: reload catalog: %v", iter, err)
		}
		if _, stillInCatalog := afterCatalog.Server(server.Name); stillInCatalog {
			t.Fatalf("iter %d: server still present in catalog after RemoveWithProjections", iter)
		}

		// Inspect every project and global config file: ZERO orphaned projections!
		inspectMgr := NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{server.Name: server}}, client.DefaultRegistry())
		for _, scope := range []Scope{ScopeProject, ScopeGlobal} {
			for _, cid := range clients {
				state, err := inspectMgr.directState(server, cid, scope)
				if err != nil {
					t.Fatalf("iter %d: inspect %s/%s: %v", iter, scope, cid, err)
				}
				if state != StateDisabled {
					t.Fatalf("iter %d: orphaned %s projection left in %s (state=%s)", iter, scope, cid, state)
				}
			}
		}
	}
}

// B5: PreparedApply.Verify and Apply must re-check live on-disk catalog when
// catalog.Path is set and reject enabling a concurrently deleted server.
func TestPreparedApplyVerifyRejectsConcurrentlyRemovedCatalogServer(t *testing.T) {
	home := t.TempDir()
	catalogPath := filepath.Join(t.TempDir(), "mcp.json")
	server := Server{Name: "context7", Transport: TransportStdio, Command: "npx"}
	if err := AddServer(catalogPath, server); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCatalog(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManagerWithUserHome("", home, loaded, client.DefaultRegistry())

	ops := []Operation{{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}
	lockPaths, err := manager.TargetPathsForOps(ops)
	if err != nil {
		t.Fatalf("TargetPathsForOps: %v", err)
	}
	foundCatalog := false
	for _, p := range lockPaths {
		if p == filepath.Clean(catalogPath) {
			foundCatalog = true
			break
		}
	}
	if !foundCatalog {
		t.Fatalf("TargetPathsForOps = %v, missing catalog path %s", lockPaths, catalogPath)
	}

	prepared, err := manager.Prepare(ops)
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	// Concurrently remove the server from the catalog before Verify/Apply.
	if err := RemoveServer(catalogPath, server.Name); err != nil {
		t.Fatalf("RemoveServer: %v", err)
	}
	if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "unknown MCP server") {
		t.Fatalf("Verify() = %v, want unknown MCP server error", err)
	}
	if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "unknown MCP server") {
		t.Fatalf("Apply() = %v, want unknown MCP server error", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Apply created orphaned ~/.claude.json despite catalog deletion: %v", err)
	}
}

// B5: when catalog removal fails AFTER projections were retired under the
// single lock, RemoveWithProjections must roll back those projections inside
// the same lock.
func TestRemoveWithProjectionsRollsBackInsideLockWhenCatalogWriteFails(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only directory permission test requires non-root Unix")
	}
	project := t.TempDir()
	home := t.TempDir()
	catalogDir := filepath.Join(t.TempDir(), "readonly-catalog")
	if err := os.MkdirAll(catalogDir, 0o755); err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(catalogDir, "mcp.json")
	server := Server{Name: "context7", Transport: TransportStdio, Command: "npx"}
	if err := AddServer(catalogPath, server); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadCatalog(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	manager := NewManagerWithUserHome(project, home, loaded, client.DefaultRegistry())
	if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatal(err)
	}

	// Make catalogDir read-only: LoadCatalog succeeds, projection retirement
	// writes cleanly, then atomicfile.Write in removeServerUnlocked fails to
	// create a temp file in catalogDir -> Rollback MUST restore Codex config!
	if err := os.Chmod(catalogDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(catalogDir, 0o755) })

	if err := RemoveWithProjections(manager, catalogPath, server.Name, []client.ID{client.Codex}); err == nil {
		t.Fatal("RemoveWithProjections unexpectedly succeeded with read-only catalog dir")
	}
	if state, err := manager.StateAt(server.Name, client.Codex, ScopeGlobal); err != nil || state != StateEnabled {
		t.Fatalf("codex global state after locked rollback = %q, %v; want enabled", state, err)
	}
}

// B6: Verify and Apply must detect external chmod drift and repointed symlinks
// on requestedPath without reverting permissions or writing through the wrong target.
func TestVerifyAndApplyCatchChmodDriftAndRepointedSymlink(t *testing.T) {
	t.Run("chmod drift before Verify and Apply", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix file mode bits not supported on Windows")
		}
		home := t.TempDir()
		claudePath := filepath.Join(home, ".claude.json")
		original := "{\n  \"mcpServers\": {}\n}\n"
		writeTestFile(t, claudePath, original)
		if err := os.Chmod(claudePath, 0o644); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatal(err)
		}

		// External actor tightens permissions to 0600 without changing bytes.
		if err := os.Chmod(claudePath, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Fatalf("Verify() after chmod = %v, want mode mismatch error", err)
		}
		if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "mode") {
			t.Fatalf("Apply() after chmod = %v, want mode mismatch error", err)
		}
		info, err := os.Stat(claudePath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("external chmod 0600 was reverted to %#o", info.Mode().Perm())
		}
		if got := readTestFile(t, claudePath); got != original {
			t.Fatalf("config content modified despite mode drift:\n%s", got)
		}
	})

	t.Run("symlink repointed before Verify and Apply", func(t *testing.T) {
		home := t.TempDir()
		targetsDir := t.TempDir()
		targetA := filepath.Join(targetsDir, "a.json")
		targetB := filepath.Join(targetsDir, "b.json")
		original := "{\n  \"mcpServers\": {}\n}\n"
		writeTestFile(t, targetA, original)
		writeTestFile(t, targetB, original)
		linkPath := filepath.Join(home, ".claude.json")
		if err := os.Symlink(targetA, linkPath); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatal(err)
		}

		// Repoint symlink to targetB (which has identical bytes and mode!).
		if err := os.Remove(linkPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetB, linkPath); err != nil {
			t.Fatal(err)
		}
		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "now leads to") {
			t.Fatalf("Verify() after symlink repoint = %v, want target mismatch error", err)
		}
		if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "now leads to") {
			t.Fatalf("Apply() after symlink repoint = %v, want target mismatch error", err)
		}
		if got := readTestFile(t, targetA); got != original {
			t.Fatalf("old symlink targetA was modified:\n%s", got)
		}
		if got := readTestFile(t, targetB); got != original {
			t.Fatalf("new symlink targetB was modified:\n%s", got)
		}
	})
}

// B6: Rollback must detect external chmod drift and repointed symlinks and
// refuse to overwrite/revert them.
func TestRollbackCatchesChmodDriftAndRepointedSymlink(t *testing.T) {
	t.Run("chmod drift before Rollback", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("Unix file mode bits not supported on Windows")
		}
		home := t.TempDir()
		claudePath := filepath.Join(home, ".claude.json")
		writeTestFile(t, claudePath, "{\n  \"mcpServers\": {}\n}\n")
		if err := os.Chmod(claudePath, 0o644); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatal(err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatal(err)
		}
		applied := readTestFile(t, claudePath)

		// External chmod after Apply must block Rollback from reverting to 0644.
		if err := os.Chmod(claudePath, 0o600); err != nil {
			t.Fatal(err)
		}
		rbErr := prepared.Rollback()
		if rbErr == nil || !strings.Contains(rbErr.Error(), "refuse to overwrite concurrently changed config during rollback") || !strings.Contains(rbErr.Error(), "mode") {
			t.Fatalf("Rollback() after chmod = %v, want refusal with mode mismatch", rbErr)
		}
		info, err := os.Stat(claudePath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("external chmod 0600 was reverted during rollback to %#o", info.Mode().Perm())
		}
		if got := readTestFile(t, claudePath); got != applied {
			t.Fatalf("file overwritten during refused rollback:\n%s", got)
		}
	})

	t.Run("requestedPath symlink repointed before Rollback still rolls back resolvedPath", func(t *testing.T) {
		home := t.TempDir()
		targetsDir := t.TempDir()
		targetA := filepath.Join(targetsDir, "a.json")
		targetB := filepath.Join(targetsDir, "b.json")
		originalA := "{\n  \"mcpServers\": {}\n}\n"
		writeTestFile(t, targetA, originalA)
		linkPath := filepath.Join(home, ".claude.json")
		if err := os.Symlink(targetA, linkPath); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatal(err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatal(err)
		}
		appliedA := readTestFile(t, targetA)
		writeTestFile(t, targetB, appliedA)

		// Repoint requested symlink to targetB: Rollback must revert targetA
		// (the file Apply actually wrote) and leave targetB untouched.
		if err := os.Remove(linkPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetB, linkPath); err != nil {
			t.Fatal(err)
		}
		if rbErr := prepared.Rollback(); rbErr != nil {
			t.Fatalf("Rollback() after requestedPath symlink repoint = %v, want nil", rbErr)
		}
		if got := readTestFile(t, targetA); got != originalA {
			t.Fatalf("targetA was not rolled back:\ngot:\n%s\nwant:\n%s", got, originalA)
		}
		if got := readTestFile(t, targetB); got != appliedA {
			t.Fatalf("targetB was modified during rollback:\n%s", got)
		}
	})

	t.Run("resolvedPath symlinked before Rollback", func(t *testing.T) {
		home := t.TempDir()
		targetsDir := t.TempDir()
		targetA := filepath.Join(targetsDir, "a.json")
		targetB := filepath.Join(targetsDir, "b.json")
		writeTestFile(t, targetA, "{\n  \"mcpServers\": {}\n}\n")

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatal(err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatal(err)
		}
		claudePath := filepath.Join(home, ".claude.json")
		appliedA := readTestFile(t, claudePath)
		writeTestFile(t, targetB, appliedA)

		if err := os.Remove(claudePath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(targetB, claudePath); err != nil {
			t.Fatal(err)
		}
		rbErr := prepared.Rollback()
		if rbErr == nil || !strings.Contains(rbErr.Error(), "refuse to overwrite concurrently changed config during rollback") || !strings.Contains(rbErr.Error(), "now leads to") {
			t.Fatalf("Rollback() after resolvedPath symlink replace = %v, want refusal with target mismatch", rbErr)
		}
		if got := readTestFile(t, targetB); got != appliedA {
			t.Fatalf("targetB was modified despite resolvedPath target mismatch:\n%s", got)
		}
	})
}

// S6: JSONC append must place the separating comma BEFORE a trailing line or
// block comment on the previous sibling and begin the new entry on the next
// line AFTER the comment.
func TestJSONCAppendPreservesTrailingCommentsOnPreviousSibling(t *testing.T) {
	t.Run("root object trailing line comment", func(t *testing.T) {
		home := t.TempDir()
		claudePath := filepath.Join(home, ".claude.json")
		original := "{\n  \"other\": true // explains other\n}\n"
		writeTestFile(t, claudePath, original)

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		got := readTestFile(t, claudePath)
		wantPrefix := "{\n  \"other\": true, // explains other\n  \"mcpServers\": {"
		if !strings.HasPrefix(got, wantPrefix) {
			t.Fatalf("trailing comment displaced on root append:\ngot:\n%s\nwant prefix:\n%s", got, wantPrefix)
		}
	})

	t.Run("mcpServers trailing line comment without trailing comma", func(t *testing.T) {
		project := t.TempDir()
		path := filepath.Join(project, ".mcp.json")
		original := "{\n  \"mcpServers\": {\n    \"existing\": {\n      \"command\": \"keep\"\n    } // explains existing\n  }\n}\n"
		writeTestFile(t, path, original)

		manager := testDualScopeManager(project, "", map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		got := readTestFile(t, path)
		if !strings.Contains(got, "    }, // explains existing\n    \"context7\": {") {
			t.Fatalf("trailing // comment not kept on existing sibling:\n%s", got)
		}
	})

	t.Run("mcpServers trailing comma with trailing line comment", func(t *testing.T) {
		project := t.TempDir()
		path := filepath.Join(project, ".mcp.json")
		original := "{\n  \"mcpServers\": {\n    \"existing\": {\n      \"command\": \"keep\"\n    }, // explains existing\n  }\n}\n"
		writeTestFile(t, path, original)

		manager := testDualScopeManager(project, "", map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		got := readTestFile(t, path)
		if !strings.Contains(got, "    }, // explains existing\n    \"context7\": {") {
			t.Fatalf("trailing comma + // comment corrupted:\n%s", got)
		}
		if strings.Contains(got, ",,") {
			t.Fatalf("duplicate comma emitted:\n%s", got)
		}
	})

	t.Run("mcpServers trailing block comment", func(t *testing.T) {
		project := t.TempDir()
		path := filepath.Join(project, ".mcp.json")
		original := "{\n  \"mcpServers\": {\n    \"existing\": {\n      \"command\": \"keep\"\n    } /* explains existing */\n  }\n}\n"
		writeTestFile(t, path, original)

		manager := testDualScopeManager(project, "", map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		got := readTestFile(t, path)
		if !strings.Contains(got, "    }, /* explains existing */\n    \"context7\": {") {
			t.Fatalf("trailing /* */ comment not kept on existing sibling:\n%s", got)
		}
	})
}

// S6: CRLF line endings must be preserved across insertIntoEmpty, non-empty
// appends, indented JSON blocks, and empty-object collapse roundtrips.
func TestJSONCPreservesCRLFLineEndings(t *testing.T) {
	assertOnlyCRLF := func(t *testing.T, label string, data []byte) {
		t.Helper()
		stripped := bytes.ReplaceAll(data, []byte("\r\n"), nil)
		if bytes.ContainsRune(stripped, '\n') {
			t.Fatalf("%s introduced bare LF in CRLF file:\n%q", label, string(data))
		}
	}

	t.Run("empty mcpServers CRLF roundtrip", func(t *testing.T) {
		home := t.TempDir()
		claudePath := filepath.Join(home, ".claude.json")
		original := "{\r\n  \"userID\": \"u1\",\r\n  \"mcpServers\": {}\r\n}\r\n"
		writeTestFile(t, claudePath, original)

		manager := testDualScopeManager("", home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx", Args: []string{"-y", "ctx7"}},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		enabled := []byte(readTestFile(t, claudePath))
		assertOnlyCRLF(t, "enable into empty CRLF", enabled)

		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: false}}); err != nil {
			t.Fatal(err)
		}
		disabled := readTestFile(t, claudePath)
		if disabled != original {
			t.Fatalf("CRLF empty roundtrip altered file:\ngot:  %q\nwant: %q", disabled, original)
		}
	})

	t.Run("non-empty CRLF append with trailing line comment", func(t *testing.T) {
		project := t.TempDir()
		path := filepath.Join(project, ".mcp.json")
		original := "{\r\n  \"mcpServers\": {\r\n    \"existing\": {\r\n      \"command\": \"keep\"\r\n    } // explains existing\r\n  }\r\n}\r\n"
		writeTestFile(t, path, original)

		manager := testDualScopeManager(project, "", map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
			t.Fatal(err)
		}
		enabled := readTestFile(t, path)
		assertOnlyCRLF(t, "non-empty CRLF append", []byte(enabled))
		if !strings.Contains(enabled, "    }, // explains existing\r\n    \"context7\": {") {
			t.Fatalf("CRLF trailing comment append unexpected:\n%q", enabled)
		}
	})
}

// S7: targeted TOML deletion of [mcp_servers.<name>] (and its subtables) must
// preserve standalone comments preceding the next unrelated table (e.g. [hooks.state]).
func TestCodexTOMLDeletionPreservesStandaloneCommentsBeforeNextTable(t *testing.T) {
	home := t.TempDir()
	codexPath := filepath.Join(home, ".codex", "config.toml")
	original := `# Global Codex configuration
model = "gpt-5"

[mcp_servers.foo]
command = "npx"
args = ["-y", "foo-mcp"]

[mcp_servers.foo.env]
TOKEN = "static"

# Standalone comment introducing hooks.state
# Must survive deletion of [mcp_servers.foo]

[hooks.state]
enabled = true

[mcp_servers.bar]
command = "uvx"

# Trailing standalone comment at EOF
`
	writeTestFile(t, codexPath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"foo": {Name: "foo", Transport: TransportStdio, Command: "npx", Args: []string{"-y", "foo-mcp"}, Env: map[string]string{"TOKEN": "static"}},
		"bar": {Name: "bar", Transport: TransportStdio, Command: "uvx"},
	})

	if err := manager.Apply([]Operation{
		{Server: "foo", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
		{Server: "bar", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
	}); err != nil {
		t.Fatalf("disable foo and bar: %v", err)
	}

	got := readTestFile(t, codexPath)
	var decoded map[string]any
	if _, err := burnttoml.Decode(got, &decoded); err != nil {
		t.Fatalf("TOML invalid after targeted deletion: %v\n%s", err, got)
	}
	for _, want := range []string{
		"# Global Codex configuration",
		`model = "gpt-5"`,
		"# Standalone comment introducing hooks.state",
		"# Must survive deletion of [mcp_servers.foo]",
		"[hooks.state]",
		"enabled = true",
		"# Trailing standalone comment at EOF",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("targeted TOML deletion dropped %q:\n%s", want, got)
		}
	}
	if _, exists := decoded["mcp_servers"]; exists {
		t.Fatalf("deleted mcp_servers entries still decoded: %#v\n%s", decoded["mcp_servers"], got)
	}
	for _, forbidden := range []string{"\n[mcp_servers.foo]", "\n[mcp_servers.foo.env]", "\n[mcp_servers.bar]"} {
		if strings.Contains(got, forbidden) {
			t.Fatalf("deleted server table %q still present:\n%s", forbidden, got)
		}
	}
}

// R2-B3: RemoveWithProjections and AddServer through a symlinked mcp/mcp.json
// must write through to the symlink target without replacing the symlink with a
// regular file.
func TestCatalogMutationsPreserveSymlinkAndUpdateTarget(t *testing.T) {
	rootA := filepath.Join(t.TempDir(), "root-a")
	rootB := filepath.Join(t.TempDir(), "root-b")
	catalogB := filepath.Join(rootB, "mcp", "mcp.json")
	catalogA := filepath.Join(rootA, "mcp", "mcp.json")

	srvTarget := Server{Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"}
	srvKeep := Server{Name: "beta", Transport: TransportStdio, Command: "beta-bin"}
	if err := AddServers(catalogB, []Server{srvTarget, srvKeep}); err != nil {
		t.Fatalf("seed catalogB: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(catalogA), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(catalogB, catalogA); err != nil {
		t.Fatal(err)
	}

	loadedA, err := LoadCatalog(catalogA)
	if err != nil {
		t.Fatalf("LoadCatalog(catalogA): %v", err)
	}
	project := t.TempDir()
	home := t.TempDir()
	manager := NewManagerWithUserHome(project, home, loadedA, client.DefaultRegistry())
	if err := manager.Apply([]Operation{{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable alpha: %v", err)
	}

	if err := RemoveWithProjections(manager, catalogA, "alpha", []client.ID{client.Codex}); err != nil {
		t.Fatalf("RemoveWithProjections(catalogA): %v", err)
	}

	info, err := os.Lstat(catalogA)
	if err != nil {
		t.Fatalf("Lstat(catalogA): %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("catalogA was replaced with non-symlink mode %v", info.Mode())
	}

	loadedB, err := LoadCatalog(catalogB)
	if err != nil {
		t.Fatalf("LoadCatalog(catalogB): %v", err)
	}
	if _, exists := loadedB.Server("alpha"); exists {
		t.Fatalf("alpha still present in target catalogB after RemoveWithProjections through symlink A")
	}
	if _, exists := loadedB.Server("beta"); !exists {
		t.Fatalf("unrelated server beta missing from target catalogB")
	}

	srvGamma := Server{Name: "gamma", Transport: TransportStdio, Command: "gamma-bin"}
	if err := AddServer(catalogA, srvGamma); err != nil {
		t.Fatalf("AddServer(catalogA): %v", err)
	}
	info, err = os.Lstat(catalogA)
	if err != nil {
		t.Fatalf("Lstat(catalogA) after AddServer: %v", err)
	}
	if info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("catalogA replaced after AddServer: %v", info.Mode())
	}
	loadedB, err = LoadCatalog(catalogB)
	if err != nil {
		t.Fatalf("LoadCatalog(catalogB) after AddServer: %v", err)
	}
	if _, exists := loadedB.Server("gamma"); !exists {
		t.Fatalf("gamma missing from target catalogB after AddServer through symlink A")
	}
}

// R2-B4: Verify must catch (1) repointing a secondary alias requestedPath when
// plans were merged, and (2) a missing project file appearing between Prepare
// and Verify during global auto-promotion.
func TestVerifyCatchesSecondaryAliasRepointAndLateProjectFile(t *testing.T) {
	t.Run("repointing secondary alias pathB caught in Verify", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()

		globalCodexDir := filepath.Join(home, ".codex")
		if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
			t.Fatal(err)
		}
		globalConfig := filepath.Join(globalCodexDir, "config.toml")
		writeTestFile(t, globalConfig, "# shared\n")

		projectCodexLink := filepath.Join(project, ".codex")
		if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
			t.Fatal(err)
		}

		otherCodexDir := filepath.Join(t.TempDir(), ".codex-other")
		if err := os.MkdirAll(otherCodexDir, 0o755); err != nil {
			t.Fatal(err)
		}

		servers := map[string]Server{
			"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
			"beta":  {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
		}
		manager := testDualScopeManager(project, home, servers)
		prepared, err := manager.Prepare([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
			{Server: "beta", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		})
		if err != nil {
			t.Fatalf("Prepare merged alias ops: %v", err)
		}

		// Repoint secondary alias (<project>/.codex) after Prepare.
		if err := os.Remove(projectCodexLink); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(otherCodexDir, projectCodexLink); err != nil {
			t.Fatal(err)
		}

		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "now leads to") {
			t.Fatalf("Verify() after repointing secondary alias = %v, want target drift error", err)
		}
		if err := prepared.Apply(); err == nil {
			t.Fatal("Apply() succeeded after secondary alias repoint")
		}
		if got := readTestFile(t, globalConfig); got != "# shared\n" {
			t.Fatalf("globalConfig modified despite failed Verify:\n%s", got)
		}
	})

	t.Run("project config created after Prepare caught in Verify", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		claudePath := filepath.Join(home, ".claude.json")
		writeTestFile(t, claudePath, "{\n}\n")

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{
			{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		})
		if err != nil {
			t.Fatalf("Prepare global enable with missing project file: %v", err)
		}

		// Create <project>/.mcp.json between Prepare and Verify.
		writeTestFile(t, filepath.Join(project, ".mcp.json"), "{\n  \"mcpServers\": {\n    \"context7\": {\"command\": \"npx\", \"type\": \"stdio\"}\n  }\n}\n")

		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "created or removed") {
			t.Fatalf("Verify() after late project file creation = %v, want created/removed error", err)
		}
		if err := prepared.Apply(); err == nil {
			t.Fatal("Apply() succeeded after late project file creation")
		}
		if got := readTestFile(t, claudePath); got != "{\n}\n" {
			t.Fatalf("claude.json modified despite failed Verify:\n%s", got)
		}
	})
}

// R2-B5: ScopeProject creating a new config file whose canonical path equals a
// registered client's global MCP target (<project>/.codex -> ~/.codex) must
// create it with 0o600 rather than 0o644.
func TestProjectEnableOnGlobalSymlinkAliasUsesGlobalMode0600(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX file mode bits are not enforced on Windows")
	}
	project := t.TempDir()
	home := t.TempDir()

	globalCodexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(globalCodexDir, filepath.Join(project, ".codex")); err != nil {
		t.Fatal(err)
	}

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeProject, Enabled: true}}); err != nil {
		t.Fatalf("ScopeProject enable on ~/.codex alias: %v", err)
	}

	globalFile := filepath.Join(globalCodexDir, "config.toml")
	info, err := os.Stat(globalFile)
	if err != nil {
		t.Fatalf("Stat(%s): %v", globalFile, err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("created aliased global config mode = %04o, want 0600", got)
	}

	// Non-aliased project config still uses 0o644.
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true}}); err != nil {
		t.Fatalf("ScopeProject enable on regular project .mcp.json: %v", err)
	}
	projInfo, err := os.Stat(filepath.Join(project, ".mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if got := projInfo.Mode().Perm(); got != 0o644 {
		t.Fatalf("created non-aliased project config mode = %04o, want 0644", got)
	}
}

// R2-S1: TOML 1.1 basic string escapes \xNN and \e (\x1b) in unrelated strings
// and keys must scan cleanly and survive MCP enable/disable roundtrips.
func TestCodexTOML11EscapesPreservedInUnrelatedKeysAndStrings(t *testing.T) {
	home := t.TempDir()
	codexPath := filepath.Join(home, ".codex", "config.toml")
	original := "banner = \"esc \\x1b[32mok\\e[0m\"\n\"key\\x1bname\" = \"v1\"\n\n[\"section\\e\"]\n\"sub\\e\" = \"v2\"\n"
	writeTestFile(t, codexPath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("enable with TOML 1.1 \\x1b/\\e escapes: %v", err)
	}
	enabled := readTestFile(t, codexPath)
	for _, want := range []string{`banner = "esc \x1b[32mok\e[0m"`, `"key\x1bname" = "v1"`, `["section\e"]`, `"sub\e" = "v2"`} {
		if !strings.Contains(enabled, want) {
			t.Fatalf("TOML 1.1 escape line %q lost on enable:\n%s", want, enabled)
		}
	}

	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("disable with TOML 1.1 \\x1b/\\e escapes: %v", err)
	}
	if got := readTestFile(t, codexPath); got != original {
		t.Fatalf("roundtrip altered TOML 1.1 escapes:\ngot:\n%q\nwant:\n%q", got, original)
	}
}

// R2-S2: Non-empty multiline inline mcp_servers = { ... } must splice individual
// member spans so untouched sibling entries preserve exact bytes, float
// literals (timeout = 10.0), and comments across both add and remove.
func TestCodexTOMLMultilineInlineTablePreservesFloatsAndComments(t *testing.T) {
	home := t.TempDir()
	codexPath := filepath.Join(home, ".codex", "config.toml")
	original := "model = \"gpt-5\"\nmcp_servers = {\n  old = { command = \"old\", timeout = 10.0 }, # keep comment\n}\n"
	writeTestFile(t, codexPath, original)

	manager := testDualScopeManager("", home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		"old":      {Name: "old", Transport: TransportStdio, Command: "old"},
	})
	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}}); err != nil {
		t.Fatalf("add to multiline inline mcp_servers: %v", err)
	}
	enabled := readTestFile(t, codexPath)
	if !strings.Contains(enabled, `old = { command = "old", timeout = 10.0 }, # keep comment`) {
		t.Fatalf("add altered sibling entry or comment:\n%s", enabled)
	}
	var decoded map[string]any
	if _, err := burnttoml.Decode(enabled, &decoded); err != nil {
		t.Fatalf("enabled multiline inline TOML invalid: %v\n%s", err, enabled)
	}
	servers := decoded["mcp_servers"].(map[string]any)
	if _, ok := servers["context7"]; !ok {
		t.Fatalf("context7 missing after add: %#v", servers)
	}
	if servers["old"].(map[string]any)["timeout"] != float64(10.0) {
		t.Fatalf("old timeout decoded as %#v, want 10.0", servers["old"])
	}

	if err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: false}}); err != nil {
		t.Fatalf("remove from multiline inline mcp_servers: %v", err)
	}
	disabled := readTestFile(t, codexPath)
	if !strings.Contains(disabled, `old = { command = "old", timeout = 10.0 }`) {
		t.Fatalf("remove altered untouched sibling float literal:\n%s", disabled)
	}
	if !strings.Contains(disabled, "# keep comment") {
		t.Fatalf("remove dropped inline comment:\n%s", disabled)
	}
	decoded = nil
	if _, err := burnttoml.Decode(disabled, &decoded); err != nil {
		t.Fatalf("disabled multiline inline TOML invalid: %v\n%s", err, disabled)
	}
	servers = decoded["mcp_servers"].(map[string]any)
	if _, hasContext7 := servers["context7"]; hasContext7 {
		t.Fatalf("context7 still present after remove: %#v", servers)
	}
	if _, hasOld := servers["old"]; !hasOld {
		t.Fatalf("old missing after remove: %#v", servers)
	}
}

// R2-S8: ValidateConfig must return (path, nil) for absent or valid configs and
// (path, err) for corrupt/unparseable configs including {"mcpServers": null}.
func TestValidateConfig(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()
	manager := testDualScopeManager(project, home, nil)

	// Absent file returns (path, nil).
	claudeProject := filepath.Join(project, ".mcp.json")
	if gotPath, err := manager.ValidateConfig(client.Claude, ScopeProject); err != nil || gotPath != claudeProject {
		t.Fatalf("ValidateConfig(absent) = (%q, %v), want (%q, nil)", gotPath, err, claudeProject)
	}

	// Valid JSONC returns (path, nil).
	writeTestFile(t, claudeProject, "{\n  // comment\n  \"mcpServers\": {}\n}\n")
	if gotPath, err := manager.ValidateConfig(client.Claude, ScopeProject); err != nil || gotPath != claudeProject {
		t.Fatalf("ValidateConfig(valid JSONC) = (%q, %v), want (%q, nil)", gotPath, err, claudeProject)
	}

	// {"mcpServers": null} returns (path, err).
	writeTestFile(t, claudeProject, "{\"mcpServers\": null}\n")
	if gotPath, err := manager.ValidateConfig(client.Claude, ScopeProject); err == nil || gotPath != claudeProject {
		t.Fatalf("ValidateConfig(null mcpServers) = (%q, %v), want (%q, error)", gotPath, err, claudeProject)
	}

	// Non-object server entry returns (path, err).
	writeTestFile(t, claudeProject, "{\"mcpServers\": {\"broken\": 42}}\n")
	if gotPath, err := manager.ValidateConfig(client.Claude, ScopeProject); err == nil || gotPath != claudeProject {
		t.Fatalf("ValidateConfig(non-object server) = (%q, %v), want (%q, error)", gotPath, err, claudeProject)
	}

	// Corrupt TOML and wrong-type mcp_servers return (path, err).
	codexGlobal := filepath.Join(home, ".codex", "config.toml")
	writeTestFile(t, codexGlobal, "mcp_servers = \"bad\"\n")
	if gotPath, err := manager.ValidateConfig(client.Codex, ScopeGlobal); err == nil || gotPath != codexGlobal {
		t.Fatalf("ValidateConfig(string mcp_servers) = (%q, %v), want (%q, error)", gotPath, err, codexGlobal)
	}

	writeTestFile(t, codexGlobal, "mcp_servers = [unterminated\n")
	if gotPath, err := manager.ValidateConfig(client.Codex, ScopeGlobal); err == nil || gotPath != codexGlobal {
		t.Fatalf("ValidateConfig(corrupt TOML) = (%q, %v), want (%q, error)", gotPath, err, codexGlobal)
	}

	writeTestFile(t, codexGlobal, "[mcp_servers.ok]\ncommand = \"npx\"\n")
	if gotPath, err := manager.ValidateConfig(client.Codex, ScopeGlobal); err != nil || gotPath != codexGlobal {
		t.Fatalf("ValidateConfig(valid TOML) = (%q, %v), want (%q, nil)", gotPath, err, codexGlobal)
	}

	// Unsupported scope/client returns ("", err).
	if gotPath, err := manager.ValidateConfig(client.ID("unknown"), ScopeProject); err == nil || gotPath != "" {
		t.Fatalf("ValidateConfig(unknown client) = (%q, %v), want (\"\", error)", gotPath, err)
	}
}

// R3-B3: When project and global scopes start aliased to the same file,
// splitting the alias between Prepare and Verify/Apply must fail cleanly
// instead of skipping cross-scope checks and leaving a project entry behind.
func TestSplitAliasBetweenPrepareAndApplyFailsCleanly(t *testing.T) {
	splitProjectLink := func(t *testing.T, projectCodexLink, splitConfig string) {
		t.Helper()
		if err := os.Remove(projectCodexLink); err != nil {
			t.Fatal(err)
		}
		writeTestFile(t, splitConfig, "[mcp_servers.context7]\ncommand = \"npx\"\n")
	}

	t.Run("ScopeGlobal auto-promotion detects broken symlink before Verify and Apply", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()

		globalCodexDir := filepath.Join(home, ".codex")
		if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
			t.Fatal(err)
		}
		globalConfig := filepath.Join(globalCodexDir, "config.toml")
		writeTestFile(t, globalConfig, "# shared global\n")

		projectCodexLink := filepath.Join(project, ".codex")
		if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatalf("Prepare(ScopeGlobal on alias): %v", err)
		}

		splitConfig := filepath.Join(projectCodexLink, "config.toml")
		splitProjectLink(t, projectCodexLink, splitConfig)

		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "alias changed") {
			t.Fatalf("Verify() after splitting alias = %v, want alias changed error", err)
		}
		if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "alias changed") {
			t.Fatalf("Apply() after splitting alias = %v, want alias changed error", err)
		}
		if got := readTestFile(t, globalConfig); got != "# shared global\n" {
			t.Fatalf("globalConfig modified despite broken alias:\n%s", got)
		}
	})

	t.Run("ScopeGlobal already enabled still detects broken alias in Verify", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()

		globalCodexDir := filepath.Join(home, ".codex")
		if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
			t.Fatal(err)
		}
		globalConfig := filepath.Join(globalCodexDir, "config.toml")
		writeTestFile(t, globalConfig, "[mcp_servers.context7]\ncommand = \"npx\"\n")

		projectCodexLink := filepath.Join(project, ".codex")
		if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		prepared, err := manager.Prepare([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatalf("Prepare(noop ScopeGlobal on alias): %v", err)
		}
		if len(prepared.TargetPaths()) != 1 {
			t.Fatalf("TargetPaths() = %v, want 1", prepared.TargetPaths())
		}

		splitConfig := filepath.Join(projectCodexLink, "config.toml")
		splitProjectLink(t, projectCodexLink, splitConfig)

		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "alias changed") {
			t.Fatalf("Verify() after splitting noop alias = %v, want alias changed error", err)
		}
	})

	t.Run("ScopeProject mutual exclusion detects broken alias before write", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()

		globalCodexDir := filepath.Join(home, ".codex")
		if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
			t.Fatal(err)
		}
		globalConfig := filepath.Join(globalCodexDir, "config.toml")
		writeTestFile(t, globalConfig, "# shared global\n")

		projectCodexLink := filepath.Join(project, ".codex")
		if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		manager.beforeWrite = func(string) {
			if err := os.Remove(projectCodexLink); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(projectCodexLink, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		err := manager.Apply([]Operation{{Server: "context7", Client: client.Codex, Scope: ScopeProject, Enabled: true}})
		if err == nil || !strings.Contains(err.Error(), "alias changed") {
			t.Fatalf("Apply(ScopeProject) after breaking alias beforeWrite = %v, want alias changed error", err)
		}
		if _, statErr := os.Lstat(filepath.Join(projectCodexLink, "config.toml")); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("split project config unexpectedly written: %v", statErr)
		}
		if got := readTestFile(t, globalConfig); got != "# shared global\n" {
			t.Fatalf("globalConfig modified despite broken alias:\n%s", got)
		}
	})
}

// R3-B4: Repointing a secondary unused alias pathB after the primary
// resolvedPath was written via alias A must not abort rollback when a later
// write fails.
func TestRollbackSucceedsWhenSecondaryAliasRepointedAfterWrite(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()

	globalCodexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalConfig := filepath.Join(globalCodexDir, "config.toml")
	originalCodex := "# shared original\n"
	writeTestFile(t, globalConfig, originalCodex)

	projectCodexLink := filepath.Join(project, ".codex")
	if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
		t.Fatal(err)
	}

	otherCodexDir := filepath.Join(t.TempDir(), ".codex-other")
	if err := os.MkdirAll(otherCodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	otherConfig := filepath.Join(otherCodexDir, "config.toml")
	writeTestFile(t, otherConfig, "# other untouched\n")

	manager := testDualScopeManager(project, home, map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
		"beta":  {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
	})
	manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if strings.HasSuffix(path, ".mcp.json") {
			// Primary Codex file (globalConfig) has already been written; now
			// repoint the secondary alias (<project>/.codex) as the later write fails.
			if err := os.Remove(projectCodexLink); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(otherCodexDir, projectCodexLink); err != nil {
				t.Fatal(err)
			}
			return errors.New("injected claude write failure")
		}
		return testDefaultWriteFile(path, data, mode)
	}

	err := manager.Apply([]Operation{
		{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		{Server: "beta", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		{Server: "alpha", Client: client.Claude, Scope: ScopeProject, Enabled: true},
	})
	if err == nil || !strings.Contains(err.Error(), "injected claude write failure") {
		t.Fatalf("Apply() error = %v, want injected claude write failure", err)
	}
	if strings.Contains(err.Error(), "refuse to overwrite concurrently changed config during rollback") {
		t.Fatalf("rollback aborted due to secondary alias drift: %v", err)
	}
	if got := readTestFile(t, globalConfig); got != originalCodex {
		t.Fatalf("globalConfig was not rolled back:\ngot:\n%s\nwant:\n%s", got, originalCodex)
	}
	if got := readTestFile(t, otherConfig); got != "# other untouched\n" {
		t.Fatalf("repointed otherConfig was modified:\n%s", got)
	}
}

func testDefaultWriteFile(path string, data []byte, mode os.FileMode) error {
	return NewManager("", Catalog{}, client.DefaultRegistry()).writeFile(path, data, mode)
}

// R3-S3: First-time creation via case-only aliases (config.toml vs CONFIG.toml)
// on a case-insensitive volume must verify and apply cleanly without failing
// exact-string comparison against the uncreated leaf casing.
func TestCaseOnlyAliasFirstTimeCreationVerifyAndApply(t *testing.T) {
	base := t.TempDir()
	if !isCaseInsensitiveDir(t, base) {
		t.Skip("filesystem is case-sensitive")
	}

	project := filepath.Join(base, "Project")
	if err := os.MkdirAll(project, 0o755); err != nil {
		t.Fatal(err)
	}
	upperClient := client.ID("codex-upper")
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		upperClient: {
			ProjectMCPFile:   ".codex/CONFIG.toml",
			ProjectMCPFormat: client.MCPCodexTOML,
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	manager := NewManager(project, Catalog{Servers: map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
		"beta":  {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
	}}, registry)

	prepared, err := manager.Prepare([]Operation{
		{Server: "alpha", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		{Server: "beta", Client: upperClient, Scope: ScopeProject, Enabled: true},
	})
	if err != nil {
		t.Fatalf("Prepare(case-only first-time aliases): %v", err)
	}
	if len(prepared.TargetPaths()) != 1 {
		t.Fatalf("TargetPaths() = %v, want 1 merged plan", prepared.TargetPaths())
	}
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(case-only first-time aliases): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(case-only first-time aliases): %v", err)
	}

	for _, name := range []string{"alpha", "beta"} {
		if state, err := manager.StateAt(name, client.Codex, ScopeProject); err != nil || state != StateEnabled {
			t.Fatalf("%s state = %q, %v; want enabled", name, state, err)
		}
	}

	// Verify rollback of newly-created case-only alias file also succeeds cleanly.
	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(case-only first-time aliases): %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(project, ".codex", "config.toml")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("config still exists after rollback: %v", statErr)
	}

	// Verify symlink repointing on the case-only alias between Prepare and Verify is still caught.
	prepared2, err := manager.Prepare([]Operation{
		{Server: "alpha", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		{Server: "beta", Client: upperClient, Scope: ScopeProject, Enabled: true},
	})
	if err != nil {
		t.Fatalf("Prepare(second case-only batch): %v", err)
	}
	if err := os.MkdirAll(filepath.Join(project, ".codex"), 0o755); err != nil {
		t.Fatal(err)
	}
	decoy := filepath.Join(t.TempDir(), "decoy.toml")
	if err := os.Symlink(decoy, filepath.Join(project, ".codex", "CONFIG.toml")); err != nil {
		t.Fatal(err)
	}
	if err := prepared2.Verify(); err == nil || !strings.Contains(err.Error(), "now leads to") {
		t.Fatalf("Verify(repointed case-only symlink) = %v, want target drift error", err)
	}
}

// R3-S5: Commented TOML inline mcp_servers deletions must not emit overlapping
// splices, leave stray commas before/after comments, or swallow comments inside
// multi-member deleted runs.
func TestCodexTOMLInlineTableCommentedDeletions(t *testing.T) {
	servers := map[string]Server{
		"alpha":  {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
		"beta":   {Name: "beta", Transport: TransportStdio, Command: "beta-bin"},
		"gamma":  {Name: "gamma", Transport: TransportStdio, Command: "gamma-bin"},
		"keep":   {Name: "keep", Transport: TransportStdio, Command: "keep-bin"},
		"keep2":  {Name: "keep2", Transport: TransportStdio, Command: "keep2-bin"},
		"added":  {Name: "added", Transport: TransportStdio, Command: "added-bin"},
		"added2": {Name: "added2", Transport: TransportStdio, Command: "added2-bin"},
	}

	assertValidServers := func(t *testing.T, content string, wantServers []string, wantComments []string) {
		t.Helper()
		var decoded map[string]any
		if _, err := burnttoml.Decode(content, &decoded); err != nil {
			t.Fatalf("rendered TOML invalid: %v\n%s", err, content)
		}
		gotServers, _ := decoded["mcp_servers"].(map[string]any)
		if len(gotServers) != len(wantServers) {
			t.Fatalf("mcp_servers keys = %#v, want %v\n%s", gotServers, wantServers, content)
		}
		for _, name := range wantServers {
			if _, ok := gotServers[name]; !ok {
				t.Fatalf("missing expected server %q in:\n%s", name, content)
			}
		}
		for _, comment := range wantComments {
			if !strings.Contains(content, comment) {
				t.Fatalf("lost comment %q in:\n%s", comment, content)
			}
		}
	}

	t.Run("(a) kept==0 with comment between 2 deleted members", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		writeTestFile(t, codexPath, "mcp_servers = {\n  alpha = { command = \"alpha-bin\" },\n  # between alpha and beta\n  beta = { command = \"beta-bin\" },\n}\n")

		manager := testDualScopeManager("", home, servers)
		if err := manager.Apply([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "beta", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
		}); err != nil {
			t.Fatalf("disable all commented inline members: %v", err)
		}
		assertValidServers(t, readTestFile(t, codexPath), nil, []string{"# between alpha and beta"})
	})

	t.Run("(b) 1 member with comment before trailing comma", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		writeTestFile(t, codexPath, "mcp_servers = {\n  alpha = { command = \"alpha-bin\" } # comment before comma\n  ,\n}\n")

		manager := testDualScopeManager("", home, servers)
		if err := manager.Apply([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
		}); err != nil {
			t.Fatalf("disable member with comment before trailing comma: %v", err)
		}
		got := readTestFile(t, codexPath)
		assertValidServers(t, got, nil, []string{"# comment before comma"})
		if strings.Contains(got, ",") {
			t.Fatalf("stray comma left behind:\n%s", got)
		}
	})

	t.Run("(c) multi-member contiguous run with internal comment", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		writeTestFile(t, codexPath, "mcp_servers = {\n  keep = { command = \"keep-bin\" },\n  alpha = { command = \"alpha-bin\" },\n  # inside deleted run\n  beta = { command = \"beta-bin\" },\n}\n")

		manager := testDualScopeManager("", home, servers)
		if err := manager.Apply([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "beta", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
		}); err != nil {
			t.Fatalf("disable contiguous tail run with internal comment: %v", err)
		}
		assertValidServers(t, readTestFile(t, codexPath), []string{"keep"}, []string{"# inside deleted run"})
	})

	t.Run("(c2) middle multi-member contiguous run with internal comment", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		writeTestFile(t, codexPath, "mcp_servers = {\n  keep = { command = \"keep-bin\" },\n  alpha = { command = \"alpha-bin\" },\n  # middle run comment\n  beta = { command = \"beta-bin\" },\n  keep2 = { command = \"keep2-bin\" },\n}\n")

		manager := testDualScopeManager("", home, servers)
		if err := manager.Apply([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "beta", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
		}); err != nil {
			t.Fatalf("disable contiguous middle run with internal comment: %v", err)
		}
		assertValidServers(t, readTestFile(t, codexPath), []string{"keep", "keep2"}, []string{"# middle run comment"})
	})

	t.Run("(d) mixed add and remove with comments", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		writeTestFile(t, codexPath, "mcp_servers = {\n  # header\n  alpha = { command = \"alpha-bin\" } # alpha comment\n  ,\n  keep = { command = \"keep-bin\" },\n  # before beta\n  beta = { command = \"beta-bin\" },\n  # between beta and gamma\n  gamma = { command = \"gamma-bin\" } # before trailing comma\n  ,\n}\n")

		manager := testDualScopeManager("", home, servers)
		if err := manager.Apply([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "beta", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "gamma", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "added", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
			{Server: "added2", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		}); err != nil {
			t.Fatalf("mixed add/remove with comments: %v", err)
		}
		assertValidServers(
			t,
			readTestFile(t, codexPath),
			[]string{"keep", "added", "added2"},
			[]string{"# header", "# alpha comment", "# before beta", "# between beta and gamma", "# before trailing comma"},
		)
	})

	t.Run("(d2) replace all deleted commented members with new item", func(t *testing.T) {
		home := t.TempDir()
		codexPath := filepath.Join(home, ".codex", "config.toml")
		writeTestFile(t, codexPath, "mcp_servers = {\n  alpha = { command = \"alpha-bin\" },\n  # keep comment\n  beta = { command = \"beta-bin\" } # before trailing comma\n  ,\n}\n")

		manager := testDualScopeManager("", home, servers)
		if err := manager.Apply([]Operation{
			{Server: "alpha", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "beta", Client: client.Codex, Scope: ScopeGlobal, Enabled: false},
			{Server: "added", Client: client.Codex, Scope: ScopeGlobal, Enabled: true},
		}); err != nil {
			t.Fatalf("replace all deleted commented members: %v", err)
		}
		assertValidServers(
			t,
			readTestFile(t, codexPath),
			[]string{"added"},
			[]string{"# keep comment", "# before trailing comma"},
		)
	})
}

// R4-B3: PreparedApply.Apply must re-verify verifyOnly opposite-scope plans on
// every write-loop iteration (and after committing) so an external opposite-scope
// mutation mid-Apply is caught and rolls back earlier writes.
func TestApplyVerifiesVerifyOnlyOppositeScopeMidLoop(t *testing.T) {
	t.Run("beforeWrite creates opposite-scope config before second write", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		globalClaudePath := filepath.Join(home, ".claude.json")
		projectClaudePath := filepath.Join(project, ".mcp.json")
		projectCodexPath := filepath.Join(project, ".codex", "config.toml")

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		writes := 0
		manager.beforeWrite = func(string) {
			writes++
			if writes == 2 {
				writeTestFile(t, globalClaudePath, "{\n  \"mcpServers\": {\n    \"context7\": {\n      \"command\": \"npx\"\n    }\n  }\n}\n")
			}
		}

		err := manager.Apply([]Operation{
			{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true},
			{Server: "context7", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		})
		if err == nil || !strings.Contains(err.Error(), "MCP config changed during operation") {
			t.Fatalf("Apply() error = %v, want verifyOnly opposite-scope change error", err)
		}
		if _, statErr := os.Lstat(projectClaudePath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("projectClaudePath was not rolled back: %v", statErr)
		}
		if _, statErr := os.Lstat(projectCodexPath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("projectCodexPath should not have been written: %v", statErr)
		}
	})

	t.Run("single write catches opposite-scope mutation during write", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		globalClaudePath := filepath.Join(home, ".claude.json")
		projectClaudePath := filepath.Join(project, ".mcp.json")

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if err := testDefaultWriteFile(path, data, mode); err != nil {
				return err
			}
			writeTestFile(t, globalClaudePath, "{}\n")
			return nil
		}

		err := manager.Apply([]Operation{
			{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true},
		})
		if err == nil || !strings.Contains(err.Error(), "MCP config changed during operation") {
			t.Fatalf("Apply() error = %v, want post-write verifyOnly change error", err)
		}
		if _, statErr := os.Lstat(projectClaudePath); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("projectClaudePath was not rolled back after post-write verify failure: %v", statErr)
		}
	})
}

// R4-B4: Repointing the primary requestedPath symlink after resolvedPath was
// written must not block rollback of resolvedPath when a subsequent write fails.
func TestRollbackSucceedsWhenPrimaryRequestedSymlinkRepointedAfterWrite(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()

	globalCodexDir := filepath.Join(home, ".codex")
	if err := os.MkdirAll(globalCodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	globalConfig := filepath.Join(globalCodexDir, "config.toml")
	originalCodex := "# shared original\n"
	writeTestFile(t, globalConfig, originalCodex)

	// Project .codex symlinks to globalCodexDir, so a ScopeProject Codex
	// operation has requestedPath=<project>/.codex/config.toml and
	// resolvedPath=<home>/.codex/config.toml.
	projectCodexLink := filepath.Join(project, ".codex")
	if err := os.Symlink(globalCodexDir, projectCodexLink); err != nil {
		t.Fatal(err)
	}

	otherCodexDir := filepath.Join(t.TempDir(), ".codex-other")
	if err := os.MkdirAll(otherCodexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	otherConfig := filepath.Join(otherCodexDir, "config.toml")
	writeTestFile(t, otherConfig, "# other untouched\n")

	manager := testDualScopeManager(project, home, map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
	})
	manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
		if strings.HasSuffix(path, ".mcp.json") {
			// Primary Codex file (globalConfig) has already been written; now
			// repoint the primary requestedPath parent symlink (<project>/.codex)
			// as the later Claude write fails.
			if err := os.Remove(projectCodexLink); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(otherCodexDir, projectCodexLink); err != nil {
				t.Fatal(err)
			}
			return errors.New("injected claude write failure")
		}
		return testDefaultWriteFile(path, data, mode)
	}

	err := manager.Apply([]Operation{
		{Server: "alpha", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		{Server: "alpha", Client: client.Claude, Scope: ScopeProject, Enabled: true},
	})
	if err == nil || !strings.Contains(err.Error(), "injected claude write failure") {
		t.Fatalf("Apply() error = %v, want injected claude write failure", err)
	}
	if strings.Contains(err.Error(), "refuse to overwrite concurrently changed config during rollback") {
		t.Fatalf("rollback aborted due to requestedPath alias drift: %v", err)
	}
	if got := readTestFile(t, globalConfig); got != originalCodex {
		t.Fatalf("globalConfig was not rolled back:\ngot:\n%s\nwant:\n%s", got, originalCodex)
	}
	if got := readTestFile(t, otherConfig); got != "# other untouched\n" {
		t.Fatalf("repointed otherConfig was modified:\n%s", got)
	}
}

// R4-S1: Appending to a single-line inline TOML table with space before comma
// and a trailing comma must not emit a double comma ",,".
func TestCodexTOMLInlineTableSpaceBeforeCommaAndTrailingCommaAppend(t *testing.T) {
	servers := map[string]Server{
		"a": {Name: "a", Transport: TransportStdio, Command: "a"},
		"b": {Name: "b", Transport: TransportStdio, Command: "b"},
		"c": {Name: "c", Transport: TransportStdio, Command: "c"},
	}

	for _, tc := range []struct {
		name  string
		input string
		add   []string
		want  []string
	}{
		{
			name:  "single member with space before trailing comma",
			input: "mcp_servers = { a = { command = \"a\" } , }\n",
			add:   []string{"b"},
			want:  []string{"a", "b"},
		},
		{
			name:  "two members with space before comma and trailing comma",
			input: "mcp_servers = { a = { command = \"a\" } , b = { command = \"b\" } , }\n",
			add:   []string{"c"},
			want:  []string{"a", "b", "c"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			codexPath := filepath.Join(home, ".codex", "config.toml")
			writeTestFile(t, codexPath, tc.input)

			manager := testDualScopeManager("", home, servers)
			var ops []Operation
			for _, name := range tc.add {
				ops = append(ops, Operation{Server: name, Client: client.Codex, Scope: ScopeGlobal, Enabled: true})
			}
			if err := manager.Apply(ops); err != nil {
				t.Fatalf("Apply(append %v): %v", tc.add, err)
			}
			got := readTestFile(t, codexPath)
			if strings.Contains(got, ",,") {
				t.Fatalf("double comma emitted:\n%s", got)
			}
			var decoded map[string]any
			if _, err := burnttoml.Decode(got, &decoded); err != nil {
				t.Fatalf("rendered TOML invalid: %v\n%s", err, got)
			}
			gotServers, _ := decoded["mcp_servers"].(map[string]any)
			if len(gotServers) != len(tc.want) {
				t.Fatalf("mcp_servers = %#v, want keys %v\n%s", gotServers, tc.want, got)
			}
			for _, key := range tc.want {
				if _, ok := gotServers[key]; !ok {
					t.Fatalf("missing key %q in %s", key, got)
				}
			}

			// Clean remove roundtrip of added server(s).
			var removeOps []Operation
			for _, name := range tc.add {
				removeOps = append(removeOps, Operation{Server: name, Client: client.Codex, Scope: ScopeGlobal, Enabled: false})
			}
			if err := manager.Apply(removeOps); err != nil {
				t.Fatalf("Apply(remove %v): %v", tc.add, err)
			}
			afterRemove := readTestFile(t, codexPath)
			var decodedAfter map[string]any
			if _, err := burnttoml.Decode(afterRemove, &decodedAfter); err != nil {
				t.Fatalf("TOML invalid after remove roundtrip: %v\n%s", err, afterRemove)
			}
		})
	}
}

// R4-S2: Manager.StateAt(ScopeProject) must return project StateConflict
// immediately without failing on an unparseable global MCP config.
func TestStateAtProjectConflictNotHiddenByCorruptGlobalConfig(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()

	writeTestFile(t, filepath.Join(project, ".mcp.json"), "{\n  \"mcpServers\": {\n    \"context7\": {\n      \"command\": \"other-cmd\"\n    }\n  }\n}\n")
	writeTestFile(t, filepath.Join(home, ".claude.json"), "{broken global json")

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		"other":    {Name: "other", Transport: TransportStdio, Command: "other"},
	})

	state, err := manager.StateAt("context7", client.Claude, ScopeProject)
	if err != nil {
		t.Fatalf("StateAt(project conflict with corrupt global) error = %v, want nil", err)
	}
	if state != StateConflict {
		t.Fatalf("StateAt(project conflict) = %q, want %q", state, StateConflict)
	}

	// Non-conflicting server still reports global config parse error.
	if _, err := manager.StateAt("other", client.Claude, ScopeProject); err == nil {
		t.Fatal("StateAt(project disabled with corrupt global) unexpectedly succeeded")
	}
}

// R5-B5(a): Post-merge batch mutual exclusion must catch cases where another
// client's project operation in the same batch mutates a file shared with a
// client's global config.
func TestBatchPostMergeMutualExclusionSharedFileBetweenClients(t *testing.T) {
	alphaClient := client.ID("alpha")
	betaClient := client.ID("beta")
	newAlphaBetaManager := func(t *testing.T, project, home string) Manager {
		t.Helper()
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			alphaClient: {
				ProjectMCPFile:   ".alpha.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".alpha-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
			betaClient: {
				ProjectMCPFile:   ".beta/mcp.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".beta-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		return NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		}}, registry)
	}

	t.Run("project enables on two clients where beta project aliases alpha global", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		globalAlpha := filepath.Join(home, ".alpha-global.json")
		projectAlpha := filepath.Join(project, ".alpha.json")
		projectBetaDir := filepath.Join(project, ".beta")
		if err := os.MkdirAll(projectBetaDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(globalAlpha, filepath.Join(projectBetaDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)

		err := manager.Apply([]Operation{
			{Server: "context7", Client: alphaClient, Scope: ScopeProject, Enabled: true},
			{Server: "context7", Client: betaClient, Scope: ScopeProject, Enabled: true},
		})
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Apply() error = %v, want ConflictError mentioning globally configured", err)
		}
		if _, statErr := os.Lstat(projectAlpha); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("project .alpha.json was created despite post-merge conflict: %v", statErr)
		}
		if _, statErr := os.Lstat(globalAlpha); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("global .alpha-global.json was created despite post-merge conflict: %v", statErr)
		}
	})

	t.Run("atomic demote of alpha while beta project re-adds to shared alpha global", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		globalAlpha := filepath.Join(home, ".alpha-global.json")
		origGlobal := "{\n  \"mcpServers\": {\n    \"context7\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\"\n    }\n  }\n}\n"
		writeTestFile(t, globalAlpha, origGlobal)
		projectBetaDir := filepath.Join(project, ".beta")
		if err := os.MkdirAll(projectBetaDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(globalAlpha, filepath.Join(projectBetaDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)

		err := manager.Apply([]Operation{
			{Server: "context7", Client: alphaClient, Scope: ScopeGlobal, Enabled: false},
			{Server: "context7", Client: alphaClient, Scope: ScopeProject, Enabled: true},
			{Server: "context7", Client: betaClient, Scope: ScopeProject, Enabled: true},
		})
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Apply() error = %v, want ConflictError mentioning globally configured", err)
		}
		if got := readTestFile(t, globalAlpha); got != origGlobal {
			t.Fatalf("globalAlpha was mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, origGlobal)
		}
	})
}

// R5-B5(b): Global auto-promotion must verify dependency plans even when the
// global plan initially matches (no-op) or was already committed earlier in the
// same Apply write loop.
func TestGlobalAutoPromotionVerifiesDependencyPlans(t *testing.T) {
	t.Run("no-op global plan deleted externally before project auto-promotion write", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		globalClaude := filepath.Join(home, ".claude.json")
		projectClaude := filepath.Join(project, ".mcp.json")
		entry := "{\n  \"mcpServers\": {\n    \"context7\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\"\n    }\n  }\n}\n"
		writeTestFile(t, globalClaude, entry)
		writeTestFile(t, projectClaude, entry)

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		manager.beforeWrite = func(path string) {
			if path == projectClaude {
				_ = os.Remove(globalClaude)
			}
		}

		err := manager.Apply([]Operation{
			{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		})
		if err == nil || !strings.Contains(err.Error(), "MCP config changed during operation") {
			t.Fatalf("Apply() error = %v, want MCP config changed during operation", err)
		}
		if got := readTestFile(t, projectClaude); got != entry {
			t.Fatalf("projectClaude was modified despite global deletion:\ngot:\n%s\nwant:\n%s", got, entry)
		}
	})

	t.Run("committed global plan deleted externally before project auto-promotion write", func(t *testing.T) {
		base := t.TempDir()
		home := filepath.Join(base, "a-home")
		project := filepath.Join(base, "z-project")
		globalClaude := filepath.Join(home, ".claude.json")
		projectClaude := filepath.Join(project, ".mcp.json")
		entry := "{\n  \"mcpServers\": {\n    \"context7\": {\n      \"type\": \"stdio\",\n      \"command\": \"npx\"\n    }\n  }\n}\n"
		writeTestFile(t, globalClaude, "{\n  \"mcpServers\": {}\n}\n")
		writeTestFile(t, projectClaude, entry)

		manager := testDualScopeManager(project, home, map[string]Server{
			"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
		})
		manager.beforeWrite = func(path string) {
			if path == projectClaude {
				_ = os.Remove(globalClaude)
			}
		}

		err := manager.Apply([]Operation{
			{Server: "context7", Client: client.Claude, Scope: ScopeGlobal, Enabled: true},
		})
		if err == nil || !strings.Contains(err.Error(), "MCP config changed during operation") {
			t.Fatalf("Apply() error = %v, want MCP config changed during operation", err)
		}
		if got := readTestFile(t, projectClaude); got != entry {
			t.Fatalf("projectClaude was modified despite committed global deletion:\ngot:\n%s\nwant:\n%s", got, entry)
		}
	})
}

// R5-B6: writtenMode must record NormalizePerm(mode) rather than post-rename
// os.Stat, so an external chmod immediately after atomicfile.Write is detected
// as mode drift on rollback instead of silently overwritten.
func TestWriteModeUsesNormalizedModeAndDetectsPostWriteChmodOnRollback(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX chmod 0600 vs 0644 distinction requires non-Windows")
	}

	project := t.TempDir()
	home := t.TempDir()
	projectCodex := filepath.Join(project, ".codex", "config.toml")
	writeTestFile(t, projectCodex, "# original\n")
	if err := os.Chmod(projectCodex, 0o644); err != nil {
		t.Fatal(err)
	}

	manager := testDualScopeManager(project, home, map[string]Server{
		"context7": {Name: "context7", Transport: TransportStdio, Command: "npx"},
	})
	manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
		// .codex/config.toml sorts before .mcp.json so it commits first.
		if strings.HasSuffix(path, "config.toml") {
			if err := testDefaultWriteFile(path, data, mode); err != nil {
				return err
			}
			// Simulate external chmod right after atomicfile.Write renames the file.
			return os.Chmod(path, 0o600)
		}
		return errors.New("injected claude failure")
	}

	err := manager.Apply([]Operation{
		{Server: "context7", Client: client.Codex, Scope: ScopeProject, Enabled: true},
		{Server: "context7", Client: client.Claude, Scope: ScopeProject, Enabled: true},
	})
	if err == nil || !strings.Contains(err.Error(), "refuse to overwrite concurrently changed config during rollback") {
		t.Fatalf("Apply() error = %v, want rollback refusal on post-write chmod drift", err)
	}
	info, statErr := os.Stat(projectCodex)
	if statErr != nil {
		t.Fatal(statErr)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("externally chmodded mode = %#o, want 0600 preserved", info.Mode().Perm())
	}
}

// R6-B1: When alpha.project and beta.global share the same physical file
// (initially containing srv), enabling global srv on both alpha and beta must
// detect the post-merge global+project conflict on alpha and reject the batch
// with ConflictError and zero writes instead of auto-promoting and re-adding.
func TestBatchGlobalEnablesRejectAliasedProjectReAdd(t *testing.T) {
	alphaClient := client.ID("alpha")
	betaClient := client.ID("beta")
	newAlphaBetaManager := func(t *testing.T, project, home string) Manager {
		t.Helper()
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			alphaClient: {
				ProjectMCPFile:   ".alpha/mcp.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".alpha-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
			betaClient: {
				ProjectMCPFile:   ".beta.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".beta-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		return NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		}}, registry)
	}

	t.Run("shared file initially contains srv and both global enables run together", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		sharedFile := filepath.Join(home, ".beta-global.json")
		origShared := "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n"
		writeTestFile(t, sharedFile, origShared)
		alphaProjectDir := filepath.Join(project, ".alpha")
		if err := os.MkdirAll(alphaProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(sharedFile, filepath.Join(alphaProjectDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)
		alphaGlobal := filepath.Join(home, ".alpha-global.json")

		err := manager.Apply([]Operation{
			{Server: "srv", Client: alphaClient, Scope: ScopeGlobal, Enabled: true},
			{Server: "srv", Client: betaClient, Scope: ScopeGlobal, Enabled: true},
		})
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Apply() error = %v, want ConflictError mentioning globally configured", err)
		}
		if _, statErr := os.Lstat(alphaGlobal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("alpha global config created despite conflict: %v", statErr)
		}
		if got := readTestFile(t, sharedFile); got != origShared {
			t.Fatalf("shared file mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, origShared)
		}
	})

	t.Run("alpha global enable + beta project enable where alpha.project aliases beta.project", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		sharedProject := filepath.Join(project, ".beta.json")
		origShared := "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n"
		writeTestFile(t, sharedProject, origShared)
		alphaProjectDir := filepath.Join(project, ".alpha")
		if err := os.MkdirAll(alphaProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(sharedProject, filepath.Join(alphaProjectDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)
		alphaGlobal := filepath.Join(home, ".alpha-global.json")

		err := manager.Apply([]Operation{
			{Server: "srv", Client: alphaClient, Scope: ScopeGlobal, Enabled: true},
			{Server: "srv", Client: betaClient, Scope: ScopeProject, Enabled: true},
		})
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Apply() error = %v, want ConflictError mentioning globally configured", err)
		}
		if _, statErr := os.Lstat(alphaGlobal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("alpha global config created despite conflict: %v", statErr)
		}
		if got := readTestFile(t, sharedProject); got != origShared {
			t.Fatalf("shared project file mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, origShared)
		}
	})
}

// R7-B1 & R7-S2: When beta.project aliases alpha.global (initially holding srv):
//   - R7-B1: enabling global srv on both alpha and beta must fail with
//     *ConflictError and zero writes (never silently auto-promoting/deleting alpha.global).
//   - R7-S2: enabling alpha.project + disabling beta.project must succeed cleanly
//     once mutual exclusion is evaluated post-merge over the final planned docs.
func TestBatchBetaProjectAliasesAlphaGlobalR7(t *testing.T) {
	alphaClient := client.ID("alpha")
	betaClient := client.ID("beta")
	newAlphaBetaManager := func(t *testing.T, project, home string) Manager {
		t.Helper()
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			alphaClient: {
				ProjectMCPFile:   ".alpha.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".alpha-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
			betaClient: {
				ProjectMCPFile:   ".beta/mcp.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".beta-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		return NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		}}, registry)
	}

	setupShared := func(t *testing.T) (project, home, alphaGlobal, alphaProject, betaGlobal string, origShared string, manager Manager) {
		t.Helper()
		project = t.TempDir()
		home = t.TempDir()
		alphaGlobal = filepath.Join(home, ".alpha-global.json")
		alphaProject = filepath.Join(project, ".alpha.json")
		betaGlobal = filepath.Join(home, ".beta-global.json")
		origShared = "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n"
		writeTestFile(t, alphaGlobal, origShared)
		betaProjectDir := filepath.Join(project, ".beta")
		if err := os.MkdirAll(betaProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(alphaGlobal, filepath.Join(betaProjectDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}
		manager = newAlphaBetaManager(t, project, home)
		return project, home, alphaGlobal, alphaProject, betaGlobal, origShared, manager
	}

	t.Run("R7-B1 dual global enable rejects auto-promotion retirement of shared alpha global", func(t *testing.T) {
		_, _, alphaGlobal, _, betaGlobal, origShared, manager := setupShared(t)

		err := manager.Apply([]Operation{
			{Server: "srv", Client: alphaClient, Scope: ScopeGlobal, Enabled: true},
			{Server: "srv", Client: betaClient, Scope: ScopeGlobal, Enabled: true},
		})
		var conflict *ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("Apply() error = %v, want ConflictError", err)
		}
		if _, statErr := os.Lstat(betaGlobal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("beta global config created despite conflict: %v", statErr)
		}
		if got := readTestFile(t, alphaGlobal); got != origShared {
			t.Fatalf("alpha global config mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, origShared)
		}
	})

	t.Run("R7-S2 cross-client demotion enables alpha project while disabling aliased beta project", func(t *testing.T) {
		_, _, alphaGlobal, alphaProject, _, _, manager := setupShared(t)

		if err := manager.Apply([]Operation{
			{Server: "srv", Client: alphaClient, Scope: ScopeProject, Enabled: true},
			{Server: "srv", Client: betaClient, Scope: ScopeProject, Enabled: false},
		}); err != nil {
			t.Fatalf("Apply(cross-client demotion) failed: %v", err)
		}
		if state, err := manager.StateAt("srv", alphaClient, ScopeProject); err != nil || state != StateEnabled {
			t.Fatalf("alpha project state = %q, %v; want enabled", state, err)
		}
		if state, err := manager.StateAt("srv", alphaClient, ScopeGlobal); err != nil || state != StateDisabled {
			t.Fatalf("alpha global state = %q, %v; want disabled", state, err)
		}
		if got := readTestFile(t, alphaProject); !strings.Contains(got, `"srv"`) {
			t.Fatalf("alpha project config missing srv:\n%s", got)
		}
		if got := readTestFile(t, alphaGlobal); strings.Contains(got, `"srv"`) {
			t.Fatalf("alpha global config still contains srv after demotion:\n%s", got)
		}
	})

	t.Run("R7-B1 contradicting alpha global enable and beta project disable fails with ConflictError", func(t *testing.T) {
		_, _, alphaGlobal, _, _, origShared, manager := setupShared(t)

		err := manager.Apply([]Operation{
			{Server: "srv", Client: alphaClient, Scope: ScopeGlobal, Enabled: true},
			{Server: "srv", Client: betaClient, Scope: ScopeProject, Enabled: false},
		})
		var conflict *ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("Apply() error = %v, want ConflictError", err)
		}
		if got := readTestFile(t, alphaGlobal); got != origShared {
			t.Fatalf("alpha global config mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, origShared)
		}
	})
}

// R7-B4: Catalog read/write through a dangling directory symlink
// (mcp/mcp.json -> future/) must fail cleanly without creating "future" as a
// regular file.
func TestCatalogRejectsDanglingDirectorySymlink(t *testing.T) {
	root := t.TempDir()
	mcpDir := filepath.Join(root, "mcp")
	if err := os.MkdirAll(mcpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	catalogPath := filepath.Join(mcpDir, "mcp.json")
	futureTarget := filepath.Join(mcpDir, "future")
	if err := os.Symlink("future"+string(filepath.Separator), catalogPath); err != nil {
		t.Fatal(err)
	}

	err := AddServer(catalogPath, Server{Name: "srv", Transport: TransportStdio, Command: "srv-bin"})
	if err == nil || !strings.Contains(err.Error(), "not a regular file") {
		t.Fatalf("AddServer(mcp.json -> future/) error = %v, want not a regular file error", err)
	}
	if _, statErr := os.Lstat(futureTarget); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("future target was created as %v, want non-existent", statErr)
	}
	if _, loadErr := LoadCatalog(catalogPath); loadErr == nil {
		t.Fatal("LoadCatalog(mcp.json -> future/) unexpectedly succeeded")
	}
}

// R8-B1: Alias validation and locking must cover ALL registered CapabilityMCP
// clients, including non-batch clients whose config files alias a batch target.
func TestAliasedNonBatchClientR8B1(t *testing.T) {
	alphaClient := client.ID("alpha")
	betaClient := client.ID("beta")
	newAlphaBetaManager := func(t *testing.T, project, home string) Manager {
		t.Helper()
		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			alphaClient: {
				ProjectMCPFile:   ".alpha.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".alpha-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
			betaClient: {
				ProjectMCPFile:   ".beta/mcp.json",
				ProjectMCPFormat: client.MCPClaudeJSON,
				UserMCPFile:      ".beta-global.json",
				UserMCPFormat:    client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		return NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		}}, registry)
	}

	srvJSON := "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n"

	t.Run("beta.project == alpha.global with srv only in alpha.project rejects beta project enable", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		alphaGlobal := filepath.Join(home, ".alpha-global.json")
		alphaProject := filepath.Join(project, ".alpha.json")
		writeTestFile(t, alphaProject, srvJSON)

		betaProjectDir := filepath.Join(project, ".beta")
		if err := os.MkdirAll(betaProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(alphaGlobal, filepath.Join(betaProjectDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)
		ops := []Operation{{Server: "srv", Client: betaClient, Scope: ScopeProject, Enabled: true}}

		lockPaths, err := manager.TargetPathsForOps(ops)
		if err != nil {
			t.Fatalf("TargetPathsForOps: %v", err)
		}
		foundAlphaProject := false
		for _, p := range lockPaths {
			if p == filepath.Clean(alphaProject) {
				foundAlphaProject = true
				break
			}
		}
		if !foundAlphaProject {
			t.Fatalf("TargetPathsForOps = %v, missing aliased non-batch opposite scope %s", lockPaths, alphaProject)
		}

		err = manager.Apply(ops)
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Apply() error = %v, want ConflictError mentioning globally configured", err)
		}
		if _, statErr := os.Lstat(alphaGlobal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("alphaGlobal was created despite conflict: %v", statErr)
		}
		if got := readTestFile(t, alphaProject); got != srvJSON {
			t.Fatalf("alphaProject modified despite conflict:\ngot:\n%s\nwant:\n%s", got, srvJSON)
		}
	})

	t.Run("alpha.global == beta.project holding srv rejects beta global enable without deleting alpha.global", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		alphaGlobal := filepath.Join(home, ".alpha-global.json")
		alphaProject := filepath.Join(project, ".alpha.json")
		betaGlobal := filepath.Join(home, ".beta-global.json")
		writeTestFile(t, alphaGlobal, srvJSON)

		betaProjectDir := filepath.Join(project, ".beta")
		if err := os.MkdirAll(betaProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(alphaGlobal, filepath.Join(betaProjectDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)
		ops := []Operation{{Server: "srv", Client: betaClient, Scope: ScopeGlobal, Enabled: true}}

		lockPaths, err := manager.TargetPathsForOps(ops)
		if err != nil {
			t.Fatalf("TargetPathsForOps: %v", err)
		}
		foundAlphaProject := false
		for _, p := range lockPaths {
			if p == filepath.Clean(alphaProject) {
				foundAlphaProject = true
				break
			}
		}
		if !foundAlphaProject {
			t.Fatalf("TargetPathsForOps = %v, missing aliased non-batch opposite scope %s", lockPaths, alphaProject)
		}

		err = manager.Apply(ops)
		var conflict *ConflictError
		if !errors.As(err, &conflict) {
			t.Fatalf("Apply() error = %v, want ConflictError", err)
		}
		if _, statErr := os.Lstat(betaGlobal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("betaGlobal was created despite conflict: %v", statErr)
		}
		if got := readTestFile(t, alphaGlobal); got != srvJSON {
			t.Fatalf("alphaGlobal was mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, srvJSON)
		}
	})

	t.Run("beta.global == alpha.project with srv in alpha.global rejects beta global enable", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		alphaGlobal := filepath.Join(home, ".alpha-global.json")
		alphaProject := filepath.Join(project, ".alpha.json")
		betaGlobal := filepath.Join(home, ".beta-global.json")
		writeTestFile(t, alphaGlobal, srvJSON)
		if err := os.Symlink(alphaProject, betaGlobal); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)
		ops := []Operation{{Server: "srv", Client: betaClient, Scope: ScopeGlobal, Enabled: true}}

		lockPaths, err := manager.TargetPathsForOps(ops)
		if err != nil {
			t.Fatalf("TargetPathsForOps: %v", err)
		}
		foundAlphaGlobal := false
		for _, p := range lockPaths {
			if p == filepath.Clean(alphaGlobal) {
				foundAlphaGlobal = true
				break
			}
		}
		if !foundAlphaGlobal {
			t.Fatalf("TargetPathsForOps = %v, missing aliased non-batch opposite scope %s", lockPaths, alphaGlobal)
		}

		err = manager.Apply(ops)
		var conflict *ConflictError
		if !errors.As(err, &conflict) || !strings.Contains(err.Error(), "globally configured") {
			t.Fatalf("Apply() error = %v, want ConflictError mentioning globally configured", err)
		}
		if _, statErr := os.Lstat(alphaProject); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("alphaProject was created despite conflict: %v", statErr)
		}
		if got := readTestFile(t, alphaGlobal); got != srvJSON {
			t.Fatalf("alphaGlobal was mutated despite conflict:\ngot:\n%s\nwant:\n%s", got, srvJSON)
		}
	})

	t.Run("beta.project == alpha.global records verifyOnly sentinel on non-batch alpha.project", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		alphaGlobal := filepath.Join(home, ".alpha-global.json")
		alphaProject := filepath.Join(project, ".alpha.json")

		betaProjectDir := filepath.Join(project, ".beta")
		if err := os.MkdirAll(betaProjectDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(alphaGlobal, filepath.Join(betaProjectDir, "mcp.json")); err != nil {
			t.Fatal(err)
		}

		manager := newAlphaBetaManager(t, project, home)
		prepared, err := manager.Prepare([]Operation{{Server: "srv", Client: betaClient, Scope: ScopeProject, Enabled: true}})
		if err != nil {
			t.Fatalf("Prepare(beta project when alpha.project absent): %v", err)
		}

		// TargetPaths() must not leak verifyOnly sentinel alphaProject.
		if got := prepared.TargetPaths(); len(got) != 1 {
			t.Fatalf("TargetPaths() = %v, want 1 target path", got)
		}

		// Externally creating alpha.project between Prepare and Verify/Apply must fail verification.
		writeTestFile(t, alphaProject, srvJSON)
		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "created or removed") {
			t.Fatalf("Verify() after late alphaProject creation = %v, want created or removed", err)
		}
		if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "created or removed") {
			t.Fatalf("Apply() after late alphaProject creation = %v, want created or removed", err)
		}
		if _, statErr := os.Lstat(alphaGlobal); !errors.Is(statErr, os.ErrNotExist) {
			t.Fatalf("alphaGlobal was created despite failed Verify: %v", statErr)
		}
	})
}

// R9-B1: Reject any participating MCP config target whose requestedPath,
// resolvedPath, or traversed symlink hops alias the MCP catalog file itself.
func TestRejectsCatalogSelfAliasR9B1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	server := Server{Name: "srv", Transport: TransportStdio, Command: "srv-bin"}
	sharedCatalogJSON := "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n"

	t.Run("mcp.json and ~/.claude.json both symlink to same external file", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		resourcesMCP := filepath.Join(root, "resources", "mcp")
		for _, dir := range []string{project, home, resourcesMCP} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		externalFile := filepath.Join(root, "external-shared.json")
		writeTestFile(t, externalFile, sharedCatalogJSON)

		catalogPath := filepath.Join(resourcesMCP, "mcp.json")
		if err := os.Symlink(externalFile, catalogPath); err != nil {
			t.Fatal(err)
		}
		claudeGlobal := filepath.Join(home, ".claude.json")
		if err := os.Symlink(externalFile, claudeGlobal); err != nil {
			t.Fatal(err)
		}

		catalog, err := LoadCatalog(catalogPath)
		if err != nil {
			t.Fatalf("LoadCatalog: %v", err)
		}
		manager := NewManagerWithUserHome(project, home, catalog, client.DefaultRegistry())
		if got := manager.CatalogPath(); got != catalogPath {
			t.Fatalf("CatalogPath() = %q, want %q", got, catalogPath)
		}

		for _, enabled := range []bool{false, true} {
			ops := []Operation{{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: enabled}}
			if _, err := manager.Prepare(ops); err == nil || !strings.Contains(err.Error(), "MCP catalog") {
				t.Fatalf("Prepare(enabled=%v) error = %v, want MCP catalog self-alias error", enabled, err)
			}
			if err := manager.Apply(ops); err == nil || !strings.Contains(err.Error(), "MCP catalog") {
				t.Fatalf("Apply(enabled=%v) error = %v, want MCP catalog self-alias error", enabled, err)
			}
			if got := readTestFile(t, externalFile); got != sharedCatalogJSON {
				t.Fatalf("externalFile mutated (enabled=%v):\n%s", enabled, got)
			}
		}
	})

	t.Run("hardlink to catalog file rejected", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		resourcesMCP := filepath.Join(root, "resources", "mcp")
		for _, dir := range []string{project, home, resourcesMCP} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		catalogPath := filepath.Join(resourcesMCP, "mcp.json")
		writeTestFile(t, catalogPath, sharedCatalogJSON)
		claudeGlobal := filepath.Join(home, ".claude.json")
		if err := os.Link(catalogPath, claudeGlobal); err != nil {
			t.Fatal(err)
		}
		catalog, err := LoadCatalog(catalogPath)
		if err != nil {
			t.Fatalf("LoadCatalog: %v", err)
		}
		manager := NewManagerWithUserHome(project, home, catalog, client.DefaultRegistry())

		if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: false}}); err == nil || !strings.Contains(err.Error(), "MCP catalog") {
			t.Fatalf("Apply(hardlink disable) error = %v, want MCP catalog self-alias error", err)
		}
		if got := readTestFile(t, catalogPath); got != sharedCatalogJSON {
			t.Fatalf("catalogPath mutated:\n%s", got)
		}
	})

	t.Run("catalog and client config sharing symlinked parent dir is allowed", func(t *testing.T) {
		root := t.TempDir()
		realDir := filepath.Join(root, "real")
		linkDir := filepath.Join(root, "link")
		project := filepath.Join(root, "project")
		for _, dir := range []string{realDir, project} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.Symlink(realDir, linkDir); err != nil {
			t.Fatal(err)
		}
		catalogPath := filepath.Join(linkDir, "mcp.json")
		writeTestFile(t, catalogPath, sharedCatalogJSON)
		catalog, err := LoadCatalog(catalogPath)
		if err != nil {
			t.Fatalf("LoadCatalog: %v", err)
		}
		manager := NewManagerWithUserHome(project, linkDir, catalog, client.DefaultRegistry())
		if err := manager.Apply([]Operation{{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
			t.Fatalf("Apply(shared symlink parent dir) error = %v, want nil", err)
		}
	})

	t.Run("repointing mcp.json to ~/.claude.json before Verify/Apply fails cleanly", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		resourcesMCP := filepath.Join(root, "resources", "mcp")
		for _, dir := range []string{project, home, resourcesMCP} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		catalogPath := filepath.Join(resourcesMCP, "mcp.json")
		writeTestFile(t, catalogPath, sharedCatalogJSON)
		claudeGlobal := filepath.Join(home, ".claude.json")
		writeTestFile(t, claudeGlobal, sharedCatalogJSON)

		catalog, err := LoadCatalog(catalogPath)
		if err != nil {
			t.Fatalf("LoadCatalog: %v", err)
		}
		manager := NewManagerWithUserHome(project, home, catalog, client.DefaultRegistry())
		prepared, err := manager.Prepare([]Operation{{Server: server.Name, Client: client.Claude, Scope: ScopeGlobal, Enabled: false}})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if err := os.Remove(catalogPath); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(claudeGlobal, catalogPath); err != nil {
			t.Fatal(err)
		}
		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "MCP catalog") {
			t.Fatalf("Verify after catalog repoint = %v, want MCP catalog error", err)
		}
		if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "MCP catalog") {
			t.Fatalf("Apply after catalog repoint = %v, want MCP catalog error", err)
		}
		if got := readTestFile(t, claudeGlobal); got != sharedCatalogJSON {
			t.Fatalf("claudeGlobal mutated after failed Apply:\n%s", got)
		}
	})
}

// R9-S1: TargetPathsForOps must expand reverse aliases on ScopeProject's
// opposite-scope globalPath so beta.project=P, beta.global=G, alpha.project->G,
// alpha.global=H includes H in the lock set.
func TestTargetPathsForOpsReverseAliasClosureR9S1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}

	alphaClient := client.ID("alpha")
	betaClient := client.ID("beta")
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		alphaClient: {
			ProjectMCPFile:   ".alpha.json",
			ProjectMCPFormat: client.MCPClaudeJSON,
			UserMCPFile:      ".alpha-global.json",
			UserMCPFormat:    client.MCPClaudeJSON,
		},
		betaClient: {
			ProjectMCPFile:   ".beta.json",
			ProjectMCPFormat: client.MCPClaudeJSON,
			UserMCPFile:      ".beta-global.json",
			UserMCPFormat:    client.MCPClaudeJSON,
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}

	project := t.TempDir()
	home := t.TempDir()
	pathP := filepath.Join(project, ".beta.json")
	pathG := filepath.Join(home, ".beta-global.json")
	pathH := filepath.Join(home, ".alpha-global.json")
	alphaProject := filepath.Join(project, ".alpha.json")

	srvJSON := "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n"
	writeTestFile(t, pathH, srvJSON)
	if err := os.Symlink(pathG, alphaProject); err != nil {
		t.Fatal(err)
	}

	manager := NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{
		"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
	}}, registry)
	ops := []Operation{{Server: "srv", Client: betaClient, Scope: ScopeProject, Enabled: true}}

	lockPaths, err := manager.TargetPathsForOps(ops)
	if err != nil {
		t.Fatalf("TargetPathsForOps: %v", err)
	}
	wantSet := map[string]bool{
		filepath.Clean(pathP): false,
		filepath.Clean(pathG): false,
		filepath.Clean(pathH): false,
	}
	for _, p := range lockPaths {
		if _, ok := wantSet[p]; ok {
			wantSet[p] = true
		}
	}
	for want, found := range wantSet {
		if !found {
			t.Fatalf("TargetPathsForOps = %v, missing %s", lockPaths, want)
		}
	}

	// Ensure Prepare records verifyOnly sentinel on reverse-aliased H and detects
	// external creation/modification of H before Verify/Apply.
	if err := os.Remove(pathH); err != nil {
		t.Fatal(err)
	}
	prepared, err := manager.Prepare(ops)
	if err != nil {
		t.Fatalf("Prepare(beta project): %v", err)
	}
	writeTestFile(t, pathH, srvJSON)
	if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "created or removed") {
		t.Fatalf("Verify() after late H creation = %v, want created or removed", err)
	}
	if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "created or removed") {
		t.Fatalf("Apply() after late H creation = %v, want created or removed", err)
	}
	if _, statErr := os.Lstat(pathP); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("pathP created despite failed Verify: %v", statErr)
	}
}

// R9-S3: verifyCatalog must catch server definition drift in mcp.json between
// Prepare and Verify/Apply (e.g. during BeforeCommit) for both enable and disable.
func TestVerifyCatalogDetectsDefinitionDriftR9S3(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		initial string
		drifted string
	}{
		{
			name:    "enable stdio command drift",
			enabled: true,
			initial: "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"old-cmd\",\n      \"args\": [\"--one\"]\n    }\n  }\n}\n",
			drifted: "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"new-cmd\",\n      \"args\": [\"--one\"]\n    }\n  }\n}\n",
		},
		{
			name:    "enable http url drift",
			enabled: true,
			initial: "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"http\",\n      \"url\": \"https://old.example/mcp\"\n    }\n  }\n}\n",
			drifted: "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"http\",\n      \"url\": \"https://new.example/mcp\"\n    }\n  }\n}\n",
		},
		{
			name:    "disable server definition drift",
			enabled: false,
			initial: "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"old-cmd\"\n    }\n  }\n}\n",
			drifted: "{\n  \"version\": 1,\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"new-cmd\"\n    }\n  }\n}\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			project := filepath.Join(root, "project")
			home := filepath.Join(root, "home")
			for _, dir := range []string{project, home} {
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			catalogPath := filepath.Join(root, "mcp.json")
			writeTestFile(t, catalogPath, tc.initial)
			catalog, err := LoadCatalog(catalogPath)
			if err != nil {
				t.Fatalf("LoadCatalog: %v", err)
			}
			manager := NewManagerWithUserHome(project, home, catalog, client.DefaultRegistry())

			claudeGlobal := filepath.Join(home, ".claude.json")
			if !tc.enabled {
				if err := manager.Apply([]Operation{{Server: "srv", Client: client.Claude, Scope: ScopeGlobal, Enabled: true}}); err != nil {
					t.Fatalf("setup enable: %v", err)
				}
			}
			beforeClient, clientExisted := "", false
			if data, err := os.ReadFile(claudeGlobal); err == nil {
				beforeClient = string(data)
				clientExisted = true
			}

			prepared, err := manager.Prepare([]Operation{{Server: "srv", Client: client.Claude, Scope: ScopeGlobal, Enabled: tc.enabled}})
			if err != nil {
				t.Fatalf("Prepare: %v", err)
			}

			// Mutate catalog definition before Verify/Apply (simulating BeforeCommit drift).
			writeTestFile(t, catalogPath, tc.drifted)

			if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "definition changed in catalog") {
				t.Fatalf("Verify() error = %v, want catalog definition drift error", err)
			}
			if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "definition changed in catalog") {
				t.Fatalf("Apply() error = %v, want catalog definition drift error", err)
			}

			if clientExisted {
				if got := readTestFile(t, claudeGlobal); got != beforeClient {
					t.Fatalf("claudeGlobal mutated despite catalog drift:\ngot:\n%s\nwant:\n%s", got, beforeClient)
				}
			} else if _, statErr := os.Lstat(claudeGlobal); !errors.Is(statErr, os.ErrNotExist) {
				t.Fatalf("claudeGlobal created despite catalog drift: %v", statErr)
			}
		})
	}
}

// R9-S5: MCP rollback and failed-write cleanup must surface directory removal
// errors (such as EACCES when parent directory is 0o555).
func TestMCPRollbackSurfacesDirectoryRemovalErrorR9S5(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only directory permission test requires non-root Unix")
	}

	t.Run("rollback after Apply", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})

		prepared, err := manager.Prepare([]Operation{{Server: "srv", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply: %v", err)
		}

		if err := os.Chmod(home, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(home, 0o755) })

		rbErr := prepared.Rollback()
		if !errors.Is(rbErr, os.ErrPermission) {
			t.Fatalf("Rollback() error = %v, want permission error from RemoveDirectoriesStrict", rbErr)
		}
	})

	t.Run("failed write cleanup", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		writeSentinel := errors.New("injected codex write failure")
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if err := os.Chmod(home, 0o555); err != nil {
				t.Fatal(err)
			}
			return writeSentinel
		}
		t.Cleanup(func() { _ = os.Chmod(home, 0o755) })

		err := manager.Apply([]Operation{{Server: "srv", Client: client.Codex, Scope: ScopeGlobal, Enabled: true}})
		if !errors.Is(err, writeSentinel) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Apply() error = %v, want both writeSentinel and permission error", err)
		}
	})
}

// R10-B1: ReadOnlyTargetPaths must expose deduplicated requestedPaths and
// resolvedPath of non-targeted, unmodified sentinel plans (such as the
// opposite-scope global config checked during ScopeProject enable) without
// changing TargetPaths.
func TestReadOnlyTargetPathsExposesOppositeScopeSentinelR10B1(t *testing.T) {
	var nilPrepared *PreparedApply
	if got := nilPrepared.ReadOnlyTargetPaths(); got != nil {
		t.Fatalf("(*PreparedApply)(nil).ReadOnlyTargetPaths() = %v, want nil", got)
	}

	t.Run("enabling ScopeProject exposes global sentinel path", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})

		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: true,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject enable): %v", err)
		}

		projectPath, _, err := manager.TargetFile(client.Claude, ScopeProject)
		if err != nil {
			t.Fatalf("TargetFile(project): %v", err)
		}
		wantProjectResolved, err := atomicfile.Resolve(projectPath)
		if err != nil {
			t.Fatalf("Resolve(project): %v", err)
		}
		globalPath, _, err := manager.TargetFile(client.Claude, ScopeGlobal)
		if err != nil {
			t.Fatalf("TargetFile(global): %v", err)
		}
		wantGlobalResolved, err := atomicfile.Resolve(globalPath)
		if err != nil {
			t.Fatalf("Resolve(global): %v", err)
		}

		if got := prepared.TargetPaths(); len(got) != 1 || got[0] != wantProjectResolved {
			t.Fatalf("TargetPaths() = %v, want [%q]", got, wantProjectResolved)
		}
		gotReadOnly := prepared.ReadOnlyTargetPaths()
		if !slices.Contains(gotReadOnly, globalPath) || !slices.Contains(gotReadOnly, wantGlobalResolved) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, want global paths %q and %q", gotReadOnly, globalPath, wantGlobalResolved)
		}
	})

	t.Run("symlinked opposite-scope global config exposes both requested and resolved paths", func(t *testing.T) {
		if runtime.GOOS == "windows" {
			t.Skip("symlinks require privileges on Windows")
		}
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		outside := filepath.Join(root, "outside")
		for _, dir := range []string{project, home, outside} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}

		outsideClaude := filepath.Join(outside, "claude.json")
		writeTestFile(t, outsideClaude, "{}\n")
		globalClaude := filepath.Join(home, ".claude.json")
		if err := os.Symlink(outsideClaude, globalClaude); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: true,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject enable with symlinked global): %v", err)
		}

		projectPath, _, err := manager.TargetFile(client.Claude, ScopeProject)
		if err != nil {
			t.Fatalf("TargetFile(project): %v", err)
		}
		wantProjectResolved, err := atomicfile.Resolve(projectPath)
		if err != nil {
			t.Fatalf("Resolve(project): %v", err)
		}
		wantResolvedOutside, err := atomicfile.Resolve(outsideClaude)
		if err != nil {
			t.Fatal(err)
		}

		if got := prepared.TargetPaths(); len(got) != 1 || got[0] != wantProjectResolved {
			t.Fatalf("TargetPaths() = %v, want [%q]", got, wantProjectResolved)
		}
		gotReadOnly := prepared.ReadOnlyTargetPaths()
		if len(gotReadOnly) != 2 || !slices.Contains(gotReadOnly, globalClaude) || !slices.Contains(gotReadOnly, wantResolvedOutside) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, want [%q %q]", gotReadOnly, globalClaude, wantResolvedOutside)
		}
		if slices.Contains(gotReadOnly, wantProjectResolved) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, must not overlap TargetPaths() %q", gotReadOnly, wantProjectResolved)
		}
	})

	t.Run("disabling ScopeProject and auto-promoting ScopeGlobal leave ReadOnlyTargetPaths empty", func(t *testing.T) {
		project := t.TempDir()
		home := t.TempDir()
		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})

		disableProj, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: false,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject disable): %v", err)
		}
		if got := disableProj.ReadOnlyTargetPaths(); len(got) != 0 {
			t.Fatalf("disable ScopeProject ReadOnlyTargetPaths() = %v, want empty", got)
		}

		// Enable in project first so ScopeGlobal enable auto-promotes (modifies project plan).
		if err := manager.Apply([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: true,
		}}); err != nil {
			t.Fatalf("Apply(ScopeProject enable): %v", err)
		}
		promoteGlobal, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeGlobal,
			Enabled: true,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeGlobal auto-promotion): %v", err)
		}
		if got := promoteGlobal.TargetPaths(); len(got) != 2 {
			t.Fatalf("auto-promotion TargetPaths() = %v, want 2 paths", got)
		}
		if got := promoteGlobal.ReadOnlyTargetPaths(); len(got) != 0 {
			t.Fatalf("auto-promotion ReadOnlyTargetPaths() = %v, want empty", got)
		}
	})
}

// R11-B1: ReadOnlyTargetPaths must include both project and global endpoints of
// every aliasInvariant (deduplicated against TargetPaths and each other) so
// cross-subsystem baseline and overlap checks inspect both sides when project
// and global MCP configs alias to the same canonical file.
func TestReadOnlyTargetPathsIncludesAliasedScopeEndpointsR11B1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("ScopeProject enable exposes aliased globalPath", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		for _, dir := range []string{project, home} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		projectCfg := filepath.Join(project, ".mcp.json")
		writeTestFile(t, projectCfg, "{}\n")
		globalCfg := filepath.Join(home, ".claude.json")
		if err := os.Symlink(projectCfg, globalCfg); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: true,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject enable on aliased config): %v", err)
		}

		wantResolved, err := atomicfile.Resolve(projectCfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := prepared.TargetPaths(); len(got) != 1 || got[0] != wantResolved {
			t.Fatalf("TargetPaths() = %v, want [%q]", got, wantResolved)
		}

		gotReadOnly := prepared.ReadOnlyTargetPaths()
		if !slices.Contains(gotReadOnly, globalCfg) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, missing aliased globalPath %q", gotReadOnly, globalCfg)
		}
		if slices.Contains(gotReadOnly, wantResolved) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, must not overlap TargetPaths() %q", gotReadOnly, wantResolved)
		}
		seen := make(map[string]struct{}, len(gotReadOnly))
		for _, p := range gotReadOnly {
			if _, dup := seen[p]; dup {
				t.Fatalf("ReadOnlyTargetPaths() = %v contains duplicate %q", gotReadOnly, p)
			}
			seen[p] = struct{}{}
		}
	})

	t.Run("ScopeGlobal enable exposes aliased projectPath", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		for _, dir := range []string{project, home} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		globalCfg := filepath.Join(home, ".claude.json")
		writeTestFile(t, globalCfg, "{}\n")
		projectCfg := filepath.Join(project, ".mcp.json")
		if err := os.Symlink(globalCfg, projectCfg); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeGlobal,
			Enabled: true,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeGlobal enable on aliased config): %v", err)
		}

		wantResolved, err := atomicfile.Resolve(globalCfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := prepared.TargetPaths(); len(got) != 1 || got[0] != wantResolved {
			t.Fatalf("TargetPaths() = %v, want [%q]", got, wantResolved)
		}

		gotReadOnly := prepared.ReadOnlyTargetPaths()
		if !slices.Contains(gotReadOnly, projectCfg) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, missing aliased projectPath %q", gotReadOnly, projectCfg)
		}
		if slices.Contains(gotReadOnly, wantResolved) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, must not overlap TargetPaths() %q", gotReadOnly, wantResolved)
		}
		seen := make(map[string]struct{}, len(gotReadOnly))
		for _, p := range gotReadOnly {
			if _, dup := seen[p]; dup {
				t.Fatalf("ReadOnlyTargetPaths() = %v contains duplicate %q", gotReadOnly, p)
			}
			seen[p] = struct{}{}
		}
	})
}

// R12-B2: Prepare on !operation.Enabled (disable) must also discover canonical
// aliases so ReadOnlyTargetPaths exposes aliased opposite-scope / shared
// endpoints and Verify rejects alias drift on disable as well as enable.
func TestReadOnlyTargetPathsExposesAliasesOnDisableR12B2(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	t.Run("ScopeProject disable exposes aliased globalPath ~/.claude.json", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		for _, dir := range []string{project, home} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		projectCfg := filepath.Join(project, ".mcp.json")
		writeTestFile(t, projectCfg, "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    },\n    \"other\": {\n      \"type\": \"stdio\",\n      \"command\": \"other-bin\"\n    }\n  }\n}\n")
		globalCfg := filepath.Join(home, ".claude.json")
		if err := os.Symlink(projectCfg, globalCfg); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: false,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject disable on aliased config): %v", err)
		}

		wantResolved, err := atomicfile.Resolve(projectCfg)
		if err != nil {
			t.Fatal(err)
		}
		if got := prepared.TargetPaths(); len(got) != 1 || got[0] != wantResolved {
			t.Fatalf("TargetPaths() = %v, want [%q]", got, wantResolved)
		}

		gotReadOnly := prepared.ReadOnlyTargetPaths()
		if !slices.Contains(gotReadOnly, globalCfg) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, missing aliased globalPath %q", gotReadOnly, globalCfg)
		}
		if slices.Contains(gotReadOnly, wantResolved) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, must not overlap TargetPaths() %q", gotReadOnly, wantResolved)
		}
		seen := make(map[string]struct{}, len(gotReadOnly))
		for _, p := range gotReadOnly {
			if _, dup := seen[p]; dup {
				t.Fatalf("ReadOnlyTargetPaths() = %v contains duplicate %q", gotReadOnly, p)
			}
			seen[p] = struct{}{}
		}

		// Verify detects alias drift on disable too.
		otherCfg := filepath.Join(home, "other.json")
		writeTestFile(t, otherCfg, "{}\n")
		if err := os.Remove(globalCfg); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(otherCfg, globalCfg); err != nil {
			t.Fatal(err)
		}
		if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "alias changed") {
			t.Fatalf("Verify() after alias drift on disable = %v, want alias changed error", err)
		}
	})

	t.Run("ScopeProject no-op disable still exposes aliased globalPath", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		for _, dir := range []string{project, home} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		projectCfg := filepath.Join(project, ".mcp.json")
		writeTestFile(t, projectCfg, "{}\n")
		globalCfg := filepath.Join(home, ".claude.json")
		if err := os.Symlink(projectCfg, globalCfg); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: false,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject no-op disable): %v", err)
		}
		if got := prepared.ReadOnlyTargetPaths(); !slices.Contains(got, globalCfg) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, missing aliased globalPath %q", got, globalCfg)
		}
	})

	t.Run("ScopeGlobal disable exposes aliased projectPath", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		for _, dir := range []string{project, home} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		globalCfg := filepath.Join(home, ".claude.json")
		writeTestFile(t, globalCfg, "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n")
		projectCfg := filepath.Join(project, ".mcp.json")
		if err := os.Symlink(globalCfg, projectCfg); err != nil {
			t.Fatal(err)
		}

		manager := testDualScopeManager(project, home, map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		})
		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeGlobal,
			Enabled: false,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeGlobal disable): %v", err)
		}
		if got := prepared.ReadOnlyTargetPaths(); !slices.Contains(got, projectCfg) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, missing aliased projectPath %q", got, projectCfg)
		}
	})

	t.Run("ScopeProject disable exposes cross-client global-only aliased endpoint", func(t *testing.T) {
		root := t.TempDir()
		project := filepath.Join(root, "project")
		home := filepath.Join(root, "home")
		for _, dir := range []string{project, home} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
		projectCfg := filepath.Join(project, ".mcp.json")
		writeTestFile(t, projectCfg, "{\n  \"mcpServers\": {\n    \"srv\": {\n      \"type\": \"stdio\",\n      \"command\": \"srv-bin\"\n    }\n  }\n}\n")

		peerGlobalCfg := filepath.Join(home, ".peer.json")
		if err := os.Symlink(projectCfg, peerGlobalCfg); err != nil {
			t.Fatal(err)
		}

		registry, err := client.NewRegistry(map[client.ID]client.Definition{
			"peer": {
				UserMCPFile:   ".peer.json",
				UserMCPFormat: client.MCPClaudeJSON,
			},
		})
		if err != nil {
			t.Fatalf("NewRegistry: %v", err)
		}
		catalog := Catalog{Servers: map[string]Server{
			"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
		}}
		manager := NewManagerWithUserHome(project, home, catalog, registry)

		prepared, err := manager.Prepare([]Operation{{
			Server:  "srv",
			Client:  client.Claude,
			Scope:   ScopeProject,
			Enabled: false,
		}})
		if err != nil {
			t.Fatalf("Prepare(ScopeProject disable with cross-client alias): %v", err)
		}
		if got := prepared.ReadOnlyTargetPaths(); !slices.Contains(got, peerGlobalCfg) {
			t.Fatalf("ReadOnlyTargetPaths() = %v, missing cross-client aliased %q", got, peerGlobalCfg)
		}
	})
}

// R13-B1: ReadOnlyTargetPaths must also expose aliased requestedPaths
// appended onto an existing writable filePlan (e.g. agy Project MCP enabled
// while an unselected dual-scope peer client's global config aliases
// <proj>/.agents/mcp_config.json through <proj>/.agents/skills/rtk).
func TestReadOnlyTargetPathsExposesCrossClientAliasOnWritablePlanR13B1(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks require privileges on Windows")
	}

	root := t.TempDir()
	project := filepath.Join(root, "project")
	home := filepath.Join(root, "home")
	for _, dir := range []string{filepath.Join(project, ".agents", "skills"), home} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	agyProjectCfg := filepath.Join(project, ".agents", "mcp_config.json")
	writeTestFile(t, agyProjectCfg, "{}\n")

	// Route ~/.peer.json through <proj>/.agents/skills/rtk -> <proj>/.agents/mcp_config.json.
	rtkHop := filepath.Join(project, ".agents", "skills", "rtk")
	if err := os.Symlink(filepath.Join(project, ".agents"), rtkHop); err != nil {
		t.Fatal(err)
	}
	peerGlobalCfg := filepath.Join(home, ".peer.json")
	if err := os.Symlink(filepath.Join(rtkHop, "mcp_config.json"), peerGlobalCfg); err != nil {
		t.Fatal(err)
	}

	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"peer": {
			ProjectMCPFile:   ".peer-mcp.json",
			ProjectMCPFormat: client.MCPAgyJSON,
			UserMCPFile:      ".peer.json",
			UserMCPFormat:    client.MCPAgyJSON,
		},
	})
	if err != nil {
		t.Fatalf("NewRegistry: %v", err)
	}
	manager := NewManagerWithUserHome(project, home, Catalog{Servers: map[string]Server{
		"srv": {Name: "srv", Transport: TransportStdio, Command: "srv-bin"},
	}}, registry)
	prepared, err := manager.Prepare([]Operation{{
		Server:  "srv",
		Client:  client.Agy,
		Scope:   ScopeProject,
		Enabled: true,
	}})
	if err != nil {
		t.Fatalf("Prepare(agy ScopeProject enable with aliased unselected peer): %v", err)
	}

	wantResolved, err := atomicfile.Resolve(agyProjectCfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := prepared.TargetPaths(); len(got) != 1 || got[0] != wantResolved {
		t.Fatalf("TargetPaths() = %v, want [%q]", got, wantResolved)
	}

	gotReadOnly := prepared.ReadOnlyTargetPaths()
	if !slices.Contains(gotReadOnly, peerGlobalCfg) {
		t.Fatalf("ReadOnlyTargetPaths() = %v, missing aliased unselected endpoint %q", gotReadOnly, peerGlobalCfg)
	}
	if slices.Contains(gotReadOnly, wantResolved) {
		t.Fatalf("ReadOnlyTargetPaths() = %v, must not overlap TargetPaths() %q", gotReadOnly, wantResolved)
	}
	seen := make(map[string]struct{}, len(gotReadOnly))
	for _, p := range gotReadOnly {
		if _, dup := seen[p]; dup {
			t.Fatalf("ReadOnlyTargetPaths() = %v contains duplicate %q", gotReadOnly, p)
		}
		seen[p] = struct{}{}
	}

	// Verify must also detect drift if ~/.peer.json is repointed after Prepare.
	otherCfg := filepath.Join(home, "other.json")
	writeTestFile(t, otherCfg, "{}\n")
	if err := os.Remove(peerGlobalCfg); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherCfg, peerGlobalCfg); err != nil {
		t.Fatal(err)
	}
	if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "alias changed") {
		t.Fatalf("Verify() after repointing unselected peer alias = %v, want alias changed error", err)
	}
}

// R13-S2: Rollback must verify both the parent directory and written file
// identities recorded right after writeFile succeeds, refusing to overwrite
// an externally swapped non-symlink parent directory even when the replacement
// file has identical bytes and mode.
func TestRollbackRefusesWhenResolvedParentDirectoryReplacedR13S2(t *testing.T) {
	project := t.TempDir()
	home := t.TempDir()

	codexDir := filepath.Join(project, ".codex")
	originalContent := "# original codex config\n"
	codexCfg := filepath.Join(codexDir, "config.toml")
	writeTestFile(t, codexCfg, originalContent)

	manager := testDualScopeManager(project, home, map[string]Server{
		"alpha": {Name: "alpha", Transport: TransportStdio, Command: "alpha-bin"},
	})
	prepared, err := manager.Prepare([]Operation{{
		Server:  "alpha",
		Client:  client.Codex,
		Scope:   ScopeProject,
		Enabled: true,
	}})
	if err != nil {
		t.Fatalf("Prepare(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}

	writtenBytes, err := os.ReadFile(codexCfg)
	if err != nil {
		t.Fatal(err)
	}
	writtenInfo, err := os.Lstat(codexCfg)
	if err != nil {
		t.Fatal(err)
	}

	// Replace the non-symlink parent directory .codex with a fresh directory
	// containing a config.toml with identical bytes and mode.
	backupDir := filepath.Join(project, ".codex.orig")
	if err := os.Rename(codexDir, backupDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(codexCfg, writtenBytes, writtenInfo.Mode().Perm()); err != nil {
		t.Fatal(err)
	}

	rbErr := prepared.Rollback()
	if rbErr == nil || !strings.Contains(rbErr.Error(), "refuse to overwrite concurrently changed config during rollback") {
		t.Fatalf("Rollback() after parent directory replacement = %v, want rollback refusal error", rbErr)
	}
	if got := readTestFile(t, codexCfg); got != string(writtenBytes) {
		t.Fatalf("swapped directory config.toml was overwritten:\ngot:\n%s\nwant:\n%s", got, string(writtenBytes))
	}
	if got := readTestFile(t, filepath.Join(backupDir, "config.toml")); got != string(writtenBytes) {
		t.Fatalf("original directory config.toml was unexpectedly altered:\ngot:\n%s\nwant:\n%s", got, string(writtenBytes))
	}
}
