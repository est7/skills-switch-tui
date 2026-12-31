## rig plugins

Manage composite plugins across skills, MCP, hooks, and file resources

```
rig plugins [flags]
```

### Options

```
  -h, --help   help for plugins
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
* [rig plugins disable](rig_plugins_disable.md)	 - Atomically disable a composite plugin across selected or compatible clients
* [rig plugins enable](rig_plugins_enable.md)	 - Atomically enable a composite plugin across selected or compatible clients
* [rig plugins list](rig_plugins_list.md)	 - List composite plugins and client state
* [rig plugins show](rig_plugins_show.md)	 - Inspect one composite plugin, its resources, and per-client status
* [rig plugins validate](rig_plugins_validate.md)	 - Validate one or all composite plugin manifests and SSOT references

