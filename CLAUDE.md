# CLAUDE.md

## Repository

`AgentRig` (CLI binary `rig`) is a Go CLI and Bubble Tea TUI for managing:

- mutually exclusive project or user-global Agent Skill projections;
- mutually exclusive project or user-global MCP server entries (`--scope project|global`);
- dual-scope commands (project or user-global), dual-scope agents (user-global or project), and project-local hooks;
- user-global managed hook bundles, runtime policy (`policy.yaml`), and hook audit;
- user-global output styles and system prompt projections;
- composite plugins (`plugins/<id>.yaml`) that compose Skills, MCP servers, hook bundles, and file resources into one atomic two-phase transaction across `codex`, `claude`, `agy`, and `pi`;
- Git-submodule-backed Skill source repositories.

Related paths (the commands in this file run from the root of a checkout of this repository):

- resource SSOT: `~/.agents/resources`
- runtime state & crash dumps: `~/.rig` (override with `RIG_STATE_DIR`; created lazily on panic crash dumps under `$RIG_STATE_DIR/crashes/`)
- Homebrew tap: the repository `loaful/homebrew-tap`; Homebrew's own clone of it is at `brew --repository loaful/tap`

## Architecture Order

CLI subcommands are the first-class interface. Every mutating capability lands in this order:

1. Core package operation (`internal/catalog`, `internal/mcp`, `internal/projection`, `internal/source`, `internal/userresource`, `internal/hooks`, `internal/systemprompt`, `internal/plugin`) — the single source of truth for the mutation and its invariants.
2. A first-class CLI subcommand exposing it (dual-audience human + JSON envelope via the single stdout emitter, declared in `internal/cli/contract.go`), grouped under its resource noun (`skills`, `mcp`, `sources`, `commands`, `hooks`, `agents`, `output-styles`, `prompts`, `plugins`).
3. Any UI (the TUI) drives the same core operation — it never reimplements mutation logic.

Build the CLI path first, then wrap it in UI. A capability that exists only in the TUI is incomplete: agents drive this tool through the CLI and cannot use interactive keys.

## Product Invariants

- Skills and MCP servers support mutually exclusive project and user-global scopes (enabling global auto-promotes matching managed project entries). Commands (default `project`) and agents (default `global`) support independent project and user-global scopes. Hooks support project-local file projections (`hooks list|enable|disable`) and user-global managed hook bundles (`hooks bundle`, `hooks policy`, `hooks run`, `hooks audit`). Output styles and system prompts are user-global. Composite plugins (`plugins/<id>.yaml`) reference existing SSOT resources and apply across all compatible clients in one locked two-phase transaction.
- `~/.agents/resources` is the resource SSOT. Do not add a per-project manifest.
- Mutations append or remove only managed entries. Preserve unrelated files, symlinks, MCP entries, comments, and ordering.
- Apply multi-client changes atomically: preflight every client before changing any client.
- Treat vendor checkouts as disposable read-only mirrors. A real update resets tracked changes, cleans untracked and ignored files, and checks out the exact configured remote branch SHA before discovery.
- Treat registered clients as data from `resources/registry.yaml`, not a closed enum.
- Treat file-resource kind metadata as data from `internal/userresource.Descriptor`, not duplicated CLI/TUI switches.
- Keep `local`, `archived`, and `vendor` source ownership distinct. Vendor repositories remain Git submodules, checked out at `vendor/<scope>/<owner>/<repo>` and identified by their remote rather than by repository name. Checkouts registered under a bare repository name stay discoverable; `sources migrate` moves them.
- `rig init` initializes `~/.agents/resources` without adding a self-referential vendor submodule.
- Keep English and Simplified Chinese CLI/TUI strings in sync.
- High-frequency keyboard actions must render immediately without decorative animation.

## Code Map

