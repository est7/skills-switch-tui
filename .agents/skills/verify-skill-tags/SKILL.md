---
name: verify-skill-tags
description: "Formally verify Skill Tags catalog/lifecycle invariants (internal/catalog/tags.go, internal/catalog/catalog.go, internal/source/lifecycle.go) and tag batch projection toggle / peer global-lock contracts (internal/projection/projection.go, internal/cli/root.go, internal/tui/model.go) using TLA+ and /statechart. Use when modifying tag resolution/mutations, tag cleanup on source or local-skill removal, vendor migration tag renames, PeerGloballyLocked, Plan, or CLI/TUI --tag batch toggles."
---

# Verify Skill Tags (`verify-skill-tags`)

The Skill Tags subsystem spans `catalog.yaml` tag algebra (`internal/catalog/tags.go`), catalog discovery and source lifecycle hooks (`internal/catalog/catalog.go`, `internal/source/lifecycle.go`, `internal/source/manager.go`, `internal/cli/skills.go`, `internal/tui/model.go`), and project/global batch projection toggles across shared-directory clients (`internal/projection/projection.go`, `internal/cli/root.go`, `internal/tui/model.go`).

Unit tests check fixed scenarios, whereas these two compact TLA+ models exhaustively explore every reachable combination of tag edits, source renames/removals, local-skill deletions, duplicate global+project states, shared-directory copy/symlink peers (`codex` + `agy`), and same-named skills in a tag:

1. **`SkillTagsCatalog.tla`** (45 states) — Tag membership algebra, canonical normalization, `resolveTags`, `RenameSource` / `Lifecycle.Migrate`, `unregisterSourceLocked` / `Lifecycle.Remove`, and local skill deletion cleanup.
2. **`SkillTagsToggle.tla`** (31 states) — Project-scope `--tag` enable/disable across CLI, TUI, `StateAt`, `PeerGloballyLocked`, and `Plan` for both distinct-name and same-name tag shapes.

## Properties and harm prevented

### Model 1: `SkillTagsCatalog.tla`

| Property | Plain-sentence guarantee | Harm if broken |
| --- | --- | --- |
| `DisjointSkillsAndExclude` | A skill never appears in both a tag's `Skills` and `Exclude` lists at the same time. | Ambiguous `catalog.yaml` state where a direct skill entry is silently suppressed by its own exclusion. |
| `NoRedundantDirectSkill` | A skill whose source is already in `tag.Sources` is never duplicated in `tag.Skills`. | Stale direct skill entries surviving after the parent source is detached from the tag. |
| `NoEmptyGhostTag` | An existing tag with no description always carries at least one configured source, skill, or exclude reference. | Empty zombie tags cluttering `skills tag list` and the TUI after removing all members. |
| `BidirectionalResolution` | `resolveTags` attaches `skill.Tags` and `source.Tags` in exact bidirectional agreement with `(Sources ∪ Skills) \ Exclude` over live catalog entries. | Tag filtering, TUI grouping, and `skills tag show` disagreeing on which skills belong to a tag. |
| `NoOrphanExclude` | Every skill in `tag.Exclude` belongs to a source currently attached in `tag.Sources`. | Zero-skill tags surviving on orphan excludes and silently hiding skills if their source is attached later. |
| `NoDanglingLocalSourceRef` | Every local source in `tag.Sources` still exists in the loaded catalog (even after deleting its last skill). | `skills-switch doctor` failing with `missing-source` after deleting a local skill. |
| `NoDanglingVendorSourceRef` | Every vendor source in `tag.Sources` matches its current registration and checkout path across `Migrate` (and rollback) and `Remove`. | `skills-switch doctor` failing with `missing-source` after vendor migration or removal. |
| `NoDanglingSkillOrExcludeRef` | Every skill ID in `tag.Skills ∪ tag.Exclude` exists in the loaded catalog. | `skills-switch doctor` failing with `missing-skill` or `missing-exclude` after tag edits. |

### Model 2: `SkillTagsToggle.tla`

