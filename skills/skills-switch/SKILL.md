---
name: skills-switch
description: Manage mutually exclusive project or user-global Skills and MCP servers, dual-scope commands and agents, project hooks, user-global managed hook bundles and hook policy, output styles, system prompts, and composite plugins through the skills-switch CLI across Claude Code, Codex, Antigravity, and Pi, and audit every hook those clients can run. Use when the user asks to manage these resources for a project or user account, toggle composite plugins, edit hook policy, or inspect which hooks are active.
---

# Skills Switch

Use `skills-switch` as the only mutation boundary. Let it preserve unmanaged project files, preflight conflicts, and apply multi-client changes atomically. Never replace its operations with direct symlink deletion or manual MCP config editing.

## Resolve the Target

1. Verify the binary before mutation:

   ```bash
   command -v skills-switch
   skills-switch version
   ```

   If the default resource catalog has not been initialized, bootstrap it once:

   ```bash
   skills-switch init
   ```

   This idempotently creates `~/.agents/resources` and registers this repository's bundled operator Skill as `vendor-shared/est7/skills-switch-tui/skills/skills-switch`.

2. For project operations, resolve the intended Git root and pass it explicitly:

   ```bash
   PROJECT="$(git rev-parse --show-toplevel)"
   skills-switch --project "$PROJECT" status --json
   ```

3. Use the default `~/.agents/resources` catalog unless the user explicitly supplies another resource root.
4. Read registered client IDs from `status --json` under `clients[].client`. Never hardcode the current built-in client set; adapters are extensible.
5. Resolve exact source, Skill, MCP, command, hook, and prompt identifiers before mutation:

   ```bash
   skills-switch source list --json
   skills-switch skills tag list --json
   skills-switch --project "$PROJECT" skills list --json
   skills-switch --project "$PROJECT" mcp list --json
   skills-switch mcp list --scope global --json
   skills-switch --project "$PROJECT" commands list --json
   skills-switch commands list --scope global --json
   skills-switch --project "$PROJECT" hooks list --json
   skills-switch hooks bundle list --json
   skills-switch hooks policy show --json
   skills-switch agents list --json
   skills-switch --project "$PROJECT" agents list --scope project --json
   skills-switch output-styles list --json
   skills-switch prompt list --json
   skills-switch --project "$PROJECT" plugin list --json
   ```

6. Mutating commands (`enable`, `disable`, `add`, `import`, `remove`, `delete`) also accept `--json` and report the applied change as structured data; prefer it over parsing localized human output.

## Keep Multi-client Changes Atomic

Pass every target client to one command with repeated `--client` flags. Do not loop over separate mutation commands. A single command preflights every projection before changing any of them.

For example, if `status --json` reports `codex` and `claude`:

```bash
skills-switch --project "$PROJECT" skills enable <skill-id> \
  --client codex --client claude
```

Use only compatible clients reported for the selected Skill. For source-level enablement, the CLI filters each source to compatible Skills and rejects a client with no compatible Skills.

## Choose Exactly One Skill Scope

Skills support `--scope project|global`; project is the default. Resolve both views before changing an existing Skill:

```bash
skills-switch --project "$PROJECT" skills list --scope project --json
skills-switch --project "$PROJECT" skills list --scope global --json
```

The scopes are mutually exclusive by final Skill name for each client. A project state of `global` is locked and must not be enabled at project scope. Because `codex` and `agy` share project `.agents/skills` (symlink for `codex`, managed copy with `.skills-switch-managed.json` for `agy`), enabling a project copy for `agy` is also rejected when a peer sharing `.agents/skills` does not support the Skill or has it globally configured — disable the peer's global projection first or enable with `--scope global --client agy` (where `~/.gemini/config/skills` is isolated). On an existing shared managed copy, disabling or promoting `codex` alone is refused so `agy` is not silently wiped; pass `--client codex --client agy` (or target `agy`) to remove the shared copy. To make an always-on Skill global, use one global command; it atomically retires any catalog-managed project projection and creates the native user-global link:

```bash
skills-switch --project "$PROJECT" skills enable <skill-id> \
  --client <client-1> --client <client-2> --scope global
```

