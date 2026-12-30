## skills-switch skills tag add

Create or add sources, skills, exclusions, or description to a tag

```
skills-switch skills tag add <tag> [flags]
```

### Options

```
      --description string   tag description shown to humans and agents
      --exclude strings      skill ID to exclude from source inheritance (repeatable)
  -h, --help                 help for add
      --json                 emit JSON
      --skill strings        skill ID to include (repeatable)
      --source strings       source ID to include (repeatable)
```

### Options inherited from parent commands

```
      --lang string        interface language: auto, en, or zh (default "en")
      --project string     project directory (default current directory)
      --resources string   agent resources root (default ~/.agents/resources)
```

### SEE ALSO

* [skills-switch skills tag](skills-switch_skills_tag.md)	 - Organize skills into reusable domain tag groups

