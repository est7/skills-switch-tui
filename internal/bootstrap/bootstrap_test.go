package bootstrap

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
)

func TestInitializeCreatesResourceSkeletonIdempotentlyWithoutSelfSubmodule(t *testing.T) {
	agentsRoot := filepath.Join(t.TempDir(), ".agents")
	resourcesRoot := filepath.Join(agentsRoot, "resources")
	git := &bootstrapGit{repositoryRoot: agentsRoot}
	manager := Manager{
		ResourcesRoot: resourcesRoot,
		Git:           git,
	}

	first, err := manager.Initialize(context.Background())
	if err != nil {
		t.Fatalf("first initialize: %v", err)
	}
	if !first.Created {
		t.Fatal("first initialize reported Created=false, want true")
	}
	if git.submoduleAdds != 0 {
		t.Fatalf("submodule adds = %d, want 0 (init must not register a self-referential submodule)", git.submoduleAdds)
	}
	for _, path := range []string{
		filepath.Join(resourcesRoot, "skills", "local", "shared"),
		filepath.Join(resourcesRoot, "skills", "archived", "shared"),
		filepath.Join(resourcesRoot, "skills", "vendor", "shared"),
		filepath.Join(resourcesRoot, "skills", "catalog.yaml"),
		filepath.Join(resourcesRoot, "mcp", "mcp.json"),
		filepath.Join(resourcesRoot, "system-prompts"),
		filepath.Join(resourcesRoot, "plugins"),
		filepath.Join(resourcesRoot, "commands", "shared"),
		filepath.Join(resourcesRoot, "hooks", "shared"),
	} {
		if _, err := os.Stat(path); err != nil {
			t.Fatalf("bootstrap path %s: %v", path, err)
		}
	}
	ignore, err := os.ReadFile(filepath.Join(agentsRoot, ".gitignore"))
	if err != nil || string(ignore) != "/skills/\n" {
		t.Fatalf("bootstrap .gitignore = %q, %v", ignore, err)
	}
	loaded, err := catalog.Load(filepath.Join(resourcesRoot, "skills"), client.DefaultRegistry())
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Sources) != 0 {
		t.Fatalf("loaded sources = %d, want 0", len(loaded.Sources))
	}

	customMCP := []byte("{\"mcpServers\":{\"keep\":{\"command\":\"keep\"}}}\n")
	if err := os.WriteFile(filepath.Join(resourcesRoot, "mcp", "mcp.json"), customMCP, 0o644); err != nil {
		t.Fatal(err)
	}
	second, err := manager.Initialize(context.Background())
	if err != nil {
		t.Fatalf("second initialize: %v", err)
	}
	if second.Created {
		t.Fatal("second initialize reported Created=true, want false")
	}
	if git.submoduleAdds != 0 {
		t.Fatalf("submodule adds = %d, want 0", git.submoduleAdds)
	}
	data, err := os.ReadFile(filepath.Join(resourcesRoot, "mcp", "mcp.json"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(customMCP) {
		t.Fatalf("second initialize overwrote MCP catalog: %s", data)
	}
}

func TestEnsureGitIgnoreEntryPreservesExistingContentAndIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".gitignore")
	if err := os.WriteFile(path, []byte("generated/"), 0o644); err != nil {
		t.Fatal(err)
	}
	changed, err := ensureGitIgnoreEntry(path, "/skills/")
	if err != nil || !changed {
		t.Fatalf("first ensureGitIgnoreEntry = %v, %v; want true, nil", changed, err)
	}
	changed, err = ensureGitIgnoreEntry(path, "/skills/")
	if err != nil || changed {
		t.Fatalf("second ensureGitIgnoreEntry = %v, %v; want false, nil", changed, err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(contents), "generated/\n/skills/\n"; got != want {
		t.Fatalf(".gitignore = %q, want %q", got, want)
	}
}

func TestEnsureGitIgnoreEntryMigratesLegacySpellingsInPlace(t *testing.T) {
	path := filepath.Join(t.TempDir(), ".gitignore")
	if err := os.WriteFile(path, []byte("generated/\n/skills/\nskills/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureGitIgnoreEntry(path, "/skills/", "skills/"); err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(contents), "generated/\n/skills/\n"; got != want {
		t.Fatalf(".gitignore = %q, want %q", got, want)
	}

	if err := os.WriteFile(path, []byte("generated/\nskills/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := ensureGitIgnoreEntry(path, "/skills/", "skills/"); err != nil {
		t.Fatal(err)
	}
	contents, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(contents), "generated/\n/skills/\n"; got != want {
		t.Fatalf(".gitignore = %q, want %q", got, want)
	}
	changed, err := ensureGitIgnoreEntry(path, "/skills/", "skills/")
	if err != nil || changed {
		t.Fatalf("repeat ensureGitIgnoreEntry = %v, %v; want false, nil", changed, err)
	}
	contents, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(contents), "generated/\n/skills/\n"; got != want {
		t.Fatalf(".gitignore = %q, want repeat run to stay idempotent with %q", got, want)
	}
}

type bootstrapGit struct {
	repositoryRoot string
	initialized    bool
	submoduleAdds  int
}

func (g *bootstrapGit) Output(_ context.Context, _ string, arguments ...string) ([]byte, error) {
	command := strings.Join(arguments, " ")
	switch {
	case command == "rev-parse --show-toplevel":
		if !g.initialized {
			return nil, errors.New("not a git repository")
		}
		return []byte(g.repositoryRoot + "\n"), nil
	case command == "init":
		g.initialized = true
		return nil, nil
	case strings.HasPrefix(command, "submodule add "):
		g.submoduleAdds++
		return nil, errors.New("init must not add submodules")
	default:
		return nil, errors.New("unexpected git command: " + command)
	}
}