To return it to project ownership, disable global first, then enable project. Never create both links manually; `doctor` reports that historical state as `duplicate`.

## Add a GitHub Skill Repository

Interpret “add/register this GitHub Skill” as catalog source registration. Interpret “for all clients” as shared source registration plus project enablement for every compatible registered client.

### Normalize the reference and name

`source add <ref>` derives the clone URL, source name, branch, and (for a tree/blob link or an `owner/repo/subpath` shorthand) the Skill subpath from any of these forms:

- `owner/repo` and `owner/repo/sub/path` — GitHub shorthand
- `github:owner/repo`, `gitlab:owner/repo` — host prefix
- `https://github.com/<owner>/<repo>/tree/<branch>/<path>` (or `/blob/`), and the GitLab `/-/tree/` form
- a plain repository URL, `<repo>.git`, or an scp-style `git@host:owner/repo` (the `user@` part is optional)

The derived name is the remote's `owner/repo`, so the checkout lands at `vendor/<scope>/<owner>/<repo>` and two repositories sharing a repository name never collide. So `--name` is optional when it can be derived — a tree link or `owner/repo/plugins/<x>` registers `<owner>/<repo>` with Skill subtree `<x>` on its own. Pass `--name`, `--branch`, or `--skill-path` only to override a derived value, and always pass `--name` for an input the parser cannot resolve (it fails with a clear "source name is required" error rather than guessing). Local filesystem paths are not accepted — author local Skills with `skills create`.

Adding a remote that is already tracked fails and names the source it is registered as, whatever `--name` you pass; a repository is identified by its remote, not by its path. Checkouts registered before the owner level existed keep their bare `vendor/<scope>/<repo>` path and keep working — run `skills-switch source migrate --dry-run` to see what moving them under their owner would do, then `skills-switch source migrate` to apply it. Migration carries the catalog registration and per-Skill overrides across and repoints the projections in the current project and user-global scopes; projections in other projects are repaired by re-enabling those Skills there.

### Prefer automatic discovery — do not hand-list paths

`source add` **without** `--skill-path` auto-discovers the repository's Skills by walking its manifests. This is the default and correct path for any repo that ships a plugin manifest or a top-level `skills/` directory. Do not enumerate `--skill-path` for such a repo; a plain add reads its manifest and checks out exactly the declared Skills.

```bash
skills-switch source add https://github.com/<owner>/<repo>.git \
  --name <owner>/<repo> --branch <branch>  # --branch defaults to "main"
```

Discovery tries these strategies in priority order and stops at the first that matches the repo root:

| strategy | matches when the root has | checks out |
|---|---|---|
| `agents-marketplace` | `.agents/plugins/marketplace.json` | each listed plugin's `.codex-plugin/plugin.json` skills |
| `claude-marketplace` | `.claude-plugin/marketplace.json` | each listed plugin's `.claude-plugin/plugin.json` skills |
| `codex-plugin` | `.codex-plugin/plugin.json` | that manifest's `skills` array |
| `claude-plugin` | `.claude-plugin/plugin.json` | that manifest's `skills` array |
| `skills-dir` | a top-level `skills/` directory | every Skill under `skills/` |

A `plugin.json` `skills` field may be an array of paths (checked out exactly) or a string pointing at a skills directory (e.g. `"./skills/"`); a `plugin.json` with no `skills` field, or a marketplace plugin that has no manifest, falls back to that plugin's `skills/` directory. When a repo has **no manifest and no top-level `skills/`** (a curated repo of skills laid out by category, like `github.com/android/skills`), discovery **root-walks the whole repo** and registers every `SKILL.md` — so `source add <owner>/<repo>` on such a repo discovers all of them and you enable the ones you want. A skill whose frontmatter is not strictly valid YAML (a common unquoted `:` in the description) is still read, not dropped.

Restrict or reorder the chain with `--discovery-priority` (repeatable strategy names from the table). For example, force the top-level `skills/` tree and ignore any manifest:

```bash
skills-switch source add <url> --name <owner>/<repo> --discovery-priority skills-dir
```

`--discovery-priority` and `--skill-path` are mutually exclusive; passing both is refused.

