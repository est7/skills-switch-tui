## rig skills delete

Delete a local Skill or group directory from the resource SSOT

```
rig skills delete <skill-or-group-id> [flags]
```

### Options

```
      --client strings   registered target client (repeatable)
      --confirm string   confirm irreversible SSOT deletion by repeating the exact target id
      --dry-run          preview the deletion target without modifying disk
  -h, --help             help for delete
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

