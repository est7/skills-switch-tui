---
topic: skills
summary: List, show, adopt, create, delete, enable/disable, prune, and tag skills.
---

# Skills and tags

Skills live under `~/.agents/resources/skills/<local|vendor|archived>/<scope>/`. Project and global scopes are mutually exclusive per skill name: enabling globally auto-promotes matching managed project projections.

## Inspect and discover

```sh
rig skills list --scope project --limit 50 --fields id,source,clients
rig skills list --scope global --tag ui --archive
rig skills show <skill-id>
rig skills discover --scope project --limit 50
```

## Enable and disable

Select exactly one target: `<skill-id>`, `--source <source-id>`, or `--tag <tag>`. Pass every client in one command so preflight runs atomically across clients.

```sh
rig skills enable <skill-id> --client claude --client codex --scope project
rig skills enable --source vendor-shared/owner/repo --client claude --scope global
rig skills enable --tag ui --client claude --client codex
rig skills disable <skill-id> --client claude --client codex --scope project
rig skills disable --tag ui --client claude
```

Note on shared `.agents/skills` (`codex` + `agy`): enabling `agy` in project scope materializes a managed copy carrying `.rig-managed.json`. Disabling `codex` alone on an active shared copy is refused so `agy` is not silently wiped; include `--client agy` as well.

## Create, adopt, prune, and delete

```sh
rig skills create my-skill --group core --scope shared --description "One-line purpose."
rig skills adopt .claude/skills/stray --scope shared --group core
rig skills prune --scope project
rig skills prune --scope project --yes
```

`rig skills prune` previews orphaned projections unless `--yes` is passed.

Irreversible SSOT deletion supports `--dry-run` and requires repeating the exact ID via `--confirm` (`-y`/`--yes` is rejected with exit `2`):

```sh
rig skills delete local-shared/core/my-skill --dry-run
rig skills delete local-shared/core/my-skill --confirm local-shared/core/my-skill --client claude
```

## Tags

Tags live in `skills/catalog.yaml` and support source-level membership with optional skill exclusions:

```sh
rig skills tag list --limit 50
rig skills tag show ui
rig skills tag add ui --source vendor-shared/owner/repo --exclude vendor-shared/owner/repo/skills/skip --description "UI helpers"
rig skills tag add ui --skill local-shared/core/my-skill
rig skills tag remove ui --skill local-shared/core/my-skill
rig skills tag remove ui --all
```
