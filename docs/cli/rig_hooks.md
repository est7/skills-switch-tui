## rig hooks

Manage project hook files, hook bundles, policy, and audit

```
rig hooks [flags]
```

### Options

```
  -h, --help   help for hooks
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

* [rig](rig.md)	 - Manage project resources and user-global agent files
* [rig hooks audit](rig_hooks_audit.md)	 - Audit every hook each client can run, read-only
* [rig hooks bundle](rig_hooks_bundle.md)	 - Manage user-global hook bundles
* [rig hooks disable](rig_hooks_disable.md)	 - Disable a project resource for selected clients
* [rig hooks enable](rig_hooks_enable.md)	 - Enable a project resource for selected clients
* [rig hooks list](rig_hooks_list.md)	 - List project resources and client state
* [rig hooks policy](rig_hooks_policy.md)	 - Show or edit runtime hook policy (policy.yaml) without rewriting client configs
* [rig hooks run](rig_hooks_run.md)	 - Run a hook bundle handler under policy.yaml (the command native hook config calls)

