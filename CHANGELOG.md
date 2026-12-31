# Changelog

All notable changes to this project will be documented in this file.

## [v1.0.0] - 2026-12-31

### Features

- **rename (breaking):** Rename the product and CLI cleanly from `skills-switch` to AgentRig (`rig`):
  - Binary, state, and metadata: ship `rig` (`project_name: agentrig`), move runtime state and crash dumps to `~/.rig` (`RIG_STATE_DIR`), rename environment variables to `RIG_RESOURCES` and `RIG_LANG`, and rename managed project copy markers to `.rig-managed.json` (plus Antigravity and Pi hook bundle projections to `rig-<id>` and `rig-<id>.ts`)
  - CLI nouns: pluralize resource command groups (`skills`, `sources`, `commands`, `agents`, `output-styles`, `prompts`, `plugins`)
  - Bootstrap: `rig init` creates `~/.agents/resources` without adding a self-referential vendor submodule
- **cli (breaking):** Align `rig` with the dual-audience `agent-cli-design` R1-R8 contracts:
  - Output and TTY rules: choose structured JSON or plain text from `isatty(stdout)` independently of stderr, overridable with `--json` or `--pretty`. Piped or `--json` mode writes a single stdout envelope (`{"ok", "data", "error", "meta"}`, where partial failures such as incomplete `hooks audit` carry both `data` and `error`) with empty stderr, while `hooks run` keeps raw pass-through and `rig skill list|show --text` writes raw Markdown. Bare `rig` and group commands print root help or schema and exit `0` off a TTY; `rig tui` exits `2` off a TTY
  - Offline self-description: add `rig schema`, `rig schema errors`, `rig schema <command>`, and the `--version` alias, and update `rig version` to use the shared CLI output format; all work offline with empty `HOME` and no config
  - Validation, paging, and confirmation: validate flags and arguments before I/O (rejecting ANSI, control, bidi, zero-width, and traversal payloads with exit `2`), add `--limit`, `--offset`, and `--fields` on list commands, and require `--confirm <id>` on `rig skills delete` (supporting `--dry-run` and rejecting `-y`/`--yes`)
  - Exit codes and crash handling: publish semantic exit codes (`0` ok, `1` runtime/check failure or panic, `2` usage/validation/confirmation, `3` auth/permission, `4` not found, `5` conflict/precondition, `6` incomplete audit, `130`/`143` signals), redact credentials from Git auth errors, and write `0600` redacted panic crash dumps under `$RIG_STATE_DIR/crashes/`
- **resolve:** Add read-only, offline `rig resolve <target>` to map catalog IDs, bare short names, symlinks, managed copies (`.rig-managed.json`), generated prompts, live MCP/hook configs, and unmanaged paths to `local`, `vendor`, `archived`, or `unmanaged` ownership, editability, sanitized vendor `remoteUrl`, active projections, and a concrete `nextAction`
- **guide:** Embed the version-locked, topic-based operator skill inside the `rig` binary (`rig skill list|show|install`), with a thin `rig-stub`-marked `SKILL.md` that front-loads the locate-before-edit workflow and installs atomically without overwriting foreign files
- **repo (breaking):** Migrate the Go module path, internal imports, docs, and release references from `github.com/est7/agentrig` and `est7/homebrew-tap` to `github.com/loaful/agentrig`, `loaful/homebrew-tap`, and `loaful/tap/agentrig`

### Bug Fixes

- **source,bootstrap:** Canonicalize symlinked repository and target paths in `sources add` (fixing macOS symlinked-`HOME` submodule relative-path errors), compare symlinked catalog repository roots by filesystem identity in `rig init`, and validate `registry.yaml`, `catalog.yaml`, and `mcp.json` during `rig init`

### Testing

- **cli,guide:** Add the hermetic black-box CLI contract gate profile (`scripts/cli-contract.env`) and embedded operator-guide drift tests


## [v0.24.0] - 2026-12-30

### Features

- **skills:** Add domain Skill tags in `skills/catalog.yaml` (`tags:` with `description`, `sources`, `skills`, and `exclude`) so Skills from multiple local and vendor sources can be grouped and toggled as one routing pool:
  - CLI: `skills tag list|show|add|remove`, `skills list --tag` (repeatable AND filter), `skills show` tag display, and `skills enable|disable --tag` (project-scope enable skips Skills already active globally and reports `skippedGlobal`; project-scope disable leaves global projections intact)
  - Lifecycle: `source migrate` rewrites tag references, `source remove` and `skills delete` prune deleted references, and `doctor` flags dangling tag references
  - TUI: press `g` on the Skills tab to switch between source and tag grouping (with `Space` / `a` toggling an entire `#tag` group), press `t` to edit tags on a source or Skill, and search by `#tag` with `/`