### Use --skill-path to scope, including inside a marketplace repo

Pass `--skill-path` (authoritative, repeatable) when:

- the user names a specific Skill subtree, or
- the repo has no manifest and no top-level `skills/` directory, or
- you must register a strict subset of the discoverable Skills, or
- the user wants one plugin (or a few) out of a **marketplace-of-plugins** repo.

Each `--skill-path` may point at either a **leaf Skill directory** (one that directly contains a `SKILL.md`) or a **container directory** whose `SKILL.md` files live beneath it — for example a plugin directory like `plugins/<name>` in a repo that nests many plugins under `plugins/`. A container is walked and expands to the Skills inside it; only a subtree that contains no `SKILL.md` at all is rejected. Discovery and sparse checkout are scoped to exactly the listed paths, so unlisted plugins are neither registered nor checked out. Use `--sparse` (repeatable) for extra checkout paths a Skill depends on but that are not themselves Skill roots.

```bash
# a single plugin from a marketplace repo (its Skills expand automatically)
skills-switch source add <url> --skill-path plugins/android-debug-tools

# select several plugins into one source, still one clone
skills-switch source add <url> \
  --skill-path plugins/android-debug-tools \
  --skill-path plugins/android-ui-tools
```

One repository is one vendor source (a single git submodule, cloned shallowly at `--depth 1` with `shallow = true` recorded in `.gitmodules`), so plugins selected from the same repo share one source id; their Skill ids carry the `plugins/<name>/...` path that distinguishes them, and each Skill still enables/disables independently. `--name` defaults to the remote's `owner/repo`; pass it to override.

Restrict the whole source to a single client with `--client <client>`; on `source add` this flag is single-valued (one client per source), unlike the repeatable `--client` on `skills enable`/`skills disable`.

### Confirm and enable

Re-run `source list --json` and `skills list --json`. Find the new source ID (normally `vendor-shared/<owner>/<repo>`), confirm the recorded `discoveryStrategy`, and read its discovered Skill IDs. If immediate use was requested, enable the Skill or the entire source for every compatible registered client in one atomic command:

```bash
skills-switch --project "$PROJECT" skills enable \
  --source vendor-shared/<owner>/<repo> \
  --client <client-1> --client <client-2>
```

## Disable or Re-enable Project Skills

Treat “disable/remove this Skill from this project” as projection removal, not source deletion. Preserve the SSOT in the catalog.

```bash
skills-switch --project "$PROJECT" skills disable <skill-id> \
  --client <client-1> --client <client-2>
```

Operate on a whole source or domain tag group when requested:

```bash
skills-switch --project "$PROJECT" skills disable \
  --source <source-id> \
  --client <client-1> --client <client-2>

skills-switch --project "$PROJECT" skills enable \
  --tag <tag> \
  --client <client-1> --client <client-2>
```

Use `skills enable` with the same argument shape to re-enable it. If the user says “this project” without naming a client, target all currently registered compatible clients in one command.

## Group Skills by Domain Tag for Agent Routing

Tags live under `tags:` in `~/.agents/resources/skills/catalog.yaml` and group Skills across local and vendor sources (`description`, `sources`, `skills`, `exclude`) so a user or agent can activate an entire domain pool (for example `ui`, `android`, `writing`, `video-edit`) during a work phase and turn it back off afterward.

```bash
# discover domain tag groups (with descriptions and resolved Skill IDs)
skills-switch skills tag list --json
skills-switch skills tag show <tag> --json

# filter catalog Skills by one or more tags (AND intersection)
skills-switch --project "$PROJECT" skills list --tag <tag> --json

# create or update a tag group
skills-switch skills tag add <tag> \
  --description "UI polish and visual design skills" \
  --source vendor-shared/emilkowalski/skills \
  --skill local-shared/design-sketch/design-sketch \
  --exclude vendor-shared/emilkowalski/skills/skills/write-swift --json

# remove members (removing an inherited Skill records it in exclude) or delete the whole tag
skills-switch skills tag remove <tag> --skill <skill-id> --json
skills-switch skills tag remove <tag> --all --json

# project an entire domain tag pool for the current project, then retire it when done
skills-switch --project "$PROJECT" skills enable --tag <tag> --client codex --client claude --json
skills-switch --project "$PROJECT" skills disable --tag <tag> --client codex --client claude --json
```

