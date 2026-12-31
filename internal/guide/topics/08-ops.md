---
topic: ops
summary: Bootstrap init, status/doctor, offline schema/version, TUI, and rig skill.
---

# Operations, schema, TUI, and embedded skill

## Bootstrap and diagnostics

```sh
rig init
rig --project <dir> status
rig --project <dir> doctor
```

`rig init` idempotently initializes `~/.agents/resources` without adding any self-referential vendor submodule. `rig status` summarizes project projection state per client. `rig doctor` validates catalog and projection integrity and exits `1` (`check_failed`) when issues are found.

## Offline schema, version, and output contracts

All of these work offline with empty `HOME`, no config, and no network:

```sh
rig schema
rig schema errors
rig schema skills.list
rig version --json
rig --pretty --lang en
```

Global flags on every command: `--resources <dir>`, `--project <dir>`, `--lang auto|en|zh`, `--json`, `--pretty`, `--fields a,b`.

Exit codes: `0` success/preview/empty, `1` runtime/check failure or recovered panic (redacted dump under `$RIG_STATE_DIR/crashes/`), `2` usage/validation/confirmation required, `3` auth/permission, `4` not found, `5` conflict/precondition, `6` incomplete audit, `130`/`143` signals.

## Interactive TUI

```sh
rig tui
```

Requires real TTYs on stdin and stdout (exits `2` off a TTY). Bare `rig` off a TTY prints root help (`--pretty`) or root schema (JSON) and exits `0`.

## Embedded operator skill

The guide ships inside the `rig` binary:

```sh
rig skill list --text
rig skill list --limit 20
rig skill show resolve --text
rig skill install --dry-run
rig skill install --dir ~/.agents/resources/skills/local/shared
```

`rig skill install` defaults `--dir` to `~/.agents/resources/skills/local/shared` when it exists, else `~/.agents/skills`, writes `<dir>/rig/SKILL.md` atomically, is idempotent (`changed: false`), and refuses to overwrite a foreign `SKILL.md` lacking the `rig-stub` marker (exit `5` conflict).
