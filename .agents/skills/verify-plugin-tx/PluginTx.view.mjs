export const title = "Composite Plugin Transaction (internal/plugin/tx.go)";

export const colors = {
  locking: "yellow",
  preflight: "blue",
  applying: "teal",
  rollback: "orange",
  cleanup: "purple",
  terminal: "tan",
};

export const group = (v) => {
  if (v.tx1Phase === "idle" || v.tx1Phase === "acquiring" || v.tx1Phase === "releasing") {
    return "locking";
  }
  if (v.tx1Phase === "prepare" || v.tx1Phase === "pre_verify") {
    return "preflight";
  }
  if (v.tx1Phase === "s1_mcp" || v.tx1Phase === "s2_hooks" || v.tx1Phase === "s3_skills") {
    return "applying";
  }
  if (v.tx1Phase === "rb") {
    return "rollback";
  }
  if (v.tx1Phase === "finalize") {
    return "cleanup";
  }
  return "terminal";
};

export const state = (v) => {
  if ((v.tx1Phase === "idle" || v.tx1Phase === "acquiring") && v.tx2Phase === "in_cs") {
    return "Peer holds overlapping locks";
  }
  switch (v.tx1Phase) {
    case "idle":
    case "acquiring":
      return "Waiting for locks";
    case "prepare":
      return "Preparing and verifying plan";
    case "pre_verify":
      return "Re-verifying before first write";
    case "s1_mcp":
      return "Applying MCP config";
    case "s2_hooks":
      return "Applying hook bundles";
    case "s3_skills":
      return "Applying skill projections";
    case "rb":
      return "Rolling back applied steps";
    case "finalize":
      return "Finalizing stashes and handles";
    case "releasing":
      return "Releasing locks";
    case "done":
      if (v.tx1Outcome === "committed") return "Committed cleanly";
      if (v.tx1Outcome === "rolled_back") return "Rolled back cleanly";
      return "Aborted before first write";
    default:
      return v.tx1Phase;
  }
};

export const step = (action, from, to) => {
  switch (action) {
    case "Tx2AcquireSecondEnterCS":
      return "peer transaction acquires locks";
    case "Tx2ExitCSReleaseSecond":
      return "peer transaction releases locks";
    case "Tx1AcquireNextLock":
      return to.tx1Phase === "prepare" ? "all locks acquired" : "acquiring sorted locks";
    case "Tx1PrepareOk":
      return "plan and preflight succeed";
    case "Tx1PrepareOrBeforeCommitAbort":
      return "preflight conflict or before-commit abort";
    case "Tx1PreApplyVerifyOk":
      return "pre-apply verify passes";
    case "Tx1PreApplyVerifyFail":
      return "pre-apply verify catches external edit";
    case "Tx1Step1ApplyOk":
      return "MCP step verified and written";
    case "Tx1Step1Fail":
      return "MCP verify or write fails";
    case "Tx1Step2ApplyOk":
      return "hook bundles verified and written";
    case "Tx1Step2Fail":
      return "hook verify or write fails";
    case "Tx1Step3ApplyOk":
      return "skills verified and written";
    case "Tx1Step3Fail":
      return "skill verify or write fails";
    case "Tx1RollbackStep":
      return "reverse rollback completes (preserving external edits)";
    case "Tx1Finalize":
      return "cleanup stashes and backups";
    case "Tx1ReleaseNextLock":
      if (to.tx1Phase !== "done") return "releasing locks";
      if (to.tx1Outcome === "committed") return "locks released (committed)";
      if (to.tx1Outcome === "rolled_back") return "locks released (rolled back)";
      return "locks released (aborted)";
    case "ExternalWrite":
      return "external writer modifies target";
    default:
      return action;
  }
};
