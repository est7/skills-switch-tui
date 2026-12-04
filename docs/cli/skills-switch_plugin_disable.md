## skills-switch plugin disable

Atomically disable a composite plugin across selected or compatible clients

```
skills-switch plugin disable <id> [flags]
```

### Options

```
      --client strings   target client (repeatable; default every compatible client)
      --dry-run          preflight and print planned changes without modifying disk
  -h, --help             help for disable
      --json             emit JSON
```

### Options inherited from parent commands

```
      --lang string        interface language: auto, en, or zh (default "en")
      --project string     project directory (default current directory)
      --resources string   agent resources root (default ~/.agents/resources)
```

### SEE ALSO

* [skills-switch plugin](skills-switch_plugin.md)	 - Manage composite plugins across skills, MCP, hooks, and file resources

