---
name: verify-plugin-tx
description: "Formally verify the composite plugin two-phase transaction (internal/plugin/tx.go) and its sorted exclusive locking (internal/filelock/set.go) using TLA+ and /statechart. Use when modifying plugin Apply/applyLocked/collectLockTargets/rollbackSteps, txStep lifecycle (Verify/Apply/Rollback/Finalize), or filelock.WithExclusiveSet."
---

# Verify Composite Plugin Transaction (`verify-plugin-tx`)

`plugin.Manager.Apply` in [internal/plugin/tx.go](../../../internal/plugin/tx.go) orchestrates up to seven heterogeneous subsystems (`mcp`, `hook-bundles`, `skills`, `project-hooks`, `commands`, `agents`, `output-styles`) as one locked, preflighted, reversible two-phase transaction. Unit tests check fixed fault-injection cases, whereas this TLA+ model exhaustively explores every interleaving of sorted lock acquisition, concurrent peer transactions, lock-free external writers, pre-apply verification, mid-apply failures, reverse-order rollback, and deferred finalization.

## Properties and harm prevented

| Property | Plain-sentence guarantee | Harm if broken |
| --- | --- | --- |
| `MutualExclusion` | Two overlapping transactions never enter `applyLocked` at the same time. | Silent lost updates or corrupted native configs when concurrent `plugin` or subsystem mutations interleave. |
| `NoDeadlock` | Sorted lock acquisition never enters an AB/BA cycle, and every run reaches a clean terminal state. | Hung CLI/TUI processes when two invocations target overlapping clients in opposite order. |
| `NoPartialCommitOnFailure` | If a transaction aborts or rolls back, no resource retains a partial `tx1` write (unless overwritten afterward by an external writer). | Split-brain plugin state where MCP servers are enabled while hooks or skills failed. |
| `NoSilentClobber` | Neither forward `Apply` nor reverse `Rollback` overwrites a concurrent external edit made outside `filelock`. | Destroying a user's or AI client's (e.g., Claude Code) concurrent edits to `~/.claude.json` or skill slots. |
| `FinalizeOnlyAfterAllCommitted` | `Finalize` runs only after every step in `steps` has committed cleanly. | Deleting rollback stashes or quarantined plugin directories early, making mid-transaction rollback impossible. |
| `ReverseOrderRollback` | On failure after step `k`, already-applied steps `1..k-1` roll back in strict reverse order, continuing even if one target refuses rollback due to an external edit. | Leftover partial mutations or corrupted rollback order across dependent steps. |

## Sync commit and coverage table

- **Last synced commit:** `dba4714` (`dba4714eb106081c86c0625ca5280f583d128664`)
- Check whether a change touches covered code before editing or merging:

```sh
git diff dba4714 -- internal/plugin/tx.go internal/filelock/set.go internal/mcp/atomic.go internal/mcp/manager.go internal/hooks/bundlemanager.go internal/projection/transaction.go internal/linkprojection/manager.go
```

If that diff is non-empty, inspect the changed lines against the mapping below, update `PluginTx.tla` / `PluginTx.cfg` / `PluginTx.view.mjs` if the protocol changed, re-run verification, and bump **Last synced commit** only after confirming the model accurately describes the code at the new commit.

| Model element | Repo file & symbol | Line anchor (at `dba4714`) |
| --- | --- | --- |
| `Tx1AcquireNextLock`, `Tx1ReleaseNextLock`, `Tx2*` | `internal/plugin/tx.go` (`Apply`, `collectLockTargets`) & `internal/filelock/set.go` (`WithExclusiveSet`) | `tx.go:167-177,244-357`; `set.go:28-70` |
| `Tx1PrepareOk`, `Tx1PrepareOrBeforeCommitAbort` | `internal/plugin/tx.go` (`applyLocked` Phase 1: `Prepare`/`Plan`, `captureConfigChainBaseline`, `verifyPreflightInvariants` overlap checks, `step.Verify()`, `BeforeCommit`) | `tx.go:392-579` |
| `Tx1PreApplyVerifyOk`, `Tx1PreApplyVerifyFail` | `internal/plugin/tx.go` (`applyLocked` Phase 2 post-`BeforeCommit` `verifyPreflightInvariants` (`verifyConfigChainBaseline` + cross-step overlap re-check) + pre-apply `step.Verify()`) | `tx.go:581-591` |
| `Tx1Step1*`, `Tx1Step2*`, `Tx1Step3*` | `internal/plugin/tx.go` (`assembleSteps`, per-step `verifyPreflightInvariants` + `step.Verify()` + `step.Apply()`) | `tx.go:593-616,1963-2015` |
| `Tx1RollbackStep` | `internal/plugin/tx.go` (`rollbackSteps`), `internal/mcp/atomic.go` (`rollbackPlans`), `internal/hooks/bundlemanager.go` (`rollbackTargets`), `internal/projection/transaction.go` (`Restore`), `internal/linkprojection/manager.go` (`Rollback`) | `tx.go:610,2017-2025`; `atomic.go:105-135`; `bundlemanager.go:376-385,705-711`; `transaction.go:204-213,311-331`; `manager.go:177-191` |
| `Tx1Finalize` | `internal/plugin/tx.go` (`applyLocked` Phase 3 `step.Finalize()`) | `tx.go:618-623` |
| `ExternalWrite` | Lock-free external writers (e.g., Claude Code or user editing configs/slots on disk) | Unsynchronized filesystem writes |

