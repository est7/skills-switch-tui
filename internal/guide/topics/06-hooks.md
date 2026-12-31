---
topic: hooks
summary: Manage project hooks, user-global hook bundles, policy.yaml, run, and audit.
---

# Hooks, hook bundles, policy, and audit

AgentRig separates project-local hook files from user-global managed hook bundles and runtime policy.

## Project-local hooks

```sh
rig hooks list --limit 50
rig hooks enable claude-only/audit.sh --client claude
rig hooks disable claude-only/audit.sh --client claude
```

## User-global managed hook bundles

Bundles live under `~/.agents/resources/hooks/.bundles/<id>/` with `bundle.yaml` and per-adapter fragments. Projections cover Claude JSON, Codex JSON, Agy generated plugin dirs (`rig-<id>`), and Pi extension symlinks (`rig-<id>.ts`).

```sh
rig hooks bundle list --limit 50
rig hooks bundle enable guard --client claude --client codex
rig hooks bundle disable guard --client codex
```

When disabling a bundle on Codex, inspect `shifts[]` for matcher group index shifts that require trust re-approval.

## Runtime policy (`policy.yaml`)

Policy edits write only `hooks/.bundles/policy.yaml` and never touch native client configs:

```sh
rig hooks policy --scope guard
rig hooks policy show --scope guard/notify
rig hooks policy set --scope guard/notify --enabled false --timeout 2s --fail-mode open --include /repo --exclude /tmp --clear-repos
rig hooks policy unset --scope guard/notify --enabled --timeout --fail-mode --repos --all
```

## Runner and audit

`rig hooks run` is invoked by native client hook configs and forwards handler stdout, stderr, and exit code verbatim (raw pass-through):

```sh
rig hooks run --client claude guard/pre-bash
```

`rig hooks audit` performs a read-only, lock-free audit of every native hook a client can run. If any source cannot be read, it exits `6` with `meta.complete: false` and partial results:

```sh
rig hooks audit
rig hooks audit --client codex
```