- `cmd/rig`: executable entry point and build-time version variable.
- `internal/guide`: version-locked, topic-based embedded operator skill (`//go:embed topics/*.md`, `MaxTopic = 8 << 10`, `MaxIndex = 1536`, `StubMarker = "rig-stub"`, thin `SKILL.md` stub front-loading the locate-before-edit SOP, and atomic non-clobbering `Install` for `rig skill list|show|install`).
- `internal/resolve`: read-only reverse and source resolution (`rig resolve <target>`) mapping catalog IDs, short names, symlinks, managed copies (`.rig-managed.json`), generated prompts, live materialized MCP/hook configs, and unmanaged paths to ownership (`local|vendor|archived|unmanaged`), editability, offline sanitized vendor `remoteUrl`, active projections, and actionable `nextAction`.
- `internal/cli`: Cobra commands, dual-audience single stdout emitter (`envelope.go`), pre-I/O zero-trust input validation (`validate.go`), single-source command contracts (`contract.go`), offline `schema`/`version` (`schema.go`), semantic exit codes (`exitcode.go`), and top-level panic recovery with redacted crash dumps (`execute.go`, `crash.go`).
- `scripts/cli-contract.env`: tracked black-box contract gate profile for `verify-cli-contract.sh`.
- `internal/bootstrap`: idempotent `rig init` orchestration.
- `internal/catalog`: Skill discovery, manifest priority, and catalog policy.
- `internal/client`: extensible client adapter registry.
- `internal/projection`: project/global Skill projection policy, mutual exclusion, retirement, and orphan reconciliation.
- `internal/linktransaction`: common validated, reversible symlink transaction engine.
- `internal/linkprojection`: file-projection planning adapter over link transactions.
- `internal/mcp`: MCP catalog and surgical project/global client-config mutations (byte-offset JSONC splice + targeted TOML edits) with mutual exclusion, auto-promotion, and 2PC `Prepare`.
- `internal/userresource`: descriptor-driven command, hook, agent, and output-style discovery and dual-scope projection with 2PC `Prepare`.
- `internal/hooks`: read-only audit of every native hook a client can run (user, project, plugin, legacy projection), dispatched by registry `userHooksAdapter`; managed hook bundles, `policy.yaml` (`SavePolicy`/`UpdatePolicy`), the `hooks run` runner, and `BundleManager`, which projects bundles across Claude and Codex tail-append JSON, Antigravity generated plugin directories (`rig-<id>`), and Pi extension symlinks (`rig-<id>.ts`) with atomic plan/verify/write/rollback and 2PC `Prepare`.
- `internal/plugin`: composite plugin manifest loader (`plugins/<id>.yaml`), inspection/validation, and cross-resource two-phase transaction engine coordinating `mcp`, `hooks`, `projection`, and `userresource` under `filelock.WithExclusiveSet`.
- `internal/atomicfile`: symlink-resolving read, atomic write, and parent-directory primitives shared by config transactions.
- `internal/systemprompt`: user-global prompt discovery, concat builds, and projection.
- `internal/source`: vendor Git mechanics plus cross-catalog project/global projection lifecycle.
- `internal/filelock`: inter-process locks for persistent catalog and configuration mutations.
- `internal/tui`: Bubble Tea model, keyboard behavior, Lip Gloss themes, and rendering.
- `internal/i18n`: shared English and Chinese messages.

## Development

Require Go 1.25 or newer.

```bash
make check   # before every land: build, vet, lint, docs/cli, the tests under the race detector
make build   # dist/rig
scripts/test.sh -race ./internal/<package>   # one package, with the reason of each skipped test
```

- `make gate` is the full suite. `full.yml` runs it on Linux and macOS, with a Windows job beside it, on a release candidate and every night that `main` has a new commit. Do not wait for it before a land; when a change touches something only another system shows, start `full.yml` by hand on the branch.
- Outside CI, `make gate` fails unless the codex-cli version pinned in `internal/hooks/codextrust_test.go` is on `PATH`.
- Run `go test` with `-count=1`. With its result cache on, `go test` goes through every path that a test looked at, and `internal/plugin` looks at millions.
- When a command or flag changes, regenerate its reference: `rm -rf docs/cli && go run ./cmd/gendoc`.

