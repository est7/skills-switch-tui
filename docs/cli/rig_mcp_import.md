## rig mcp import

Add MCP servers from a pasted JSON definition

```
rig mcp import [json] [flags]
```

### Options

```
      --file string   read the JSON definition from a file
  -h, --help          help for import
      --name string   server name for a bare (unkeyed) object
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