When enabling a tag at `--scope project`, Skills that are already active globally (`global` or peer-locked) are skipped automatically and reported in `skippedGlobal` instead of failing the batch. Disabling a tag at `--scope project` removes only project projections and leaves global Skills untouched. `source migrate` rewrites tag references automatically, `skills delete` and `source remove` prune deleted references, and `doctor` flags dangling tag references.

## Manage Project and User-global MCP Servers

MCP servers support `--scope project|global` (default `project`). Global MCP commands (`--scope global`, plus `mcp add|import|remove`) work outside any Git project. Built-in targets are:

- `claude`: `.mcp.json` (project) / `~/.claude.json` top-level `mcpServers` (global)
- `codex`: `.codex/config.toml` (project) / `~/.codex/config.toml` (global)
- `agy`: `.agents/mcp_config.json` (project) / `~/.gemini/config/mcp_config.json` (global)
- `pi`: `.pi/mcp.json` (project) / `~/.pi/agent/mcp.json` (global)

Resolve the server name with `mcp list --json` (and `mcp list --scope global --json`), then mutate all requested clients atomically:

```bash
skills-switch --project "$PROJECT" mcp disable <server> \
  --client <client-1> --client <client-2>

skills-switch --project "$PROJECT" mcp enable <server> \
  --client <client-1> --client <client-2>

# Enable globally (auto-promotes matching managed project entries)
skills-switch mcp enable <server> --scope global \
  --client claude --client codex --client agy --client pi
```

Project and global MCP scopes are mutually exclusive per server name and client: a server enabled globally reports `global` in project scope and refuses project enablement until disabled globally; enabling globally atomically retires an identical catalog-managed project entry in the current project while leaving user-owned project overrides untouched. Do not edit `.mcp.json`, `~/.claude.json`, `~/.codex/config.toml`, `~/.gemini/config/mcp_config.json`, or `~/.pi/agent/mcp.json` directly: the CLI uses byte-offset JSONC splicing and targeted TOML deletion to preserve unrelated keys, comments, formatting, and symlinks verbatim.

Register a new server definition in the catalog SSOT. Transport is inferred from whether you pass a command or a URL; pass `--transport` only to override:

```bash
# stdio server
skills-switch mcp add <server> \
  --command <exe> --arg <a1> --arg <a2> --env API_TOKEN='${API_TOKEN}' --cwd <dir>

# http server
skills-switch mcp add <server> --url https://<host>/mcp --header 'Authorization=${MCP_AUTHORIZATION}'
```

When the user pastes a client-style JSON block, register it with `mcp import` instead of translating it into flags. It accepts either a full `{"mcpServers": {...}}` wrapper (names come from the keys; several servers are validated and added in one catalog transaction) or a single bare object such as `{"command": "npx", ...}` / `{"url": "..."}` / `{"serverUrl": "..."}` (supply the name with `--name`). Read the JSON from an argument, `--file`, or standard input. Never store plaintext credentials in secret-like environment or header fields; new definitions must use `${ENV_VAR}` references.

```bash
# full wrapper (names from keys)
skills-switch mcp import '{"mcpServers":{"context7":{"command":"npx","args":["-y","ctx7"]}}}'

# bare object needs a name
skills-switch mcp import '{"url":"https://mcp.example.com"}' --name grafana

# from a file or stdin
skills-switch mcp import --file servers.json
pbpaste | skills-switch mcp import
```

Remove a server definition from the catalog. This first clears its enabled projections across both project and global scopes from every registered client, then deletes the catalog entry (and restores them on failure):

```bash
skills-switch --project "$PROJECT" mcp remove <server>
```

Interpret “add/register this MCP server” as `mcp add` (catalog definition) and “enable it here” as a subsequent `mcp enable ... --client`. Interpret “remove this MCP server” as `mcp remove` (deletes the definition); interpret “turn it off here” as `mcp disable` (projection only).

## Update, Query, or Remove Sources

