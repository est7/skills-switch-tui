package client

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestRegistryExtendsBuiltinsWithConfiguredClient(t *testing.T) {
	registry, err := NewRegistry(map[ID]Definition{
		"cursor": {ProjectSkillsDir: ".cursor/skills", UserPromptDir: ".cursor"},
	})
	if err != nil {
		t.Fatal(err)
	}

	wantIDs := []ID{Codex, Claude, Agy, Pi, "cursor"}
	if got := registry.IDs(); !reflect.DeepEqual(got, wantIDs) {
		t.Fatalf("IDs() = %v, want %v", got, wantIDs)
	}
	got, err := registry.TargetDir("/tmp/project", "cursor")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/tmp/project", ".cursor", "skills"); got != want {
		t.Fatalf("TargetDir() = %q, want %q", got, want)
	}
	promptDir, err := registry.UserPromptTargetDir("/tmp/home", "cursor")
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/tmp/home", ".cursor"); promptDir != want {
		t.Fatalf("UserPromptTargetDir() = %q, want %q", promptDir, want)
	}
	if _, _, err := registry.MCPProjectFile("/tmp/project", "cursor"); err == nil {
		t.Fatal("cursor unexpectedly has an MCP adapter")
	}
}

func TestRegistryFiltersClientsByResourceCapability(t *testing.T) {
	registry, err := NewRegistry(map[ID]Definition{
		"mcp-only":   {ProjectMCPFile: ".mcp-only.json", ProjectMCPFormat: MCPClaudeJSON},
		"skill-only": {ProjectSkillsDir: ".skill-only/skills"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := registry.IDsFor(CapabilityProjectSkills); !reflect.DeepEqual(got, []ID{Codex, Claude, Agy, Pi, "skill-only"}) {
		t.Fatalf("project Skill clients = %v", got)
	}
	if got := registry.IDsFor(CapabilityMCP); !reflect.DeepEqual(got, []ID{Codex, Claude, Agy, Pi, "mcp-only"}) {
		t.Fatalf("MCP clients = %v", got)
	}
	if err := registry.Require("mcp-only", CapabilitySkills); err == nil {
		t.Fatal("MCP-only client unexpectedly accepted as a Skill adapter")
	}
}

func TestRegistryRejectsProjectEscapingPath(t *testing.T) {
	if _, err := NewRegistry(map[ID]Definition{"pi": {ProjectSkillsDir: "../shared/skills"}}); err == nil {
		t.Fatal("NewRegistry() accepted a path outside the project")
	}
	if _, err := NewRegistry(map[ID]Definition{"pi": {UserPromptDir: "../shared/prompts"}}); err == nil {
		t.Fatal("NewRegistry() accepted a prompt path outside the user home")
	}
	if _, err := NewRegistry(map[ID]Definition{"pi": {UserSkillsDir: "../shared/skills"}}); err == nil {
		t.Fatal("NewRegistry() accepted a Skill path outside the user home")
	}
}

func TestRegistryExposesBuiltinUserSkillAdapters(t *testing.T) {
	registry := DefaultRegistry()
	for id, relative := range map[ID]string{
		Codex:  filepath.Join(".agents", "skills"),
		Claude: filepath.Join(".claude", "skills"),
		Agy:    filepath.Join(".gemini", "config", "skills"),
	} {
		got, err := registry.UserSkillsTargetDir("/tmp/home", id)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join("/tmp/home", relative); got != want {
			t.Fatalf("%s user Skill dir = %q, want %q", id, got, want)
		}
	}
	mode, err := registry.ProjectSkillsMode(Agy)
	if err != nil || mode != SkillModeCopy {
		t.Fatalf("Agy project skills mode = %q, %v; want %q", mode, err, SkillModeCopy)
	}
	mode, err = registry.ProjectSkillsMode(Codex)
	if err != nil || mode != SkillModeSymlink {
		t.Fatalf("Codex project skills mode = %q, %v; want %q", mode, err, SkillModeSymlink)
	}
}

func TestRegistryExposesBuiltinPromptAndMCPAdapters(t *testing.T) {
	registry := DefaultRegistry()
	for id, relative := range map[ID]string{
		Codex:  ".codex",
		Claude: ".claude",
		Agy:    filepath.Join(".gemini", "config"),
	} {
		promptDir, err := registry.UserPromptTargetDir("/tmp/home", id)
		if err != nil {
			t.Fatal(err)
		}
		if want := filepath.Join("/tmp/home", relative); promptDir != want {
			t.Fatalf("%s prompt dir = %q, want %q", id, promptDir, want)
		}
	}
	mode, entry, err := registry.UserPromptAdapter(Codex)
	if err != nil || mode != PromptConcat || entry != "AGENTS.md" {
		t.Fatalf("Codex prompt adapter = %q %q, %v", mode, entry, err)
	}
	mode, entry, err = registry.UserPromptAdapter(Claude)
	if err != nil || mode != PromptTree || entry != "" {
		t.Fatalf("Claude prompt adapter = %q %q, %v", mode, entry, err)
	}
	mode, entry, err = registry.UserPromptAdapter(Agy)
	if err != nil || mode != PromptConcat || entry != "AGENTS.md" {
		t.Fatalf("Agy prompt adapter = %q %q, %v", mode, entry, err)
	}
	mcpFile, format, err := registry.MCPProjectFile("/tmp/project", Codex)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/tmp/project", ".codex", "config.toml"); mcpFile != want || format != MCPCodexTOML {
		t.Fatalf("Codex MCP adapter = %q %q, want %q %q", mcpFile, format, want, MCPCodexTOML)
	}
	mcpFile, format, err = registry.MCPProjectFile("/tmp/project", Agy)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join("/tmp/project", ".agents", "mcp_config.json"); mcpFile != want || format != MCPAgyJSON {
		t.Fatalf("Agy MCP adapter = %q %q, want %q %q", mcpFile, format, want, MCPAgyJSON)
	}
	agentsDir, err := registry.UserAgentsTargetDir("/tmp/home", Agy)
	if err != nil || agentsDir != filepath.Join("/tmp/home", ".gemini", "config", "agents") {
		t.Fatalf("Agy user agents dir = %q, %v", agentsDir, err)
	}
}

func TestRegistryValidatesConcatPromptAdapter(t *testing.T) {
	if _, err := NewRegistry(map[ID]Definition{"custom": {UserPromptDir: ".custom", UserPromptMode: PromptConcat}}); err == nil {
		t.Fatal("concat prompt adapter without an entry was accepted")
	}
	registry, err := NewRegistry(map[ID]Definition{"custom": {
		UserPromptDir: ".custom", UserPromptMode: PromptConcat, UserPromptEntry: "AGENTS.md",
	}})
	if err != nil {
		t.Fatal(err)
	}
	mode, entry, err := registry.UserPromptAdapter("custom")
	if err != nil || mode != PromptConcat || entry != "AGENTS.md" {
		t.Fatalf("custom prompt adapter = %q %q, %v", mode, entry, err)
	}
}

func TestRegistryExposesBuiltinCommandAndHookAdapters(t *testing.T) {
	registry := DefaultRegistry()
	commandDir, err := registry.ProjectCommandsTargetDir("/tmp/project", Claude)
	if err != nil || commandDir != filepath.Join("/tmp/project", ".claude", "commands") {
		t.Fatalf("ProjectCommandsTargetDir() = %q, %v", commandDir, err)
	}
	hookDir, err := registry.ProjectHooksTargetDir("/tmp/project", Codex)
	if err != nil || hookDir != filepath.Join("/tmp/project", ".codex", "hooks") {
		t.Fatalf("ProjectHooksTargetDir() = %q, %v", hookDir, err)
	}
}

func TestRegistryValidatesProjectSkillsModeAndCanonicalizesRelativePaths(t *testing.T) {
	if _, err := NewRegistry(map[ID]Definition{
		"badmode": {ProjectSkillsDir: ".bad/skills", ProjectSkillsMode: SkillMode("hardlink")},
	}); err == nil {
		t.Fatal("NewRegistry accepted unknown projectSkillsMode")
	}
	if _, err := NewRegistry(map[ID]Definition{
		"nodir": {UserSkillsDir: ".nodir/skills", ProjectSkillsMode: SkillModeCopy},
	}); err == nil {
		t.Fatal("NewRegistry accepted projectSkillsMode without projectSkillsDir")
	}

	registry, err := NewRegistry(map[ID]Definition{
		Agy:      {ProjectSkillsMode: SkillModeSymlink},
		"custom": {ProjectSkillsDir: "./.agents//skills/", UserSkillsDir: "./.custom/skills/"},
	})
	if err != nil {
		t.Fatalf("NewRegistry override: %v", err)
	}
	if mode, err := registry.ProjectSkillsMode(Agy); err != nil || mode != SkillModeSymlink {
		t.Fatalf("overridden agy mode = %q, %v; want symlink", mode, err)
	}
	def, ok := registry.Definition("custom")
	if !ok || def.ProjectSkillsDir != ".agents/skills" || def.UserSkillsDir != ".custom/skills" {
		t.Fatalf("normalized custom definition = %+v, %v", def, ok)
	}
	for _, d := range registry.Definitions() {
		if d.ID == "custom" && d.ProjectSkillsDir != ".agents/skills" {
			t.Fatalf("Definitions() did not preserve normalized path: %+v", d)
		}
	}
}

func TestRegistryBuiltinPiFirstClassCapabilities(t *testing.T) {
	registry := DefaultRegistry()
	if got, want := registry.IDs(), []ID{Codex, Claude, Agy, Pi}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDs() = %v, want %v", got, want)
	}
	for _, capability := range []Capability{
		CapabilitySkills, CapabilityProjectSkills, CapabilityGlobalSkills,
		CapabilitySystemPrompts,
		CapabilityCommands, CapabilityProjectCommands, CapabilityGlobalCommands,
		CapabilityMCP, CapabilityProjectMCP, CapabilityGlobalMCP,
		CapabilityUserHooks,
	} {
		if !registry.Supports(Pi, capability) {
			t.Fatalf("built-in Pi should support %s", capability)
		}
		if got := registry.IDsFor(capability); !slices.Contains(got, Pi) {
			t.Fatalf("IDsFor(%s) = %v missing Pi", capability, got)
		}
	}
	for _, capability := range []Capability{
		CapabilityHooks, CapabilityAgents, CapabilityProjectAgents, CapabilityGlobalAgents, CapabilityOutputStyles,
	} {
		if registry.Supports(Pi, capability) {
			t.Fatalf("built-in Pi unexpectedly supports %s", capability)
		}
		if got := registry.IDsFor(capability); slices.Contains(got, Pi) {
			t.Fatalf("IDsFor(%s) = %v includes Pi", capability, got)
		}
	}

	if got, err := registry.TargetDir("/tmp/project", Pi); err != nil || got != filepath.Join("/tmp/project", ".pi", "skills") {
		t.Fatalf("Pi project skills = %q, %v", got, err)
	}
	if mode, err := registry.ProjectSkillsMode(Pi); err != nil || mode != SkillModeSymlink {
		t.Fatalf("Pi project skills mode = %q, %v", mode, err)
	}
	if got, err := registry.UserSkillsTargetDir("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent", "skills") {
		t.Fatalf("Pi user skills = %q, %v", got, err)
	}
	if got, err := registry.UserPromptTargetDir("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent") {
		t.Fatalf("Pi prompt dir = %q, %v", got, err)
	}
	if mode, entry, err := registry.UserPromptAdapter(Pi); err != nil || mode != PromptConcat || entry != "AGENTS.md" {
		t.Fatalf("Pi prompt adapter = %q %q, %v", mode, entry, err)
	}
	if got, err := registry.ProjectCommandsTargetDir("/tmp/project", Pi); err != nil || got != filepath.Join("/tmp/project", ".pi", "prompts") {
		t.Fatalf("Pi project commands = %q, %v", got, err)
	}
	if got, err := registry.UserCommandsTargetDir("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent", "prompts") {
		t.Fatalf("Pi user commands = %q, %v", got, err)
	}
	if got, format, err := registry.MCPProjectFile("/tmp/project", Pi); err != nil || got != filepath.Join("/tmp/project", ".pi", "mcp.json") || format != MCPPiJSON {
		t.Fatalf("Pi project MCP = %q %q, %v", got, format, err)
	}
	if got, format, err := registry.MCPUserFile("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent", "mcp.json") || format != MCPPiJSON {
		t.Fatalf("Pi user MCP = %q %q, %v", got, format, err)
	}
}

func TestRegistryExposesBuiltinGlobalMCPAndScopeSymmetryAdapters(t *testing.T) {
	registry := DefaultRegistry()

	if got, want := registry.IDsFor(CapabilityProjectMCP), []ID{Codex, Claude, Agy, Pi}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDsFor(project-mcp) = %v, want %v", got, want)
	}
	if got, want := registry.IDsFor(CapabilityGlobalMCP), []ID{Codex, Claude, Agy, Pi}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDsFor(global-mcp) = %v, want %v", got, want)
	}
	if got, want := registry.IDsFor(CapabilityProjectCommands), []ID{Codex, Claude, Pi}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDsFor(project-commands) = %v, want %v", got, want)
	}
	if got, want := registry.IDsFor(CapabilityGlobalCommands), []ID{Codex, Claude, Pi}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDsFor(global-commands) = %v, want %v", got, want)
	}
	if got, want := registry.IDsFor(CapabilityProjectAgents), []ID{Codex, Claude}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDsFor(project-agents) = %v, want %v", got, want)
	}
	if got, want := registry.IDsFor(CapabilityGlobalAgents), []ID{Codex, Claude, Agy}; !reflect.DeepEqual(got, want) {
		t.Fatalf("IDsFor(global-agents) = %v, want %v", got, want)
	}

	for id, want := range map[ID]struct {
		file   string
		format MCPFormat
	}{
		Codex:  {filepath.Join(".codex", "config.toml"), MCPCodexTOML},
		Claude: {".claude.json", MCPClaudeJSON},
		Agy:    {filepath.Join(".gemini", "config", "mcp_config.json"), MCPAgyJSON},
		Pi:     {filepath.Join(".pi", "agent", "mcp.json"), MCPPiJSON},
	} {
		gotFile, gotFormat, err := registry.MCPUserFile("/tmp/home", id)
		if err != nil {
			t.Fatalf("MCPUserFile(%s): %v", id, err)
		}
		if gotFile != filepath.Join("/tmp/home", want.file) || gotFormat != want.format {
			t.Fatalf("MCPUserFile(%s) = %q %q, want %q %q", id, gotFile, gotFormat, filepath.Join("/tmp/home", want.file), want.format)
		}
	}

	for id, rel := range map[ID]string{
		Codex:  filepath.Join(".codex", "prompts"),
		Claude: filepath.Join(".claude", "commands"),
		Pi:     filepath.Join(".pi", "agent", "prompts"),
	} {
		got, err := registry.UserCommandsTargetDir("/tmp/home", id)
		if err != nil || got != filepath.Join("/tmp/home", rel) {
			t.Fatalf("UserCommandsTargetDir(%s) = %q, %v", id, got, err)
		}
	}
	if _, err := registry.UserCommandsTargetDir("/tmp/home", Agy); err == nil {
		t.Fatal("Agy unexpectedly supports global commands")
	}

	for id, rel := range map[ID]string{
		Codex:  filepath.Join(".codex", "agents"),
		Claude: filepath.Join(".claude", "agents"),
	} {
		got, err := registry.ProjectAgentsTargetDir("/tmp/project", id)
		if err != nil || got != filepath.Join("/tmp/project", rel) {
			t.Fatalf("ProjectAgentsTargetDir(%s) = %q, %v", id, got, err)
		}
	}
	if _, err := registry.ProjectAgentsTargetDir("/tmp/project", Agy); err == nil {
		t.Fatal("Agy unexpectedly supports project agents by default")
	}
}

