## rig hooks policy unset

Unset runtime hook policy fields in policy.yaml

```
rig hooks policy unset [flags]
```

### Options

```
      --all            unset all fields in the selected scope
      --enabled        unset enabled
      --fail-mode      unset failMode
  -h, --help           help for unset
      --repos          unset repos
      --scope string   policy override scope: <bundle> or <bundle>/<handler> (default top-level)
      --timeout        unset timeout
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

