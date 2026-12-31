package cli

import (
	"strings"

	"github.com/spf13/cobra"
)

// ConfirmationTier classifies the consequence of a command (agent-cli-design R6).
type ConfirmationTier string

const (
	TierNone          ConfirmationTier = "none"
	TierUndoable      ConfirmationTier = "undoable"
	TierRecoverable   ConfirmationTier = "recoverable"
	TierUnrecoverable ConfirmationTier = "unrecoverable"
	TierCatastrophic  ConfirmationTier = "catastrophic"
)

// ArgContract declares one positional argument's name and zero-trust kind.
type ArgContract struct {
	Name     string    `json:"name"`
	Kind     InputKind `json:"-"`
	Required bool      `json:"required"`
	Variadic bool      `json:"variadic,omitempty"`
	Help     string    `json:"help,omitempty"`
}

// CommandContract is the single source of truth for a leaf command's
// machine-readable metadata (`rig schema`) and pre-I/O input validation.
type CommandContract struct {
	Mutating         bool
	Idempotent       bool
	SupportsDryRun   bool
	List             bool
	RawPassthrough   bool
	ConfirmationTier ConfirmationTier
	Args             []ArgContract
	FlagKinds        map[string]InputKind
	Guardrails       []string
	Examples         []string
}

func commandContractKey(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	parts := strings.Fields(cmd.CommandPath())
	if len(parts) <= 1 {
		return ""
	}
	return strings.Join(parts[1:], " ")
}

