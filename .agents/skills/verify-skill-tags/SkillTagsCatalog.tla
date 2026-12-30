-------------------------- MODULE SkillTagsCatalog --------------------------
EXTENDS FiniteSets

(*
 * Formal model of Skill Tags configuration mutations and catalog/source
 * lifecycle hooks:
 *   - internal/catalog/tags.go       (resolveTags, AddTag, RemoveTag,
 *                                     SetSourceTags, SetSkillTags,
 *                                     pruneTagsInConfig, CleanupTagReferences,
 *                                     renameSourceTags, TagIssues)
 *   - internal/catalog/catalog.go    (Load, discoverLocalSources,
 *                                     RenameSource, unregisterSourceLocked)
 *   - internal/source/lifecycle.go   (Lifecycle.Remove, Lifecycle.Migrate)
 *   - internal/source/manager.go     (Manager.Remove, Manager.MigrateSource)
 *   - internal/cli/skills.go         (resolveLocalDeletion, newSkillDeleteCommand)
 *   - internal/tui/model.go          (executeDelete tag cleanup)
 *)

Sources == {"loc", "ven", "ven2"}
RealSkills == {"loc_s1", "ven_s1", "ven2_s1"}
AllSkillRefs == {"loc_s1", "loc_missing", "ven_s1", "ven2_s1"}

SourceOf(k) ==
    IF k \in {"loc_s1", "loc_missing"} THEN "loc"
    ELSE IF k = "ven_s1" THEN "ven"
    ELSE "ven2"

SkillsOf(s) ==
    IF s = "loc" THEN {"loc_s1"}
    ELSE IF s = "ven" THEN {"ven_s1"}
    ELSE {"ven2_s1"}

VARIABLES
    locAlive,    \* TRUE while local-shared/design has its sole skill loc_s1 on disk
    venState,    \* "at_old" (vendor-shared/ui-repo) | "at_new" (vendor-shared/acme/ui-repo) | "removed"
    tagExists,   \* TRUE iff tag "ui" exists in catalog.yaml (description omitted)
    tagSources,  \* subset of Sources
    tagSkills,   \* subset of RealSkills
    tagExclude   \* subset of AllSkillRefs

vars == <<locAlive, venState, tagExists, tagSources, tagSkills, tagExclude>>

(* ---- Derived catalog discovery: catalog.Load & discoverLocalSources (catalog.go:580-690) ---- *)

LiveSources ==
    (IF locAlive THEN {"loc"} ELSE {})
    \cup (IF venState = "at_old" THEN {"ven"}
          ELSE IF venState = "at_new" THEN {"ven2"}
          ELSE {})

LiveSkills ==
    (IF locAlive THEN {"loc_s1"} ELSE {})
    \cup (IF venState = "at_old" THEN {"ven_s1"}
          ELSE IF venState = "at_new" THEN {"ven2_s1"}
          ELSE {})

(* ---- Derived tag resolution: resolveTags (tags.go:129-226) ---- *)

ResolvedMembers ==
    IF ~tagExists THEN {}
    ELSE
        LET inherited == UNION {SkillsOf(s) \cap LiveSkills : s \in (tagSources \cap LiveSources)}
            direct    == tagSkills \cap LiveSkills
        IN (inherited \cup direct) \ tagExclude

SkillHasTag(k) == k \in ResolvedMembers
SourceHasTag(s) == tagExists /\ s \in (tagSources \cap LiveSources)

(* ---- Helper: isEmptyTagConfig (tags.go:678-683) ---- *)

IsEmpty(srcs, sks, excs) == (srcs = {} /\ sks = {} /\ excs = {})

Init ==
    /\ locAlive = TRUE
    /\ venState = "at_old"
    /\ tagExists = FALSE
    /\ tagSources = {}
    /\ tagSkills = {}
    /\ tagExclude = {}

(* ---- AddTag (internal/catalog/tags.go:229-332) ---- *)

AddTagSource(s) ==
    /\ s \in LiveSources
    /\ LET nextSources == tagSources \cup {s}
           nextSkills  == {k \in tagSkills : SourceOf(k) \notin nextSources}
       IN
       /\ tagExists' = TRUE
       /\ tagSources' = nextSources
       /\ tagSkills' = nextSkills
       /\ UNCHANGED <<locAlive, venState, tagExclude>>

AddTagSkill(k) ==
    /\ k \in LiveSkills
    /\ LET nextExclude == tagExclude \ {k}
           nextSkills  == IF SourceOf(k) \in tagSources THEN tagSkills ELSE tagSkills \cup {k}
       IN
       /\ tagExists' = TRUE
       /\ tagSkills' = nextSkills
       /\ tagExclude' = nextExclude
       /\ UNCHANGED <<locAlive, venState, tagSources>>

(* Faithful to tags.go:267-299: validates k \in LiveSkills AND SourceOf(k) \in tagSources *)
AddTagExclude(k) ==
    /\ k \in LiveSkills
    /\ SourceOf(k) \in tagSources
    /\ tagExists' = TRUE
    /\ tagExclude' = tagExclude \cup {k}
    /\ tagSkills' = tagSkills \ {k}
    /\ UNCHANGED <<locAlive, venState, tagSources>>

