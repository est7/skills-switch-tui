------------------------------ MODULE PluginTx ------------------------------
EXTENDS Integers, Sequences, FiniteSets

CONSTANTS MaxExtWrites

Resources == {"mcp", "hooks", "skills"}
Tx1LockOrder == <<"hooks", "mcp", "skills">>
Tx2LockOrder == <<"mcp", "skills">>

VARIABLES
    lockOwner,     \* [r \in Resources -> {"none", "tx1", "tx2"}]
    disk,          \* [r \in Resources -> {"orig", "tx1", "ext"}]
    snap,          \* [r \in Resources -> {"orig", "tx1", "ext"}]
    extActive,     \* [r \in Resources -> BOOLEAN]
    extWrites,     \* 0..MaxExtWrites
    tx1Phase,      \* lifecycle phase of composite plugin transaction tx1
    tx1LockIdx,    \* 0..3 locks currently held by tx1 along Tx1LockOrder
    tx1Applied,    \* sequence of steps applied by tx1 (for reverse-order rollback)
    tx1ApplyLog,   \* sequence of steps applied in forward order
    tx1RbLog,      \* sequence of steps rolled back in reverse order
    tx1Outcome,    \* {"none", "aborted", "rolled_back", "committed"}
    tx1Finalized,  \* BOOLEAN
    tx1RbRefused,  \* subset of Resources whose rollback refused to clobber ext write
    tx2Phase       \* {"idle", "acq1", "in_cs", "rel1", "done"}

vars == <<
    lockOwner, disk, snap, extActive, extWrites,
    tx1Phase, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog,
    tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase
>>

Init ==
    /\ lockOwner = [r \in Resources |-> "none"]
    /\ disk = [r \in Resources |-> "orig"]
    /\ snap = [r \in Resources |-> "orig"]
    /\ extActive = [r \in Resources |-> FALSE]
    /\ extWrites = 0
    /\ tx1Phase = "idle"
    /\ tx1LockIdx = 0
    /\ tx1Applied = <<>>
    /\ tx1ApplyLog = <<>>
    /\ tx1RbLog = <<>>
    /\ tx1Outcome = "none"
    /\ tx1Finalized = FALSE
    /\ tx1RbRefused = {}
    /\ tx2Phase = "idle"

(* ---- Lock acquisition & release: filelock.WithExclusiveSet (internal/filelock/set.go) ---- *)

Tx1AcquireNextLock ==
    /\ tx1Phase \in {"idle", "acquiring"}
    /\ tx1LockIdx < Len(Tx1LockOrder)
    /\ LET r == Tx1LockOrder[tx1LockIdx + 1] IN
       /\ lockOwner[r] = "none"
       /\ lockOwner' = [lockOwner EXCEPT ![r] = "tx1"]
       /\ tx1LockIdx' = tx1LockIdx + 1
       /\ tx1Phase' = IF tx1LockIdx + 1 = Len(Tx1LockOrder) THEN "prepare" ELSE "acquiring"
    /\ UNCHANGED <<disk, snap, extActive, extWrites, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

Tx1ReleaseNextLock ==
    /\ tx1Phase = "releasing"
    /\ tx1LockIdx > 0
    /\ LET r == Tx1LockOrder[tx1LockIdx] IN
       /\ lockOwner[r] = "tx1"
       /\ lockOwner' = [lockOwner EXCEPT ![r] = "none"]
       /\ tx1LockIdx' = tx1LockIdx - 1
       /\ tx1Phase' = IF tx1LockIdx - 1 = 0 THEN "done" ELSE "releasing"
    /\ UNCHANGED <<disk, snap, extActive, extWrites, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Composite tx1 Phase 1: Prepare + Baseline + Verify + BeforeCommit (internal/plugin/tx.go:392-579) ---- *)

Tx1PrepareOk ==
    /\ tx1Phase = "prepare"
    /\ \A r \in Resources : disk[r] # "ext"
    /\ snap' = disk
    /\ tx1Phase' = "pre_verify"
    /\ UNCHANGED <<lockOwner, disk, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

Tx1PrepareOrBeforeCommitAbort ==
    /\ tx1Phase = "prepare"
    /\ tx1Outcome' = "aborted"
    /\ tx1Phase' = "releasing"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Phase 2: Post-BeforeCommit verifyPreflightInvariants + Verify all steps (internal/plugin/tx.go:581-591) ---- *)

Tx1PreApplyVerifyOk ==
    /\ tx1Phase = "pre_verify"
    /\ \A r \in Resources : disk[r] = snap[r]
    /\ tx1Phase' = "s1_mcp"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

