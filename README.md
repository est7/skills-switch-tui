# AgentRig (`rig`)

`AgentRig` (CLI binary `rig`) manages mutually exclusive project or user-global Skills and MCP servers, dual-scope commands and agents, project-local hooks, user-global managed hook bundles (with `policy.yaml` and `hooks run`), output styles, system prompts, and composite plugins (`plugins/<id>.yaml`) from a central resource catalog across `codex`, `claude`, `agy`, and `pi`. There is no per-project manifest to drift away from the real client files.

The TUI is built with Bubble Tea v2, Bubbles v2, and Lip Gloss v2. Human-facing CLI and TUI text supports English and Simplified Chinese.

## Model

The default resource root is `~/.agents/resources`:

```text
~/.agents/
└── resources/
    ├── skills/
    │   ├── catalog.yaml
    │   ├── local/
    │   │   ├── shared/          # local skills supported by every client
    │   │   ├── codex/           # local skills supported only by Codex
    │   │   └── pi/              # valid when the pi client is registered
    │   ├── archived/
    │   │   ├── shared/          # reference-only collections; never enabled
    │   │   ├── codex/
    │   │   └── pi/
    │   └── vendor/
    │       ├── shared/<repo>/   # upstream repositories as git submodules
    │       ├── codex/<repo>/
    │       └── pi/<repo>/
    ├── registry.yaml            # client adapters; built-ins work without this file
    ├── mcp/
    │   └── mcp.json             # client-neutral MCP definitions
    ├── commands/
    │   ├── shared/              # available to every command-capable client
    │   └── codex-only/          # available only to Codex
    ├── hooks/
    │   ├── .bundles/
    │   │   ├── policy.yaml      # runtime policy for `hooks run` (never rewrites client configs)
    │   │   └── <id>/            # bundle.yaml + per-adapter native fragments (user-global)
    │   ├── shared/              # project-local hooks for every project-hook client
    │   └── claude-only/         # project-local hooks for Claude only
    ├── agents/                  # user-global or project-local model-specific agent definitions
    ├── output-styles/           # user-global Claude output styles
    ├── plugins/
    │   └── <id>.yaml            # composite plugin manifests referencing SSOT resources
    └── system-prompts/
        ├── claude-prompt/
        │   ├── CLAUDE.md
        │   └── rules/*.md
        ├── codex-prompt/
        │   └── AGENTS.md
        └── pi-prompt/
            └── AGENTS.md
```

Inside `resources/skills`, the physical layout remains a strict `kind / client-scope` matrix. TUI and CLI use stable logical source IDs derived from it:

| Physical path | Logical source ID |
| --- | --- |
| `local/shared` | `local-shared` |
| `local/pi` | `local-pi-only` |
| `archived/pi/<name>` | `archived-pi-only/<name>` |
| `vendor/shared/<owner>/<repo>` | `vendor-shared/<owner>/<repo>` |
| `vendor/pi/<owner>/<repo>` | `vendor-pi-only/<owner>/<repo>` |

The built-in client registry owns both project-local and user-global client adapters:

| Client | Project Skills | User Skills | Project MCP | User MCP | Commands (project / user) | Project Hooks | Agents (project / user) | User Output Styles | User System Prompts |
| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |
| `codex` | `.agents/skills` (symlink) | `~/.agents/skills` | `.codex/config.toml` | `~/.codex/config.toml` | `.codex/prompts` / `~/.codex/prompts` | `.codex/hooks` | `.codex/agents` / `~/.codex/agents` | — | `~/.codex/` (`AGENTS.md`) |
| `claude` | `.claude/skills` (symlink) | `~/.claude/skills` | `.mcp.json` | `~/.claude.json` | `.claude/commands` / `~/.claude/commands` | `.claude/hooks` | `.claude/agents` / `~/.claude/agents` | `~/.claude/output-styles` | `~/.claude/` |
| `agy` | `.agents/skills` (managed copy) | `~/.gemini/config/skills` | `.agents/mcp_config.json` | `~/.gemini/config/mcp_config.json` | — | — | — / `~/.gemini/config/agents` | — | `~/.gemini/config/` (`AGENTS.md`) |
| `pi` | `.pi/skills` (symlink) | `~/.pi/agent/skills` | `.pi/mcp.json` | `~/.pi/agent/mcp.json` | `.pi/prompts` / `~/.pi/agent/prompts` | — | — | — | `~/.pi/agent/` (`AGENTS.md`) |