- **hooks (breaking):** Remove the `unattended` policy axis and `ME_LANE` detection; a handler now runs or skips on `enabled` and `repos` alone, and `hooks run` / `hooks policy` refuse unknown or removed fields in `policy.yaml` loudly instead of ignoring them

### Testing

- **skills:** Add TLA+ formal verification models (`SkillTagsCatalog.tla` and `SkillTagsToggle.tla`) under `.agents/skills/verify-skill-tags/`

### Build

- **release:** Let the newest device test status decide which candidate artifact is published


## [v0.23.1] - 2026-12-28

### Bug Fixes

- **hooks:** List in `hooks audit` the hooks that Codex 0.180.0 loads, and no others:
  - A Codex plugin may keep its manifest in `.claude-plugin/` or `.cursor-plugin/`, or be an Agent Plugins `plugin.json` in the plugin's root. The audit now reads these too, and lists the hooks they name
  - Codex loads nothing of a plugin whose manifest is missing or not valid. The audit no longer lists hooks for it: it reports a missing manifest as `plugin-not-loaded`, and one that Codex refuses as an error, with exit code `6`
  - A `.git` folder without a `HEAD` is no repository to Codex, so the audit now also finds the project hooks of the repository above it. A Git worktree that was moved without `git worktree move` no longer counts as part of its main checkout
- **hooks:** Stop everything that a managed hook started when it runs into its timeout. Now and then one process was missed and kept running. This does not change on Windows, where only the hook itself is stopped

### Performance

- **plugin:** Make `plugin enable` and `plugin disable` several times faster with a large catalog. With 258 skills, enabling a plugin of nine resources took 10 seconds or more and now takes about 1.5. The check that no config file leads into the catalog is as strict as before

### Testing

- **hooks:** Compare `hooks audit` with an installed Codex 0.180.0 on 47 layouts of plugins and projects

### Build

- **release:** Tell a release candidate's job that got no machine from GitHub apart from one that failed, and publish only the archives that `SHA256SUMS` lists, with `SHA256SUMS` and `checksums.txt`

## [v0.23.0] - 2026-12-27

### Features

- **hooks:** Let a non-empty delegated-lane marker alone decide whether `hooks policy` skips a handler; launchers set it to `delegated`. Other launcher markers no longer counted, so a launcher that sets only those now runs the handlers it used to skip

### Bug Fixes

- **hooks:** Judge Codex hooks in `hooks audit` as Codex 0.180.0 does. An approved hook with `onFailure` or `includeWorkspaceRoots`, or an MCP hook with `additionalContextLimit` or the integer `-0` in its input, is no longer called `modified`; a hook that Codex skips because its `onFailure: "block"` cannot block is reported as skipped; and a file that Codex refuses for a wrong value of the first two is an error, and `hooks bundle enable` and `disable` do not write to it. With an older Codex, these hooks can show a status that Codex does not

### Documentation

- **docs:** Describe `make check`, `make gate`, and release candidates, and record what the release pipeline was seen to do
- **docs:** Correct the paths in `CLAUDE.md`, and give a changelog command that keeps the older sections

### Testing

- **hooks:** Move the comparison with an installed Codex to 0.180.0, and let it cover the pinned declaration hashes, TOML numbers, and matchers, and the handlers that Codex 0.180.0 refuses for `onFailure`, `includeWorkspaceRoots`, `additionalContextLimit`, or MCP input
- Run the full suite without the result cache of `go test`, and print why each test was skipped

### Build

- **release:** Publish only the files that a green release candidate built. The archives keep their names, and a release also contains `SHA256SUMS`

## [v0.22.0] - 2026-12-04

### Features

- **mcp:** Add user-global MCP scope and surgical JSONC/TOML config splicers that preserve comments and sibling entries
- **client:** Add scope symmetry (`project` and `global`) for commands and agents, and extend the built-in `pi` adapter with skills, prompts, commands, and `pi-json` MCP support
- **plugin:** Add composite plugin manifests and a cross-resource two-phase transaction engine (`plugin list|show|validate|enable|disable`) with sorted exclusive locking and rollback
- **cli,tui:** Add `plugin` subcommands, `--scope` support on `mcp`/`commands`/`agents`, `doctor` diagnostics for plugins, MCP, and symlinks, and a Plugins tab with scope toggles in the TUI