Tx1PreApplyVerifyFail ==
    /\ tx1Phase = "pre_verify"
    /\ \E r \in Resources : disk[r] # snap[r]
    /\ tx1Outcome' = "aborted"
    /\ tx1Phase' = "releasing"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Step 1: mcp (internal/plugin/tx.go:593-616, 1963-2015) ---- *)

Tx1Step1ApplyOk ==
    /\ tx1Phase = "s1_mcp"
    /\ disk["mcp"] = snap["mcp"]
    /\ disk' = [disk EXCEPT !["mcp"] = "tx1"]
    /\ tx1Applied' = Append(tx1Applied, "mcp")
    /\ tx1ApplyLog' = Append(tx1ApplyLog, "mcp")
    /\ tx1Phase' = "s2_hooks"
    /\ UNCHANGED <<lockOwner, snap, extActive, extWrites, tx1LockIdx, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

Tx1Step1Fail ==
    /\ tx1Phase = "s1_mcp"
    /\ tx1Outcome' = "aborted"
    /\ tx1Phase' = "releasing"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Step 2: hook-bundles (internal/plugin/tx.go:593-616, 1963-2015) ---- *)

Tx1Step2ApplyOk ==
    /\ tx1Phase = "s2_hooks"
    /\ disk["hooks"] = snap["hooks"]
    /\ disk' = [disk EXCEPT !["hooks"] = "tx1"]
    /\ tx1Applied' = Append(tx1Applied, "hooks")
    /\ tx1ApplyLog' = Append(tx1ApplyLog, "hooks")
    /\ tx1Phase' = "s3_skills"
    /\ UNCHANGED <<lockOwner, snap, extActive, extWrites, tx1LockIdx, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

Tx1Step2Fail ==
    /\ tx1Phase = "s2_hooks"
    /\ tx1Phase' = "rb"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Step 3: skills (internal/plugin/tx.go:593-616, 1963-2015) ---- *)

Tx1Step3ApplyOk ==
    /\ tx1Phase = "s3_skills"
    /\ disk["skills"] = snap["skills"]
    /\ disk' = [disk EXCEPT !["skills"] = "tx1"]
    /\ tx1Applied' = Append(tx1Applied, "skills")
    /\ tx1ApplyLog' = Append(tx1ApplyLog, "skills")
    /\ tx1Phase' = "finalize"
    /\ UNCHANGED <<lockOwner, snap, extActive, extWrites, tx1LockIdx, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

Tx1Step3Fail ==
    /\ tx1Phase = "s3_skills"
    /\ tx1Phase' = "rb"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Reverse-order rollback with non-clobbering check (tx.go:610, 2017-2025) ---- *)

Tx1RollbackStep ==
    /\ tx1Phase = "rb"
    /\ Len(tx1Applied) > 0
    /\ LET idx == Len(tx1Applied)
           r   == tx1Applied[idx]
       IN
       /\ tx1Applied' = SubSeq(tx1Applied, 1, idx - 1)
       /\ tx1RbLog' = Append(tx1RbLog, r)
       /\ IF disk[r] = "tx1"
          THEN /\ disk' = [disk EXCEPT ![r] = snap[r]]
               /\ UNCHANGED tx1RbRefused
          ELSE /\ tx1RbRefused' = tx1RbRefused \cup {r}
               /\ UNCHANGED disk
       /\ IF idx = 1
          THEN /\ tx1Outcome' = "rolled_back"
               /\ tx1Phase' = "releasing"
          ELSE /\ UNCHANGED <<tx1Outcome, tx1Phase>>
    /\ UNCHANGED <<lockOwner, snap, extActive, extWrites, tx1LockIdx, tx1ApplyLog, tx1Finalized, tx2Phase>>

(* ---- Phase 3: Finalize only after all steps commit (tx.go:618-623) ---- *)

Tx1Finalize ==
    /\ tx1Phase = "finalize"
    /\ tx1Finalized' = TRUE
    /\ tx1Outcome' = "committed"
    /\ tx1Phase' = "releasing"
    /\ UNCHANGED <<lockOwner, disk, snap, extActive, extWrites, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1RbRefused, tx2Phase>>

(* ---- Concurrent overlapping transaction tx2 using sorted lock order ---- *)

Tx2AcquireFirst ==
    /\ tx2Phase = "idle"
    /\ lockOwner[Tx2LockOrder[1]] = "none"
    /\ lockOwner' = [lockOwner EXCEPT ![Tx2LockOrder[1]] = "tx2"]
    /\ tx2Phase' = "acq1"
    /\ UNCHANGED <<disk, snap, extActive, extWrites, tx1Phase, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused>>

