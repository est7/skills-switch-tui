package bootstrap

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/loaful/agentrig/internal/catalog"
	"github.com/loaful/agentrig/internal/client"
	"github.com/loaful/agentrig/internal/mcp"
	"github.com/loaful/agentrig/internal/resource"
	"github.com/loaful/agentrig/internal/source"
	"github.com/loaful/agentrig/internal/userresource"
)

type Manager struct {
	ResourcesRoot string
	Git           source.Commander
}

type Result struct {
	ResourcesRoot string `json:"resourcesRoot"`
	Created       bool   `json:"created"`
}

func (m Manager) Initialize(ctx context.Context) (Result, error) {
	layout, err := resource.NewLayout(m.ResourcesRoot)
	if err != nil {
		return Result{}, err
	}
	filesCreated, err := initializeResourceFiles(layout)
	if err != nil {
		return Result{}, err
	}

	git := m.Git
	if git == nil {
		git = source.GitCommander{}
	}
	repositoryRoot := filepath.Dir(layout.Root)
	repoCreated, err := ensureRepository(ctx, git, repositoryRoot)
	if err != nil {
		return Result{}, err
	}
	ignoreChanged := false
	if filepath.Base(repositoryRoot) == ".agents" && filepath.Base(layout.Root) == "resources" {
		// Anchor the derived-projection ignore to the repository root: the
		// unanchored "skills/" earlier versions wrote also ignored
		// resources/skills/, which blocks every vendor submodule add.
		ignoreChanged, err = ensureGitIgnoreEntry(filepath.Join(repositoryRoot, ".gitignore"), "/skills/", "skills/")
		if err != nil {
			return Result{}, err
		}
	}

	clients, err := client.LoadRegistry(layout.RegistryFile())
	if err != nil {
		return Result{}, err
	}
	if _, err := catalog.Load(layout.SkillsRoot(), clients); err != nil {
		return Result{}, err
	}
	if _, err := mcp.LoadCatalog(layout.MCPCatalogFile()); err != nil {
		return Result{}, err
	}

	return Result{
		ResourcesRoot: layout.Root,
		Created:       filesCreated || repoCreated || ignoreChanged,
	}, nil
}

func initializeResourceFiles(layout resource.Layout) (bool, error) {
	directories := []string{
		filepath.Join(layout.SkillsRoot(), "local", "shared"),
		filepath.Join(layout.SkillsRoot(), "archived", "shared"),
		filepath.Join(layout.SkillsRoot(), "vendor", "shared"),
		filepath.Dir(layout.MCPCatalogFile()),
		layout.SystemPromptsRoot(),
		layout.PluginsRoot(),
	}
	for _, descriptor := range userresource.Descriptors() {
		directories = append(directories, filepath.Join(layout.UserResourceRoot(descriptor.Directory), descriptor.BootstrapScope))
	}
	created := false
	for _, directory := range directories {
		if _, err := os.Stat(directory); errors.Is(err, os.ErrNotExist) {
			created = true
		}
		if err := os.MkdirAll(directory, 0o755); err != nil {
			return false, fmt.Errorf("create resource directory %s: %w", directory, err)
		}
	}
	files := []struct {
		path    string
		content string
	}{
		{path: filepath.Join(layout.SkillsRoot(), "catalog.yaml"), content: "version: 1\nsources: {}\n"},
		{path: layout.MCPCatalogFile(), content: "{\n  \"version\": 1,\n  \"mcpServers\": {}\n}\n"},
	}
	for _, file := range files {
		wrote, err := writeFileIfAbsent(file.path, file.content)
		if err != nil {
			return false, err
		}
		if wrote {
			created = true
		}
	}
	return created, nil
}

func writeFileIfAbsent(path, content string) (bool, error) {
	file, err := os.CreateTemp(filepath.Dir(path), ".resource-init-*")
	if err != nil {
		return false, fmt.Errorf("create temporary resource file for %s: %w", path, err)
	}
	temporaryPath := file.Name()
	defer os.Remove(temporaryPath)
	if _, err := file.WriteString(content); err != nil {
		file.Close()
		return false, fmt.Errorf("write resource file %s: %w", path, err)
	}
	if err := file.Chmod(0o644); err != nil {
		file.Close()
		return false, fmt.Errorf("set resource file permissions %s: %w", path, err)
	}
	if err := file.Sync(); err != nil {
		file.Close()
		return false, fmt.Errorf("sync resource file %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return false, fmt.Errorf("close resource file %s: %w", path, err)
	}
	if err := os.Link(temporaryPath, path); errors.Is(err, os.ErrExist) {
		return false, nil
	} else if err != nil {
		return false, fmt.Errorf("install resource file %s: %w", path, err)
	}
	return true, nil
}

// ensureGitIgnoreEntry guarantees path contains an exact entry line. A line
// matching one of legacyEntries — an earlier spelling this tool wrote — is
// rewritten to entry in place instead of accumulating alongside it.
func ensureGitIgnoreEntry(path, entry string, legacyEntries ...string) (bool, error) {
	contents, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("read Git ignore file %s: %w", path, err)
	}
	legacy := make(map[string]bool, len(legacyEntries))
	for _, spelling := range legacyEntries {
		legacy[spelling] = true
	}
	lines := strings.Split(string(contents), "\n")
	kept := make([]string, 0, len(lines))
	found := false
	migrated := false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if legacy[trimmed] || (trimmed == entry && found) {
			migrated = true
			if !found {
				kept = append(kept, entry)
				found = true
			}
			continue
		}
		if trimmed == entry {
			found = true
		}
		kept = append(kept, line)
	}
	if migrated {
		if err := os.WriteFile(path, []byte(strings.Join(kept, "\n")), 0o644); err != nil {
			return false, fmt.Errorf("write Git ignore file %s: %w", path, err)
		}
		return true, nil
	}
	if found {
		return false, nil
	}
	prefix := ""
	if len(contents) > 0 && contents[len(contents)-1] != '\n' {
		prefix = "\n"
	}
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return false, fmt.Errorf("open Git ignore file %s: %w", path, err)
	}
	if _, err := file.WriteString(prefix + entry + "\n"); err != nil {
		file.Close()
		return false, fmt.Errorf("write Git ignore file %s: %w", path, err)
	}
	if err := file.Close(); err != nil {
		return false, fmt.Errorf("close Git ignore file %s: %w", path, err)
	}
	return true, nil
}

func ensureRepository(ctx context.Context, git source.Commander, repositoryRoot string) (bool, error) {
	if err := os.MkdirAll(repositoryRoot, 0o755); err != nil {
		return false, fmt.Errorf("create catalog repository root: %w", err)
	}
	output, err := git.Output(ctx, repositoryRoot, "rev-parse", "--show-toplevel")
	if err == nil && sameDirectoryPath(strings.TrimSpace(string(output)), repositoryRoot) {
		return false, nil
	}
	if _, err := git.Output(ctx, repositoryRoot, "init"); err != nil {
		return false, fmt.Errorf("initialize catalog Git repository: %w", err)
	}
	return true, nil
}

func sameDirectoryPath(left, right string) bool {
	if left == "" || right == "" {
		return false
	}
	cleanLeft := filepath.Clean(left)
	cleanRight := filepath.Clean(right)
	if cleanLeft == cleanRight {
		return true
	}
	leftInfo, leftErr := os.Stat(cleanLeft)
	rightInfo, rightErr := os.Stat(cleanRight)
	if leftErr == nil && rightErr == nil {
		return os.SameFile(leftInfo, rightInfo)
	}
	return false
}
