## skills-switch hooks policy set

Set runtime hook policy fields in policy.yaml

```
skills-switch hooks policy set [flags]
```

### Options

```
      --clear-repos           clear repository scope (unscoped; overrides inherited repos when --scope is set)
      --enabled string        enable or disable handlers: true or false
      --exclude stringArray   absolute repository path or glob to exclude (repeatable)
      --fail-mode string      infrastructure failure behavior: open or closed
  -h, --help                  help for set
      --include stringArray   absolute repository path or glob to include (repeatable)
      --json                  emit JSON
      --scope string          policy override scope: <bundle> or <bundle>/<handler> (default top-level)
      --timeout string        policy timeout as a duration (e.g. 20s) or integer seconds
      --unattended string     behavior during unattended runs: run or skip
```

### Options inherited from parent commands

```
      --lang string        interface language: auto, en, or zh (default "en")
      --project string     project directory (default current directory)
      --resources string   agent resources root (default ~/.agents/resources)
```

### SEE ALSO

* [skills-switch hooks policy](skills-switch_hooks_policy.md)	 - Show or edit runtime hook policy (policy.yaml) without rewriting client configs

