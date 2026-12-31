## rig skills disable

Disable a skill, source, or tag in one projection scope

```
rig skills disable [skill-id] [flags]
```

### Options

```
      --client strings   registered target client (repeatable)
  -h, --help             help for disable
      --scope string     projection scope: project or global (default "project")
      --source string    operate on every compatible skill in a source
      --tag string       operate on every compatible skill in a tag group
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