| Property | Plain-sentence guarantee | Harm if broken |
| --- | --- | --- |
| `GlobalProjectionPreserved` | Project-scope tag enable or disable never alters or deletes any client's global projection. | Project-level tag toggle silently breaking globally configured skills across all projects. |
| `NoCopyEnableWhilePeerGlobal` | Enabling a tag for a copy-mode client (`agy`) at project scope never materializes a managed copy when a shared-directory peer (`codex`) already has that skill globally. | Shadowing a peer client's global skill with a project copy in `.agents/skills` and creating silent duplicates. |
| `NoSameNameDoubleEnable` | Enabling a tag with two same-named skills never silently overwrites one provider with the other in one batch. | Unpredictable winner-takes-last slot overwrites when a tag groups two same-named skills from different sources. |
| `CLITagEnablePreFilterMatchesPlan` | CLI `enable --tag` never forwards a globally-locked skill (including `StateDuplicate`) into `Plan` to abort the entire batch. | Valid project-eligible skills in a tag failing to enable because another tag member is already duplicated globally and locally. |
| `TUISelfLockMatchesPlan` | TUI Space tag toggle self-global lock detection agrees with `Plan`. | TUI tag toggle aborting the whole batch on a global-lock conflict instead of skipping the locked member. |
| `TUIPeerLockMatchesPlan` | TUI `m.peerGloballyLocked` agrees with `projection.Manager.PeerGloballyLocked` and `Plan` for copy-mode clients (`agy`). | TUI Space toggle for `agy` failing with a peer global-lock conflict when `codex` has a skill in `StateDuplicate`. |
| `EnabledTagCanBeDisabled` | A tag with active project projections can always be disabled at project scope without a false conflict (even when it contains two same-named skills). | Users able to `enable --tag` (when one same-named provider is global) yet permanently blocked from `disable --tag`. |

## Sync commit and coverage table

- **Base commit (at last sync):** `2a950db` (`2a950dbc5dc4c91e7477aecb9ec335a25dbdc877`) — verified against the committed Skill Tags implementation (all invariants PASS in both models).
- Check whether a change touches covered code before editing or merging:

```sh
git diff 2a950db -- internal/catalog/tags.go internal/catalog/catalog.go internal/projection/projection.go internal/source/lifecycle.go internal/source/manager.go internal/cli/root.go internal/cli/skills.go internal/tui/model.go
```

| Model & element | Repo file & symbol | Line anchor (at `2a950db`) |
| --- | --- | --- |
| `SkillTagsCatalog`: `LiveSources`, `LiveSkills`, `DeleteLocalLastSkill` | `internal/catalog/catalog.go` (`Load`, `discoverLocalSources`), `internal/cli/skills.go` (`resolveLocalDeletion`, `newSkillDeleteCommand`), `internal/tui/model.go` (`executeDelete`) | `catalog.go:580-690`; `skills.go:296-375`; `model.go:855-875` |
| `SkillTagsCatalog`: `ResolvedMembers`, `SkillHasTag`, `SourceHasTag` | `internal/catalog/tags.go` (`resolveTags`, `TagIssues`) | `tags.go:89-226` |
| `SkillTagsCatalog`: `AddTagSource`, `AddTagSkill`, `AddTagExclude` | `internal/catalog/tags.go` (`AddTag`) | `tags.go:229-332` |
| `SkillTagsCatalog`: `RemoveTagSource`, `RemoveTagSkill`, `RemoveTagExclude`, `RemoveTagAll` | `internal/catalog/tags.go` (`RemoveTag`, `isEmptyTagConfig`) | `tags.go:337-426,678-683` |
| `SkillTagsCatalog`: `SetSourceTags*`, `SetSkillTags*` | `internal/catalog/tags.go` (`SetSourceTags`, `SetSkillTags`) | `tags.go:429-550` |
| `SkillTagsCatalog`: `MigrateVendorForward`, `MigrateVendorRollback` | `internal/source/lifecycle.go` (`Migrate`), `internal/source/manager.go` (`MigrateSource`), `internal/catalog/catalog.go` (`renameSourceLocked`), `internal/catalog/tags.go` (`renameSourceTags`) | `lifecycle.go:113-179`; `manager.go:400-440`; `catalog.go:335-398`; `tags.go:640-667` |
| `SkillTagsCatalog`: `RemoveVendor` | `internal/source/lifecycle.go` (`Remove`), `internal/source/manager.go` (`Remove`, `removeOrphanCheckout`), `internal/catalog/catalog.go` (`unregisterSourceLocked`), `internal/catalog/tags.go` (`pruneTagsInConfig`, `CleanupTagReferences`) | `lifecycle.go:182-211`; `manager.go:919-998`; `catalog.go:310-322`; `tags.go:552-638` |
| `SkillTagsToggle`: `CodexState*`, `AgyState*`, `MgrPeerGloballyLocked*`, `Plan*`, `NextP*AfterDisable` | `internal/projection/projection.go` (`StateAt`, `HealthAt`, `PeerGloballyLocked`, `Plan`, `planEnableSlot`, `planDisableSlot`, `yieldsSlot`) | `projection.go:91-260,586-608,871-1265,1378-1390` |
| `SkillTagsToggle`: `CLIEnableTag`, `CLIDisableTag` | `internal/cli/root.go` (`newEnableCommand`, `selectedSkills`) | `root.go:204-345,1093-1120` |
| `SkillTagsToggle`: `TUIToggleTag`, `TUIPeerGloballyLocked*` | `internal/tui/model.go` (`toggleSkillSelection`, `projectedInScope`, `peerGloballyLocked`) | `model.go:1196-1365` |