Preview and then update one vendor source:

```bash
skills-switch --project "$PROJECT" source update <source-id> --dry-run
skills-switch --project "$PROJECT" source update <source-id>
```

When a project is in scope, pass `--project "$PROJECT"` to `source update`, `source remove`, and `source migrate`. Without it they resolve a project from the current working directory, so reconciliation, projection retirement, and migration repointing can attach to an unrelated project or to none. Omit it only when the operation intentionally has no project scope.

Update every vendor source by omitting the source ID. Each checkout is a read-only mirror: before remote inspection, a real update runs `git reset --hard HEAD` and `git clean -ffdx`, discarding tracked, untracked, and ignored local changes. It initializes a missing registered checkout, reads the exact configured branch tip, fetches that ref (with `--depth 1` on shallow checkouts so history stays shallow), resets to the advertised SHA, and verifies `HEAD`. `--dry-run` is non-mutating. Failures are isolated per source and identify the source, path, operation, and underlying Git error.

After changed sources are rediscovered, the command removes dangling catalog-managed Skill projections (symlinks and clean managed copies) from the current project scope (when available) and user-global scope, and refreshes clean managed copies whose SSOT changed. Locally modified copies are preserved (never overwritten or auto-pruned) and surface as `conflict` in `doctor` even when orphaned. Reconciliation failures are command failures, not warnings. JSON output contains `updates`, scope-bearing `pruned` projections, optional `refreshed` managed copies, and structured `failures`.

### Move legacy checkouts under their owner

A vendor source is named for its remote's `owner/repo` and lives at `vendor/<scope>/<owner>/<repo>`. Checkouts registered before that owner level existed keep a bare `vendor/<scope>/<repo>` path and stay discoverable, so migration is never urgent — but two repositories that share a repository name cannot both use the bare form.

Migration is a one-way step for the catalog: a `skills-switch` older than v0.13.0 rejects an owner-qualified source ID as an invalid vendor source id and refuses to load the catalog at all. Before migrating, confirm every machine that shares this resource root runs v0.13.0 or newer.

Always preview first; `--dry-run` touches nothing:

```bash
skills-switch --project "$PROJECT" source migrate --dry-run --json
skills-switch --project "$PROJECT" source migrate
```

Each entry carries a `status`, and the four post-run values mean different things for the operator:

| status | meaning | what to do |
|---|---|---|
| `planned` | dry-run only: this source would move | run without `--dry-run` |
| `moved` | checkout, registration, overrides, and reachable projections all moved | nothing |
| `skipped` | preflight refused it; `reason` says why (commonly a dirty checkout) | resolve the reason, re-run |
| `failed` | the attempt failed and the checkout is back where it started | read `reason`; state is unchanged |
| `rolled_back` | the move happened, a later step failed, and the checkout was restored | read `reason`; state is unchanged |
| `rollback_failed` | the checkout could not be put back and is not at its registered path | stop and repair by hand before any other source operation |

Migration carries the catalog registration and per-Skill overrides across, and repoints the projections it can reach: the `--project` scope and user-global. Project-scoped projections in *other* projects still point at the old path and are repaired by re-enabling those Skills there — report that instead of assuming the migration finished everywhere. A source whose remote has no owner segment, and one whose checkout is dirty, are reported as `skipped` rather than silently left out.

Remove a vendor repository only when the user explicitly asks to delete the repository source, not merely disable a project Skill:

```bash
skills-switch --project "$PROJECT" source remove <source-id>
```

This first retires catalog-managed projections in the current project and user-global scopes, then removes the clean vendor submodule and its catalog policy. If Git or catalog removal fails, the retired projections are restored. Report that projects outside the current one may still reference the source and must be handled in their own scope. Never force-remove a dirty source.

## Delete Local Skills or Groups

Local sources are authored in place, not vendored. Each directory under `local/<scope>/` is a distinct group source (for example `local-shared/core`), and the Skills inside it carry ids like `local-shared/core/<skill>`. Deletion here removes files from the resource SSOT, so it is destructive and irreversible; it is separate from `disable`, which only removes a project projection.

Choose the operation by ownership:

- Vendor source (a submodule): `source remove <source-id>`.
- Local group or a single local Skill: `skills delete <id> --yes`.

```bash
# resolve ids first
skills-switch skills list --json

# delete one local Skill (keeps its group and siblings)
skills-switch --project "$PROJECT" skills delete local-<scope>/<group>/<skill> --yes

# delete an entire local group
skills-switch --project "$PROJECT" skills delete local-<scope>/<group> --yes
```

`skills delete` refuses to run without `--yes`, and rejects vendor sources (use `source remove`), read-only vendor Skills, archived references, and unknown ids. It first clears the target's project projections and every supported user-global projection across all registered clients, then removes the directory. Confirm the exact user intent before deleting, since the Skill source cannot be restored except from version control.

## Scaffold a Local Skill

Interpret “create/scaffold a new local skill” as `skills create <name>`. It writes a minimal discoverable `SKILL.md` skeleton (frontmatter `name` + `description`, placeholder body) under the resource SSOT and does not touch the project until the user enables it. By default the Skill becomes its own standalone group at `skills/local/shared/<name>/SKILL.md` (id `local-shared/<name>/<name>`); pass `--group` to nest it under an existing or new group, `--scope` to target a client-only scope, and `--description` to fill the frontmatter:

```bash
skills-switch skills create <name> --description "<one line>"
skills-switch skills create <name> --group <group> --scope <client>
```

It refuses to overwrite an existing Skill and rejects invalid names. After scaffolding, the user edits the generated `SKILL.md`; enable it into a project with `skills enable` like any other Skill.

## Manage User-global System Prompts

System prompt operations are user-global (including `pi-prompt` -> `~/.pi/agent/AGENTS.md`). Skills and MCP servers have mutually exclusive `--scope project|global`; commands and agents support independent `--scope project|global`; legacy project hook files are project-scoped; user-global managed hook bundles are managed under `hooks bundle` and `hooks policy`:

```bash
skills-switch prompt list --json
skills-switch prompt build <concat-group>
skills-switch prompt enable <group>
skills-switch prompt disable <group>
```

Prompt groups are model-owned source trees. Never copy or symlink rules between different model groups. Read `mode` from `prompt list --json`: `tree` projects every Markdown file at its relative path, while `concat` compiles the entry file and remaining Markdown files in lexical path order into the managed generated directory, then projects only that generated entry. Use `prompt build` to refresh a concat output without changing enablement. `prompt enable` builds first. Treat `stale` as an issue requiring a rebuild; never edit a generated prompt directly. State the user-global scope explicitly before mutation when the request could be mistaken for project-local behavior.

## Manage Commands, Hooks, Agents, and Output Styles

Commands and hooks are catalog files under `shared/<path>` or `<client>-only/<path>`. Resolve their logical IDs first, then mutate every requested compatible client in one command:

```bash
skills-switch --project "$PROJECT" commands list --json
skills-switch commands list --scope global --json
skills-switch --project "$PROJECT" commands enable shared/<path> --client <client-1> --client <client-2>
skills-switch commands enable shared/<path> --scope global --client claude --client codex --client pi

skills-switch --project "$PROJECT" hooks list --json
skills-switch hooks enable <client>-only/<path> --client <client>
skills-switch hooks disable <client>-only/<path> --client <client>

skills-switch agents list --json
skills-switch agents enable <client>-only/<path> --client <client>
skills-switch --project "$PROJECT" agents enable shared/<path> --scope project --client claude --client codex
skills-switch output-styles enable claude-only/<path> --client claude
```

Commands default to `project` and also accept `--scope global` (`codex`, `claude`, `pi`). Agents default to `global` (`codex`, `claude`, `agy`) and also accept `--scope project` (`codex`, `claude`). Commands and agents coexist independently across project and global scopes. Legacy project hook files are project-scoped (`codex`, `claude`); output styles are user-global (`claude`). All preserve unmanaged files. Do not create or remove target symlinks manually.

## Manage Composite Plugins