### Bug Fixes

- **tx,mcp,projection:** Enforce project-root confinement (`os.Root`), canonicalize symlink and case-insensitive paths, and preflight cross-step and aliased writable-plan slots across projections, MCP, and hooks
- **atomicfile,linktransaction:** Pin rollback parent handles, support Windows directory symlinks, preserve symlink traversal order, and surface cleanup and metadata errors cleanly
- **projection:** Isolate the Unix-only `syscall.Mkfifo` copy test behind `!windows` so Windows `go vet` succeeds

### Documentation

- **docs:** Sync `CLAUDE.md`, `README.md`, the operator skill, and generated `docs/cli/` reference for `plugin`, global MCP, scope symmetry, and `pi`
- **skills:** Add the `.agents/skills/verify-plugin-tx` TLA+ formal verification skill for composite plugin transactions and sorted locking

## [v0.21.0] - 2026-12-02

### Features

- **hooks:** Add read-only `hooks audit` across Claude Code, Codex, Antigravity, and Pi, exiting 6 on an incomplete report
- **hooks:** Add user-global managed hook bundles with `policy.yaml` runtime policy, the stable-command `hooks run` runner, and `piCallbacks` declarations for the Pi callbacks that invoke it
- **hooks:** Project bundles into Claude and Codex tail-append JSON, Antigravity plugin directories, and Pi extension symlinks, preflighting every selected client before writing any
- **cli:** Add `hooks bundle list|enable|disable` and `hooks policy show|set|unset` with English and Chinese output
- **client:** Add the built-in `pi` client and registry-driven user hook adapters
- **tui:** Toggle the Hooks tab between project hooks and global managed bundles

### Bug Fixes

- **hooks:** Decode each client's native hook shapes, trust entries, and plugin rules as the client itself does
- **hooks:** Accept the matchers and counted repetitions Codex loads, and keep a matcher the audit cannot settle unknown instead of dropping its hook
- **hooks:** Keep native bytes, symlinks, and Codex `[hooks.state]` approvals intact across enable and policy edits, rolling back earlier writes when a later client fails while leaving concurrent edits alone
- **hooks:** Answer an unreadable payload by the handler's `failMode`, after the policy skips that do not depend on it
- **hooks:** Warn which later Codex hook groups shift, and so need re-approval, when `hooks bundle disable` removes a group
- **cli:** Keep secrets and terminal control characters out of the `hooks audit` human view
- **source:** Discard the retirement commit error explicitly on projection retirement

## [v0.20.0] - 2026-11-25

### Features

- **agy:** Add native Antigravity client and managed copy projections

## [v0.19.0] - 2026-11-24

### Features

- **source:** Default source add to shallow clones and keep updates shallow

### Other

- Merge branch 'source/s1-shallow-clone' into main

### Documentation

- **changelog:** Update for v0.19.0

## [v0.18.3] - 2026-11-09

### Bug Fixes

- **catalog:** Keep skill-less marketplace plugins in sparse checkouts

### Documentation

- **changelog:** Update for v0.18.3

## [v0.18.2] - 2026-10-15

### Bug Fixes

- **projection:** Reclaim stale links left by source relocation
- **tui:** Toggle a global duplicate off in project scope

### Documentation

- **changelog:** Update for v0.18.2

### Styling

- **source:** Gofmt source test fixtures
- **source:** Make git fixture maps gofmt-stable across Go versions

### Testing

- **cli:** Isolate HOME in the enable-then-list test

## [v0.18.1] - 2026-10-14

### Documentation

- **readme:** Document agy-only Skill roots via a configured client
- **changelog:** Update for v0.18.1

## [v0.18.0] - 2026-10-14

### Documentation

- **changelog:** Update for v0.18.0

### Refactoring

- **client:** **Breaking:** Drop the agy client; Antigravity shares .agents/skills

## [v0.17.0] - 2026-10-14

### Features

- **client:** **Breaking:** Replace the gemini client with agy (Antigravity CLI)

### Documentation

- **changelog:** Update for v0.17.0

## [v0.16.0] - 2026-09-16

### Bug Fixes

- **catalog:** Isolate a source's discovery failure to that source

### Documentation

- **changelog:** Update for v0.16.0

## [v0.15.2] - 2026-09-10

### Bug Fixes

- **source:** Recover from a submodule add that fails after its clone

### Documentation

- **changelog:** Update for v0.15.2

## [v0.15.1] - 2026-08-17

### Bug Fixes

- **projection:** Scope same-name conflicts to the same provider

