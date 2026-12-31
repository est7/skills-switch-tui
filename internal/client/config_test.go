package client

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadRegistryExtendsBuiltins(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	contents := `version: 1
clients:
  pi:
    projectSkillsDir: .pi/skills
    userSkillsDir: .pi/skills
    userPromptDir: .pi
`
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}

	registry, err := LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	if !registry.Has(Codex) || !registry.Has("pi") {
		t.Fatalf("registry IDs = %v, want builtins and pi", registry.IDs())
	}
	if target, targetErr := registry.UserSkillsTargetDir("/tmp/home", "pi"); targetErr != nil || target != filepath.Join("/tmp/home", ".pi", "skills") {
		t.Fatalf("Pi user Skill dir = %q, %v", target, targetErr)
	}
}

func TestLoadRegistryParsesProjectSkillsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	contents := `version: 1
clients:
  custom:
    projectSkillsDir: .custom/skills
    projectSkillsMode: copy
`
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	mode, err := registry.ProjectSkillsMode("custom")
	if err != nil || mode != SkillModeCopy {
		t.Fatalf("ProjectSkillsMode(custom) = %q, %v; want %q", mode, err, SkillModeCopy)
	}
}

func TestLoadRegistryMissingFileUsesBuiltins(t *testing.T) {
	registry, err := LoadRegistry(filepath.Join(t.TempDir(), "registry.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if got, want := registry.IDs(), DefaultRegistry().IDs(); len(got) != len(want) {
		t.Fatalf("registry IDs = %v, want %v", got, want)
	}
}

func TestLoadRegistryRejectsUnknownFieldsAndVersions(t *testing.T) {
	tests := []struct {
		name     string
		contents string
		want     string
	}{
		{name: "unknown field", contents: "version: 1\nunknown: true\n", want: "field unknown not found"},
		{name: "unknown version", contents: "version: 2\n", want: "unsupported client registry version"},
		{name: "multiple documents", contents: "version: 1\n---\nversion: 1\n", want: "multiple YAML documents"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "registry.yaml")
			if err := os.WriteFile(path, []byte(test.contents), 0o644); err != nil {
				t.Fatal(err)
			}
			_, err := LoadRegistry(path)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("LoadRegistry() error = %v, want %q", err, test.want)
			}
		})
	}
}

func TestLoadRegistryParsesUserHooksFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	contents := `version: 1
clients:
  custom:
    userHooksTarget: .custom/hooks.json
    userHooksAdapter: codex-json
`
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := LoadRegistry(path)
	if err != nil {
		t.Fatal(err)
	}
	target, adapter, err := registry.UserHooks("/tmp/home", "custom")
	if err != nil || target != filepath.Join("/tmp/home", ".custom", "hooks.json") || adapter != UserHooksCodexJSON {
		t.Fatalf("custom UserHooks = %q %q, %v", target, adapter, err)
	}

	if err := os.WriteFile(path, []byte("version: 1\nclients:\n  custom:\n    userHooksTarget: .custom/hooks.json\n    userHooksAdapter: yaml-hooks\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadRegistry(path); err == nil || !strings.Contains(err.Error(), "unknown userHooksAdapter") {
		t.Fatalf("LoadRegistry() error = %v, want unknown adapter rejection", err)
	}
}

func TestLoadRegistryParsesScopeSymmetryAndUserMCPFields(t *testing.T) {
	path := filepath.Join(t.TempDir(), "registry.yaml")
	contents := `version: 1
clients:
  custom:
    userCommandsDir: .custom/prompts
    projectAgentsDir: .custom/agents
    userMCPFile: .custom/mcp.json
    userMCPFormat: pi-json
`
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err := LoadRegistry(path)
	if err != nil {
		t.Fatalf("LoadRegistry(): %v", err)
	}
	if got, err := registry.UserCommandsTargetDir("/tmp/home", "custom"); err != nil || got != filepath.Join("/tmp/home", ".custom", "prompts") {
		t.Fatalf("custom UserCommandsTargetDir = %q, %v", got, err)
	}
	if got, err := registry.ProjectAgentsTargetDir("/tmp/project", "custom"); err != nil || got != filepath.Join("/tmp/project", ".custom", "agents") {
		t.Fatalf("custom ProjectAgentsTargetDir = %q, %v", got, err)
	}
	if got, format, err := registry.MCPUserFile("/tmp/home", "custom"); err != nil || got != filepath.Join("/tmp/home", ".custom", "mcp.json") || format != MCPPiJSON {
		t.Fatalf("custom MCPUserFile = %q %q, %v", got, format, err)
	}

	// Legacy registry.yaml without the new fields still loads and inherits built-in defaults.
	legacy := `version: 1
clients:
  claude-code-fiction-ai:
    userPromptDir: .cache/skills-switch/system-prompts/claude-code-fiction-ai
    userPromptMode: tree
`
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatal(err)
	}
	registry, err = LoadRegistry(path)
	if err != nil {
		t.Fatalf("LoadRegistry(legacy): %v", err)
	}
	if got, err := registry.UserPromptTargetDir("/tmp/home", "claude-code-fiction-ai"); err != nil || got != filepath.Join("/tmp/home", ".cache", "skills-switch", "system-prompts", "claude-code-fiction-ai") {
		t.Fatalf("legacy custom UserPromptTargetDir = %q, %v", got, err)
	}
	if got, format, err := registry.MCPUserFile("/tmp/home", Claude); err != nil || got != filepath.Join("/tmp/home", ".claude.json") || format != MCPClaudeJSON {
		t.Fatalf("legacy Claude MCPUserFile = %q %q, %v", got, format, err)
	}
	if got, err := registry.UserCommandsTargetDir("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent", "prompts") {
		t.Fatalf("legacy Pi UserCommandsTargetDir = %q, %v", got, err)
	}
}
