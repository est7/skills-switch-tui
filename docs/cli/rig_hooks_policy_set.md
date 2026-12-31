## rig hooks policy set

Set runtime hook policy fields in policy.yaml

```
rig hooks policy set [flags]
```

### Options

```
      --clear-repos           clear repository scope (unscoped; overrides inherited repos when --scope is set)
      --enabled string        enable or disable handlers: true or false
      --exclude stringArray   absolute repository path or glob to exclude (repeatable)
      --fail-mode string      infrastructure failure behavior: open or closed
  -h, --help                  help for set
      --include stringArray   absolute repository path or glob to include (repeatable)
      --scope string          policy override scope: <bundle> or <bundle>/<handler> (default top-level)
      --timeout string        policy timeout as a duration (e.g. 20s) or integer seconds
```

### Options inherited from parent commands

```
      --fields string      comma-separated JSON fields to project on data (or each list item)
      --json               emit JSON
      --lang string        interface language: auto, en, or zh (default "en")
      --pretty             emit plain human-readable text even off a TTY
      --project string     project directory (default current directory)
      --resources string   agent resources root (default ~/.agents/resources)
```

### SEE ALSO

* [rig hooks policy](rig_hooks_policy.md)	 - Show or edit runtime hook policy (policy.yaml) without rewriting client configs

