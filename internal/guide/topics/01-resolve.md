---
topic: resolve
summary: Locate real SSOT paths, check ownership, and refresh copy projections.
---

# Locate before editing (`rig resolve`)

Always resolve a skill or resource before editing it so you never edit a read-only vendor mirror, a generated file, or a copy-mode projection by mistake.

## Command

```sh
rig resolve <target>
rig --project <dir> resolve .agents/skills/demo/SKILL.md
rig resolve demo --fields status,matches
```

`<target>` accepts:
- A full catalog ID (`local-shared/core/alpha`, `vendor-shared/owner/repo/skills/demo`, `shared/remember.md`).
- A bare short name (`demo`, `alpha`, `codex-prompt`). Bare names union every matching family so ambiguity is never hidden by a single-segment ID or an unrelated directory in the current working directory.
- A filesystem path (absolute, `~/...`, `./...`, `../...`, or an existing relative path such as `.agents/skills/demo/SKILL.md` or `~/.claude.json`).

`rig resolve` is read-only and offline. It works inside non-Git directories and without `catalog.yaml`.

## Interpreting output

Every entry in `matches[]` reports:
- `managed`: `true` for catalog resources and live managed projections, `false` for unmanaged files/symlinks outside `~/.agents/resources`.
- `ownership`: `local`, `vendor`, `archived`, or `unmanaged`.
- `editable`: `true` only when the resolved entry is owned locally and does not escape its declared provider through symlinks.
- `sourcePath` and `skillFile`: authoritative files on disk.
- `remoteUrl`: offline sanitized upstream Git URL for `vendor` checkouts (credentials stripped).
- `activeProjections[]`: live projections with `client`, `scope`, `mode` (`symlink` or `copy`), `path`, `stale`, and `modified`.
- `nextAction`: concrete next command.

## Rules by ownership

- `local` (`editable: true`): edit `sourcePath` / `skillFile`. Symlink projections update immediately. If `activeProjections` contains a clean `copy` entry (for example `agy`), refresh it with `rig skills enable <id> --client <client>`. If `modified: true`, merge wanted edits into `sourcePath` and reconcile with `rig doctor` before re-enabling (re-enabling a modified copy fails with exit `5` conflict).
- `vendor` (`editable: false`): never edit in place (`rig sources update` discards local changes). Submit upstream changes to `remoteUrl` and run `rig sources update <source-id>`.
- `archived` (`editable: false`): reference-only and cannot be enabled; create a local skill with `rig skills create <name>`.
- `unmanaged`: adopt a stray skill directory into local SSOT with `rig skills adopt <path>` before managing projections.
- `status: "ambiguous"`: pick the intended full ID from `matches[]` instead of guessing. Unknown targets exit `4` (`not_found`).