### Documentation

- **changelog:** Update for v0.15.1

## [v0.15.0] - 2026-08-14

### Features

- **tui:** Surface discover/adopt, spinner, and errors

### Documentation

- **changelog:** Update for v0.15.0

## [v0.14.0] - 2026-08-14

### Features

- **cli:** Report mutating command results as JSON
- **cli:** Cancel git work on SIGINT/SIGTERM
- **skills:** Discover and adopt unmanaged skills

### Documentation

- **cli:** Generate the command reference
- **release:** Generate the changelog with git-cliff
- **changelog:** Update for v0.14.0

### Styling

- **core:** Satisfy golangci-lint defaults

### Performance

- **tui:** Serve rendering from a state cache

### Testing

- **filelock:** Prove exclusive lock serialization

### Continuous Integration

- Add lint, race matrix, and docs drift guard

## [v0.13.0] - 2026-08-11

### Features

- **source:** Identify vendor sources by remote under owner/repo

### Documentation

- **core:** Record the owner-qualified layout and source migrate
- **core:** State the version floor a migrated catalog requires

## [v0.12.2] - 2026-07-17

### Bug Fixes

- **bootstrap:** Anchor derived skills/ gitignore entry to repo root

## [v0.12.1] - 2026-07-17

### Bug Fixes

- **catalog:** Fall back past unusable marketplace manifests

## [v0.12.0] - 2026-07-16

### Features

- **skills:** 支持互斥的全局 Skill 作用域
- **tui:** 优化界面并校准作用域文案

### Bug Fixes

- **init:** 隔离全局 Skill 派生目录

### Documentation

- **skills:** 说明全局作用域互斥规则
- **core:** 同步资源作用域与更新契约

### Refactoring

- **core:** 统一资源生命周期与投影事务
- **core:** 深化投影事务接口

## [v0.11.0] - 2026-07-16

### Features

- **resources:** 管理全局 Agent 资源与提示词

### Bug Fixes

- **source:** 隔离只读仓库更新失败
- **resources:** 恢复命令与钩子的项目作用域

## [v0.10.0] - 2026-07-15

### Features

- **projection:** Detect and prune orphaned projections
- **cli:** Reconcile project projections against source updates

### Documentation

- **readme:** Document orphan reconciliation and skills prune

## [v0.9.1] - 2026-07-15

### Documentation

- **readme:** Add end-to-end usage quickstart

## [v0.9.0] - 2026-07-14

### Features

- **catalog:** Root-walk a manifest-less vendor repo so a flat skills repo works
- **catalog:** Make discovery robust to real-world skill repos

### Documentation

- Document container/plugin-dir --skill-path and marketplace-repo selection
- Document owner/repo shorthand and manifest-less root-walk discovery

### Refactoring

- **source:** Unify source input parsing into ParseSourceRef

## [v0.8.0] - 2026-07-14

### Features

- **catalog,source:** Register one plugin from a marketplace repo via a container skill-path

## [v0.7.0] - 2026-07-14

### Features

- **cli,tui:** **Breaking:** URL/JSON-driven adds, local skill scaffold, huh dialogs, noun-grouped CLI

### Bug Fixes

- **source:** Force-remove staged submodules on source remove

### Documentation

- **skill:** Clarify manifest discovery vs --skill-path in operator prompt
- Update operator SKILL, README, and CLAUDE for the new commands and CLI reorg

## [v0.6.0] - 2026-07-13

### Features

- **tui:** Add and delete MCP servers from the catalog
- **cli:** Add skills delete and mcp add/remove subcommands

### Documentation

- **skill:** Document skills delete and mcp add/remove in the operator SKILL

## [v0.5.0] - 2026-07-13

### Features

- **catalog:** Treat local group directories as distinct sources
- **tui:** Delete sources and local skills with confirmation

## [v0.4.1] - 2026-07-13

### Bug Fixes

- **tui:** Eliminate transparent spacing gaps

## [v0.4.0] - 2026-07-13

### Features

- **tui:** Add cohesive bulk resource controls

## [v0.3.1] - 2026-07-13

### Bug Fixes

- **tui:** Render an opaque full-window background

### Documentation

- Add repository and release guidance

## [v0.3.0] - 2026-07-13

### Features

- **app:** Add bootstrap skill and multi-client TUI controls

## [v0.2.0] - 2026-07-13

### Features

- **resources:** 统一多类 Agent 资源管理

## [v0.1.0] - 2026-07-13

### Other

- Build project-local skill switcher
- Document Homebrew installation

