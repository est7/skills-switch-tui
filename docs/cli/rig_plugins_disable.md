## rig plugins disable

Atomically disable a composite plugin across selected or compatible clients

```
rig plugins disable <id> [flags]
```

### Options

```
      --client strings   target client (repeatable; default every compatible client)
      --dry-run          preflight and print planned changes without modifying disk
  -h, --help             help for disable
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

* [rig plugins](rig_plugins.md)	 - Manage composite plugins across skills, MCP, hooks, and file resources

