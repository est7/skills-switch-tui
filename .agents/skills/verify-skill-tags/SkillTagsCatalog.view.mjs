export const title = "Skill Tags Catalog and Lifecycle (tags.go / catalog.go / lifecycle.go)";

export const colors = {
  clean: "teal",
  migrated: "blue",
  orphan: "orange",
  dangling: "pink",
  empty: "tan",
};

const liveSkills = (v) => {
  const s = new Set();
  if (v.locAlive) s.add("loc_s1");
  if (v.venState === "at_old") s.add("ven_s1");
  if (v.venState === "at_new") s.add("ven2_s1");
  return s;
};

const sourceOf = (k) => {
  if (k === "loc_s1" || k === "loc_missing") return "loc";
  if (k === "ven_s1") return "ven";
  return "ven2";
};

const brokenFlags = (v) => {
  const dLoc = v.tagSources.includes("loc") && !v.locAlive;
  const dVen =
    (v.tagSources.includes("ven") && v.venState !== "at_old") ||
    (v.tagSources.includes("ven2") && v.venState !== "at_new");
  const live = liveSkills(v);
  const dSk =
    v.tagSkills.some((k) => !live.has(k)) || v.tagExclude.some((k) => !live.has(k));
  const srcs = new Set(v.tagSources);
  const orph = v.tagExclude.some((e) => !srcs.has(sourceOf(e)));
  return { dLoc, dVen, dSk, orph };
};

export const group = (v) => {
  const { dLoc, dVen, dSk, orph } = brokenFlags(v);
  if (dLoc || dVen || dSk) return "dangling";
  if (orph) return "orphan";
  if (!v.tagExists) return "empty";
  if (v.venState === "at_new") return "migrated";
  return "clean";
};

export const state = (v) => {
  const { dLoc, dVen, dSk, orph } = brokenFlags(v);
  const parts = [];
  if (dLoc) parts.push("dangling local source");
  if (dVen) parts.push("dangling vendor source");
  if (dSk) parts.push("dangling skill/exclude");
  if (orph) parts.push("orphan exclude");
  if (parts.length > 0) {
    return "Broken: " + parts.join(" + ");
  }
  if (!v.tagExists) return "No tag configured";
  if (v.venState === "at_new") return "Tag valid (vendor migrated)";
  return "Tag valid";
};

export const step = (action, from, to) => {
  if (action === "Done") return null;
  switch (action) {
    case "AddTagSource":
    case "SetSourceTagsAttach":
      return "attach source to tag";
    case "AddTagSkill":
    case "SetSkillTagsAttach":
      return "attach skill to tag";
    case "AddTagExclude":
      return "add exclude to tag";
    case "RemoveTagSource":
    case "SetSourceTagsDetach":
      return "detach source from tag";
    case "RemoveTagSkill":
    case "SetSkillTagsDetach":
      return "remove skill from tag";
    case "RemoveTagExclude":
      return "remove exclude from tag";
    case "RemoveTagAll":
      return "remove entire tag";
    case "MigrateVendorForward":
      return "migrate vendor source";
    case "MigrateVendorRollback":
      return "roll back vendor migration";
    case "RemoveVendor":
      return "remove vendor source and prune tags";
    case "DeleteLocalLastSkill":
      return "delete last local skill and prune source";
    default:
      return action;
  }
};
