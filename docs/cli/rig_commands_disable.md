## rig commands disable

Disable a resource in one projection scope for selected clients

```
rig commands disable <resource-id> [flags]
```

### Options

```
      --client strings   registered target client (repeatable)
  -h, --help             help for disable
      --scope string     projection scope: project or global (default "project")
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

* [rig commands](rig_commands.md)	 - Manage project and user-global command files

