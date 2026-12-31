## rig skills tag add

Create or add sources, skills, exclusions, or description to a tag

```
rig skills tag add <tag> [flags]
```

### Options

```
      --description string   tag description shown to humans and agents
      --exclude strings      skill ID to exclude from source inheritance (repeatable)
  -h, --help                 help for add
      --skill strings        skill ID to include (repeatable)
      --source strings       source ID to include (repeatable)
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