## Scope, bounds, and assumptions

- **Bounded model:** 3 representative ordered transaction steps (`"mcp"`, `"hooks"`, `"skills"`), 1 overlapping peer transaction `tx2` locking `{"mcp", "skills"}` in canonical order, and `MaxExtWrites = 1` external write per trace.
- **What is not modeled:** Individual file-level `atomicfile.Write` temp-rename internals, per-subsystem internal multi-target loops inside a single `step.Apply()` (modeled as indivisible success or self-rolled-back failure per the `txStep` contract), OS crash recovery after power loss, `DryRun` mode, and `collectLockTargets` path-enumeration bugs on individual adapters (verify those via `go test ./internal/plugin/...` alongside this model).

## How to run the check

Use the `/statechart` skill to check `.agents/skills/verify-plugin-tx/PluginTx.tla` with:

- Spec: `.agents/skills/verify-plugin-tx/PluginTx.tla`
- Config: `.agents/skills/verify-plugin-tx/PluginTx.cfg`
- View: `.agents/skills/verify-plugin-tx/PluginTx.view.mjs`
- Output directory: write to a fresh directory under `/tmp/agent-scratch/` outside the repository so no `tlc.out` or `.mmd` files enter the working tree.

Read every result using `/statechart`. On a clean pass, it verifies all 7 rules (`TypeOK`, `MutualExclusion`, `NoPartialCommitOnFailure`, `NoSilentClobber`, `FinalizeOnlyAfterAllCommitted`, `ReverseOrderRollback`, `NoDeadlock`) over all 388 distinct states and renders `chart.mmd`.

Also run the Go rollback and concurrency tests whenever `internal/plugin/tx.go` or `internal/filelock/set.go` changes:

```sh
go test ./internal/plugin/... ./internal/filelock/...
```

## Real bug vs. modeling error

1. **Follow the counterexample step-by-step in Go:** When `/statechart` reports a violated invariant, replay the exact sequence of actions from `report.md` against `internal/plugin/tx.go` and the subsystem `txStep` implementations (as a Go test in `internal/plugin/tx_rollback_test.go` or `plugin_test.go`).
2. **Real bug:** If the real Go code exhibits the same bad interleaving (for example, `Verify()` omitted before `Apply()`, `Finalize()` invoked before all steps succeed, `Rollback()` clobbering an external edit or aborting remaining steps early, or unsorted lock targets deadlocking `WithExclusiveSet`), fix the Go code and keep the invariant intact. Never weaken an invariant to force a pass.
3. **Modeling error:** If the real Go code prevents the trace via a guard that `PluginTx.tla` omitted (for example, an extra check in `applyLocked` or `collectLockTargets`), tighten the model guard to match the exact Go line, re-run `/statechart`, and document the added guard in the coverage table.

## Updating after an intentional change

When an intentional design change alters lock ordering, step phases, verification points, rollback behavior, or finalization:

1. Update `PluginTx.tla` (and `PluginTx.cfg` / `PluginTx.view.mjs` if phases or bounds changed) so every indivisible step matches the updated Go code.
2. Intentionally verify the model still fails if the corresponding safety guard is removed, then restore the clean implementation and confirm `/statechart` and `go test ./internal/plugin/... ./internal/filelock/...` both pass.
3. Update the coverage table above and bump **Last synced commit** to the new commit SHA (or use `/maintain-formal-verification-skill` to reconcile drift).