func TestRegistryValidatesUserMCPAndScopeSymmetryFields(t *testing.T) {
	tests := []struct {
		name       string
		definition Definition
		want       string
	}{
		{"escaping userCommandsDir", Definition{UserCommandsDir: "../commands"}, "userCommandsDir must stay inside the user home"},
		{"escaping projectAgentsDir", Definition{ProjectAgentsDir: "../agents"}, "projectAgentsDir must stay inside the project"},
		{"escaping userMCPFile", Definition{UserMCPFile: "../mcp.json", UserMCPFormat: MCPClaudeJSON}, "userMCPFile must stay inside the user home"},
		{"userMCPFile without format", Definition{UserMCPFile: ".x/mcp.json"}, "userMCPFormat is required"},
		{"userMCPFormat without file", Definition{ProjectSkillsDir: ".x/skills", UserMCPFormat: MCPPiJSON}, "userMCPFile is required"},
		{"unknown userMCPFormat", Definition{UserMCPFile: ".x/mcp.json", UserMCPFormat: "yaml-mcp"}, `unknown userMCPFormat "yaml-mcp"`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewRegistry(map[ID]Definition{"custom": test.definition})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("NewRegistry() error = %v, want %q", err, test.want)
			}
		})
	}

	registry, err := NewRegistry(map[ID]Definition{
		"global-mcp-only": {UserMCPFile: "./.gmcp//mcp.json", UserMCPFormat: MCPPiJSON},
		"global-cmd-only": {UserCommandsDir: "./.gcmd//prompts/"},
		"proj-agent-only": {ProjectAgentsDir: "./.pagent//agents/"},
		Pi:                {ProjectSkillsDir: ".pi/custom-skills"},
		Agy:               {ProjectAgentsDir: ".agents/agents"},
	})
	if err != nil {
		t.Fatalf("NewRegistry() rejected valid single-scope/override definitions: %v", err)
	}
	if !registry.Supports("global-mcp-only", CapabilityMCP) || !registry.Supports("global-mcp-only", CapabilityGlobalMCP) || registry.Supports("global-mcp-only", CapabilityProjectMCP) {
		t.Fatal("global-mcp-only capabilities mismatch")
	}
	if !registry.Supports("global-cmd-only", CapabilityCommands) || !registry.Supports("global-cmd-only", CapabilityGlobalCommands) || registry.Supports("global-cmd-only", CapabilityProjectCommands) {
		t.Fatal("global-cmd-only capabilities mismatch")
	}
	if !registry.Supports("proj-agent-only", CapabilityAgents) || !registry.Supports("proj-agent-only", CapabilityProjectAgents) || registry.Supports("proj-agent-only", CapabilityGlobalAgents) {
		t.Fatal("proj-agent-only capabilities mismatch")
	}
	// Partial Pi override preserves all other built-in defaults.
	if got, err := registry.UserCommandsTargetDir("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent", "prompts") {
		t.Fatalf("partial Pi override lost UserCommandsDir: %q, %v", got, err)
	}
	if got, format, err := registry.MCPUserFile("/tmp/home", Pi); err != nil || got != filepath.Join("/tmp/home", ".pi", "agent", "mcp.json") || format != MCPPiJSON {
		t.Fatalf("partial Pi override lost UserMCPFile: %q %q, %v", got, format, err)
	}
	// Opt-in Agy projectAgentsDir override works when explicitly configured.
	if got, err := registry.ProjectAgentsTargetDir("/tmp/project", Agy); err != nil || got != filepath.Join("/tmp/project", ".agents", "agents") {
		t.Fatalf("Agy opt-in ProjectAgentsDir = %q, %v", got, err)
	}
}