Composite plugins live as pure composition manifests under `~/.agents/resources/plugins/<id>.yaml` (`version: 1`, `id`, `description`, `resources: {skills, mcp, hookBundles, hooks, commands, agents, outputStyles}`). They reference existing SSOT resources (requiring explicit `scope: project|global` on `skills`, `mcp`, `commands`, and `agents`) and never duplicate files or replace `hooks/.bundles/`.

```bash
skills-switch --project "$PROJECT" plugin list --json
skills-switch --project "$PROJECT" plugin show <id> --json
skills-switch --project "$PROJECT" plugin validate [id] --json
skills-switch --project "$PROJECT" plugin enable <id> --dry-run --json
skills-switch --project "$PROJECT" plugin enable <id> --json
skills-switch --project "$PROJECT" plugin disable <id> --json
```

`plugin enable` and `plugin disable` run one locked, preflighted two-phase transaction across every participating subsystem (`mcp`, `hook-bundles`, `skills`, `hooks`, `commands`, `agents`, `output-styles`). Incompatible members are skipped per client (reported in `skipped[]`); targeting a client with zero applicable members fails cleanly; any preflight conflict aborts with zero writes; any mid-apply failure rolls back every earlier subsystem in reverse order. Global-only plugins work outside any Git repository. Check `shifts[]` (Codex hook index shifts) and `warnings[]` (including resources shared with other enabled plugins) after `plugin disable --json`. `plugin validate` exits `1` after printing JSON/human issues when invalid; `doctor` also reports invalid plugins.

## Manage User-global Hook Bundles and Policy

Legacy `hooks list|enable|disable` manages project-local hook files only. User-global managed hook bundles live under `~/.agents/resources/hooks/.bundles/<id>/` (`bundle.yaml` plus per-adapter native fragments for `claude-json`, `codex-json`, `agy-plugin-dir`, and `pi-extension`) and are installed through one atomic transaction:

```bash
skills-switch hooks bundle list --json
skills-switch hooks bundle enable <bundle-id> --json
skills-switch hooks bundle enable <bundle-id> --client codex --client claude --json
skills-switch hooks bundle disable <bundle-id> --json
```

`hooks bundle enable` rewrites each fragment command to the absolute PATH-resolved, shell-quoted `skills-switch hooks run --client <id> <bundle>/<handler>` command. Claude (`~/.claude/settings.json`) and Codex (`~/.codex/hooks.json`) tail-append managed matcher groups with native timeouts preserved (omitted 600s default, `3`s on Codex `SessionEnd` and `Interrupt`); Antigravity writes `~/.gemini/config/plugins/skills-switch-<id>` with `.skills-switch-managed.json`; Pi symlinks `~/.pi/agent/extensions/skills-switch-<id>.ts`. Never hand-edit managed rows inside client configs; modified or duplicate rows become `conflict` and block mutations.

Use `hooks policy` for runtime changes instead of disabling and re-enabling bundles:

```bash
skills-switch hooks policy show --json
skills-switch hooks policy show --scope <bundle> --json
skills-switch hooks policy set --enabled false --scope <bundle>/<handler> --json
skills-switch hooks policy set --enabled false --timeout 15s --scope <bundle> --json
skills-switch hooks policy set --include '/work/*' --exclude '/work/vendor' --json
skills-switch hooks policy set --fail-mode closed --scope <bundle>/<handler> --json
skills-switch hooks policy unset --all --scope <bundle>/<handler> --json
```

Follow these hook invariants:

- `hooks policy set` and `hooks policy unset` edit only `~/.agents/resources/hooks/.bundles/policy.yaml` and never rewrite client config files, so existing Codex `[hooks.state]` approvals and `trusted_hash` values remain valid.
- When `hooks bundle disable --json` returns non-empty `shifts[]`, report every shifted Codex `[hooks.state]` key (`<path>:<event>:<from> -> <to>`) to the user so they can re-approve the moved hooks in Codex. Never edit `~/.codex/config.toml` directly. Also report any non-empty `warnings[]`.
- Antigravity `PreToolUse` requires an explicit decision (`allow` grants permission) and has no proven native abstention, so plan-time validation rejects skip (`enabled: false`, `repos`) and `failMode: open` for handlers bound to `agy PreToolUse`. Keep an explicit handler override (`--enabled true --clear-repos --fail-mode closed`) when applying top-level skip or fail-open rules alongside an `agy PreToolUse` bundle.
- A handler runs or skips on `enabled` and `repos` alone; a `policy.yaml` that still declares a removed policy field is rejected with an error naming the field instead of being ignored.
- Pi bundles receive native symlink enable or disable only; `policy.yaml` applies only to Pi callbacks declared in `piCallbacks` that call `skills-switch hooks run`.
- `hooks run --client <id> <bundle>/<handler>` is the runner entry point invoked by native host hooks; do not invoke it as a management command.
- In the interactive TUI, the `Hooks` tab defaults to legacy project hooks; press `s` to switch to user-global hook bundles across all user-hook clients (`Space` toggles the selected client, `a` toggles every compatible client, and policy edits remain in `hooks policy` or `policy.yaml`).

## Audit Client Hooks

`hooks list|enable|disable` manage only the project hook files skills-switch projects. To see every hook a client can actually run, use the read-only audit, which covers Claude Code, Codex, Antigravity (`agy`), and Pi:

```bash
skills-switch --project "$PROJECT" hooks audit --json
skills-switch --project "$PROJECT" hooks audit --client codex --client claude --json
```

It reads user-global and project config, native plugins and packages, and legacy projections, and never runs a hook or writes a file, so it is safe on any home. Pass the directory the user works in as `--project`; a nested directory is fine. Read the exit code before the JSON:

- `0`: every source was read; `complete` is `true`.
- `6`: at least one expected source could not be read or parsed. Stdout still holds the full report with `complete: false`; report each `sources[]` entry whose `state` is `error`, and do not treat a hook missing from that report as absent.
- `1`: fatal error (unknown `--client`, a missing `--project` directory, an unreadable `registry.yaml`); stdout is empty and stderr says why.

Each `items[]` entry keeps its client's native `event` and fields. Its `state` is `enabled`, `disabled`, `gated` (project trust withheld), or `unknown`, and `disabledBy[]` names each setting and file responsible. Codex items carry `trust.status` (`trusted`, `untrusted`, `modified`, `managed`, or `unknown`). The audit only reports: change a native hook in the client's own configuration, never by editing plugin or package files.

## Verify Every Mutation

Run the nearest read command after each change:

- Skill or source projection: `skills-switch --project "$PROJECT" skills list --json` (enabled copy-mode Skills must not be `stale`; re-enable to refresh)
- Local Skill scaffold or deletion: `skills-switch skills list --json` (the id appears or is gone)
- MCP server projection or definition: `skills-switch --project "$PROJECT" mcp list --json` and `skills-switch mcp list --scope global --json`
- Commands: `skills-switch --project "$PROJECT" commands list --json` and `skills-switch commands list --scope global --json`
- Project hook: `skills-switch --project "$PROJECT" hooks list --json`
- User-global hook bundles: `skills-switch hooks bundle list --json`
- Hook runtime policy: `skills-switch hooks policy show --json`
- Hooks a client can run (read-only): `skills-switch --project "$PROJECT" hooks audit --json` (exit `6` means incomplete)
- Agents: `skills-switch agents list --json` and `skills-switch --project "$PROJECT" agents list --scope project --json`
- User-global output style: `skills-switch output-styles list --json`
- Source repository: `skills-switch source list --json`
- System prompt: `skills-switch prompt list --json` (enabled concat prompts must not be `stale`)
- Composite plugin: `skills-switch --project "$PROJECT" plugin show <id> --json` and `skills-switch --project "$PROJECT" plugin validate --json`

Finish project mutations with:

```bash
skills-switch --project "$PROJECT" doctor --json
```

Treat vendor sources as read-only mirrors. Before remote inspection, a real source update discards tracked, untracked, and ignored local changes with `git reset --hard HEAD` plus `git clean -ffdx`; `--dry-run` never mutates them. In a batch update, isolate reset, clean, and other Git failures to the affected source, allow independent sources to finish, and report every Git or reconciliation error exactly. Treat conflicts, broken links, incompatible projections, malformed manifests, and unknown identifiers as hard stops for the affected resource.
