export const title = "Skill Tags Batch Toggle and Peer Global Lock (projection.go / root.go / model.go)";

export const colors = {
  clean: "teal",
  global: "blue",
  conflict: "yellow",
  bug: "pink",
};

const isBug = (v) =>
  v.lastOutcome === "cli_global_mismatch" ||
  v.lastOutcome === "tui_self_global_mismatch" ||
  v.lastOutcome === "tui_peer_global_mismatch" ||
  v.lastOutcome === "same_name_disable_conflict";

export const group = (v) => {
  if (isBug(v)) return "bug";
  if (v.lastOutcome === "expected_conflict") return "conflict";
  if (v.g1 === "s1") return "global";
  return "clean";
};

export const state = (v) => {
  if (v.lastOutcome === "cli_global_mismatch") {
    return "CLI enable fails on duplicate global lock";
  }
  if (v.lastOutcome === "tui_self_global_mismatch") {
    return "TUI codex toggle fails on duplicate global lock";
  }
  if (v.lastOutcome === "tui_peer_global_mismatch") {
    return "TUI agy toggle misses codex duplicate peer lock";
  }
  if (v.lastOutcome === "same_name_disable_conflict") {
    return "Disable tag fails with same-name conflict";
  }
  if (v.lastOutcome === "expected_conflict") {
    return "Blocked by expected conflict";
  }
  if (v.shape === "same_name") {
    if (v.g1 === "s1" && (v.p1 === "s2_sym" || v.p1 === "s2_copy")) {
      return "Same-name tag: s1 global, s2 project";
    }
    if (v.g1 === "s1") return "Same-name tag: s1 global";
    if (v.p1 === "none") return "Same-name tag: idle";
    return "Same-name tag: s1 project";
  }
  if (v.g1 === "s1" && (v.p1 === "s1_sym" || v.p1 === "s1_copy")) {
    return "Distinct tag: s1 duplicate (global + project)";
  }
  if (v.g1 === "s1") {
    return v.p2 === "none" ? "Distinct tag: s1 global" : "Distinct tag: s1 global, s2 project";
  }
  if (v.p1 === "none" && v.p2 === "none") return "Distinct tag: idle";
  return "Distinct tag: project enabled";
};

export const step = (action, from, to) => {
  if (action === "Done") return null;
  switch (action) {
    case "SetupEnableProjectS1Codex":
      return "enable s1 in project for codex";
    case "SetupEnableGlobalS1Codex":
      return "enable s1 globally for codex";
    case "CLIEnableTag":
      return "CLI enable --tag";
    case "CLIDisableTag":
      return "CLI disable --tag";
    case "TUIToggleTag":
      return "TUI Space toggle tag";
    default:
      return action;
  }
};
