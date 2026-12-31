---
topic: plugins
summary: List, show, validate, and atomically enable/disable composite plugins.
---

# Composite plugins

Composite plugin manifests live at `~/.agents/resources/plugins/<id>.yaml` and compose existing SSOT Skills, MCP servers, hook bundles, project hooks, commands, agents, and output styles into one locked two-phase transaction across compatible clients.

## Inspect and validate

```sh
rig plugins list --limit 50 --fields id,description,members
rig plugins show dev-kit
rig plugins validate
rig plugins validate dev-kit
```

## Enable and disable

Preview planned cross-resource changes with `--dry-run` before applying. Omit `--client` to target every compatible client, or pass repeatable `--client` flags to narrow targets:

```sh
rig plugins enable dev-kit --dry-run
rig plugins enable dev-kit --client claude --client codex
rig plugins disable dev-kit --dry-run
rig plugins disable dev-kit --client claude
```

Every plugin apply acquires sorted exclusive file locks across all touched catalogs and configs, verifies every step before writing, and rolls back on failure. Disabling skips shared members still required by another enabled resource or plugin.
