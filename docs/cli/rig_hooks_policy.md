## rig hooks policy

Show or edit runtime hook policy (policy.yaml) without rewriting client configs

```
rig hooks policy [flags]
```

### Options

```
  -h, --help           help for policy
      --json           emit JSON
      --scope string   policy override scope: <bundle> or <bundle>/<handler> (default top-level)
```

### Options inherited from parent commands

```
      --lang string        interface language: auto, en, or zh (default "en")
      --project string     project directory (default current directory)
      --resources string   agent resources root (default ~/.agents/resources)
```

### SEE ALSO

* [rig hooks](rig_hooks.md)	 - Manage project hook files, hook bundles, policy, and audit
* [rig hooks policy set](rig_hooks_policy_set.md)	 - Set runtime hook policy fields in policy.yaml
* [rig hooks policy show](rig_hooks_policy_show.md)	 - Show hook policy rules and effective settings
* [rig hooks policy unset](rig_hooks_policy_unset.md)	 - Unset runtime hook policy fields in policy.yaml

