---
topic: sources
summary: List, add, update, migrate, and remove vendor Git submodule sources.
---

# Vendor sources

Vendor skill repositories are Git submodules under `~/.agents/resources/skills/vendor/<scope>/<owner>/<repo>` with logical IDs `vendor-shared/<owner>/<repo>` or `vendor-<client>-only/<owner>/<repo>`. Vendor checkouts are disposable read-only mirrors.

## List and add

```sh
rig sources list --archive --limit 50 --fields id,kind,branch
rig sources add owner/repo
rig sources add https://github.com/owner/repo.git --branch main --client codex --name owner/repo --skill-path skills --sparse skills --discovery-priority agents-marketplace
```

`owner/repo` shorthand expands to GitHub. Omit `--client` for `shared` scope (available to every client), or pass `--client <id>` for a single-client source.

## Update

Preview before mutating checkouts:

```sh
rig sources update --dry-run
rig sources update vendor-shared/owner/repo --dry-run
rig sources update vendor-shared/owner/repo
```

A real update resets tracked changes, cleans untracked/ignored files in vendor mirrors, checks out the configured remote branch SHA, and refreshes clean managed copies (`agy`). Locally modified managed copies fail preflight with exit `5` (`conflict`) instead of being overwritten.

## Migrate legacy layouts

Repositories registered under legacy bare names (`vendor/<scope>/<repo>`) stay discoverable; migrate them to canonical `<owner>/<repo>` paths safely:

```sh
rig sources migrate --dry-run
rig sources migrate
```

## Remove

Removes a clean vendor submodule, its catalog policy entry, and its managed projections across project and global scopes (refuses dirty vendor checkouts):

```sh
rig sources remove vendor-shared/owner/repo
```