Run against the real catalog without mutating it:

```bash
dist/rig \
  --resources ~/.agents/resources \
  --project "$PWD" \
  tui
```

The TUI uses `Space` for the selected client; `a` for every compatible client; `s` for project/global scope on Skills, MCP, Commands, Hooks, and Agents; `g` on Skills to switch between source and tag grouping; `t` on Skills to edit tags on the selected source or Skill; `Shift+Tab` to cycle backward one tab (jumping straight from `Skills` to `Plugins`); `u`/`U` to update one/all vendor sources; `b` to build the selected concat prompt; `n` for the context-appropriate "new" dialog (add repo / create local Skill / paste MCP JSON, built on `charm.land/huh/v2`); `d` to delete with confirmation; `e` for error and notice details; and `L` to switch between English and Chinese.

## Versioning

There is no version file to edit. `cmd/rig/main.go` defaults to `dev`; GoReleaser injects the release version with:

```text
-X main.version={{ .Version }}
```

Therefore, “bump version” means choosing the next SemVer version, for its candidate tags and then its final tag:

- patch: compatible bug fix, for example `v0.3.0` to `v0.3.1`;
- minor: backward-compatible feature, for example `v0.3.0` to `v0.4.0`;
- major: breaking public CLI, config, or behavior contract.

Never edit generated Homebrew checksums by hand. The tap workflow renders them from the published release.

## Release

A release goes through a candidate: skill `cut-release` has the steps and says who may push a `v*` tag. Never push `vX.Y.Z` without a green `vX.Y.Z-rc.N` on the same commit, and never move a tag that was pushed. What is particular to this repository:

1. Before the candidate, land the changelog of the new version on `main`. The final tag goes on the same commit, and the archives contain the file. The command adds a draft of the new section and leaves the older ones, which were edited by hand, as they are; rewrite the draft for the people who use the tool:

   ```bash
   VERSION=vX.Y.Z   # the version to release, not one that has a section
   npx -y git-cliff --unreleased --tag "$VERSION" --prepend CHANGELOG.md
   git add CHANGELOG.md
   git commit -m "docs(changelog): 📝 update for $VERSION"
   ```

2. Check the commit, then tag it as the candidate:

   ```bash
   scripts/verify-promote.sh --rc "$VERSION-rc.1" origin/main
   ```

3. `full.yml` runs the full suite and uploads the files as the artifact `candidate`. They already report the final version, so unpack them only under a scratch directory.

4. Before pushing the final tag, an annotated one whose message body is the release notes, check it:

   ```bash
   scripts/verify-promote.sh "$VERSION"
   ```

5. `release.yml` publishes the candidate's files. A complete release contains `SHA256SUMS`, `checksums.txt` with the same content, plus macOS, Linux, and Windows archives for both `amd64` and `arm64`:

   ```bash
   gh release view "$VERSION"
   ```

6. Update the third-party Homebrew tap immediately instead of waiting for its hourly schedule. It reads `SHA256SUMS` from the release (and `checksums.txt` is published as an identical copy):

   ```bash
   gh workflow run update-agentrig.yml \
     -R loaful/homebrew-tap \
     -f tag="$VERSION"
   gh run list \
     -R loaful/homebrew-tap \
     --workflow update-agentrig.yml \
     --limit 3
   gh run watch <tap-run-id> -R loaful/homebrew-tap --exit-status
   ```

7. Install or refresh the local tap and verify the shipped binary:

   ```bash
   # First release (or on a fresh machine where loaful/tap/agentrig is not installed yet):
   brew install loaful/tap/agentrig

   # Subsequent releases (requires loaful/tap to be tapped and agentrig already installed):
   git -C "$(brew --repository loaful/tap)" pull --ff-only
   brew upgrade loaful/tap/agentrig

   brew test loaful/tap/agentrig
   rig version
   rig init --json
   ```

## Git Scope

Before committing, inspect the worktree and stage only files owned by this task. Use English Conventional Commit messages. Do not include generated `dist/` artifacts.
