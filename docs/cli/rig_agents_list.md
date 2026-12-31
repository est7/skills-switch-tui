## rig agents list

List resources and client state in one projection scope

```
rig agents list [flags]
```

### Options

```
  -h, --help           help for list
      --limit int      maximum number of items to return (0 for unlimited) (default 100)
      --offset int     number of items to skip before returning results
      --scope string   projection scope: project or global (default "global")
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

* [rig agents](rig_agents.md)	 - Manage user-global and project agent files

