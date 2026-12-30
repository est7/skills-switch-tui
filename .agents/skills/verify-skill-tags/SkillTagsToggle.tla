-------------------------- MODULE SkillTagsToggle --------------------------
EXTENDS FiniteSets

(*
 * Formal model of Skill Tags project-scope batch toggles and shared-directory
 * peer global-lock enforcement across:
 *   - internal/projection/projection.go (StateAt, PeerGloballyLocked, Plan)
 *   - internal/cli/root.go              (newEnableCommand --tag enable/disable)
 *   - internal/tui/model.go             (toggleSkillSelection, peerGloballyLocked)
 *
 * Shared project directory: .agents/skills shared by codex (symlink mode,
 * global ~/.agents/skills) and agy (copy mode, global ~/.gemini/config/skills).
 * Tag #ui contains two compatible skills {s1, s2} under two shapes:
 *   - "distinct":  s1 = design/layout, s2 = design/motion (distinct slot names)
 *   - "same_name": s1 = alpha/apple,   s2 = beta/apple    (same slot name "apple")
 *)

VARIABLES
    shape,                     \* "distinct" | "same_name"
    p1,                        \* project slot 1: "none" | "s1_sym" | "s1_copy" | "s2_sym" | "s2_copy"
    p2,                        \* project slot 2 (distinct only): "none" | "s2_sym" | "s2_copy"
    g1,                        \* codex global slot for s1: "none" | "s1"
    globalTouchedByTag,        \* TRUE if a project-scope tag toggle ever altered g1
    copyEnabledWhilePeerGlobal,\* TRUE if a project-scope agy enable wrote s1_copy while g1 = "s1"
    sameNameDoubleEnabled,     \* TRUE if a project-scope enable bypassed same-name conflict
    lastOutcome                \* "idle" | "ok" | "cli_global_mismatch" | "tui_self_global_mismatch" | "tui_peer_global_mismatch" | "same_name_disable_conflict" | "expected_conflict"

vars == <<
    shape, p1, p2, g1,
    globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled,
    lastOutcome
>>

Init ==
    /\ shape \in {"distinct", "same_name"}
    /\ p1 = "none"
    /\ p2 = "none"
    /\ g1 = "none"
    /\ globalTouchedByTag = FALSE
    /\ copyEnabledWhilePeerGlobal = FALSE
    /\ sameNameDoubleEnabled = FALSE
    /\ lastOutcome = "idle"

(* ---- Projection state queries: StateAt & PeerGloballyLocked (projection.go:91-127, 586-608) ---- *)

CodexStateS1 ==
    IF g1 = "s1" THEN
        IF p1 \in {"s1_sym", "s1_copy"} THEN "duplicate" ELSE "global"
    ELSE
        IF p1 \in {"s1_sym", "s1_copy"} THEN "enabled" ELSE "disabled"

CodexStateS2 ==
    IF shape = "distinct" THEN
        IF p2 \in {"s2_sym", "s2_copy"} THEN "enabled" ELSE "disabled"
    ELSE
        \* In same_name shape, global s1 yields slot to alternative provider s2 (projection.go:97, 1372).
        IF p1 \in {"s2_sym", "s2_copy"} THEN "enabled" ELSE "disabled"

(* Copy-mode client agy treats managed symlinks in .agents/skills as disabled (projection.go:175). *)
AgyStateS1 == IF p1 = "s1_copy" THEN "enabled" ELSE "disabled"

AgyStateS2 ==
    IF shape = "distinct" THEN
        IF p2 = "s2_copy" THEN "enabled" ELSE "disabled"
    ELSE
        IF p1 = "s2_copy" THEN "enabled" ELSE "disabled"

(* projection.Manager.PeerGloballyLocked (projection.go:586-608): directState(skill, peer, ScopeGlobal) == StateEnabled *)
MgrPeerGloballyLockedS1(c) == (c = "agy" /\ g1 = "s1")
MgrPeerGloballyLockedS2(c) == FALSE

