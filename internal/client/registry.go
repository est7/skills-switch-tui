package client

import (
	"fmt"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type ID string

type MCPFormat string
type UserHooksAdapter string
type PromptMode string
type SkillMode string
type Capability string

const (
	Codex  ID = "codex"
	Claude ID = "claude"
	Agy    ID = "agy"
	Pi     ID = "pi"
)

const (
	MCPClaudeJSON MCPFormat = "claude-json"
	MCPCodexTOML  MCPFormat = "codex-toml"
	MCPAgyJSON    MCPFormat = "agy-json"
	MCPPiJSON     MCPFormat = "pi-json"
)

// UserHooksAdapter names the reader that understands a client's native
// user-global hook configuration rooted at UserHooksTarget.
const (
	UserHooksClaudeJSON   UserHooksAdapter = "claude-json"
	UserHooksCodexJSON    UserHooksAdapter = "codex-json"
	UserHooksAgyPluginDir UserHooksAdapter = "agy-plugin-dir"
	UserHooksPiExtension  UserHooksAdapter = "pi-extension"
)

const (
	PromptTree   PromptMode = "tree"
	PromptConcat PromptMode = "concat"
)

const (
	SkillModeSymlink SkillMode = "symlink"
	SkillModeCopy    SkillMode = "copy"
)

const (
	CapabilitySkills          Capability = "skills"
	CapabilityProjectSkills   Capability = "project-skills"
	CapabilityGlobalSkills    Capability = "global-skills"
	CapabilitySystemPrompts   Capability = "system-prompts"
	CapabilityCommands        Capability = "commands"
	CapabilityProjectCommands Capability = "project-commands"
	CapabilityGlobalCommands  Capability = "global-commands"
	CapabilityHooks           Capability = "hooks"
	CapabilityAgents          Capability = "agents"
	CapabilityProjectAgents   Capability = "project-agents"
	CapabilityGlobalAgents    Capability = "global-agents"
	CapabilityOutputStyles    Capability = "output-styles"
	CapabilityMCP             Capability = "mcp"
	CapabilityProjectMCP      Capability = "project-mcp"
	CapabilityGlobalMCP       Capability = "global-mcp"
	CapabilityUserHooks       Capability = "user-hooks"
)

type Definition struct {
	ID                  ID
	ProjectSkillsDir    string
	ProjectSkillsMode   SkillMode
	UserSkillsDir       string
	UserPromptDir       string
	UserPromptMode      PromptMode
	UserPromptEntry     string
	ProjectCommandsDir  string
	UserCommandsDir     string
	ProjectHooksDir     string
	ProjectAgentsDir    string
	UserAgentsDir       string
	UserOutputStylesDir string
	ProjectMCPFile      string
	ProjectMCPFormat    MCPFormat
	UserMCPFile         string
	UserMCPFormat       MCPFormat
	UserHooksTarget     string
	UserHooksAdapter    UserHooksAdapter
}

type Registry struct {
	ordered []Definition
	byID    map[ID]Definition
}

var clientIDPattern = regexp.MustCompile(`^[a-z][a-z0-9_-]*$`)

var builtins = []Definition{
	{
		ID:                 Codex,
		ProjectSkillsDir:   ".agents/skills",
		ProjectSkillsMode:  SkillModeSymlink,
		UserSkillsDir:      ".agents/skills",
		UserPromptDir:      ".codex",
		UserPromptMode:     PromptConcat,
		UserPromptEntry:    "AGENTS.md",
		ProjectCommandsDir: ".codex/prompts",
		UserCommandsDir:    ".codex/prompts",
		ProjectHooksDir:    ".codex/hooks",
		ProjectAgentsDir:   ".codex/agents",
		UserAgentsDir:      ".codex/agents",
		ProjectMCPFile:     ".codex/config.toml",
		ProjectMCPFormat:   MCPCodexTOML,
		UserMCPFile:        ".codex/config.toml",
		UserMCPFormat:      MCPCodexTOML,
		UserHooksTarget:    ".codex/hooks.json",
		UserHooksAdapter:   UserHooksCodexJSON,
	},
	{
		ID:                  Claude,
		ProjectSkillsDir:    ".claude/skills",
		ProjectSkillsMode:   SkillModeSymlink,
		UserSkillsDir:       ".claude/skills",
		UserPromptDir:       ".claude",
		UserPromptMode:      PromptTree,
		ProjectCommandsDir:  ".claude/commands",
		UserCommandsDir:     ".claude/commands",
		ProjectHooksDir:     ".claude/hooks",
		ProjectAgentsDir:    ".claude/agents",
		UserAgentsDir:       ".claude/agents",
		UserOutputStylesDir: ".claude/output-styles",
		ProjectMCPFile:      ".mcp.json",
		ProjectMCPFormat:    MCPClaudeJSON,
		UserMCPFile:         ".claude.json",
		UserMCPFormat:       MCPClaudeJSON,
		UserHooksTarget:     ".claude/settings.json",
		UserHooksAdapter:    UserHooksClaudeJSON,
	},
	// Antigravity (agy) ignores project-scope symlinks that resolve outside the
	// workspace root, so project Skills must be materialized as managed copies
	// under its native .agents/skills directory; global Skills, agents, MCP, and
	// concat prompts live under ~/.gemini/config where symlinks work natively.
	// ProjectAgentsDir is intentionally left empty: a live probe against agy 1.5.24
	// confirmed .agents/agents/ loads in-workspace files but silently ignores
	// symlinks resolving outside the workspace root.
	{
		ID:                Agy,
		ProjectSkillsDir:  ".agents/skills",
		ProjectSkillsMode: SkillModeCopy,
		UserSkillsDir:     ".gemini/config/skills",
		UserPromptDir:     ".gemini/config",
		UserPromptMode:    PromptConcat,
		UserPromptEntry:   "AGENTS.md",
		UserAgentsDir:     ".gemini/config/agents",
		ProjectMCPFile:    ".agents/mcp_config.json",
		ProjectMCPFormat:  MCPAgyJSON,
		UserMCPFile:       ".gemini/config/mcp_config.json",
		UserMCPFormat:     MCPAgyJSON,
		UserHooksTarget:   ".gemini/config/plugins",
		UserHooksAdapter:  UserHooksAgyPluginDir,
	},
	// Pi uses its native .pi/ and ~/.pi/agent/ directories for independent
	// per-client toggling (Pi deduplicates identical symlink targets across
	// .pi/skills and .agents/skills by canonical realpath). Pi has no built-in
	// sub-agents and uses .pi/extensions for TS/JS modules rather than legacy
	// project hook scripts.
	{
		ID:                 Pi,
		ProjectSkillsDir:   ".pi/skills",
		ProjectSkillsMode:  SkillModeSymlink,
		UserSkillsDir:      ".pi/agent/skills",
		UserPromptDir:      ".pi/agent",
		UserPromptMode:     PromptConcat,
		UserPromptEntry:    "AGENTS.md",
		ProjectCommandsDir: ".pi/prompts",
		UserCommandsDir:    ".pi/agent/prompts",
		ProjectMCPFile:     ".pi/mcp.json",
		ProjectMCPFormat:   MCPPiJSON,
		UserMCPFile:        ".pi/agent/mcp.json",
		UserMCPFormat:      MCPPiJSON,
		UserHooksTarget:    ".pi/agent/extensions",
		UserHooksAdapter:   UserHooksPiExtension,
	},
}

func NewRegistry(configured map[ID]Definition) (Registry, error) {
	definitions := make(map[ID]Definition, len(builtins)+len(configured))
	for _, definition := range builtins {
		definitions[definition.ID] = definition
	}
	for id, configuredDefinition := range configured {
		definition := configuredDefinition
		definition.ID = id
		if builtin, ok := definitions[id]; ok {
			definition = mergeDefinition(builtin, definition)
		}
		definition = normalizeDefinition(definition)
		if err := validateDefinition(definition); err != nil {
			return Registry{}, err
		}
		definitions[id] = definition
	}

	ordered := make([]Definition, 0, len(definitions))
	for _, builtin := range builtins {
		ordered = append(ordered, definitions[builtin.ID])
		delete(definitions, builtin.ID)
	}
	customIDs := make([]string, 0, len(definitions))
	for id := range definitions {
		customIDs = append(customIDs, string(id))
	}
	sort.Strings(customIDs)
	for _, rawID := range customIDs {
		ordered = append(ordered, definitions[ID(rawID)])
	}

	byID := make(map[ID]Definition, len(ordered))
	for index, definition := range ordered {
		definition = normalizeDefinition(definition)
		if err := validateDefinition(definition); err != nil {
			return Registry{}, err
		}
		ordered[index] = definition
		byID[definition.ID] = definition
	}
	return Registry{ordered: ordered, byID: byID}, nil
}

func mergeDefinition(base, override Definition) Definition {
	base.ID = override.ID
	if override.ProjectSkillsDir != "" {
		base.ProjectSkillsDir = override.ProjectSkillsDir
	}
	if override.ProjectSkillsMode != "" {
		base.ProjectSkillsMode = override.ProjectSkillsMode
	}
	if override.UserSkillsDir != "" {
		base.UserSkillsDir = override.UserSkillsDir
	}
	if override.UserPromptDir != "" {
		base.UserPromptDir = override.UserPromptDir
		// Pre-OWL-35 registry.yaml entries for pi with userPromptDir alone
		// defaulted to tree mode when userPromptMode and userPromptEntry were
		// omitted. Preserve that default strictly for pi while keeping concat
		// built-ins (codex, agy) on their concat+AGENTS.md defaults.
		if base.ID == Pi && override.UserPromptMode == "" && override.UserPromptEntry == "" {
			base.UserPromptMode = PromptTree
			base.UserPromptEntry = ""
		}
	}
	if override.UserPromptMode != "" {
		base.UserPromptMode = override.UserPromptMode
		if override.UserPromptMode == PromptTree {
			base.UserPromptEntry = ""
		}
	}
	if override.UserPromptEntry != "" {
		base.UserPromptEntry = override.UserPromptEntry
	}
	if override.ProjectCommandsDir != "" {
		base.ProjectCommandsDir = override.ProjectCommandsDir
	}
	if override.UserCommandsDir != "" {
		base.UserCommandsDir = override.UserCommandsDir
	}
	if override.ProjectHooksDir != "" {
		base.ProjectHooksDir = override.ProjectHooksDir
	}
	if override.ProjectAgentsDir != "" {
		base.ProjectAgentsDir = override.ProjectAgentsDir
	}
	if override.UserAgentsDir != "" {
		base.UserAgentsDir = override.UserAgentsDir
	}
	if override.UserOutputStylesDir != "" {
		base.UserOutputStylesDir = override.UserOutputStylesDir
	}
	if override.ProjectMCPFile != "" {
		base.ProjectMCPFile = override.ProjectMCPFile
	}
	if override.ProjectMCPFormat != "" {
		base.ProjectMCPFormat = override.ProjectMCPFormat
	}
	if override.UserMCPFile != "" {
		base.UserMCPFile = override.UserMCPFile
	}
	if override.UserMCPFormat != "" {
		base.UserMCPFormat = override.UserMCPFormat
	}
	if override.UserHooksTarget != "" {
		base.UserHooksTarget = override.UserHooksTarget
	}
	if override.UserHooksAdapter != "" {
		base.UserHooksAdapter = override.UserHooksAdapter
	}
	return base
}

func normalizeDefinition(definition Definition) Definition {
	definition.ProjectSkillsDir = cleanRelativePath(definition.ProjectSkillsDir)
	definition.UserSkillsDir = cleanRelativePath(definition.UserSkillsDir)
	definition.UserPromptDir = cleanRelativePath(definition.UserPromptDir)
	definition.UserPromptEntry = cleanRelativePath(definition.UserPromptEntry)
	definition.ProjectCommandsDir = cleanRelativePath(definition.ProjectCommandsDir)
	definition.UserCommandsDir = cleanRelativePath(definition.UserCommandsDir)
	definition.ProjectHooksDir = cleanRelativePath(definition.ProjectHooksDir)
	definition.ProjectAgentsDir = cleanRelativePath(definition.ProjectAgentsDir)
	definition.UserAgentsDir = cleanRelativePath(definition.UserAgentsDir)
	definition.UserOutputStylesDir = cleanRelativePath(definition.UserOutputStylesDir)
	definition.ProjectMCPFile = cleanRelativePath(definition.ProjectMCPFile)
	definition.UserMCPFile = cleanRelativePath(definition.UserMCPFile)
	definition.UserHooksTarget = cleanRelativePath(definition.UserHooksTarget)
	if definition.ProjectSkillsDir != "" && definition.ProjectSkillsMode == "" {
		definition.ProjectSkillsMode = SkillModeSymlink
	}
	if definition.UserPromptDir != "" && definition.UserPromptMode == "" {
		definition.UserPromptMode = PromptTree
	}
	return definition
}

func cleanRelativePath(raw string) string {
	if raw == "" {
		return ""
	}
	return filepath.ToSlash(filepath.Clean(filepath.FromSlash(raw)))
}

func DefaultRegistry() Registry {
	registry, err := NewRegistry(nil)
	if err != nil {
		panic(err)
	}
	return registry
}

func (r Registry) IDs() []ID {
	ids := make([]ID, 0, len(r.ordered))
	for _, definition := range r.ordered {
		ids = append(ids, definition.ID)
	}
	return ids
}

func (r Registry) IDsFor(capability Capability) []ID {
	ids := make([]ID, 0, len(r.ordered))
	for _, definition := range r.ordered {
		if definition.Supports(capability) {
			ids = append(ids, definition.ID)
		}
	}
	return ids
}

func (r Registry) Supports(id ID, capability Capability) bool {
	definition, ok := r.byID[id]
	return ok && definition.Supports(capability)
}

func (r Registry) Require(id ID, capability Capability) error {
	if !r.Has(id) {
		return fmt.Errorf("unknown client %q", id)
	}
	if !r.Supports(id, capability) {
		return fmt.Errorf("client %s does not support %s", id, capability)
	}
	return nil
}

func (d Definition) Supports(capability Capability) bool {
	switch capability {
	case CapabilitySkills:
		return d.ProjectSkillsDir != "" || d.UserSkillsDir != ""
	case CapabilityProjectSkills:
		return d.ProjectSkillsDir != ""
	case CapabilityGlobalSkills:
		return d.UserSkillsDir != ""
	case CapabilitySystemPrompts:
		return d.UserPromptDir != ""
	case CapabilityCommands:
		return d.ProjectCommandsDir != "" || d.UserCommandsDir != ""
	case CapabilityProjectCommands:
		return d.ProjectCommandsDir != ""
	case CapabilityGlobalCommands:
		return d.UserCommandsDir != ""
	case CapabilityHooks:
		return d.ProjectHooksDir != ""
	case CapabilityAgents:
		return d.ProjectAgentsDir != "" || d.UserAgentsDir != ""
	case CapabilityProjectAgents:
		return d.ProjectAgentsDir != ""
	case CapabilityGlobalAgents:
		return d.UserAgentsDir != ""
	case CapabilityOutputStyles:
		return d.UserOutputStylesDir != ""
	case CapabilityMCP:
		return (d.ProjectMCPFile != "" && d.ProjectMCPFormat != "") || (d.UserMCPFile != "" && d.UserMCPFormat != "")
	case CapabilityProjectMCP:
		return d.ProjectMCPFile != "" && d.ProjectMCPFormat != ""
	case CapabilityGlobalMCP:
		return d.UserMCPFile != "" && d.UserMCPFormat != ""
	case CapabilityUserHooks:
		return d.UserHooksTarget != "" && d.UserHooksAdapter != ""
	default:
		return false
	}
}

func (r Registry) Definitions() []Definition {
	return append([]Definition(nil), r.ordered...)
}

func (r Registry) Has(id ID) bool {
	_, ok := r.byID[id]
	return ok
}

func (r Registry) Definition(id ID) (Definition, bool) {
	definition, ok := r.byID[id]
	return definition, ok
}

func (r Registry) TargetDir(projectRoot string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.ProjectSkillsDir == "" {
		return "", fmt.Errorf("client %s does not support skills", id)
	}
	return filepath.Join(projectRoot, filepath.FromSlash(definition.ProjectSkillsDir)), nil
}

func (r Registry) ProjectSkillsMode(id ID) (SkillMode, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.ProjectSkillsDir == "" {
		return "", fmt.Errorf("client %s does not support skills", id)
	}
	if definition.ProjectSkillsMode == "" {
		return SkillModeSymlink, nil
	}
	return definition.ProjectSkillsMode, nil
}

func (r Registry) UserSkillsTargetDir(userHome string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserSkillsDir == "" {
		return "", fmt.Errorf("client %s does not support global skills", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserSkillsDir)), nil
}

func (r Registry) UserPromptTargetDir(userHome string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserPromptDir == "" {
		return "", fmt.Errorf("client %s does not support system prompts", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserPromptDir)), nil
}

func (r Registry) UserPromptAdapter(id ID) (PromptMode, string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserPromptDir == "" {
		return "", "", fmt.Errorf("client %s does not support system prompts", id)
	}
	return definition.UserPromptMode, definition.UserPromptEntry, nil
}

func (r Registry) ProjectCommandsTargetDir(projectRoot string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.ProjectCommandsDir == "" {
		return "", fmt.Errorf("client %s does not support project commands", id)
	}
	return filepath.Join(projectRoot, filepath.FromSlash(definition.ProjectCommandsDir)), nil
}

func (r Registry) UserCommandsTargetDir(userHome string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserCommandsDir == "" {
		return "", fmt.Errorf("client %s does not support global commands", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserCommandsDir)), nil
}

func (r Registry) ProjectHooksTargetDir(projectRoot string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.ProjectHooksDir == "" {
		return "", fmt.Errorf("client %s does not support hooks", id)
	}
	return filepath.Join(projectRoot, filepath.FromSlash(definition.ProjectHooksDir)), nil
}

func (r Registry) ProjectAgentsTargetDir(projectRoot string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.ProjectAgentsDir == "" {
		return "", fmt.Errorf("client %s does not support project agents", id)
	}
	return filepath.Join(projectRoot, filepath.FromSlash(definition.ProjectAgentsDir)), nil
}

func (r Registry) UserAgentsTargetDir(userHome string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserAgentsDir == "" {
		return "", fmt.Errorf("client %s does not support global agents", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserAgentsDir)), nil
}

func (r Registry) UserOutputStylesTargetDir(userHome string, id ID) (string, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserOutputStylesDir == "" {
		return "", fmt.Errorf("client %s does not support output styles", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserOutputStylesDir)), nil
}

func (r Registry) MCPProjectFile(projectRoot string, id ID) (string, MCPFormat, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", "", fmt.Errorf("unknown client %q", id)
	}
	if definition.ProjectMCPFile == "" || definition.ProjectMCPFormat == "" {
		return "", "", fmt.Errorf("client %s does not support project MCP", id)
	}
	return filepath.Join(projectRoot, filepath.FromSlash(definition.ProjectMCPFile)), definition.ProjectMCPFormat, nil
}