func TestRegistryExposesBuiltinUserHooksAdapters(t *testing.T) {
	registry := DefaultRegistry()
	for id, want := range map[ID]struct {
		target  string
		adapter UserHooksAdapter
	}{
		Codex:  {filepath.Join(".codex", "hooks.json"), UserHooksCodexJSON},
		Claude: {filepath.Join(".claude", "settings.json"), UserHooksClaudeJSON},
		Agy:    {filepath.Join(".gemini", "config", "plugins"), UserHooksAgyPluginDir},
		Pi:     {filepath.Join(".pi", "agent", "extensions"), UserHooksPiExtension},
	} {
		target, adapter, err := registry.UserHooks("/tmp/home", id)
		if err != nil {
			t.Fatalf("UserHooks(%s): %v", id, err)
		}
		if target != filepath.Join("/tmp/home", want.target) || adapter != want.adapter {
			t.Fatalf("UserHooks(%s) = %q %q, want %q %q", id, target, adapter, filepath.Join("/tmp/home", want.target), want.adapter)
		}
	}
	if _, _, err := registry.UserHooks("/tmp/home", "cursor"); err == nil || !strings.Contains(err.Error(), `unknown client "cursor"`) {
		t.Fatalf("UserHooks(cursor) error = %v, want unknown client", err)
	}
}