(* TUI Model.peerGloballyLocked (tui/model.go:1337-1365): checks StateGlobal || StateDuplicate *)
TUIPeerGloballyLockedS1(c) == (c = "agy" /\ CodexStateS1 \in {"global", "duplicate"})
TUIPeerGloballyLockedS2(c) == FALSE

ProjectedInScope(st) == st \in {"enabled", "duplicate"}

(* ---- Setup actions (individual enable / global enable from another project) ---- *)

SetupEnableProjectS1Codex ==
    /\ g1 = "none"
    /\ p1 = "none"
    /\ p1' = "s1_sym"
    /\ lastOutcome' = "idle"
    /\ UNCHANGED <<shape, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>

(* Simulates enabling s1 globally for codex (directly or promoted from another project). *)
SetupEnableGlobalS1Codex ==
    /\ g1 = "none"
    /\ g1' = "s1"
    /\ lastOutcome' = "idle"
    /\ UNCHANGED <<shape, p1, p2, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>

(* ---- Plan() semantics for a project-scope enable set S \subseteq {"s1", "s2"} (projection.go:932-1080) ---- *)

PlanEnableBlockedByGlobal(c, S) ==
    "s1" \in S /\ g1 = "s1"

PlanEnableBlockedBySameName(S) ==
    shape = "same_name" /\ S = {"s1", "s2"}

NextP1AfterEnable(c, S) ==
    IF shape = "distinct" THEN
        IF "s1" \in S THEN
            IF c = "agy" THEN "s1_copy"
            ELSE IF p1 = "s1_copy" THEN "s1_copy"
            ELSE "s1_sym"
        ELSE p1
    ELSE
        IF "s1" \in S THEN (IF c = "agy" THEN "s1_copy" ELSE IF p1 = "s1_copy" THEN "s1_copy" ELSE "s1_sym")
        ELSE IF "s2" \in S THEN (IF c = "agy" THEN "s2_copy" ELSE IF p1 = "s2_copy" THEN "s2_copy" ELSE "s2_sym")
        ELSE p1

NextP2AfterEnable(c, S) ==
    IF shape = "distinct" /\ "s2" \in S THEN
        IF c = "agy" THEN "s2_copy"
        ELSE IF p2 = "s2_copy" THEN "s2_copy"
        ELSE "s2_sym"
    ELSE p2

(* ---- Plan() semantics for a project-scope disable set S \subseteq {"s1", "s2"} (projection.go:969-975,1150-1260) ---- *)

DisableBlockedBySharedCopy(c, S) ==
    /\ c = "codex"
    /\ (   (shape = "distinct" /\ (("s1" \in S /\ p1 = "s1_copy") \/ ("s2" \in S /\ p2 = "s2_copy")))
        \/ (shape = "same_name" /\ (("s1" \in S /\ p1 = "s1_copy") \/ ("s2" \in S /\ p1 = "s2_copy"))) )

NextP1AfterDisable(c, S) ==
    IF shape = "distinct" THEN
        IF "s1" \in S /\ ((c = "codex" /\ p1 = "s1_sym") \/ (c = "agy" /\ p1 = "s1_copy"))
        THEN "none" ELSE p1
    ELSE
        IF ("s1" \in S /\ ((c = "codex" /\ p1 = "s1_sym") \/ (c = "agy" /\ p1 = "s1_copy")))
           \/ ("s2" \in S /\ ((c = "codex" /\ p1 = "s2_sym") \/ (c = "agy" /\ p1 = "s2_copy")))
        THEN "none" ELSE p1

NextP2AfterDisable(c, S) ==
    IF shape = "distinct" /\ "s2" \in S /\ ((c = "codex" /\ p2 = "s2_sym") \/ (c = "agy" /\ p2 = "s2_copy"))
    THEN "none" ELSE p2

(* ---- CLI: skills enable --tag ui --client c (internal/cli/root.go:273-305) ---- *)