Each built-in also declares where its native user-global hooks live, driving both the read-only `hooks audit` and user-global managed hook bundles (`hooks bundle`): `codex` `~/.codex/hooks.json` (`codex-json`), `claude` `~/.claude/settings.json` (`claude-json`), `agy` `~/.gemini/config/plugins` (`agy-plugin-dir`), and `pi` `~/.pi/agent/extensions` (`pi-extension`). Legacy `hooks list|enable|disable` stays a project-local file projection for clients with a project hooks directory (`codex` and `claude` by default). Pi uses its native `.pi/` and `~/.pi/agent/` paths for independent per-client toggling (Pi deduplicates identical symlinks across `.pi/skills` and `.agents/skills` by canonical realpath), and has no built-in sub-agents or legacy shell-hook files.

Antigravity (`agy`) ignores project-scope symlinks whose target resolves outside the workspace root, so enabling a project Skill for `agy` materializes a managed directory copy (carrying an internal `.rig-managed.json` ownership and content-hash marker) under `.agents/skills/<name>`. Because `codex` and `agy` share `.agents/skills`, a managed copy is visible to both clients: enabling `codex` alone keeps a lightweight symlink (`agy` stays disabled), enabling `agy` upgrades a managed symlink to a copy (rejected if a peer sharing `.agents/skills`, such as `codex`, does not support the Skill or already has it configured globally — disable the peer's global projection first or use `--scope global --client agy`), and disabling or promoting `codex` alone on an existing shared copy is refused so `agy` is not silently wiped (include `--client agy`, or disable/promote `agy`, to remove the shared copy). `sources update` refreshes clean copies automatically while refusing to overwrite locally edited copies (`conflict`). User-global `agy` Skills under `~/.gemini/config/skills` use symlinks and stay isolated from `~/.agents/skills` — remove any `~/.gemini/config/skills.json` entry bridging `~/.agents/skills` if you want `codex` and `agy` global Skills toggled independently.

Clients are data, not a closed enum. Built-ins live in the binary; `resources/registry.yaml` can override them (including `projectSkillsMode: symlink|copy`, `projectMCPFormat` / `userMCPFormat: claude-json|codex-toml|agy-json|pi-json`, `userCommandsDir`, `projectAgentsDir`, `userMCPFile`, and `userHooksTarget` with `userHooksAdapter: claude-json|codex-json|agy-plugin-dir|pi-extension`) or add another client without changing Go code:

```yaml
version: 1

clients:
  pi:
    projectSkillsDir: .pi/skills
    userSkillsDir: .pi/skills
    userPromptDir: .pi
    userPromptMode: tree
    projectCommandsDir: .pi/commands
    projectHooksDir: .pi/hooks
    userAgentsDir: .pi/agents
```

`userPromptMode` is either `tree` (project every Markdown source at its relative path) or `concat` (compile all Markdown sources into `userPromptEntry`). A concat adapter must declare its entry file, for example `userPromptMode: concat` plus `userPromptEntry: AGENTS.md`.

Skill discovery policy remains separate in `resources/skills/catalog.yaml`:

```yaml
version: 1
sources:
  vendor-shared/max-sixty/worktrunk:
    branch: main
    discoveryPriority:
      - agents-marketplace
      - claude-marketplace
      - skills-dir
```

Override the complete resource root with `--resources` or `RIG_RESOURCES`.

When `defaults.targets` is omitted, shared local and vendor Skills support every registered client. A physical scope directory named after a client with a Skill adapter supports only that client (including built-in `pi`), so `local/pi`, `vendor/pi`, and `archived/pi` are valid scopes whose logical IDs become `local-pi-only`, `vendor-pi-only/*`, and `archived-pi-only/*`. Unknown scope directories fail catalog loading instead of being ignored. Per-Skill overrides remain available for exceptions within a shared source. A new MCP serialization format still requires a Go adapter.

## Build and install

Install with Homebrew on macOS or Linux:

```sh
brew install loaful/tap/agentrig
rig init
```

Or build locally with Go 1.25 or newer and add `dist` to `PATH`:

```sh
make build # dist/rig
export PATH="$PWD/dist:$PATH"
rig init
```

`rig init` is an idempotent bootstrap. It creates the default `~/.agents/resources` skeleton, initializes `~/.agents` as the catalog Git repository when needed, validates `registry.yaml`, `catalog.yaml`, and `mcp.json`, and writes the anchored `/skills/` `.gitignore` entry. Re-running `init` preserves existing catalogs and configuration.

Run the commit-stage check before landing changes:

```sh
make check # what a change must pass before it lands
```

| Command | What it runs | When |
| --- | --- | --- |
| `make check` | build, vet, lint, the generated `docs/cli`, and the tests under the race detector | before every land; `ci.yml` on every pull request and push to `main` (Linux) |
| `make gate` | the same, with the comparison against an installed Codex | `full.yml` on Linux and macOS, for a release candidate and every night that `main` has a new commit |

`full.yml` also compiles and vets every package on Windows and runs the tests of file locking there. Outside CI, `make gate` needs the exact codex-cli version that the comparison is pinned to and fails without it. The tests need `jq`.

## Usage

Every mutating capability is a first-class CLI subcommand grouped under its resource noun — `skills`, `mcp`, `sources`, `commands`, `hooks`, `agents`, `output-styles`, `prompts`, `plugins` — alongside the top-level `resolve`, `skill`, `init`, `status`, `doctor`, `tui`, `schema`, and `version`. Project commands act on the nearest Git root or an explicit `--project`; global operations (`mcp --scope global`, `commands --scope global`, `agents`, `output-styles`, `prompts`, `hooks bundle`, and global-only `plugins`) do not require a Git project; `resolve` also works in non-Git directories; `skill`, `schema`, and `version` work offline with empty `HOME` and no config. The TUI exposes the same mutation surfaces.

### Agent-CLI contract

`rig` is a dual-audience CLI designed for both terminals and non-interactive agents:

- **Stream & format selection:** stdout format is picked from real `isatty(stdout)` independently of stderr, overridable with `--json` or `--pretty`. Piped or `--json` output emits a single stdout JSON envelope (`{"ok": true, "data": ..., "meta": {"command", "complete", "trace_id?"}}` on success, `{"ok": false, "error": {"code", "message", "retryable", "hint?", "next_action?", "details?"}, "meta": ...}` on failure) with empty stderr. Text/`--pretty` mode writes plain data to stdout and diagnostics without ANSI to stderr. `hooks run` remains raw pass-through for native client hook hosts.
- **Never blocks off TTY:** bare `rig` launches the TUI only when both stdin and stdout are real TTYs; off a TTY it emits root help (`--pretty`) or the root JSON schema and exits `0`. Command groups without a default verb (`rig skills`, `rig sources`, etc.) behave the same way. `rig tui` fails fast with exit `2` off a TTY.
- **Self-description & version:** `rig schema`, `rig schema errors`, `rig schema <command>`, `rig version`, and `rig --version` work offline with empty `HOME`, no config, and no network.
- **Context-window discipline & safety:** list commands support `--limit` (default `100`, `0` for unlimited), `--offset`, and `--fields a,b`, returning `{items, total, truncated}`. All arguments and flags are validated before I/O (rejecting ANSI, control, bidi, zero-width, and traversal/query payloads with exit `2`). Irreversible SSOT deletion (`rig skills delete <id>`) supports `--dry-run` and requires `--confirm <id>` (never satisfied by `-y`/`--yes`).
- **Semantic exit codes & crash dumps:** `0` success/preview/empty, `1` runtime/check failure or recovered panic (writing a `0600` redacted dump under `$RIG_STATE_DIR/crashes/`, default `~/.rig/crashes/`, carrying `RIG_TRACE_ID`/`AGENT_TRACE_ID`), `2` usage/validation/missing confirmation, `3` auth/permission, `4` not found, `5` conflict/precondition, `6` incomplete audit (`hooks audit`), `130`/`143` signals.

A complete end-to-end flow, from an empty machine to enabled resources:

```sh
# 1. build dist/rig, put it on PATH, and bootstrap ~/.agents/resources (idempotent)
make build
export PATH="$PWD/dist:$PATH"
rig init

# 2. register an upstream Skill repository — owner/repo shorthand is enough
rig sources add vercel-labs/agent-skills

# 3. inspect what was discovered and which clients each Skill supports
rig sources list
rig skills list

# 4. enable a Skill (or a whole --source) for this project, across clients atomically
cd ~/my-project
rig skills enable <skill-id> --client claude --client codex

# Or promote an always-on Skill to each client's native user-global directory
rig skills enable <skill-id> --client claude --client codex --scope global

# 5. register and enable a project or user-global MCP server
rig mcp import '{"mcpServers":{"context7":{"command":"npx","args":["-y","ctx7"]}}}'
rig mcp enable context7 --client claude
rig mcp enable context7 --scope global --client claude --client codex --client agy --client pi

# 6. project or global commands/agents, hooks, hook bundles, prompts, and composite plugins
rig commands enable shared/remember.md --client claude --client codex --client pi
rig commands enable shared/remember.md --scope global --client claude --client pi
rig hooks enable claude-only/audit.sh --client claude
rig hooks bundle enable guard
rig hooks policy set --timeout 2s --scope guard/notify
rig prompts enable claude-prompt
rig plugins enable dev-kit

# 7. verify the project, or drive the same operations interactively
rig doctor
rig            # opens the TUI in the current Git project
```

Author a local Skill instead of vendoring one, then enable it like any other:

```sh
rig skills create make-goal --description "Draft a project goal."
rig skills enable local-shared/make-goal/make-goal --client claude
```

### Embedded operator skill (`rig skill`) and reverse resolution (`rig resolve`)

AgentRig ships a version-locked, topic-based operator guide inside the `rig` binary (no self-referential vendor submodule):

```sh
# Read the embedded topic index or a single topic as raw markdown (offline, no config required)
rig skill list --text
rig skill show resolve --text

# Install the thin SKILL.md stub (defaults to ~/.agents/resources/skills/local/shared when present, else ~/.agents/skills)
rig skill install --dry-run
rig skill install

# Resolve any catalog ID, short name, or projection path to authoritative SSOT ownership before editing
rig resolve .agents/skills/demo/SKILL.md
rig resolve demo
```

The sections below detail each surface: vendor source registration and discovery, non-interactive operations, and TUI keys.

## Vendor sources

Add an upstream repository as a shallow submodule (`--depth 1`, recording `shallow = true` in `.gitmodules`) tracking `main`. `sources add <ref>` accepts an `owner/repo` (or `owner/repo/sub/path`) GitHub shorthand, a `github:`/`gitlab:` prefix, a full web link (including `/tree/<branch>/<path>` and the GitLab `/-/tree/` form), a plain `<repo>.git`, or an scp-style `git@host:owner/repo`. It derives the source name, branch, and Skill subpath, so `--name` is optional when it can be derived and explicit flags override:

```sh
rig sources add DannyMac180/skills                                   # owner/repo shorthand
rig sources add https://github.com/DannyMac180/skills/tree/main/codex-dynamic-workflows
```

A source is named for its remote's `owner/repo` and occupies `vendor/<scope>/<owner>/<repo>`, so two repositories that share a repository name — `lencx/skills` and `markdown-viewer/skills` — are separate sources instead of a path collision. The derived source ID is therefore `vendor-shared/lencx/skills`. Re-adding a remote that is already tracked fails and names where it is registered, whatever name you give it.

Checkouts registered before the owner level existed keep their bare `vendor/<scope>/<repo>` path and keep working. `sources migrate` moves them under the owner their remote names, carrying the catalog registration and per-Skill overrides with them and repointing the projections in the current project and user-global scopes; `--dry-run` reports the plan without touching anything. Projections in other projects still point at the old paths and are repaired by re-enabling those Skills there.

```sh
rig sources migrate --dry-run
rig sources migrate
```

JSON output carries a `status` per source: `planned` (dry run), `moved`, `skipped` with the preflight `reason`, `failed` and `rolled_back` (both leave the checkout where it started), and `rollback_failed` — the one state that needs manual repair before any further source operation. Pass `--project` so the migration repoints that project's projections; without it the project is resolved from the working directory.

A repository with no manifest and no top-level `skills/` (a curated repo laid out by category, e.g. `github.com/android/skills`) is discovered by root-walking every `SKILL.md`; you then enable the ones you want.

Discovery uses the first available strategy in this default priority:

1. `agents-marketplace` — `.agents/plugins/marketplace.json`
2. `claude-marketplace` — `.claude-plugin/marketplace.json`
3. `codex-plugin` — `.codex-plugin/plugin.json`
4. `claude-plugin` — `.claude-plugin/plugin.json`
5. `skills-dir` — every Skill below the root `skills/` directory

A matched manifest is authoritative. A `skills` array exposes only its declared paths; an explicit empty array exposes no Skills. Marketplace entries resolve their local plugin source and then use that plugin's manifest or conventional `skills/` directory. Lower-priority strategies are not merged into the result.

When a repository has no authoritative manifest, or only a subset of its Skills is wanted, register exact directories with repeatable `--skill-path`. Explicit paths are the complete Skill set for that source and also drive sparse checkout; they cannot be combined with `--discovery-priority`:

```sh
rig sources add https://github.com/majiayu000/spellbook.git \
  --name spellbook \
  --skill-path skills/codebase-audit
```

A `--skill-path` may point at a leaf Skill directory (one holding a `SKILL.md`) or a container directory whose `SKILL.md` files live beneath it — a plugin directory such as `plugins/<name>` in a marketplace-of-plugins repo. A container expands to the Skills inside it and scopes discovery and sparse checkout to that subtree, so selecting one or several plugins from a large repo checks out only those:

```sh
rig sources add <marketplace-repo-url> \
  --skill-path plugins/android-debug-tools \
  --skill-path plugins/android-ui-tools
```

The default scope is `shared`. Restrict a complete vendor source to a registered client with `--client`; this stores it under the matching physical scope and exposes the corresponding logical ID:

```sh
rig sources add https://example.com/pi-tools.git \
  --name pi-tools \
  --client pi
# physical: vendor/pi/pi-tools
# logical:  vendor-pi-only/pi-tools
```

`sources add` derives a sparse checkout from the matched manifest and registered Skill paths. Worktrunk therefore checks out its marketplace metadata and registered plugin Skills, without materializing the rest of the working tree:

```sh
rig sources add https://github.com/max-sixty/worktrunk.git \
  --name worktrunk \
  --branch main
```

Override the priority when a repository intentionally uses a simpler contract. Emil Kowalski's current repository has no registration manifest, so pinning `skills-dir` checks out its complete `skills/` tree and prevents a future manifest from silently changing discovery:

```sh
rig sources add https://github.com/emilkowalski/skills.git \
  --name emilkowalski-skills \
  --discovery-priority skills-dir
```

Matt Pocock's root plugin manifest declares a curated subset of a larger `skills/` tree:

```sh
rig sources add https://github.com/mattpocock/skills.git \
  --name mattpocock-skills \
  --discovery-priority claude-plugin \
  --discovery-priority skills-dir
```

Use `--sparse` only for additional non-Skill paths that must remain in the working tree. Manifest metadata and registered Skill paths are derived automatically.

Inspect and explicitly update vendor sources:

```sh
rig sources list
rig sources update --dry-run
rig sources update
rig sources update vendor-shared/max-sixty/worktrunk
rig sources remove vendor-shared/max-sixty/worktrunk
```

Launching the TUI never updates submodules automatically. Press `u` for the selected vendor source, `U` for every vendor source, or use `sources update` without a source ID. Vendor submodules are read-only mirrors: before remote inspection, a real update runs `git reset --hard HEAD` and `git clean -ffdx` in each selected checkout, discarding tracked, untracked, and ignored local changes. It then reads the exact configured branch tip, fetches that ref (with `--depth 1` on shallow checkouts so history stays shallow), resets to the advertised SHA, and verifies the resulting `HEAD`. A missing registered checkout is initialized by a real update. `--dry-run` remains non-mutating.

Batch updates isolate failures per source, so a reset, clean, or Git failure in one repository does not block independent repositories. Source Git failures include the source id, repository path, failed operation, and underlying Git detail. After an update, the catalog is rediscovered from the new upstream snapshot; added and removed Skills immediately change each source's enabled/total counts.

When an update changes or removes a Skill that was enabled, `sources update` reconciles the changed source automatically: it removes dangling catalog-managed projections (symlinks and clean managed copies) from both the current project scope (when available) and user-global scope, and refreshes clean project-scope managed copies whose upstream contents changed. Locally modified managed copies are never overwritten or auto-pruned; `doctor` reports them as `conflict` (including orphaned modified copies whose upstream Skill was removed). A Skill that is merely no longer discovered but still exists on disk is never removed. Reconciliation failures remain observable and make the command fail instead of silently leaving state inconsistent. JSON output is an object `{updates, pruned, refreshed?, failures}` (`refreshed` is emitted when managed copies were refreshed); every pruned projection includes its scope, source-attributed failures include source/path/operation fields, and every failure includes its error. Run `skills prune` at any time to review other orphaned projections (`--yes` removes clean orphans only), and `doctor` reports them as unhealthy. A projection is also orphaned when it is stale: it points into the resources `skills/` tree, outside every registered source, and its target is gone. Moving a source (`sources migrate`) or removing it rewrites projections only in the project it ran against, so other projects keep such projections. A stale projection never blocks a Skill: enabling a Skill of the same name replaces it, and promoting the Skill to global removes it.

`sources remove` first retires the source's catalog-managed projections in the current project and user-global scopes, then removes the clean vendor submodule, gitlink, `.gitmodules` entry, and catalog policy. If source removal fails, the retired projections are restored. The command still refuses a dirty vendor checkout; other projects may retain links to the removed source and must be handled in their own scope.

## Operations

Run the TUI anywhere inside a Git worktree. The nearest Git root receives Skills, MCP, Commands, and Hooks changes; Agents, Output Styles, and System Prompts manage the current user's client directories:

```sh
rig
```

Common non-interactive commands:

```sh
rig skills list
rig resolve .agents/skills/demo/SKILL.md # locate SSOT source, ownership, editability, active projections
rig resolve demo                         # short name lookup (returns all candidates if ambiguous)
rig skills show vendor-shared/max-sixty/worktrunk/plugins/worktrunk/skills/worktrunk
rig skills create make-goal --description "Draft a goal."
rig skills delete local-shared/make-goal/make-goal --dry-run
rig skills delete local-shared/make-goal/make-goal --confirm local-shared/make-goal/make-goal
rig schema errors
rig version --json
rig status
rig skills enable --source vendor-shared/max-sixty/worktrunk --client codex --client claude
rig skills disable local-shared/make-goal --client codex
rig skills prune            # list orphaned or stale projections; add --yes to remove
rig mcp list --scope global
rig mcp enable context7 --client claude --client codex
rig mcp enable context7 --scope global --client claude --client codex --client agy --client pi
rig mcp disable context7 --client claude --client codex
rig mcp import '{"mcpServers":{"context7":{"command":"npx","args":["-y","ctx7"]}}}'
rig commands list --scope global
rig commands enable shared/remember.md --client claude --client codex --client pi
rig commands disable shared/remember.md --client claude --client codex --client pi
rig hooks list
rig hooks enable claude-only/audit.sh --client claude
rig hooks disable claude-only/audit.sh --client claude
rig hooks bundle list
rig hooks bundle enable guard                          # all compatible user-hook clients
rig hooks bundle disable guard --client codex
rig hooks policy show
rig hooks policy set --enabled false --scope guard/notify
rig hooks policy unset --all --scope guard/notify
rig hooks audit             # read-only: every hook Claude Code, Codex, agy, and Pi can run
rig hooks audit --client codex --json
rig agents enable codex-only/reviewer.toml --client codex
rig agents enable codex-only/reviewer.toml --scope project --client codex
rig output-styles enable claude-only/tech-mentor.md --client claude
rig prompts list
rig prompts build codex-prompt
rig prompts enable claude-prompt
rig prompts disable claude-prompt
rig plugins list
rig plugins show dev-kit
rig plugins validate
rig plugins enable dev-kit --dry-run
rig plugins enable dev-kit
rig plugins disable dev-kit
rig doctor
```

Source-group and multi-client changes are preflighted as one transaction. A conflict prevents every selected projection from changing; an apply failure rolls back already-applied links or configuration files.

Skills from different active sources may intentionally share a name. They are alternative providers for the same project slot: enabling one atomically switches a symlink or clean managed copy (`.rig-managed.json`) currently owned by another catalog provider. An unmanaged directory without `.rig-managed.json`, a locally modified managed copy, or a symlink outside the active catalog remains a conflict and is never overwritten.

Skill scope is selected with `--scope project|global` and defaults to `project`. The two scopes are mutually exclusive by final Skill name and client target: a global projection locks the matching project projection, so project enablement is rejected instead of creating a redundant shadow link. Promoting a catalog-managed project Skill to global atomically removes its project link and creates the user-global link. Disabling the global projection unlocks project scope. `doctor` reports historical global/project duplicates with both the scope and exact path. Such a duplicate appears when a Skill was promoted from another project. In the TUI's project scope, toggling it removes the project copy and keeps the global one; from the CLI, run `skills disable <id> --scope project`. Because Codex's native `~/.agents/skills` target sits beside the default `~/.agents/resources` catalog, `init` keeps the derived `skills/` directory out of the catalog repository through `.gitignore`.

MCP ownership is entry-level and supports `--scope project|global` (default `project`). Like Skills, project and global scopes are mutually exclusive per server name and client: enabling globally auto-promotes an identical catalog-managed project entry out of the current project in the same transaction while leaving user-owned project overrides untouched; enabling in project scope is refused while the same catalog server is enabled globally. Byte-offset JSONC splicing (preserving all unrelated keys such as Claude Code state in `~/.claude.json`, comments, and formatting verbatim) and targeted TOML deletion (preserving comments and unrelated sections in `~/.codex/config.toml`) ensure only the managed server entry changes, while symlinks are written through and newly created global files default to `0600`. Unknown servers and same-name different definitions are never overwritten. New or imported definitions reject plaintext secret-like environment variables or headers; store values as `${ENV_VAR}` references instead. Multi-server imports validate and commit as one catalog transaction. `mcp remove` retires enabled projections across both project and global scopes before removing the catalog entry.

Commands (`--scope project|global`, default `project`), agents (`--scope project|global`, default `global`), hooks (project-local), and output styles (user-global) use the same scoped catalog convention: `shared/<path>` supports every client with a registered target directory for the active scope, while `<client>-only/<path>` supports only that client. Commands and agents coexist independently across project and global scopes. Files are recursively projected at the same relative path. Multi-client changes preflight the whole selected set and roll back on apply failure; an unmanaged file or foreign symlink is a conflict and is never overwritten.

Composite plugins live as pure composition manifests under `~/.agents/resources/plugins/<id>.yaml` (`version: 1`, `id`, `description`, `resources: {skills, mcp, hookBundles, hooks, commands, agents, outputStyles}` — referencing existing SSOT resources rather than duplicating payloads or replacing `hooks/.bundles/`). Dual-scope kinds (`skills`, `mcp`, `commands`, `agents`) declare an explicit `scope: project|global`. `plugins enable|disable` runs one locked, preflighted two-phase transaction across all participating subsystems (`mcp`, `hook-bundles`, `skills`, `hooks`, `commands`, `agents`, `output-styles`): incompatible members are skipped per client (while targeting a client with zero applicable members fails), any conflict aborts before touching disk, and any mid-apply failure rolls back every earlier subsystem in reverse order. `plugins validate [id]` checks manifest syntax, SSOT referential integrity, hook policy compatibility, and client applicability (exiting `1` on issues); `doctor` also surfaces invalid plugins. Global-only plugins work outside any Git project.

`hooks audit` is separate from that projection and only reads. It reports every hook that Claude Code, Codex, Antigravity (`agy`), and Pi can run for the current user and project: user-global and project config, native plugins and packages (each with its version), and legacy `hooks enable` projections. Each row shows its client's native event, matcher, and handler type, an owner (`managed`, `external`, `native-plugin`, or `legacy-projection`), and a state (`enabled`, `disabled`, `gated` by project trust, or `unknown`) with the setting that caused it. Codex rows also carry their `[hooks.state]` trust key and status (`trusted`, `untrusted`, `modified`, `managed`, or `unknown`). The audit never runs a hook, writes a file, takes a lock, or touches the network, and it works on a home where `init` never ran. Project sources are read from `--project` exactly as given (nested directories included) or from the current directory. The human view names each hook's executable without its arguments, environment, or body; `--json` emits the full `{version, complete, sources, items, diagnostics}` report. The exit code is `0` when every source was read, `6` when an expected source could not be read or parsed (the full partial report is still emitted with `complete: false`), `2` on usage errors such as an unknown `--client`, `4` on a missing `--project` directory, `5` on an unsupported client, and `1` on runtime errors such as an unreadable registry.

User-global managed hook bundles live under `~/.agents/resources/hooks/.bundles/<id>/`. Each bundle holds a `bundle.yaml` declaring handlers (`id`, real `argv`, and `fallback: run|skip`) alongside native per-adapter fragments (`claude-json`, `codex-json`, `agy-plugin-dir`, `pi-extension`). There is no cross-client hook DSL and no marker keys injected into Claude or Codex JSON. Running `hooks bundle enable <id>` preflights every selected compatible client atomically and rewrites fragment commands into the absolute PATH-resolved, shell-quoted `rig hooks run --client <id> <bundle>/<handler>` invocation:

- Claude (`~/.claude/settings.json`) and Codex (`~/.codex/hooks.json`) tail-append managed matcher groups into each event array, keeping sibling settings, unmanaged hooks, ordering, and native timeouts intact (omitted for the 600s default, `3`s on Codex `SessionEnd` and `Interrupt`).
- Antigravity (`~/.gemini/config/plugins/rig-<id>`) writes a managed plugin directory containing `.rig-managed.json`, `plugin.json`, and the rewritten `hooks.json`.
- Pi (`~/.pi/agent/extensions/rig-<id>.ts`) projects a symlink to the bundle's extension file. Pi bundles support native enable and disable only; `policy.yaml` applies only to Pi callbacks that invoke `rig hooks run` and are declared under `piCallbacks`.

Rows that run a bundle's runner command with altered fields or duplicate entries are reported as `conflict`, and `hooks bundle enable|disable` refuses the entire transaction without touching any client config.

Runtime behavior lives in `~/.agents/resources/hooks/.bundles/policy.yaml`, managed with `hooks policy [show|set|unset]`. Policy rules control `enabled`, `repos` (`--include`, `--exclude`, `--clear-repos`), `timeout`, and `failMode` (`open` or `closed`) at top level, `<bundle>`, or `<bundle>/<handler>`. Every `hooks policy` edit writes only `policy.yaml` and never touches native client configs, so existing Codex `[hooks.state]` approvals and `trusted_hash` values stay valid across policy changes. Removing a bundle whose Codex group sits before another group shifts later group indices; `hooks bundle disable` and the TUI report every shifted `[hooks.state]` key (`<path>:<event>:<from> -> <to>`) because Codex keys approvals by index and hook-bundle / `hooks policy` operations never rewrite `~/.codex/config.toml`. Because Antigravity `PreToolUse` requires an explicit decision (`allow` grants permission) and has no proven native abstention, plan-time validation rejects skip (`enabled: false`, `repos`) and `failMode: open` on handlers bound to `agy PreToolUse`. Legacy project `hooks list|enable|disable` stays unchanged for project-local hook files.

Each `<client>-prompt` directory is one atomic user-global group with its own model-specific source files. Do not share or symlink rules between model directories. A `tree` adapter, such as Claude, projects every Markdown file at its relative path. A `concat` adapter, such as Codex, builds the root entry followed by the remaining Markdown files in lexical path order into `~/.agents/generated/system-prompts/<group>/<entry>` and projects only that generated entry. Generated files carry source markers and must not be edited. `prompts build <group>` refreshes a concat output without changing enablement; `prompts enable` builds before linking. Editing a concat source makes an enabled group `stale` until rebuilt; `doctor` reports that state as an issue. Prompt commands do not require a Git project.

Archived sources are hidden by default and reference-only:

```sh
rig skills list --archive
rig sources list --archive
```

## TUI keys

| Key | Action |
| --- | --- |
| `Tab` / `Shift+Tab` | Switch Skills, MCP, Commands, Hooks, Agents, Output Styles, System Prompts, and Plugins (`Shift+Tab` jumps straight from Skills to Plugins) |
| `↑` / `↓`, `j` / `k` | Navigate resource rows |
| `←` / `→`, `h` / `l` | Select a client column |
| `Space` | Toggle the selected resource, Skill source group, or composite plugin for the selected client |
| `a` | Toggle the selected Skill, source, MCP server, command, project hook, global hook bundle, agent, output style, or composite plugin for every compatible client atomically |
| `b` | Build the selected concat system prompt (System Prompts tab only) |
| `s` | Switch project/global scope on the Skills, MCP, Commands, Hooks, and Agents tabs (`G` marks a project Skill or MCP server locked by global scope; global Hooks shows user-global hook bundles across `codex`, `claude`, `agy`, and `pi`) |
| `n` | New: on Skills, a menu to add a remote repo source or scaffold a local Skill; on MCP, paste a JSON server definition |
| `d` | Delete the selected source, local Skill/group, or MCP server (two-step confirmation) |
| `e` | Open error or notice details (including hook bundle conflicts, Codex index shifts, and cleanup warnings) |
| `Enter` | Expand or collapse a Skill source |
| `/` | Search the active resource tab |
| `f` | Cycle all, enabled, issues, and Skill archive views |
| `u` | Update the selected Skill vendor source |
| `U` | Update every vendor source and rediscover its current Skills |
| `L` | Switch the TUI language between English and Chinese |
| `?` | Toggle full help |
| `q` | Quit |

Keyboard actions render immediately and intentionally have no decorative animation. Dark and light themes use separate opaque, full-window terminal canvases; informational text and state colors are contrast-tested against their rendered backgrounds.

## Language

Language selection precedence is `--lang`, `RIG_LANG`, then the process locale:

```sh
rig --lang zh
RIG_LANG=en rig status
```

Accepted values are `auto`, `en`, and `zh`. JSON field names, client IDs, skill IDs, and state values remain stable English protocol values in every language.

## Release

A release goes through a candidate. The tag `vX.Y.Z-rc.N` makes `full.yml` run the full suite on Linux and macOS, run what Windows can, and build the archives, which already carry the version `X.Y.Z`. It has no permission to publish them. The tag `vX.Y.Z` goes on the commit of the highest candidate, once that is green; its message becomes the release notes. `release.yml` checks this with `scripts/verify-promote.sh` and publishes the candidate's files unchanged.

A release holds six archives, `SHA256SUMS`, and `checksums.txt`, a copy of `SHA256SUMS` under the name that `loaful/homebrew-tap` reads. The tap follows the latest stable release by itself, without a cross-repository token.

With GoReleaser v2.17.0 on `PATH`, `make dist VERSION=vX.Y.Z` builds the same files into `dist/`.