func TestRegistryValidatesUserHooksAdapter(t *testing.T) {
	tests := []struct {
		name       string
		definition Definition
		want       string
	}{
		{"target without adapter", Definition{UserHooksTarget: ".x/hooks.json"}, "userHooksAdapter is required"},
		{"adapter without target", Definition{ProjectSkillsDir: ".x/skills", UserHooksAdapter: UserHooksClaudeJSON}, "userHooksTarget is required"},
		{"unknown adapter", Definition{UserHooksTarget: ".x/hooks.json", UserHooksAdapter: "yaml-hooks"}, `unknown userHooksAdapter "yaml-hooks"`},
		{"escaping target", Definition{UserHooksTarget: "../shared/hooks.json", UserHooksAdapter: UserHooksCodexJSON}, "must stay inside the user home"},
		{"absolute target", Definition{UserHooksTarget: "/etc/hooks.json", UserHooksAdapter: UserHooksCodexJSON}, "must stay inside the user home"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := NewRegistry(map[ID]Definition{"custom": test.definition})
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("NewRegistry() error = %v, want %q", err, test.want)
			}
		})
	}

	registry, err := NewRegistry(map[ID]Definition{
		"hooks-only": {UserHooksTarget: "./.hooks-only//settings.json", UserHooksAdapter: UserHooksClaudeJSON},
		Pi:           {UserHooksTarget: ".pi/agent/custom-extensions"},
		Agy:          {UserHooksTarget: ".gemini/settings.json", UserHooksAdapter: UserHooksClaudeJSON},
	})
	if err != nil {
		t.Fatalf("hooks-only client rejected: %v", err)
	}
	target, adapter, err := registry.UserHooks("/tmp/home", "hooks-only")
	if err != nil || target != filepath.Join("/tmp/home", ".hooks-only", "settings.json") || adapter != UserHooksClaudeJSON {
		t.Fatalf("hooks-only UserHooks = %q %q, %v", target, adapter, err)
	}
	target, adapter, err = registry.UserHooks("/tmp/home", Pi)
	if err != nil || target != filepath.Join("/tmp/home", ".pi", "agent", "custom-extensions") || adapter != UserHooksPiExtension {
		t.Fatalf("overridden Pi UserHooks = %q %q, %v; want the built-in adapter kept", target, adapter, err)
	}
	target, adapter, err = registry.UserHooks("/tmp/home", Agy)
	if err != nil || target != filepath.Join("/tmp/home", ".gemini", "settings.json") || adapter != UserHooksClaudeJSON {
		t.Fatalf("overridden Agy UserHooks = %q %q, %v; want both fields replaced", target, adapter, err)
	}
}

