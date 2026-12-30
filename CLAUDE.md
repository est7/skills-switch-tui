# CLAUDE.md

## Repository

`skills-switch` is a Go CLI and Bubble Tea TUI for managing:

- mutually exclusive project or user-global Agent Skill projections;
- mutually exclusive project or user-global MCP server entries (`--scope project|global`);
- dual-scope commands (project or user-global), dual-scope agents (user-global or project), and project-local hooks;
- user-global managed hook bundles, runtime policy (`policy.yaml`), and hook audit;
- user-global output styles and system prompt projections;
- composite plugins (`plugins/<id>.yaml`) that compose Skills, MCP servers, hook bundles, and file resources into one atomic two-phase transaction across `codex`, `claude`, `agy`, and `pi`;
- Git-submodule-backed Skill source repositories.

Related paths (the commands in this file run from the root of a checkout of this repository):

- resource SSOT: `~/.agents/resources`
- registered self source: `~/.agents/resources/skills/vendor/shared/est7/skills-switch-tui`
- Homebrew tap: the repository `est7/homebrew-tap`; Homebrew's own clone of it is at `brew --repository est7/tap`
- bundled operator Skill: `skills/skills-switch/SKILL.md`
- marketplace registration: `.agents/plugins/marketplace.json`

## Architecture Order

CLI subcommands are the first-class interface. Every mutating capability lands in this order:

1. Core package operation (`internal/catalog`, `internal/mcp`, `internal/projection`, `internal/source`, `internal/userresource`, `internal/hooks`, `internal/systemprompt`, `internal/plugin`) — the single source of truth for the mutation and its invariants.
2. A first-class CLI subcommand exposing it (human + `--json`), grouped under its resource noun (`skills`, `mcp`, `source`, `commands`, `hooks`, `agents`, `output-styles`, `prompt`, `plugin`).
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
- Keep `local`, `archived`, and `vendor` source ownership distinct. Vendor repositories remain Git submodules, checked out at `vendor/<scope>/<owner>/<repo>` and identified by their remote rather than by repository name. Checkouts registered under a bare repository name stay discoverable; `source migrate` moves them.
- Do not copy the bundled `skills-switch` Skill into `local/shared`; `skills-switch init` registers this repository as a vendor source.
- Keep English and Simplified Chinese CLI/TUI strings in sync.
- High-frequency keyboard actions must render immediately without decorative animation.

## Code Map

- `cmd/skills-switch`: executable entry point and build-time version variable.
- `internal/cli`: Cobra commands and human/JSON output.
- `internal/bootstrap`: idempotent `skills-switch init` orchestration.
- `internal/catalog`: Skill discovery, manifest priority, and catalog policy.
- `internal/client`: extensible client adapter registry.
- `internal/projection`: project/global Skill projection policy, mutual exclusion, retirement, and orphan reconciliation.
- `internal/linktransaction`: common validated, reversible symlink transaction engine.
- `internal/linkprojection`: file-projection planning adapter over link transactions.
- `internal/mcp`: MCP catalog and surgical project/global client-config mutations (byte-offset JSONC splice + targeted TOML edits) with mutual exclusion, auto-promotion, and 2PC `Prepare`.
- `internal/userresource`: descriptor-driven command, hook, agent, and output-style discovery and dual-scope projection with 2PC `Prepare`.
- `internal/hooks`: read-only audit of every native hook a client can run (user, project, plugin, legacy projection), dispatched by registry `userHooksAdapter`; managed hook bundles, `policy.yaml` (`SavePolicy`/`UpdatePolicy`), the `hooks run` runner, and `BundleManager`, which projects bundles across Claude and Codex tail-append JSON, Antigravity generated plugin directories, and Pi extension symlinks with atomic plan/verify/write/rollback and 2PC `Prepare`.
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
make build   # dist/skills-switch
scripts/test.sh -race ./internal/<package>   # one package, with the reason of each skipped test
```

- `make gate` is the full suite. `full.yml` runs it on Linux and macOS, with a Windows job beside it, on a release candidate and every night that `main` has a new commit. Do not wait for it before a land; when a change touches something only another system shows, start `full.yml` by hand on the branch.
- Outside CI, `make gate` fails unless the codex-cli version pinned in `internal/hooks/codextrust_test.go` is on `PATH`.
- Run `go test` with `-count=1`. With its result cache on, `go test` goes through every path that a test looked at, and `internal/plugin` looks at millions.
- When a command or flag changes, regenerate its reference: `rm -rf docs/cli && go run ./cmd/gendoc`.

Run against the real catalog without mutating it:

```bash
dist/skills-switch \
  --resources ~/.agents/resources \
  --project "$PWD" \
  tui
```

The TUI uses `Space` for the selected client; `a` for every compatible client; `s` for project/global scope on Skills, MCP, Commands, Hooks, and Agents; `g` on Skills to switch between source and tag grouping; `t` on Skills to edit tags on the selected source or Skill; `Shift+Tab` to cycle backward one tab (jumping straight from `Skills` to `Plugins`); `u`/`U` to update one/all vendor sources; `b` to build the selected concat prompt; `n` for the context-appropriate "new" dialog (add repo / create local Skill / paste MCP JSON, built on `charm.land/huh/v2`); `d` to delete with confirmation; `e` for error and notice details; and `L` to switch between English and Chinese.

Validate the bundled Skill and marketplace after changing either:

```bash
uv run --no-project --with pyyaml \
  python ~/.codex/skills/.system/skill-creator/scripts/quick_validate.py \
  skills/skills-switch
jq empty .agents/plugins/marketplace.json
```

## Versioning

There is no version file to edit. `cmd/skills-switch/main.go` defaults to `dev`; GoReleaser injects the release version with:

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

6. Update the third-party Homebrew tap immediately instead of waiting for its hourly schedule. It reads `checksums.txt` from the release, so keep that name:

   ```bash
   gh workflow run update-skills-switch.yml \
     -R est7/homebrew-tap \
     -f tag="$VERSION"
   gh run list \
     -R est7/homebrew-tap \
     --workflow update-skills-switch.yml \
     --limit 3
   gh run watch <tap-run-id> -R est7/homebrew-tap --exit-status
   ```

7. Refresh the local tap and verify the shipped binary:

   ```bash
   git -C "$(brew --repository est7/tap)" pull --ff-only
   brew upgrade est7/tap/skills-switch
   brew test est7/tap/skills-switch
   skills-switch version
   skills-switch init --json
   ```

8. Verify that the self-hosted operator Skill remains discoverable:

   ```bash
   skills-switch source list --json | \
     jq '.[] | select(.id == "vendor-shared/est7/skills-switch-tui")'
   skills-switch \
     --project "$PWD" \
     skills list --json | \
     jq '.skills[] | select(.id == "vendor-shared/est7/skills-switch-tui/skills/skills-switch")'
   ```

## Git Scope

Before committing, inspect the worktree and stage only files owned by this task. Use English Conventional Commit messages. Do not include generated `dist/` artifacts. When the repository is updated after a release, update the registered vendor gitlink through `skills-switch source update vendor-shared/est7/skills-switch-tui`; do not edit the submodule checkout directly.
