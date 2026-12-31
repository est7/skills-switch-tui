## rig skills tag remove

Remove sources, skills, exclusions, or an entire tag

```
rig skills tag remove <tag> [flags]
```

### Options

```
      --all               remove the entire tag
      --exclude strings   skill ID to remove from exclusions (repeatable)
  -h, --help              help for remove
      --skill strings     skill ID to remove (repeatable)
      --source strings    source ID to remove (repeatable)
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

* [rig skills tag](rig_skills_tag.md)	 - Organize skills into reusable domain tag groups