func TestRegistryPreservesLegacyPiPromptTreeOverride(t *testing.T) {
	// Legacy registry.yaml that only overrides userPromptDir (without mode or
	// entry) keeps pre-OWL-35 tree mode instead of silently inheriting concat.
	treeRegistry, err := NewRegistry(map[ID]Definition{
		Pi: {UserPromptDir: ".pi"},
	})
	if err != nil {
		t.Fatalf("NewRegistry(pi tree override): %v", err)
	}
	if dir, err := treeRegistry.UserPromptTargetDir("/tmp/home", Pi); err != nil || dir != filepath.Join("/tmp/home", ".pi") {
		t.Fatalf("UserPromptTargetDir(pi) = %q, %v", dir, err)
	}
	if mode, entry, err := treeRegistry.UserPromptAdapter(Pi); err != nil || mode != PromptTree || entry != "" {
		t.Fatalf("UserPromptAdapter(pi) with userPromptDir-only override = %q %q, %v; want %q \"\"", mode, entry, err, PromptTree)
	}

	// Overriding an unrelated field on pi preserves built-in concat/AGENTS.md.
	partialRegistry, err := NewRegistry(map[ID]Definition{
		Pi: {ProjectSkillsDir: ".pi/custom-skills"},
	})
	if err != nil {
		t.Fatalf("NewRegistry(pi partial override): %v", err)
	}
	if mode, entry, err := partialRegistry.UserPromptAdapter(Pi); err != nil || mode != PromptConcat || entry != "AGENTS.md" {
		t.Fatalf("UserPromptAdapter(pi) without userPromptDir override = %q %q, %v; want concat AGENTS.md", mode, entry, err)
	}

	// Explicit userPromptMode: concat with custom userPromptDir keeps built-in entry.
	concatRegistry, err := NewRegistry(map[ID]Definition{
		Pi: {UserPromptDir: ".pi/custom", UserPromptMode: PromptConcat},
	})
	if err != nil {
		t.Fatalf("NewRegistry(pi explicit concat): %v", err)
	}
	if mode, entry, err := concatRegistry.UserPromptAdapter(Pi); err != nil || mode != PromptConcat || entry != "AGENTS.md" {
		t.Fatalf("UserPromptAdapter(pi) explicit concat = %q %q, %v; want concat AGENTS.md", mode, entry, err)
	}

	// Explicit userPromptEntry with custom userPromptDir keeps built-in concat mode.
	entryRegistry, err := NewRegistry(map[ID]Definition{
		Pi: {UserPromptDir: ".pi/custom", UserPromptEntry: "SYSTEM.md"},
	})
	if err != nil {
		t.Fatalf("NewRegistry(pi explicit entry): %v", err)
	}
	if mode, entry, err := entryRegistry.UserPromptAdapter(Pi); err != nil || mode != PromptConcat || entry != "SYSTEM.md" {
		t.Fatalf("UserPromptAdapter(pi) explicit entry = %q %q, %v; want concat SYSTEM.md", mode, entry, err)
	}

	// Path-only userPromptDir overrides on codex and agy must still inherit PromptConcat + AGENTS.md.
	for _, tc := range []struct {
		id  ID
		dir string
	}{
		{id: Codex, dir: ".codex-custom"},
		{id: Agy, dir: ".agy-custom"},
	} {
		reg, err := NewRegistry(map[ID]Definition{
			tc.id: {UserPromptDir: tc.dir},
		})
		if err != nil {
			t.Fatalf("NewRegistry(%s path-only userPromptDir): %v", tc.id, err)
		}
		if dir, err := reg.UserPromptTargetDir("/tmp/home", tc.id); err != nil || dir != filepath.Join("/tmp/home", tc.dir) {
			t.Fatalf("UserPromptTargetDir(%s) = %q, %v; want %q", tc.id, dir, err, filepath.Join("/tmp/home", tc.dir))
		}
		if mode, entry, err := reg.UserPromptAdapter(tc.id); err != nil || mode != PromptConcat || entry != "AGENTS.md" {
			t.Fatalf("UserPromptAdapter(%s) path-only userPromptDir = %q %q, %v; want concat AGENTS.md", tc.id, mode, entry, err)
		}
	}
}
