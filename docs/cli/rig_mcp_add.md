## rig mcp add

Register a new MCP server in the catalog

```
rig mcp add <name> [flags]
```

### Options

```
      --arg strings        stdio command argument (repeatable)
      --command string     stdio command executable
      --cwd string         stdio working directory
      --env strings        stdio environment KEY=VALUE (repeatable)
      --header strings     http header KEY=VALUE (repeatable)
  -h, --help               help for add
      --transport string   stdio or http (inferred when omitted)
      --url string         http(s) endpoint URL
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

* [rig mcp](rig_mcp.md)	 - Manage project and user-global MCP servers