## Scope, bounds, and assumptions

- **Bounded catalog model (`SkillTagsCatalog.tla`):** 1 tag (`ui`, description omitted), 1 local group (`loc` with 1 skill `loc_s1` plus 1 nonexistent typo `loc_missing`), 1 vendor source (`ven` with 1 skill `ven_s1`, migrating to `ven2` with `ven2_s1`). Unbounded operation sequences (45 distinct states).
- **Bounded toggle model (`SkillTagsToggle.tla`):** 1 tag with 2 compatible skills under both `"distinct"` and `"same_name"` shapes, 2 shared-directory clients (`codex` symlink-mode and `agy` copy-mode sharing `.agents/skills`), 1 global slot (`codex` for `s1`). Unbounded toggle sequences (31 distinct states).
- **What is not modeled:** File-locking concurrency and TOCTOU races between CLI/TUI pre-filter and `Apply` (verify filelock ordering via `.agents/skills/verify-plugin-tx/`), `Tag.Description` preservation on empty tags, archived source rejection (`AddTag`/`SetSourceTags`/`SetSkillTags`/`selectedSkills`), TUI `'a'` (`toggleAllClients`) multi-client matrix beyond shared `codex`/`agy`, `StateConflict`/`StateBroken`/`StateStale`/`StateIncompatibleEnabled` disk corruption states, YAML parsing/normalization regex edge cases, and atomic file replacement internals. Verify those with the Go test suite alongside these models.

## How to run the check

Use the `/statechart` skill on both models, writing outputs to fresh directories under `/tmp/agent-scratch/` outside the repository so no `tlc.out` or `.mmd` files enter the working tree:

1. **Catalog & lifecycle model:**
   - Spec: `.agents/skills/verify-skill-tags/SkillTagsCatalog.tla`
   - Config: `.agents/skills/verify-skill-tags/SkillTagsCatalog.cfg`
   - View: `.agents/skills/verify-skill-tags/SkillTagsCatalog.view.mjs`
2. **Batch toggle & peer global-lock model:**
   - Spec: `.agents/skills/verify-skill-tags/SkillTagsToggle.tla`
   - Config: `.agents/skills/verify-skill-tags/SkillTagsToggle.cfg`
   - View: `.agents/skills/verify-skill-tags/SkillTagsToggle.view.mjs`

Read every result using `/statechart`. On a clean pass, `SkillTagsCatalog.tla` verifies all 10 rules (`TypeOK`, `DisjointSkillsAndExclude`, `NoRedundantDirectSkill`, `NoEmptyGhostTag`, `BidirectionalResolution`, `NoOrphanExclude`, `NoDanglingLocalSourceRef`, `NoDanglingVendorSourceRef`, `NoDanglingSkillOrExcludeRef`, `NoDeadlock`) across all 45 distinct states, and `SkillTagsToggle.tla` verifies all 9 rules (`TypeOK`, `GlobalProjectionPreserved`, `NoCopyEnableWhilePeerGlobal`, `NoSameNameDoubleEnable`, `CLITagEnablePreFilterMatchesPlan`, `TUISelfLockMatchesPlan`, `TUIPeerLockMatchesPlan`, `EnabledTagCanBeDisabled`, `NoDeadlock`) across all 31 distinct states.

Also run the Go tests for every touched package:

```sh
go test ./internal/catalog/... ./internal/projection/... ./internal/source/... ./internal/cli/... ./internal/tui/...
```

## Real bug vs. modeling error

1. **Replay every counterexample step-by-step in Go:** When `/statechart` reports a violated invariant, translate the shortest path from `report.md` into a Go test calling the real functions in `internal/catalog`, `internal/projection`, `internal/source`, `internal/cli`, or `internal/tui`.
2. **Real bug:** If the real Go code reproduces the same failure or broken state, keep the invariant intact and fix the Go code. Never weaken an invariant to force TLC green.
3. **Modeling error:** If the real Go code prevents the trace via a guard the TLA+ spec omitted, tighten the TLA+ action guard to match the exact Go line, re-run `/statechart`, and record the line anchor in the coverage table.

## Updating after an intentional change

When an intentional design change alters tag membership algebra, lifecycle cleanup hooks, or batch toggle semantics:

1. Update the affected actions in `SkillTagsCatalog.tla` or `SkillTagsToggle.tla` (and `.cfg` / `.view.mjs` if states or labels change) so every indivisible transition matches the updated Go code.
2. Verify falsifiability: confirm that removing the safety check in a scratch copy still causes the guarded invariant to fail, then confirm `/statechart` passes on the clean updated model and `go test ./internal/catalog/... ./internal/projection/... ./internal/source/... ./internal/cli/... ./internal/tui/...` passes.
3. Update the coverage table above and bump **Base commit** (or use `/maintain-formal-verification-skill` to reconcile drift).