CLIEnableTag(c) ==
    /\ c \in {"codex", "agy"}
    /\ LET st1 == IF c = "codex" THEN CodexStateS1 ELSE AgyStateS1
           st2 == IF c = "codex" THEN CodexStateS2 ELSE AgyStateS2
           \* Faithful to root.go:284-290: skips StateGlobal, StateDuplicate, or Manager.PeerGloballyLocked
           skip1 == (st1 \in {"global", "duplicate"} \/ MgrPeerGloballyLockedS1(c))
           skip2 == (st2 \in {"global", "duplicate"} \/ MgrPeerGloballyLockedS2(c))
           S == (IF skip1 THEN {} ELSE {"s1"}) \cup (IF skip2 THEN {} ELSE {"s2"})
       IN
       IF S = {} THEN
           /\ lastOutcome' = "ok"
           /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
       ELSE IF PlanEnableBlockedByGlobal(c, S) THEN
           /\ lastOutcome' = "cli_global_mismatch"
           /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
       ELSE IF PlanEnableBlockedBySameName(S) THEN
           /\ lastOutcome' = "expected_conflict"
           /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
       ELSE
           /\ p1' = NextP1AfterEnable(c, S)
           /\ p2' = NextP2AfterEnable(c, S)
           /\ copyEnabledWhilePeerGlobal' = (copyEnabledWhilePeerGlobal \/ (c = "agy" /\ g1 = "s1" /\ NextP1AfterEnable(c, S) = "s1_copy" /\ p1 # "s1_copy"))
           /\ sameNameDoubleEnabled' = (sameNameDoubleEnabled \/ PlanEnableBlockedBySameName(S))
           /\ lastOutcome' = "ok"
           /\ UNCHANGED <<shape, g1, globalTouchedByTag>>

(* ---- CLI: skills disable --tag ui --client c (internal/cli/root.go:291-305 + projection.go:969-975) ---- *)

HasTagProjectProjection(c) ==
    IF c = "codex" THEN
        p1 \in {"s1_sym", "s1_copy", "s2_sym", "s2_copy"} \/ p2 \in {"s2_sym", "s2_copy"}
    ELSE
        p1 \in {"s1_copy", "s2_copy"} \/ p2 = "s2_copy"

CLIDisableTag(c) ==
    /\ c \in {"codex", "agy"}
    /\ HasTagProjectProjection(c)
    /\ LET st1 == IF c = "codex" THEN CodexStateS1 ELSE AgyStateS1
           st2 == IF c = "codex" THEN CodexStateS2 ELSE AgyStateS2
           \* Faithful to root.go:291-293: omits global-only skills while keeping StateDuplicate
           omit1 == (st1 = "global" \/ (st1 = "disabled" /\ MgrPeerGloballyLockedS1(c)))
           omit2 == (st2 = "global" \/ (st2 = "disabled" /\ MgrPeerGloballyLockedS2(c)))
           S == (IF omit1 THEN {} ELSE {"s1"}) \cup (IF omit2 THEN {} ELSE {"s2"})
       IN
       IF S = {} THEN
           /\ lastOutcome' = "ok"
           /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
       ELSE IF DisableBlockedBySharedCopy(c, S) THEN
           /\ lastOutcome' = "expected_conflict"
           /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
       ELSE
           /\ p1' = NextP1AfterDisable(c, S)
           /\ p2' = NextP2AfterDisable(c, S)
           /\ lastOutcome' = "ok"
           /\ UNCHANGED <<shape, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>

