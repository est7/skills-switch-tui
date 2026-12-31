package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/resolve"
)

func TestResolveCLIPathIDNameAmbiguousAndNotFoundExitFour(t *testing.T) {
	home := t.TempDir()
	res := filepath.Join(t.TempDir(), "res")
	proj := filepath.Join(t.TempDir(), "proj") // non-Git directory, matching DONE WHEN #5
	t.Setenv("HOME", home)
	t.Setenv("RIG_RESOURCES", "")

	skillDir := filepath.Join(res, "skills", "local", "shared", "demo")
	writeCLISkill(t, skillDir, "demo")
	if err := os.MkdirAll(filepath.Join(proj, ".agents", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	projLink := filepath.Join(proj, ".agents", "skills", "demo")
	if err := os.Symlink(skillDir, projLink); err != nil {
		t.Fatal(err)
	}

	base := []string{"--resources", res, "--project", proj}

	// 1. Resolve file inside symlinked projection in non-Git project (JSON + pretty).
	stdout, stderr, err := runSplit(t, append(base, "resolve", filepath.Join(projLink, "SKILL.md"))...)
	if err != nil || stderr != "" {
		t.Fatalf("resolve SKILL.md: err=%v stderr=%q", err, stderr)
	}
	got := decodeJSON[resolve.Result](t, []byte(stdout))
	if got.QueryKind != resolve.QueryKindPath || got.Status != resolve.StatusResolved || len(got.Matches) != 1 {
		t.Fatalf("resolve result = %+v", got)
	}
	m := got.Matches[0]
	if !m.Managed || m.Ownership != resolve.OwnershipLocal || !m.Editable || m.ID != "local-shared/demo/demo" {
		t.Fatalf("resolve match = %+v", m)
	}

	prettyOut, stderr, err := runSplit(t, append(base, "--pretty", "resolve", "demo")...)
	if err != nil || stderr != "" {
		t.Fatalf("resolve --pretty: err=%v stderr=%q", err, stderr)
	}
	for _, want := range []string{"Ownership:  local", "editable=true", "local-shared/demo/demo", "NextAction:"} {
		if !strings.Contains(prettyOut, want) {
			t.Fatalf("resolve --pretty missing %q:\n%s", want, prettyOut)
		}
	}

	// 2. --fields projection on resolve output.
	fieldsOut, stderr, err := runSplit(t, append(base, "--fields", "status,queryKind", "resolve", "demo")...)
	if err != nil || stderr != "" {
		t.Fatalf("resolve --fields: err=%v stderr=%q", err, stderr)
	}
	projMap := decodeJSON[map[string]any](t, []byte(fieldsOut))
	if len(projMap) != 2 || projMap["status"] != "resolved" || projMap["queryKind"] != "name" {
		t.Fatalf("resolve --fields = %+v", projMap)
	}

	// 3. Unknown target exits 4 not_found with structured error and next_action.
	stdout, stderr, err = runSplit(t, append(base, "resolve", "nonexistent-skill-xyz")...)
	if ExitCode(err) != ExitNotFound || stderr != "" {
		t.Fatalf("resolve unknown: code=%d err=%v stderr=%q", ExitCode(err), err, stderr)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeNotFound || cliErr.NextAction == "" {
		t.Fatalf("resolve unknown error = %+v", cliErr)
	}

	// 4. Hostile input with control/ANSI/bidi characters rejected exit 2 before I/O.
	for _, bad := range []string{"\x1b[31mdemo", "demo\u202e", "demo\x07", "demo\nfoo"} {
		if _, _, err := runSplit(t, append(base, "resolve", bad)...); ExitCode(err) != ExitUsage {
			t.Fatalf("resolve hostile %q exited %d, want %d", bad, ExitCode(err), ExitUsage)
		}
	}

	// 5. Missing explicit --project exits 4 not_found.
	missingProj := filepath.Join(t.TempDir(), "absent")
	if _, _, err := runSplit(t, "--resources", res, "--project", missingProj, "resolve", "demo"); ExitCode(err) != ExitNotFound {
		t.Fatalf("resolve --project <absent> exited %d, want %d", ExitCode(err), ExitNotFound)
	}

	// 6. Localized zh help mentions resolve.
	zhHelp, err := execute(t, "--lang", "zh", "--pretty", "resolve", "--help")
	if err != nil || !strings.Contains(string(zhHelp), "权威源路径") {
		t.Fatalf("zh resolve --help = (%s, %v)", zhHelp, err)
	}

	// 7. Malformed optional mcp/mcp.json surfaces runtime exit 1 (never unmanaged exit 0).
	badMCP := filepath.Join(res, "mcp", "mcp.json")
	if err := os.MkdirAll(filepath.Dir(badMCP), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(badMCP, []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err = runSplit(t, append(base, "resolve", badMCP)...)
	if ExitCode(err) != ExitRuntime || stderr != "" {
		t.Fatalf("resolve malformed mcp.json: code=%d err=%v stderr=%q stdout=%s", ExitCode(err), err, stderr, stdout)
	}
}