var commandSpecs = map[string]CommandContract{
	"version": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig version", "rig version --json", "rig --version"},
	},
	"schema": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args: []ArgContract{
			{Name: "target", Kind: KindCommand, Required: false, Variadic: true, Help: "errors, a command group, or a command path (dot or space separated)"},
		},
		Examples: []string{"rig schema", "rig schema errors", "rig schema skills.list"},
	},
	"resolve": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args:             []ArgContract{{Name: "target", Kind: KindPath, Required: true, Help: "catalog ID, short resource name, or filesystem path"}},
		Guardrails: []string{
			"read-only and offline; works inside non-Git directories and without catalog.yaml",
			"always check ownership and editable before editing a skill or resource; vendor and archived sources are read-only",
		},
		Examples: []string{
			"rig resolve .agents/skills/demo/SKILL.md",
			"rig resolve demo",
			"rig resolve local-shared/core/alpha",
		},
	},
	"skill list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Guardrails:       []string{"offline and zero-config; reads topics embedded inside the rig binary"},
		Examples:         []string{"rig skill list", "rig skill list --text"},
	},
	"skill show": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args: []ArgContract{
			{Name: "topic", Kind: KindID, Required: false, Help: "embedded guide topic name (omit for topic index)"},
		},
		Guardrails: []string{"offline and zero-config; exits 4 (not_found) for unknown topics"},
		Examples:   []string{"rig skill show --text", "rig skill show resolve --text"},
	},
	"skill install": {
		Mutating:         true,
		Idempotent:       true,
		SupportsDryRun:   true,
		ConfirmationTier: TierUndoable,
		FlagKinds: map[string]InputKind{
			"dir": KindPath,
		},
		Guardrails: []string{
			"writes only <dir>/rig/SKILL.md atomically; defaults to ~/.agents/resources/skills/local/shared when present else ~/.agents/skills",
			"refuses to overwrite a foreign SKILL.md without metadata.rig-stub (exit 5 conflict)",
		},
		Examples: []string{"rig skill install --dry-run", "rig skill install --dir ~/.agents/resources/skills/local/shared"},
	},
	"status": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig --project \"$PROJECT\" status", "rig status --pretty"},
	},
	"doctor": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Guardrails:       []string{"exits 1 with error.code=check_failed when issues are detected"},
		Examples:         []string{"rig --project \"$PROJECT\" doctor"},
	},
	"init": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Guardrails:       []string{"preserves existing catalogs and configurations; never adds a self-referential submodule"},
		Examples:         []string{"rig init", "rig --resources ~/.agents/resources init"},
	},
	"tui": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierUndoable,
		Guardrails:       []string{"requires real TTY on both stdin and stdout; fails with exit 2 off a TTY"},
		Examples:         []string{"rig tui"},
	},
	"skills list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		FlagKinds: map[string]InputKind{
			"scope": KindSingleLine,
			"tag":   KindID,
		},
		Examples: []string{"rig skills list", "rig skills list --scope global --fields id,name,clients --limit 20"},
	},
	"skills discover": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		FlagKinds: map[string]InputKind{
			"scope": KindSingleLine,
		},
		Examples: []string{"rig --project \"$PROJECT\" skills discover"},
	},
	"skills adopt": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierRecoverable,
		Args: []ArgContract{
			{Name: "path", Kind: KindPath, Required: true, Variadic: true, Help: "unmanaged skill directory path(s) to adopt into the local catalog"},
		},
		FlagKinds: map[string]InputKind{
			"scope": KindSingleLine,
			"group": KindID,
		},
		Examples: []string{"rig --project \"$PROJECT\" skills adopt .claude/skills/my-skill"},
	},
	"skills show": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args: []ArgContract{
			{Name: "skill-id", Kind: KindCatalogID, Required: true, Help: "catalog skill ID"},
		},
		Examples: []string{"rig skills show local-shared/my-skill/my-skill"},
	},
	"skills enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "skill-id", Kind: KindCatalogID, Required: false, Help: "catalog skill ID (mutually exclusive with --source and --tag)"},
		},
		FlagKinds: map[string]InputKind{
			"client": KindID,
			"source": KindCatalogID,
			"tag":    KindID,
			"scope":  KindSingleLine,
		},
		Guardrails: []string{"pass every target client in one command for atomic preflight", "project and global scopes are mutually exclusive per skill name"},
		Examples:   []string{"rig skills enable local-shared/demo/demo --client claude --client codex", "rig skills enable --tag ui --client claude"},
	},
	"skills disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "skill-id", Kind: KindCatalogID, Required: false, Help: "catalog skill ID (mutually exclusive with --source and --tag)"},
		},
		FlagKinds: map[string]InputKind{
			"client": KindID,
			"source": KindCatalogID,
			"tag":    KindID,
			"scope":  KindSingleLine,
		},
		Guardrails: []string{"removes projections only and preserves the SSOT"},
		Examples:   []string{"rig skills disable local-shared/demo/demo --client claude --client codex"},
	},
	"skills create": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "name", Kind: KindID, Required: true, Help: "new local skill name"},
		},
		FlagKinds: map[string]InputKind{
			"group":       KindID,
			"scope":       KindSingleLine,
			"description": KindTextLine,
		},
		Examples: []string{"rig skills create my-skill --description \"Describe the workflow.\""},
	},
	"skills delete": {
		Mutating:         true,
		Idempotent:       false,
		SupportsDryRun:   true,
		ConfirmationTier: TierCatastrophic,
		Args: []ArgContract{
			{Name: "skill-or-group-id", Kind: KindCatalogID, Required: true, Help: "local skill or group ID to permanently delete from SSOT"},
		},
		FlagKinds: map[string]InputKind{
			"confirm": KindCatalogID,
			"client":  KindID,
		},
		Guardrails: []string{"irreversible SSOT deletion requires --confirm <id>; -y/--yes is rejected", "use --dry-run to preview retired projections and deleted SSOT path"},
		Examples:   []string{"rig skills delete local-shared/demo/demo --dry-run", "rig skills delete local-shared/demo/demo --confirm local-shared/demo/demo"},
	},
	"skills prune": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierRecoverable,
		FlagKinds: map[string]InputKind{
			"scope": KindSingleLine,
		},
		Guardrails: []string{"lists orphaned projections without modifying disk unless --yes is passed"},
		Examples:   []string{"rig skills prune", "rig skills prune --yes"},
	},
	"skills tag list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig skills tag list"},
	},
	"skills tag show": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args: []ArgContract{
			{Name: "tag", Kind: KindID, Required: true, Help: "tag name"},
		},
		Examples: []string{"rig skills tag show ui"},
	},
	"skills tag add": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "tag", Kind: KindID, Required: true, Help: "tag name"},
		},
		FlagKinds: map[string]InputKind{
			"source":      KindCatalogID,
			"skill":       KindCatalogID,
			"exclude":     KindCatalogID,
			"description": KindTextLine,
		},
		Examples: []string{"rig skills tag add ui --skill local-shared/demo/demo --description \"UI skills\""},
	},
	"skills tag remove": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "tag", Kind: KindID, Required: true, Help: "tag name"},
		},
		FlagKinds: map[string]InputKind{
			"source":  KindCatalogID,
			"skill":   KindCatalogID,
			"exclude": KindCatalogID,
		},
		Examples: []string{"rig skills tag remove ui --skill local-shared/demo/demo", "rig skills tag remove ui --all"},
	},
	"sources list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig sources list", "rig sources list --archive --limit 50"},
	},
	"sources add": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierRecoverable,
		Args: []ArgContract{
			{Name: "git-url", Kind: KindURL, Required: true, Help: "Git repository URL or owner/repo shorthand"},
		},
		FlagKinds: map[string]InputKind{
			"name":               KindCatalogID,
			"branch":             KindSingleLine,
			"client":             KindID,
			"skill-path":         KindSingleLine,
			"sparse":             KindSingleLine,
			"discovery-priority": KindSingleLine,
		},
		Examples: []string{"rig sources add owner/repo"},
	},
	"sources update": {
		Mutating:         true,
		Idempotent:       true,
		SupportsDryRun:   true,
		ConfirmationTier: TierRecoverable,
		Args: []ArgContract{
			{Name: "source-id", Kind: KindCatalogID, Required: false, Help: "vendor source ID (omit to update all vendor sources)"},
		},
		Guardrails: []string{"real updates discard local edits in vendor mirror checkouts; preview with --dry-run"},
		Examples:   []string{"rig sources update --dry-run", "rig sources update vendor-shared/owner/repo"},
	},
	"sources remove": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierUnrecoverable,
		Args: []ArgContract{
			{Name: "source-id", Kind: KindCatalogID, Required: true, Help: "vendor source ID to unregister and remove"},
		},
		Guardrails: []string{"refuses dirty vendor checkouts; retires managed projections in current project and global scopes"},
		Examples:   []string{"rig sources remove vendor-shared/owner/repo"},
	},
	"sources migrate": {
		Mutating:         true,
		Idempotent:       true,
		SupportsDryRun:   true,
		ConfirmationTier: TierRecoverable,
		Guardrails:       []string{"preview planned relocations with --dry-run first"},
		Examples:         []string{"rig sources migrate --dry-run", "rig sources migrate"},
	},
	"mcp list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		FlagKinds: map[string]InputKind{
			"scope": KindSingleLine,
		},
		Examples: []string{"rig mcp list", "rig mcp list --scope global"},
	},
	"mcp enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "server", Kind: KindID, Required: true, Help: "MCP server name"},
		},
		FlagKinds: map[string]InputKind{
			"client": KindID,
			"scope":  KindSingleLine,
		},
		Examples: []string{"rig mcp enable context7 --client claude --client codex"},
	},
	"mcp disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "server", Kind: KindID, Required: true, Help: "MCP server name"},
		},
		FlagKinds: map[string]InputKind{
			"client": KindID,
			"scope":  KindSingleLine,
		},
		Examples: []string{"rig mcp disable context7 --client claude --client codex"},
	},
	"mcp add": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "name", Kind: KindID, Required: true, Help: "MCP server name"},
		},
		FlagKinds: map[string]InputKind{
			"command":   KindTextLine,
			"arg":       KindTextLine,
			"env":       KindTextLine,
			"cwd":       KindPath,
			"url":       KindURL,
			"header":    KindTextLine,
			"transport": KindSingleLine,
		},
		Guardrails: []string{"never store plaintext secrets; use ${ENV_VAR} references"},
		Examples:   []string{"rig mcp add context7 --command npx --arg -y --arg ctx7"},
	},
	"mcp import": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "json", Kind: KindBody, Required: false, Help: "inline MCP JSON definition (or pass --file or stdin)"},
		},
		FlagKinds: map[string]InputKind{
			"file": KindPath,
			"name": KindID,
		},
		Guardrails: []string{"rejects plaintext secret-like env vars or headers; use ${ENV_VAR}"},
		Examples:   []string{"rig mcp import --file servers.json"},
	},
	"mcp remove": {
		Mutating:         true,
		Idempotent:       false,
		ConfirmationTier: TierUnrecoverable,
		Args: []ArgContract{
			{Name: "name", Kind: KindID, Required: true, Help: "MCP server name to remove from catalog"},
		},
		Examples: []string{"rig mcp remove context7"},
	},
	"prompts list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig prompts list"},
	},
	"prompts build": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "group", Kind: KindID, Required: true, Help: "concat system prompt group ID"},
		},
		Examples: []string{"rig prompts build codex-prompt"},
	},
	"prompts enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "group", Kind: KindID, Required: true, Help: "system prompt group ID"},
		},
		Examples: []string{"rig prompts enable claude-prompt"},
	},
	"prompts disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args: []ArgContract{
			{Name: "group", Kind: KindID, Required: true, Help: "system prompt group ID"},
		},
		Examples: []string{"rig prompts disable claude-prompt"},
	},
	"commands list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		FlagKinds:        map[string]InputKind{"scope": KindSingleLine},
		Examples:         []string{"rig commands list", "rig commands list --scope global"},
	},
	"commands enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "command resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID, "scope": KindSingleLine},
		Examples:         []string{"rig commands enable shared/remember.md --client claude --client codex"},
	},
	"commands disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "command resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID, "scope": KindSingleLine},
		Examples:         []string{"rig commands disable shared/remember.md --client claude --client codex"},
	},
	"hooks list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig hooks list"},
	},
	"hooks enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "project hook resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig hooks enable claude-only/audit.sh --client claude"},
	},
	"hooks disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "project hook resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig hooks disable claude-only/audit.sh --client claude"},
	},
	"hooks audit": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		FlagKinds:        map[string]InputKind{"client": KindID},
		Guardrails:       []string{"read-only and lock-free; exits 6 with meta.complete=false when any source cannot be read"},
		Examples:         []string{"rig --project \"$PROJECT\" hooks audit", "rig hooks audit --client codex"},
	},
	"hooks run": {
		Mutating:         true,
		Idempotent:       false,
		RawPassthrough:   true,
		ConfirmationTier: TierNone,
		Args:             []ArgContract{{Name: "target", Kind: KindCatalogID, Required: true, Help: "<bundle>/<handler> target"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Guardrails:       []string{"executes a configured external hook handler that may have filesystem or network side effects; forwards handler stdout, stderr, and exit code verbatim"},
		Examples:         []string{"rig hooks run --client claude guard/pre-bash"},
	},
	"hooks bundle list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig hooks bundle list"},
	},
	"hooks bundle enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "bundle-id", Kind: KindID, Required: true, Help: "hook bundle ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig hooks bundle enable guard"},
	},
	"hooks bundle disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "bundle-id", Kind: KindID, Required: true, Help: "hook bundle ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Guardrails:       []string{"check shifts[] for Codex hook group index shifts needing trust re-approval"},
		Examples:         []string{"rig hooks bundle disable guard --client codex"},
	},
	"hooks policy": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		FlagKinds:        map[string]InputKind{"scope": KindCatalogID},
		Examples:         []string{"rig hooks policy", "rig hooks policy --scope guard"},
	},
	"hooks policy show": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		FlagKinds:        map[string]InputKind{"scope": KindCatalogID},
		Examples:         []string{"rig hooks policy show", "rig hooks policy show --scope guard/pre-bash"},
	},
	"hooks policy set": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		FlagKinds: map[string]InputKind{
			"scope":     KindCatalogID,
			"enabled":   KindSingleLine,
			"include":   KindPath,
			"exclude":   KindPath,
			"timeout":   KindSingleLine,
			"fail-mode": KindSingleLine,
		},
		Guardrails: []string{"modifies policy.yaml only and never rewrites native client configs"},
		Examples:   []string{"rig hooks policy set --enabled false --scope guard/notify"},
	},
	"hooks policy unset": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		FlagKinds:        map[string]InputKind{"scope": KindCatalogID},
		Examples:         []string{"rig hooks policy unset --all --scope guard/notify"},
	},
	"agents list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		FlagKinds:        map[string]InputKind{"scope": KindSingleLine},
		Examples:         []string{"rig agents list", "rig agents list --scope project"},
	},
	"agents enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "agent resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID, "scope": KindSingleLine},
		Examples:         []string{"rig agents enable codex-only/reviewer.toml --client codex"},
	},
	"agents disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "agent resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID, "scope": KindSingleLine},
		Examples:         []string{"rig agents disable codex-only/reviewer.toml --client codex"},
	},
	"output-styles list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig output-styles list"},
	},
	"output-styles enable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "output style resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig output-styles enable claude-only/mentor.md --client claude"},
	},
	"output-styles disable": {
		Mutating:         true,
		Idempotent:       true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "resource-id", Kind: KindCatalogID, Required: true, Help: "output style resource ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig output-styles disable claude-only/mentor.md --client claude"},
	},
	"plugins list": {
		Mutating:         false,
		Idempotent:       true,
		List:             true,
		ConfirmationTier: TierNone,
		Examples:         []string{"rig plugins list"},
	},
	"plugins show": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args:             []ArgContract{{Name: "id", Kind: KindID, Required: true, Help: "composite plugin ID"}},
		Examples:         []string{"rig plugins show dev-kit"},
	},
	"plugins validate": {
		Mutating:         false,
		Idempotent:       true,
		ConfirmationTier: TierNone,
		Args:             []ArgContract{{Name: "id", Kind: KindID, Required: false, Help: "optional plugin ID (omit to validate all plugins)"}},
		Examples:         []string{"rig plugins validate", "rig plugins validate dev-kit"},
	},
	"plugins enable": {
		Mutating:         true,
		Idempotent:       true,
		SupportsDryRun:   true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "id", Kind: KindID, Required: true, Help: "composite plugin ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig plugins enable dev-kit --dry-run", "rig plugins enable dev-kit"},
	},
	"plugins disable": {
		Mutating:         true,
		Idempotent:       true,
		SupportsDryRun:   true,
		ConfirmationTier: TierUndoable,
		Args:             []ArgContract{{Name: "id", Kind: KindID, Required: true, Help: "composite plugin ID"}},
		FlagKinds:        map[string]InputKind{"client": KindID},
		Examples:         []string{"rig plugins disable dev-kit --dry-run", "rig plugins disable dev-kit"},
	},
}