Tx2AcquireSecondEnterCS ==
    /\ tx2Phase = "acq1"
    /\ lockOwner[Tx2LockOrder[2]] = "none"
    /\ lockOwner' = [lockOwner EXCEPT ![Tx2LockOrder[2]] = "tx2"]
    /\ tx2Phase' = "in_cs"
    /\ UNCHANGED <<disk, snap, extActive, extWrites, tx1Phase, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused>>

Tx2ExitCSReleaseSecond ==
    /\ tx2Phase = "in_cs"
    /\ lockOwner[Tx2LockOrder[2]] = "tx2"
    /\ lockOwner' = [lockOwner EXCEPT ![Tx2LockOrder[2]] = "none"]
    /\ tx2Phase' = "rel1"
    /\ UNCHANGED <<disk, snap, extActive, extWrites, tx1Phase, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused>>

Tx2ReleaseFirst ==
    /\ tx2Phase = "rel1"
    /\ lockOwner[Tx2LockOrder[1]] = "tx2"
    /\ lockOwner' = [lockOwner EXCEPT ![Tx2LockOrder[1]] = "none"]
    /\ tx2Phase' = "done"
    /\ UNCHANGED <<disk, snap, extActive, extWrites, tx1Phase, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused>>

(* ---- Lock-free concurrent external writer (e.g. Claude Code / manual edit) ---- *)

ExternalWrite(r) ==
    /\ extWrites < MaxExtWrites
    /\ ~extActive[r]
    /\ disk' = [disk EXCEPT ![r] = "ext"]
    /\ extActive' = [extActive EXCEPT ![r] = TRUE]
    /\ extWrites' = extWrites + 1
    /\ UNCHANGED <<lockOwner, snap, tx1Phase, tx1LockIdx, tx1Applied, tx1ApplyLog, tx1RbLog, tx1Outcome, tx1Finalized, tx1RbRefused, tx2Phase>>

(* ---- Clean terminal stutter so valid end states do not trigger deadlock ---- *)

Done ==
    /\ tx1Phase = "done"
    /\ tx2Phase = "done"
    /\ UNCHANGED vars

Next ==
    \/ Tx1AcquireNextLock
    \/ Tx1ReleaseNextLock
    \/ Tx1PrepareOk
    \/ Tx1PrepareOrBeforeCommitAbort
    \/ Tx1PreApplyVerifyOk
    \/ Tx1PreApplyVerifyFail
    \/ Tx1Step1ApplyOk
    \/ Tx1Step1Fail
    \/ Tx1Step2ApplyOk
    \/ Tx1Step2Fail
    \/ Tx1Step3ApplyOk
    \/ Tx1Step3Fail
    \/ Tx1RollbackStep
    \/ Tx1Finalize
    \/ Tx2AcquireFirst
    \/ Tx2AcquireSecondEnterCS
    \/ Tx2ExitCSReleaseSecond
    \/ Tx2ReleaseFirst
    \/ \E r \in Resources : ExternalWrite(r)
    \/ Done

Spec == Init /\ [][Next]_vars

(* ---- Invariants ---- *)

Tx1InCS == tx1Phase \in {"prepare", "pre_verify", "s1_mcp", "s2_hooks", "s3_skills", "rb", "finalize"}
Tx2InCS == tx2Phase = "in_cs"

MutualExclusion ==
    ~(Tx1InCS /\ Tx2InCS)

NoPartialCommitOnFailure ==
    tx1Outcome \in {"aborted", "rolled_back"} =>
        \A r \in Resources : disk[r] # "tx1"

NoSilentClobber ==
    \A r \in Resources : extActive[r] => disk[r] = "ext"

FinalizeOnlyAfterAllCommitted ==
    tx1Finalized => (tx1ApplyLog = <<"mcp", "hooks", "skills">> /\ tx1Outcome = "committed")

ReverseOrderRollback ==
    (tx1Phase \in {"releasing", "done"} /\ tx1Outcome = "rolled_back") =>
        /\ Len(tx1RbLog) = Len(tx1ApplyLog)
        /\ \A i \in 1..Len(tx1RbLog) : tx1RbLog[i] = tx1ApplyLog[Len(tx1ApplyLog) - i + 1]

TypeOK ==
    /\ lockOwner \in [Resources -> {"none", "tx1", "tx2"}]
    /\ disk \in [Resources -> {"orig", "tx1", "ext"}]
    /\ snap \in [Resources -> {"orig", "tx1", "ext"}]
    /\ extActive \in [Resources -> BOOLEAN]
    /\ extWrites \in 0..MaxExtWrites
    /\ tx1LockIdx \in 0..3
    /\ tx1Outcome \in {"none", "aborted", "rolled_back", "committed"}
    /\ tx1Finalized \in BOOLEAN
    /\ tx1RbRefused \subseteq Resources

=============================================================================
