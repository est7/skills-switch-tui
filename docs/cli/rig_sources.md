## rig sources

Manage catalog source repositories

```
rig sources [flags]
```

### Options

```
  -h, --help   help for sources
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

* [rig](rig.md)	 - Manage project resources and user-global agent files
* [rig sources add](rig_sources_add.md)	 - Add a vendor repository as a git submodule
* [rig sources list](rig_sources_list.md)	 - List catalog sources
* [rig sources migrate](rig_sources_migrate.md)	 - Move vendor checkouts registered under a bare repository name under their owner
* [rig sources remove](rig_sources_remove.md)	 - Remove a clean vendor submodule and its catalog policy
* [rig sources update](rig_sources_update.md)	 - Update vendor sources from their tracked branches