func (r Registry) MCPUserFile(userHome string, id ID) (string, MCPFormat, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", "", fmt.Errorf("unknown client %q", id)
	}
	if definition.UserMCPFile == "" || definition.UserMCPFormat == "" {
		return "", "", fmt.Errorf("client %s does not support global MCP", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserMCPFile)), definition.UserMCPFormat, nil
}

// UserHooks returns the absolute root of a client's native user-global hook
// configuration and the adapter that reads it.
func (r Registry) UserHooks(userHome string, id ID) (string, UserHooksAdapter, error) {
	definition, ok := r.byID[id]
	if !ok {
		return "", "", fmt.Errorf("unknown client %q", id)
	}
	if !definition.Supports(CapabilityUserHooks) {
		return "", "", fmt.Errorf("client %s does not support user hooks", id)
	}
	return filepath.Join(userHome, filepath.FromSlash(definition.UserHooksTarget)), definition.UserHooksAdapter, nil
}

func validateDefinition(definition Definition) error {
	if !clientIDPattern.MatchString(string(definition.ID)) {
		return fmt.Errorf("invalid client id %q", definition.ID)
	}
	if err := validateRelativePath(definition.ProjectSkillsDir, false); err != nil {
		return fmt.Errorf("client %s projectSkillsDir must stay inside the project: %q", definition.ID, definition.ProjectSkillsDir)
	}
	switch definition.ProjectSkillsMode {
	case "":
	case SkillModeSymlink, SkillModeCopy:
		if definition.ProjectSkillsDir == "" {
			return fmt.Errorf("client %s projectSkillsDir is required when projectSkillsMode is set", definition.ID)
		}
	default:
		return fmt.Errorf("client %s has unknown projectSkillsMode %q", definition.ID, definition.ProjectSkillsMode)
	}
	if err := validateRelativePath(definition.UserSkillsDir, false); err != nil {
		return fmt.Errorf("client %s userSkillsDir must stay inside the user home: %q", definition.ID, definition.UserSkillsDir)
	}
	if err := validateRelativePath(definition.UserPromptDir, false); err != nil {
		return fmt.Errorf("client %s userPromptDir must stay inside the user home: %q", definition.ID, definition.UserPromptDir)
	}
	switch definition.UserPromptMode {
	case "":
		if definition.UserPromptDir != "" {
			return fmt.Errorf("client %s userPromptMode is required when userPromptDir is set", definition.ID)
		}
	case PromptTree:
		if definition.UserPromptEntry != "" {
			return fmt.Errorf("client %s userPromptEntry is only valid for concat prompts", definition.ID)
		}
	case PromptConcat:
		if definition.UserPromptDir == "" {
			return fmt.Errorf("client %s userPromptDir is required for concat prompts", definition.ID)
		}
		if definition.UserPromptEntry == "" {
			return fmt.Errorf("client %s userPromptEntry is required for concat prompts", definition.ID)
		}
		if err := validateRelativePath(definition.UserPromptEntry, true); err != nil {
			return fmt.Errorf("client %s userPromptEntry must stay inside the prompt directory: %q", definition.ID, definition.UserPromptEntry)
		}
	default:
		return fmt.Errorf("client %s has unknown userPromptMode %q", definition.ID, definition.UserPromptMode)
	}
	if err := validateRelativePath(definition.ProjectCommandsDir, false); err != nil {
		return fmt.Errorf("client %s projectCommandsDir must stay inside the project: %q", definition.ID, definition.ProjectCommandsDir)
	}
	if err := validateRelativePath(definition.UserCommandsDir, false); err != nil {
		return fmt.Errorf("client %s userCommandsDir must stay inside the user home: %q", definition.ID, definition.UserCommandsDir)
	}
	if err := validateRelativePath(definition.ProjectHooksDir, false); err != nil {
		return fmt.Errorf("client %s projectHooksDir must stay inside the project: %q", definition.ID, definition.ProjectHooksDir)
	}
	if err := validateRelativePath(definition.ProjectAgentsDir, false); err != nil {
		return fmt.Errorf("client %s projectAgentsDir must stay inside the project: %q", definition.ID, definition.ProjectAgentsDir)
	}
	if err := validateRelativePath(definition.UserAgentsDir, false); err != nil {
		return fmt.Errorf("client %s userAgentsDir must stay inside the user home: %q", definition.ID, definition.UserAgentsDir)
	}
	if err := validateRelativePath(definition.UserOutputStylesDir, false); err != nil {
		return fmt.Errorf("client %s userOutputStylesDir must stay inside the user home: %q", definition.ID, definition.UserOutputStylesDir)
	}
	if definition.ProjectSkillsDir == "" &&
		definition.UserSkillsDir == "" &&
		definition.UserPromptDir == "" &&
		definition.ProjectCommandsDir == "" &&
		definition.UserCommandsDir == "" &&
		definition.ProjectHooksDir == "" &&
		definition.ProjectAgentsDir == "" &&
		definition.UserAgentsDir == "" &&
		definition.UserOutputStylesDir == "" &&
		definition.ProjectMCPFile == "" &&
		definition.UserMCPFile == "" &&
		definition.UserHooksTarget == "" {
		return fmt.Errorf("client %s must declare at least one resource adapter", definition.ID)
	}
	if definition.ProjectMCPFile != "" {
		if err := validateRelativePath(definition.ProjectMCPFile, false); err != nil {
			return fmt.Errorf("client %s projectMCPFile must stay inside the project: %q", definition.ID, definition.ProjectMCPFile)
		}
		if definition.ProjectMCPFormat == "" {
			return fmt.Errorf("client %s projectMCPFormat is required when projectMCPFile is set", definition.ID)
		}
	}
	if definition.ProjectMCPFile == "" && definition.ProjectMCPFormat != "" {
		return fmt.Errorf("client %s projectMCPFile is required when projectMCPFormat is set", definition.ID)
	}
	switch definition.ProjectMCPFormat {
	case "", MCPClaudeJSON, MCPCodexTOML, MCPAgyJSON, MCPPiJSON:
	default:
		return fmt.Errorf("client %s has unknown projectMCPFormat %q", definition.ID, definition.ProjectMCPFormat)
	}
	if definition.UserMCPFile != "" {
		if err := validateRelativePath(definition.UserMCPFile, false); err != nil {
			return fmt.Errorf("client %s userMCPFile must stay inside the user home: %q", definition.ID, definition.UserMCPFile)
		}
		if definition.UserMCPFormat == "" {
			return fmt.Errorf("client %s userMCPFormat is required when userMCPFile is set", definition.ID)
		}
	}
	if definition.UserMCPFile == "" && definition.UserMCPFormat != "" {
		return fmt.Errorf("client %s userMCPFile is required when userMCPFormat is set", definition.ID)
	}
	switch definition.UserMCPFormat {
	case "", MCPClaudeJSON, MCPCodexTOML, MCPAgyJSON, MCPPiJSON:
	default:
		return fmt.Errorf("client %s has unknown userMCPFormat %q", definition.ID, definition.UserMCPFormat)
	}
	if definition.UserHooksTarget != "" {
		if err := validateRelativePath(definition.UserHooksTarget, false); err != nil {
			return fmt.Errorf("client %s userHooksTarget must stay inside the user home: %q", definition.ID, definition.UserHooksTarget)
		}
		if definition.UserHooksAdapter == "" {
			return fmt.Errorf("client %s userHooksAdapter is required when userHooksTarget is set", definition.ID)
		}
	}
	if definition.UserHooksTarget == "" && definition.UserHooksAdapter != "" {
		return fmt.Errorf("client %s userHooksTarget is required when userHooksAdapter is set", definition.ID)
	}
	switch definition.UserHooksAdapter {
	case "", UserHooksClaudeJSON, UserHooksCodexJSON, UserHooksAgyPluginDir, UserHooksPiExtension:
	default:
		return fmt.Errorf("client %s has unknown userHooksAdapter %q", definition.ID, definition.UserHooksAdapter)
	}
	return nil
}

func validateRelativePath(raw string, allowRoot bool) error {
	if raw == "" {
		return nil
	}
	path := filepath.Clean(filepath.FromSlash(raw))
	if (!allowRoot && path == ".") || filepath.IsAbs(path) || path == ".." || strings.HasPrefix(path, ".."+string(filepath.Separator)) {
		return fmt.Errorf("path escapes root")
	}
	return nil
}