(* ---- RemoveTag (internal/catalog/tags.go:337-426) ---- *)

RemoveTagSource(s) ==
    /\ tagExists
    /\ s \in tagSources
    /\ LET nextSources == tagSources \ {s}
           nextExclude == {e \in tagExclude : SourceOf(e) # s}
       IN
       /\ tagSources' = nextSources
       /\ tagExclude' = nextExclude
       /\ tagExists' = ~IsEmpty(nextSources, tagSkills, nextExclude)
       /\ UNCHANGED <<locAlive, venState, tagSkills>>

(* Faithful to tags.go:378-391: removes direct skill first, else loads catalog and requires live inherited non-excluded skill *)
RemoveTagSkill(k) ==
    /\ tagExists
    /\ IF k \in tagSkills THEN
          LET nextSkills == tagSkills \ {k}
          IN /\ tagSkills' = nextSkills
             /\ tagExists' = ~IsEmpty(tagSources, nextSkills, tagExclude)
             /\ UNCHANGED tagExclude
       ELSE
          /\ k \in LiveSkills
          /\ SourceOf(k) \in tagSources
          /\ k \notin tagExclude
          /\ tagExclude' = tagExclude \cup {k}
          /\ tagExists' = TRUE
          /\ UNCHANGED tagSkills
    /\ UNCHANGED <<locAlive, venState, tagSources>>

RemoveTagExclude(k) ==
    /\ tagExists
    /\ k \in tagExclude
    /\ LET nextExclude == tagExclude \ {k}
       IN
       /\ tagExclude' = nextExclude
       /\ tagExists' = ~IsEmpty(tagSources, tagSkills, nextExclude)
       /\ UNCHANGED <<locAlive, venState, tagSources, tagSkills>>

RemoveTagAll ==
    /\ tagExists
    /\ tagExists' = FALSE
    /\ tagSources' = {}
    /\ tagSkills' = {}
    /\ tagExclude' = {}
    /\ UNCHANGED <<locAlive, venState>>

(* ---- SetSourceTags (internal/catalog/tags.go:429-489) ---- *)

SetSourceTagsAttach(s) ==
    /\ s \in LiveSources
    /\ LET nextSources == tagSources \cup {s}
           nextSkills  == {k \in tagSkills : SourceOf(k) # s}
       IN
       /\ tagExists' = TRUE
       /\ tagSources' = nextSources
       /\ tagSkills' = nextSkills
       /\ UNCHANGED <<locAlive, venState, tagExclude>>

SetSourceTagsDetach(s) ==
    /\ s \in LiveSources
    /\ tagExists
    /\ s \in tagSources
    /\ LET nextSources == tagSources \ {s}
           nextExclude == {e \in tagExclude : SourceOf(e) # s}
       IN
       /\ tagSources' = nextSources
       /\ tagExclude' = nextExclude
       /\ tagExists' = ~IsEmpty(nextSources, tagSkills, nextExclude)
       /\ UNCHANGED <<locAlive, venState, tagSkills>>

(* ---- SetSkillTags (internal/catalog/tags.go:494-550) ---- *)

SetSkillTagsAttach(k) ==
    /\ k \in LiveSkills
    /\ LET nextExclude == tagExclude \ {k}
           nextSkills  == IF SourceOf(k) \in tagSources THEN tagSkills ELSE tagSkills \cup {k}
       IN
       /\ tagExists' = TRUE
       /\ tagSkills' = nextSkills
       /\ tagExclude' = nextExclude
       /\ UNCHANGED <<locAlive, venState, tagSources>>

SetSkillTagsDetach(k) ==
    /\ k \in LiveSkills
    /\ tagExists
    /\ LET nextSkills  == tagSkills \ {k}
           nextExclude == IF SourceOf(k) \in tagSources THEN tagExclude \cup {k} ELSE tagExclude
       IN
       /\ tagSkills' = nextSkills
       /\ tagExclude' = nextExclude
       /\ tagExists' = ~IsEmpty(tagSources, nextSkills, nextExclude)
       /\ UNCHANGED <<locAlive, venState, tagSources>>

(* ---- Lifecycle.Migrate -> RenameSource -> renameSourceTags (lifecycle.go:113-179, catalog.go:395, tags.go:640-667) ---- *)

RenameSrc(set, oldS, newS) ==
    IF oldS \in set THEN (set \ {oldS}) \cup {newS} ELSE set

RenameSk(set, oldK, newK) ==
    IF oldK \in set THEN (set \ {oldK}) \cup {newK} ELSE set

MigrateVendorForward ==
    /\ venState = "at_old"
    /\ venState' = "at_new"
    /\ tagSources' = RenameSrc(tagSources, "ven", "ven2")
    /\ tagSkills'  = RenameSk(tagSkills, "ven_s1", "ven2_s1")
    /\ tagExclude' = RenameSk(tagExclude, "ven_s1", "ven2_s1")
    /\ UNCHANGED <<locAlive, tagExists>>

MigrateVendorRollback ==
    /\ venState = "at_new"
    /\ venState' = "at_old"
    /\ tagSources' = RenameSrc(tagSources, "ven2", "ven")
    /\ tagSkills'  = RenameSk(tagSkills, "ven2_s1", "ven_s1")
    /\ tagExclude' = RenameSk(tagExclude, "ven2_s1", "ven_s1")
    /\ UNCHANGED <<locAlive, tagExists>>

(*
 * Lifecycle.Remove & unregisterSourceLocked (lifecycle.go:182-211, manager.go:948-996, catalog.go:310-322):
 * unregisterSourceLocked atomically prunes source ID and its prefixed skill/exclude
 * references inside mutateConfigLocked, so even a subsequent removeSubmoduleGitdir
 * error leaves no dangling tag references.
 *)
RemoveVendor ==
    /\ venState \in {"at_old", "at_new"}
    /\ LET curS == IF venState = "at_old" THEN "ven" ELSE "ven2"
           nextSources == tagSources \ {curS}
           nextSkills  == {k \in tagSkills : SourceOf(k) # curS}
           nextExclude == {e \in tagExclude : SourceOf(e) # curS}
       IN
       /\ venState' = "removed"
       /\ tagSources' = nextSources
       /\ tagSkills' = nextSkills
       /\ tagExclude' = nextExclude
       /\ tagExists' = IF tagExists THEN ~IsEmpty(nextSources, nextSkills, nextExclude) ELSE FALSE
       /\ UNCHANGED locAlive

(*
 * Local last-skill deletion (cli/skills.go:305-309,360-367 & tui/model.go:859-869):
 * When len(source.Skills) <= 1 or skill.Path == source.Path, CleanupTagReferences
 * receives both prunedSources = [source.ID] and prunedSkills = [skill.ID], matching
 * discoverLocalSources dropping the now-empty local group (catalog.go:676).
 *)
DeleteLocalLastSkill ==
    /\ locAlive = TRUE
    /\ LET nextSources == tagSources \ {"loc"}
           nextSkills  == tagSkills \ {"loc_s1"}
           nextExclude == tagExclude \ {"loc_s1"}
       IN
       /\ locAlive' = FALSE
       /\ tagSources' = nextSources
       /\ tagSkills' = nextSkills
       /\ tagExclude' = nextExclude
       /\ tagExists' = IF tagExists THEN ~IsEmpty(nextSources, nextSkills, nextExclude) ELSE FALSE
       /\ UNCHANGED venState

Done ==
    /\ ~locAlive
    /\ venState = "removed"
    /\ ~tagExists
    /\ UNCHANGED vars

Next ==
    \/ \E s \in Sources : AddTagSource(s)
    \/ \E k \in RealSkills : AddTagSkill(k)
    \/ \E k \in RealSkills : AddTagExclude(k)
    \/ \E s \in Sources : RemoveTagSource(s)
    \/ \E k \in AllSkillRefs : RemoveTagSkill(k)
    \/ \E k \in AllSkillRefs : RemoveTagExclude(k)
    \/ RemoveTagAll
    \/ \E s \in Sources : SetSourceTagsAttach(s)
    \/ \E s \in Sources : SetSourceTagsDetach(s)
    \/ \E k \in RealSkills : SetSkillTagsAttach(k)
    \/ \E k \in RealSkills : SetSkillTagsDetach(k)
    \/ MigrateVendorForward
    \/ MigrateVendorRollback
    \/ RemoveVendor
    \/ DeleteLocalLastSkill
    \/ Done

Spec == Init /\ [][Next]_vars

(* ---- Invariants ---- *)

TypeOK ==
    /\ locAlive \in BOOLEAN
    /\ venState \in {"at_old", "at_new", "removed"}
    /\ tagExists \in BOOLEAN
    /\ tagSources \subseteq Sources
    /\ tagSkills \subseteq RealSkills
    /\ tagExclude \subseteq AllSkillRefs

DisjointSkillsAndExclude ==
    (tagSkills \cap tagExclude) = {}

NoRedundantDirectSkill ==
    \A k \in tagSkills : SourceOf(k) \notin tagSources

NoEmptyGhostTag ==
    tagExists => ~IsEmpty(tagSources, tagSkills, tagExclude)

BidirectionalResolution ==
    /\ \A k \in LiveSkills :
          SkillHasTag(k) <=> (tagExists /\ (k \in tagSkills \/ SourceOf(k) \in tagSources) /\ k \notin tagExclude)
    /\ \A s \in LiveSources :
          SourceHasTag(s) <=> (tagExists /\ s \in tagSources)

NoOrphanExclude ==
    \A e \in tagExclude : SourceOf(e) \in tagSources

NoDanglingLocalSourceRef ==
    ("loc" \in tagSources) => locAlive

NoDanglingVendorSourceRef ==
    /\ ("ven" \in tagSources) => (venState = "at_old")
    /\ ("ven2" \in tagSources) => (venState = "at_new")

NoDanglingSkillOrExcludeRef ==
    (tagSkills \cup tagExclude) \subseteq LiveSkills

=============================================================================