(* ---- TUI: Space toggleSkillSelection on #ui (internal/tui/model.go:1237-1275) ---- *)

TUIToggleTag(c) ==
    /\ c \in {"codex", "agy"}
    /\ LET st1 == IF c = "codex" THEN CodexStateS1 ELSE AgyStateS1
           st2 == IF c = "codex" THEN CodexStateS2 ELSE AgyStateS2
           \* Faithful to model.go:1251-1255 & 1357-1363: checks StateGlobal || StateDuplicate || m.peerGloballyLocked
           locked1 == (st1 \in {"global", "duplicate"} \/ TUIPeerGloballyLockedS1(c))
           locked2 == (st2 \in {"global", "duplicate"} \/ TUIPeerGloballyLockedS2(c))
           hasProjected == ProjectedInScope(st1) \/ ProjectedInScope(st2)
           hasGlobal == locked1 \/ locked2
           wantEnable == (~locked1 /\ ~ProjectedInScope(st1)) \/ (~locked2 /\ ~ProjectedInScope(st2))
           enableCandidates == (IF locked1 THEN {} ELSE {"s1"}) \cup (IF locked2 THEN {} ELSE {"s2"})
       IN
       IF wantEnable THEN
           IF PlanEnableBlockedByGlobal(c, enableCandidates) THEN
               /\ lastOutcome' = IF c = "agy" THEN "tui_peer_global_mismatch" ELSE "tui_self_global_mismatch"
               /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
           ELSE IF PlanEnableBlockedBySameName(enableCandidates) THEN
               /\ lastOutcome' = "expected_conflict"
               /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
           ELSE
               /\ p1' = NextP1AfterEnable(c, enableCandidates)
               /\ p2' = NextP2AfterEnable(c, enableCandidates)
               /\ copyEnabledWhilePeerGlobal' = (copyEnabledWhilePeerGlobal \/ (c = "agy" /\ g1 = "s1" /\ NextP1AfterEnable(c, enableCandidates) = "s1_copy" /\ p1 # "s1_copy"))
               /\ sameNameDoubleEnabled' = (sameNameDoubleEnabled \/ PlanEnableBlockedBySameName(enableCandidates))
               /\ lastOutcome' = "ok"
               /\ UNCHANGED <<shape, g1, globalTouchedByTag>>
       ELSE IF ~hasProjected /\ hasGlobal THEN
           \* All compatible skills are global -> TUI intentionally delegates to Plan for conflict message.
           /\ lastOutcome' = "expected_conflict"
           /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
       ELSE
           \* Disable branch passes all groupSkills {"s1", "s2"} to SetEnabledAt(..., false).
           IF DisableBlockedBySharedCopy(c, {"s1", "s2"}) THEN
               /\ lastOutcome' = "expected_conflict"
               /\ UNCHANGED <<shape, p1, p2, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>
           ELSE
               /\ p1' = NextP1AfterDisable(c, {"s1", "s2"})
               /\ p2' = NextP2AfterDisable(c, {"s1", "s2"})
               /\ lastOutcome' = "ok"
               /\ UNCHANGED <<shape, g1, globalTouchedByTag, copyEnabledWhilePeerGlobal, sameNameDoubleEnabled>>

Done ==
    /\ UNCHANGED vars

Next ==
    \/ SetupEnableProjectS1Codex
    \/ SetupEnableGlobalS1Codex
    \/ \E c \in {"codex", "agy"} : CLIEnableTag(c)
    \/ \E c \in {"codex", "agy"} : CLIDisableTag(c)
    \/ \E c \in {"codex", "agy"} : TUIToggleTag(c)
    \/ Done

Spec == Init /\ [][Next]_vars

(* ---- Invariants ---- *)

TypeOK ==
    /\ shape \in {"distinct", "same_name"}
    /\ p1 \in {"none", "s1_sym", "s1_copy", "s2_sym", "s2_copy"}
    /\ p2 \in {"none", "s2_sym", "s2_copy"}
    /\ g1 \in {"none", "s1"}
    /\ globalTouchedByTag \in BOOLEAN
    /\ copyEnabledWhilePeerGlobal \in BOOLEAN
    /\ sameNameDoubleEnabled \in BOOLEAN
    /\ lastOutcome \in {"idle", "ok", "cli_global_mismatch", "tui_self_global_mismatch", "tui_peer_global_mismatch", "same_name_disable_conflict", "expected_conflict"}

GlobalProjectionPreserved ==
    ~globalTouchedByTag

NoCopyEnableWhilePeerGlobal ==
    ~copyEnabledWhilePeerGlobal

NoSameNameDoubleEnable ==
    ~sameNameDoubleEnabled

CLITagEnablePreFilterMatchesPlan ==
    lastOutcome # "cli_global_mismatch"

TUISelfLockMatchesPlan ==
    lastOutcome # "tui_self_global_mismatch"

TUIPeerLockMatchesPlan ==
    lastOutcome # "tui_peer_global_mismatch"

EnabledTagCanBeDisabled ==
    lastOutcome # "same_name_disable_conflict"

=============================================================================
