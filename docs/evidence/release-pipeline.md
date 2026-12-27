# Tiered tests and the way to a release: what was run

Measured on 2026-12-27 on commit `58ded0f`, before the merge. The full suite ran on GitHub from the temporary branch `ci-probe/skills-switch-tiered-ci`, whose `full.yml` starts on a push, takes the push for the candidate `v0.23.0-rc.1`, and repeats some jobs. No tag was made on or pushed to this repository, and nothing was published.

## In short

| Question | Answer |
| --- | --- |
| How long is `make check`, all that a land waits for? | 86 and 132 s on a Mac with 15 cores that other work used too; 116 to 156 s in 12 jobs on GitHub |
| Is the full suite green on GitHub? | yes: [run 52143757961](https://github.com/est7/skills-switch-tui/actions/runs/52143757961), all 11 jobs. Two runs before it are red, because GitHub had no macOS machine free (below) |
| Which version does a candidate's file report? | the final one, `0.23.0`, not `0.23.0-rc.1` |
| Can the Homebrew tap read a candidate's `checksums.txt`? | yes, with its script as it is |
| Does the promotion check tell commits apart? | 1 eligible case allowed, 11 ineligible ones refused, each for its own reason |

Not shown here: `release.yml` on a real tag. That needs a tag, which is the owner's to give.

## What each system ran

In run 52143757961. The numbers are top-level tests; a subtest that skips is listed below and not counted.

| System | What ran | Passed | Skipped | Seconds |
| --- | --- | --- | --- | --- |
| Linux, 4 jobs | `make gate`: build, vet, lint, `docs/cli`, all tests under the race detector | 746 | 5 | 141 to 173 |
| macOS, 1 job | `make gate`, the same | 751 | 0 | 162 |
| Windows, 1 job | vet and build of every package, the tests of `internal/filelock` under the race detector | 9 | 0 | 36 |
| Linux, 3 jobs | `make check` | 746 | 5 | 129 to 139 |
| Linux | the candidate's files, then the steps with which `release.yml` downloads and checks them | | | 23 and 6 |

The commit of that run, `09c810c`, differs from `58ded0f` in `full.yml` alone:

```console
$ git diff --name-only 09c810c 58ded0f
.github/workflows/full.yml
```

### What skipped, and where it runs instead

| Tests | Skipped on | Why | Runs on |
| --- | --- | --- | --- |
| `TestCodexTrustParity/app-server` and `/app-server_symlinked_HOME` | all | GitHub's machines have no Codex. The rest of the test, with the hashes that Codex gave, runs everywhere | a machine with codex-cli 0.172.0, `make gate` |
| `TestCanonicalPathCaseInsensitiveVolume`, `TestWithExclusiveSetDeduplicatesCaseInsensitiveAliases`, `TestCaseOnlyAliasFirstTimeCreationVerifyAndApply`, `TestGlobalAutoPromotionAndPlanDedupCaseInsensitiveAlias` | Linux | they need a file system that ignores case | macOS |
| one subtest each of `TestCrossStepConfigFileOverlapAliases`, `TestMixedCaseAncestorSameFileCollision` and `TestPreflightRejectsCrossKindUserResourceSlotCollision` | Linux | the same | macOS |
| `TestHooksBundleDisableReportsCleanupWarningWhenBackupCannotBeRemoved` | Linux | it uses a file flag of macOS | macOS |
| `TestPreflightRejectsCrossKindUserResourceSlotCollision/distinct-case_filenames_allowed_in_case-sensitive_directory` | macOS | it needs a file system that respects case | Linux |
| every package but `internal/filelock` | Windows | most tests make symlinks, which a Windows runner may not without elevated rights; the same as before | Linux and macOS |

`-short`, which `make check` adds, skips nothing but the two Codex subtests.

### All runs

| Run | Linux `make gate` | macOS `make gate` | Windows | `make check` | Candidate |
| --- | --- | --- | --- | --- | --- |
| 52138661713, before the review's fixes | 4/4 | 4/4, 205 to 336 s | 1/1 | 3/3 | 1/1 |
| 52139734639 | 4/4 | 0/4, none started | 1/1 | 3/3 | 1/1 |
| 52141759114 | 4/4 | 1/2, 190 s; the other never started | 1/1 | 3/3 | 1/1 |
| 52143757961 | 4/4 | 1/1, 162 s | 1/1 | 3/3 | 1/1 |

No test failed in any of them. The five macOS jobs that did not start were cancelled by GitHub after 15 minutes without a machine: "The job was not acquired by Runner of type hosted even after multiple attempts". `full.yml` has one macOS job. When that happens to a candidate, rerun the failed job; the candidate keeps its number.

### Why it is faster

The macOS job took about 12 minutes before. `go test` reuses results, and for that it goes through every path that a test looked at. The tests of `internal/plugin` look at 26 million. On the Mac, `internal/plugin` took 294 s with this cache, of which 239 s came after its last test, and 49 s with `-count=1`. So the tests now run with `-count=1`. None was dropped, and all still run under the race detector.

## The candidate's files

The job `candidate` of run 52143757961 built them. Downloaded and checked on a Mac:

```console
$ shasum -a 256 -c SHA256SUMS
skills-switch_0.23.0_darwin_amd64.tar.gz: OK
skills-switch_0.23.0_darwin_arm64.tar.gz: OK
skills-switch_0.23.0_linux_amd64.tar.gz: OK
skills-switch_0.23.0_linux_arm64.tar.gz: OK
skills-switch_0.23.0_windows_amd64.zip: OK
skills-switch_0.23.0_windows_arm64.zip: OK
$ cmp SHA256SUMS checksums.txt && echo same
same
$ tar -tzf skills-switch_0.23.0_darwin_arm64.tar.gz
CHANGELOG.md
README.md
skills-switch
$ tar -xzf skills-switch_0.23.0_darwin_arm64.tar.gz && ./skills-switch version
0.23.0
$ go version -m skills-switch | grep mod
	mod	github.com/est7/skills-switch-tui	v0.23.0
```

The six archives are named as those of v0.22.0 are and hold the same three files, `skills-switch.exe` on Windows. A release gets one file more than before, `SHA256SUMS`.

`release.yml` finds the files by the id of the upload that it checked. That step ran by hand against real runs: it took the green run 52143757961, and it refused the red run 52141759114 and a run without files.

### The Homebrew formula

The script of `est7/homebrew-tap` at `3c33732`, unchanged, rendered the formula from this `checksums.txt`:

```console
$ ruby scripts/update-skills-switch-formula.rb v0.23.0 checksums.txt Formula/skills-switch.rb
$ ruby -c Formula/skills-switch.rb
Syntax OK
```

Against the formula of v0.22.0, only the version, the four URLs and the four checksums changed. The checksums are those of the candidate's archives.

## The promotion check

`scripts/verify-promote.sh v0.23.0` ran in a throwaway clone with an `origin` of its own and a `gh` that answers from the case. So the tags and the runs below are made up; the script, the workflows and the commits are the real ones. `58ded0f` is the candidate, `05333cd` is `main` from before these workflows.

| Case | Exit | What it said |
| --- | --- | --- |
| `rc.1` is green and its files are there | 0 | `ok: v0.23.0 may publish the files of v0.23.0-rc.1 (run 7)` |
| `full.yml` was red | 1 | `refused: full.yml run 7 for v0.23.0-rc.1 is failure` |
| `full.yml` still runs | 1 | `refused: full.yml run 7 for v0.23.0-rc.1 is in_progress` |
| `full.yml` never ran on the candidate | 1 | `refused: full.yml has no run for v0.23.0-rc.1` |
| the files have expired | 1 | `refused: run 7 has no candidate artifact left; tag the same commit as the next rc` |
| the tag has no release notes | 1 | `refused: the message of v0.23.0 has no body to use as release notes` |
| the tag is not annotated | 1 | `refused: there is no annotated tag v0.23.0 here` |
| no candidate was pushed | 1 | `refused: origin has no v0.23.0-rc.N` |
| the tag is on another commit than `rc.1` | 1 | `refused: v0.23.0-rc.1, the highest candidate, is on 58ded0fc663a, but v0.23.0 is on 30fdd9c99df8` |
| `rc.2` and `rc.10` exist, `rc.10` on another commit | 1 | `refused: v0.23.0-rc.10, the highest candidate, is on 30fdd9c99df8, but v0.23.0 is on 58ded0fc663a` |
| the version is already on `origin` | 1 | `refused: v0.23.0 is already on origin, and a published tag never moves` |
| a commit from before these workflows, all else green | 1 | `refused: pushing v0.23.0-rc.1 would also start release.yml at 05333cd57068; its tag trigger is too wide` |

`scripts/verify-promote.sh --rc v0.23.0-rc.1` allows a commit of this branch as a candidate.
