---
topic: resources
summary: Manage prompts, commands, agents, and output styles across clients.
---

# Prompts, commands, agents, and output styles

All four families project from `~/.agents/resources/` without per-project manifests.

## System prompts (user-global)

Prompt groups live under `system-prompts/<client>-prompt/`. Tree-mode groups symlink directly; concat-mode groups compile Markdown sources into the client entry file (for example `AGENTS.md`). Edit only the SSOT files under `system-prompts/<group>/`, never the generated output.

```sh
rig prompts list --limit 50
rig prompts build codex-prompt
rig prompts enable claude-prompt
rig prompts disable claude-prompt
```

## Commands (dual-scope: project default, or global)

Command files live under `commands/shared/` or `commands/<client>-only/` with IDs like `shared/remember.md`.

```sh
rig commands list --scope project --limit 50
rig commands list --scope global
rig commands enable shared/remember.md --scope project --client claude --client codex --client pi
rig commands disable shared/remember.md --scope global --client claude
```

## Agents (dual-scope: global default, or project)

Agent definitions live under `agents/shared/` or `agents/<client>-only/`.

```sh
rig agents list --scope global --limit 50
rig agents list --scope project
rig agents enable codex-only/reviewer.toml --scope global --client codex
rig agents disable codex-only/reviewer.toml --scope project --client codex
```

## Output styles (user-global)

Output styles live under `output-styles/shared/` or `output-styles/<client>-only/`.

```sh
rig output-styles list --limit 50
rig output-styles enable claude-only/mentor.md --client claude
rig output-styles disable claude-only/mentor.md --client claude
```
