## skills-switch hooks policy

Show or edit runtime hook policy (policy.yaml) without rewriting client configs

```
skills-switch hooks policy [flags]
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

* [skills-switch hooks](skills-switch_hooks.md)	 - Manage project hook files, hook bundles, policy, and audit
* [skills-switch hooks policy set](skills-switch_hooks_policy_set.md)	 - Set runtime hook policy fields in policy.yaml
* [skills-switch hooks policy show](skills-switch_hooks_policy_show.md)	 - Show hook policy rules and effective settings
* [skills-switch hooks policy unset](skills-switch_hooks_policy_unset.md)	 - Unset runtime hook policy fields in policy.yaml

