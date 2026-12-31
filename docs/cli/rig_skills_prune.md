## rig skills prune

Remove projections whose Skill left its source

```
rig skills prune [flags]
```

### Options

```
  -h, --help           help for prune
      --scope string   projection scope: project or global (default "project")
      --yes            remove the orphaned projections (default: list only)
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

* [rig skills](rig_skills.md)	 - List, adopt, show, enable, disable, create, or delete catalog skills

