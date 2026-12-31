package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

func TestEveryCommandAndFlagHasContractSpec(t *testing.T) {
	root := NewRootCommand("test")
	seenKeys := map[string]bool{}

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		children := visibleSubcommands(cmd)
		if cmd != root {
			key := commandContractKey(cmd)
			// Every leaf command and every group with its own custom action (such as hooks policy)
			// must declare a CommandContract entry.
			if len(children) == 0 {
				spec, ok := commandSpecs[key]
				if !ok {
					t.Errorf("leaf command %q has no entry in commandSpecs", key)
					return
				}
				seenKeys[key] = true
				verifyCommandFlagsAgainstSpec(t, cmd, key, spec)
			} else if spec, ok := commandSpecs[key]; ok {
				seenKeys[key] = true
				verifyCommandFlagsAgainstSpec(t, cmd, key, spec)
			}
		}
		for _, child := range children {
			walk(child)
		}
	}
	walk(root)

	for key := range commandSpecs {
		if !seenKeys[key] {
			t.Errorf("commandSpecs contains stale entry %q that matches no visible command", key)
		}
	}
}

func verifyCommandFlagsAgainstSpec(t *testing.T, cmd *cobra.Command, key string, spec CommandContract) {
	t.Helper()
	hasDryRun := false
	hasLimit := false
	cmd.Flags().VisitAll(func(f *pflag.Flag) {
		if f.Hidden || f.Name == "help" {
			return
		}
		// Skip inherited persistent flags from root.
		if cmd.Root().PersistentFlags().Lookup(f.Name) != nil {
			return
		}
		switch f.Name {
		case "dry-run":
			hasDryRun = true
			return
		case "limit", "offset":
			hasLimit = true
			return
		}
		switch f.Value.Type() {
		case "string", "stringSlice", "stringArray":
			if _, ok := spec.FlagKinds[f.Name]; !ok {
				t.Errorf("command %q flag --%s (%s) has no declared InputKind in commandSpecs", key, f.Name, f.Value.Type())
			}
		}
	})
	if hasDryRun != spec.SupportsDryRun {
		t.Errorf("command %q has --dry-run=%t but SupportsDryRun=%t", key, hasDryRun, spec.SupportsDryRun)
	}
	if hasLimit != spec.List {
		t.Errorf("command %q has --limit/--offset=%t but List=%t", key, hasLimit, spec.List)
	}
	for flagName := range spec.FlagKinds {
		if cmd.Flags().Lookup(flagName) == nil {
			t.Errorf("command %q declares FlagKinds[%q] for non-existent flag", key, flagName)
		}
	}
}

func TestBareBinaryGroupsAndTUINeverBlockOffTTY(t *testing.T) {
	home := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HOME", home)
	t.Setenv("RIG_STATE_DIR", stateDir)
	t.Setenv("RIG_RESOURCES", "")
	t.Setenv("PATH", "")

	// Bare `rig` off TTY -> JSON schema exit 0, empty stderr.
	stdout, stderr, err := runSplit(t)
	if err != nil || stderr != "" {
		t.Fatalf("bare rig off TTY: err=%v stderr=%q", err, stderr)
	}
	doc := decodeJSON[schemaRootOutput](t, []byte(stdout))
	if doc.Binary != "rig" || doc.Product != "AgentRig" || doc.Envelope.ErrorPlacement != "stdout_envelope" {
		t.Fatalf("bare rig schema = %+v", doc)
	}

	// Bare `rig --pretty` off TTY -> root help exit 0, empty stderr.
	stdout, stderr, err = runSplit(t, "--pretty")
	if err != nil || stderr != "" {
		t.Fatalf("bare rig --pretty: err=%v stderr=%q", err, stderr)
	}
	for _, want := range []string{"skills", "sources", "schema", "version", "--pretty"} {
		if !strings.Contains(stdout, want) {
			t.Fatalf("bare rig --pretty missing %q:\n%s", want, stdout)
		}
	}

	// Group with no default verb (`rig skills`) -> JSON schema off TTY, help with --pretty, exit 0.
	stdout, stderr, err = runSplit(t, "skills")
	if err != nil || stderr != "" {
		t.Fatalf("rig skills off TTY: err=%v stderr=%q", err, stderr)
	}
	groupDoc := decodeJSON[schemaCommandSpec](t, []byte(stdout))
	if !groupDoc.Group || groupDoc.Path != "rig skills" || len(groupDoc.Subcommands) == 0 {
		t.Fatalf("rig skills schema = %+v", groupDoc)
	}
	stdout, stderr, err = runSplit(t, "skills", "--pretty")
	if err != nil || stderr != "" || !strings.Contains(stdout, "Available Commands:") {
		t.Fatalf("rig skills --pretty: err=%v stderr=%q stdout=%q", err, stderr, stdout)
	}

	// Unknown subcommand fails with exit 2.
	stdout, stderr, err = runSplit(t, "skills", "nonexistent-sub")
	if ExitCode(err) != ExitUsage || stderr != "" {
		t.Fatalf("rig skills nonexistent-sub: code=%d stderr=%q stdout=%q", ExitCode(err), stderr, stdout)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeUsage {
		t.Fatalf("error code = %q, want usage", cliErr.Code)
	}

	// `rig tui` off TTY fails immediately with exit 2.
	stdout, stderr, err = runSplit(t, "tui")
	if ExitCode(err) != ExitUsage || stderr != "" {
		t.Fatalf("rig tui off TTY: code=%d stderr=%q stdout=%q", ExitCode(err), stderr, stdout)
	}
	cliErr, _ = decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeUsage {
		t.Fatalf("tui error code = %q, want usage", cliErr.Code)
	}

	// State directory was never created during read-only/pre-flight runs.
	if _, statErr := os.Stat(stateDir); !os.IsNotExist(statErr) {
		t.Fatalf("state dir %s unexpectedly created: %v", stateDir, statErr)
	}
}

func TestOfflineSchemaAndVersionWithEmptyHome(t *testing.T) {
	home := t.TempDir()
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("HOME", home)
	t.Setenv("RIG_STATE_DIR", stateDir)
	t.Setenv("RIG_RESOURCES", "")
	t.Setenv("PATH", "")

	// schema errors
	stdout, stderr, err := runSplit(t, "schema", "errors")
	if err != nil || stderr != "" {
		t.Fatalf("schema errors: err=%v stderr=%q", err, stderr)
	}
	errDoc := decodeJSON[schemaErrorsOutput](t, []byte(stdout))
	if errDoc.ErrorPlacement != "stdout_envelope" || len(errDoc.ExitCodes) < 7 || len(errDoc.Codes) < 8 {
		t.Fatalf("schema errors = %+v", errDoc)
	}

	// schema skills.list
	stdout, stderr, err = runSplit(t, "schema", "skills.list")
	if err != nil || stderr != "" {
		t.Fatalf("schema skills.list: err=%v stderr=%q", err, stderr)
	}
	cmdDoc := decodeJSON[schemaCommandSpec](t, []byte(stdout))
	if cmdDoc.Path != "rig skills list" || cmdDoc.Mutating || !cmdDoc.Idempotent || !cmdDoc.List {
		t.Fatalf("schema skills.list = %+v", cmdDoc)
	}

	// schema unknown command -> exit 4 not_found
	stdout, stderr, err = runSplit(t, "schema", "no.such.command")
	if ExitCode(err) != ExitNotFound || stderr != "" {
		t.Fatalf("schema unknown: code=%d stderr=%q", ExitCode(err), stderr)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeNotFound || cliErr.NextAction != "rig schema" {
		t.Fatalf("schema unknown error = %+v", cliErr)
	}

	// version and --version (JSON & pretty)
	for _, args := range [][]string{{"version"}, {"version", "--json"}, {"--version"}} {
		stdout, stderr, err = runSplit(t, args...)
		if err != nil || stderr != "" {
			t.Fatalf("%v: err=%v stderr=%q", args, err, stderr)
		}
		ver := decodeJSON[versionOutput](t, []byte(stdout))
		if ver.Version != "test" {
			t.Fatalf("%v version = %+v", args, ver)
		}
	}
	stdout, stderr, err = runSplit(t, "version", "--pretty")
	if err != nil || stderr != "" || !strings.HasPrefix(stdout, "rig test") {
		t.Fatalf("version --pretty = (%q, %q, %v)", stdout, stderr, err)
	}
	if _, statErr := os.Stat(stateDir); !os.IsNotExist(statErr) {
		t.Fatalf("offline schema/version created state dir %s: %v", stateDir, statErr)
	}
}

func TestZeroTrustInputValidationRejectsHostilePayloadsBeforeIO(t *testing.T) {
	// Point --resources at an unreadable/non-existent path to prove validation
	// fires before any filesystem or catalog I/O.
	missingRes := filepath.Join(t.TempDir(), "does-not-exist")
	payloads := []string{
		"../../etc/passwd",
		"res_123?fields=secret",
		"res_123#frag",
		"res_123%2f..",
		"res_123\x07",
		"\x1b[31mred",
		"\u202eevil",
		"zero\u200bwidth",
		"two words",
		"line1\nline2",
	}
	commands := [][]string{
		{"--resources", missingRes, "skills", "show", "{ID}"},
		{"--resources", missingRes, "skills", "delete", "{ID}", "--confirm", "{ID}"},
		{"--resources", missingRes, "plugins", "show", "{ID}"},
		{"--resources", missingRes, "hooks", "bundle", "enable", "{ID}"},
		{"--resources", missingRes, "skills", "tag", "show", "{ID}"},
	}
	for _, tmpl := range commands {
		for _, p := range payloads {
			args := make([]string, len(tmpl))
			for i, w := range tmpl {
				if w == "{ID}" {
					args[i] = p
				} else {
					args[i] = w
				}
			}
			stdout, stderr, err := runSplit(t, args...)
			if ExitCode(err) != ExitUsage {
				t.Fatalf("%v exited %d (err=%v), want %d", args, ExitCode(err), err, ExitUsage)
			}
			if stderr != "" {
				t.Fatalf("%v wrote stderr in JSON mode: %q", args, stderr)
			}
			cliErr, _ := decodeFailureData[any](t, []byte(stdout))
			if cliErr.Code != ErrCodeInvalidInput {
				t.Fatalf("%v error code = %q, want %q", args, cliErr.Code, ErrCodeInvalidInput)
			}
		}
	}

	// Path flags also reject ANSI, bidi, zero-width, and newlines before I/O.
	for _, badPath := range []string{"/tmp/\x1b[31mbad", "/tmp/\u202ebad", "/tmp/zero\u200bwidth", "/tmp/line\nbreak"} {
		_, _, err := runSplit(t, "--resources", badPath, "skills", "list", "--scope", "global")
		if ExitCode(err) != ExitUsage {
			t.Fatalf("--resources %q exited %d, want %d", badPath, ExitCode(err), ExitUsage)
		}
	}
	// Mutually exclusive output flags and bad --fields exit 2.
	for _, bad := range [][]string{
		{"--json", "--pretty", "version"},
		{"--fields", "version", "--pretty", "version"},
		{"--fields", "../bad", "version"},
		{"skills", "list", "--limit", "-1"},
		{"skills", "list", "--offset", "-1"},
	} {
		if _, _, err := runSplit(t, bad...); ExitCode(err) != ExitUsage {
			t.Fatalf("%v exited %d, want %d", bad, ExitCode(err), ExitUsage)
		}
	}
}

func TestListPaginationAndFieldsProjection(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"s1", "s2", "s3", "s4", "s5"} {
		writeCLISkill(t, filepath.Join(resourceRoot, "skills", "local", "shared", "grp", name), name)
	}
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	// Paginated slice (limit=2) sets truncated=true and meta.complete=false.
	stdout, stderr, err := runSplit(t, append(base, "skills", "list", "--limit", "2")...)
	if err != nil || stderr != "" {
		t.Fatalf("skills list --limit 2: err=%v stderr=%q", err, stderr)
	}
	var env struct {
		OK   bool       `json:"ok"`
		Data listOutput `json:"data"`
		Meta Meta       `json:"meta"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatal(err)
	}
	if !env.OK || len(env.Data.Items) != 2 || env.Data.Total != 5 || !env.Data.Truncated || env.Meta.Complete {
		t.Fatalf("paginated envelope = %+v", env)
	}

	// Last page via --offset 4 sets truncated=false and meta.complete=true.
	stdout, _, err = runSplit(t, append(base, "skills", "list", "--limit", "2", "--offset", "4")...)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatal(err)
	}
	if len(env.Data.Items) != 1 || env.Data.Total != 5 || env.Data.Truncated || !env.Meta.Complete {
		t.Fatalf("last page envelope = %+v", env)
	}

	// --limit 0 returns all items without truncation.
	stdout, _, err = runSplit(t, append(base, "skills", "list", "--limit", "0")...)
	if err != nil {
		t.Fatal(err)
	}
	listed := decodeJSON[listOutput](t, []byte(stdout))
	if len(listed.Items) != 5 || listed.Total != 5 || listed.Truncated {
		t.Fatalf("unlimited list = %+v", listed)
	}

	// --fields projects list items.
	stdout, _, err = runSplit(t, append(base, "skills", "list", "--fields", "id,name", "--limit", "2")...)
	if err != nil {
		t.Fatal(err)
	}
	projList := decodeJSON[struct {
		Items []map[string]any `json:"items"`
		Total int              `json:"total"`
	}](t, []byte(stdout))
	if len(projList.Items) != 2 || projList.Total != 5 {
		t.Fatalf("projected list = %+v", projList)
	}
	for _, item := range projList.Items {
		if len(item) != 2 || item["id"] == nil || item["name"] == nil {
			t.Fatalf("projected list item has unexpected keys: %+v", item)
		}
	}

	// --fields projects single object output.
	stdout, _, err = runSplit(t, append(base, "skills", "show", "local-shared/grp/s1", "--fields", "id,name")...)
	if err != nil {
		t.Fatal(err)
	}
	obj := decodeJSON[map[string]any](t, []byte(stdout))
	if len(obj) != 2 || obj["id"] != "local-shared/grp/s1" || obj["name"] != "s1" {
		t.Fatalf("projected object = %+v", obj)
	}
}

func TestSkillsDeleteConfirmationDryRunAndYesRefusal(t *testing.T) {
	resourceRoot, _, base := mutationFixture(t)
	skillPath := filepath.Join(resourceRoot, "skills", "local", "shared", "core", "alpha")
	id := "local-shared/core/alpha"

	// Missing --confirm -> exit 2 confirmation_required.
	stdout, stderr, err := runSplit(t, append(base, "skills", "delete", id)...)
	if ExitCode(err) != ExitUsage || stderr != "" {
		t.Fatalf("delete without --confirm: code=%d stderr=%q", ExitCode(err), stderr)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeConfirmationRequired || !strings.Contains(cliErr.NextAction, "--confirm") {
		t.Fatalf("confirmation error = %+v", cliErr)
	}

	// -y and --yes are BOTH refused with exit 2 confirmation_required.
	for _, flag := range []string{"-y", "--yes"} {
		stdout, stderr, err = runSplit(t, append(base, "skills", "delete", id, flag)...)
		if ExitCode(err) != ExitUsage || stderr != "" {
			t.Fatalf("delete %s: code=%d stderr=%q", flag, ExitCode(err), stderr)
		}
		cliErr, _ = decodeFailureData[any](t, []byte(stdout))
		if cliErr.Code != ErrCodeConfirmationRequired {
			t.Fatalf("delete %s error code = %q, want %q", flag, cliErr.Code, ErrCodeConfirmationRequired)
		}
	}

	// Mismatched --confirm is refused.
	if _, _, err := runSplit(t, append(base, "skills", "delete", id, "--confirm", "local-shared/core/wrong")...); ExitCode(err) != ExitUsage {
		t.Fatalf("mismatched --confirm exited %d, want %d", ExitCode(err), ExitUsage)
	}

	// --dry-run previews without modifying disk and exits 0.
	stdout, stderr, err = runSplit(t, append(base, "skills", "delete", id, "--dry-run")...)
	if err != nil || stderr != "" {
		t.Fatalf("delete --dry-run: err=%v stderr=%q", err, stderr)
	}
	dry := decodeJSON[skillDeleteOutput](t, []byte(stdout))
	if !dry.DryRun || dry.Changed || dry.Path != skillPath {
		t.Fatalf("dry-run output = %+v", dry)
	}
	if _, statErr := os.Stat(skillPath); statErr != nil {
		t.Fatalf("skill disappeared after refused/dry-run delete: %v", statErr)
	}

	// Exact --confirm deletes the target.
	stdout, stderr, err = runSplit(t, append(base, "skills", "delete", id, "--confirm", id)...)
	if err != nil || stderr != "" {
		t.Fatalf("delete --confirm: err=%v stderr=%q", err, stderr)
	}
	deleted := decodeJSON[skillDeleteOutput](t, []byte(stdout))
	if deleted.DryRun || !deleted.Changed || deleted.ID != id {
		t.Fatalf("delete output = %+v", deleted)
	}
	if _, statErr := os.Stat(skillPath); !os.IsNotExist(statErr) {
		t.Fatalf("skill still exists after confirmed delete: %v", statErr)
	}
}

func TestPanicRecoveryWritesRedactedCrashDumpAndExitsOne(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	t.Setenv("RIG_STATE_DIR", stateDir)
	t.Setenv("RIG_TRACE_ID", "trace-panic-42")

	root, opts := newRootCommandWithOptions("test")
	root.AddCommand(&cobra.Command{
		Use: "boom",
		RunE: func(*cobra.Command, []string) error {
			panic(`{"credential":"panic-secret-marker-999","token":"eyJhbGciOi123456"}`)
		},
	})

	var stdout, stderr bytes.Buffer
	code, _ := executeWithCommand(
		context.Background(),
		root,
		opts,
		[]string{"boom", `{"mcpServers":{"x":{"env":{"API_KEY":"argv-secret-marker-888"}}}}`, "--resources", "PASSWORD=my-db-pass"},
		strings.NewReader(""),
		&stdout,
		&stderr,
	)
	if code != ExitRuntime {
		t.Fatalf("panic exit code = %d, want %d (must not collide with usage exit 2)", code, ExitRuntime)
	}
	if stderr.Len() != 0 {
		t.Fatalf("panic in JSON mode wrote stderr: %q", stderr.String())
	}
	var env struct {
		OK    bool      `json:"ok"`
		Error *CLIError `json:"error"`
		Meta  Meta      `json:"meta"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("panic stdout is not JSON: %v\n%s", err, stdout.String())
	}
	if env.OK || env.Error == nil || env.Error.Code != ErrCodeInternal || env.Error.Message != "rig panicked unexpectedly" || env.Meta.TraceID != "trace-panic-42" {
		t.Fatalf("panic envelope = %+v", env)
	}
	for _, secret := range []string{"panic-secret-marker-999", "argv-secret-marker-888", "eyJhbGciOi123456", "my-db-pass"} {
		if strings.Contains(stdout.String(), secret) {
			t.Fatalf("panic stdout leaked secret %q:\n%s", secret, stdout.String())
		}
	}

	entries, err := os.ReadDir(filepath.Join(stateDir, "crashes"))
	if err != nil || len(entries) != 1 {
		t.Fatalf("crash dumps = (%v, %v), want 1 dump under %s/crashes", entries, err, stateDir)
	}
	dumpPath := filepath.Join(stateDir, "crashes", entries[0].Name())
	info, err := os.Stat(dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("crash dump permissions = %o, want 0600", perm)
	}
	rawDump, err := os.ReadFile(dumpPath)
	if err != nil {
		t.Fatal(err)
	}
	dumpStr := string(rawDump)
	if !strings.Contains(dumpStr, `"trace_id": "trace-panic-42"`) || !strings.Contains(dumpStr, "<redacted>") || !strings.Contains(dumpStr, `"panic_type": "string"`) {
		t.Fatalf("crash dump missing trace_id, panic_type, or redaction marker:\n%s", dumpStr)
	}
	for _, secret := range []string{"panic-secret-marker-999", "argv-secret-marker-888", "eyJhbGciOi123456", "my-db-pass"} {
		if strings.Contains(dumpStr, secret) {
			t.Fatalf("crash dump leaked secret %q:\n%s", secret, dumpStr)
		}
	}
}

func TestMCPImportAndUnicodeWhitespaceZeroTrustValidation(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	// JSON-escaped U+202E inside mcp import (inline, --file, and stdin) must be rejected exit 2 before catalog mutation.
	escapedPayload := `{"mcpServers":{"bad":{"command":"npx","args":["hello\u202eworld"]}}}`
	stdout, stderr, err := runSplit(t, append(base, "mcp", "import", escapedPayload)...)
	if ExitCode(err) != ExitUsage || stderr != "" {
		t.Fatalf("mcp import escaped bidi inline: code=%d err=%v stderr=%q stdout=%q", ExitCode(err), err, stderr, stdout)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeInvalidInput {
		t.Fatalf("escaped bidi error code = %q, want %q", cliErr.Code, ErrCodeInvalidInput)
	}

	defFile := filepath.Join(t.TempDir(), "escaped.json")
	if err := os.WriteFile(defFile, []byte(escapedPayload), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, _, err := runSplit(t, append(base, "mcp", "import", "--file", defFile)...); ExitCode(err) != ExitUsage {
		t.Fatalf("mcp import --file escaped bidi exited %d, want %d", ExitCode(err), ExitUsage)
	}

	var stdinOut, stdinErr bytes.Buffer
	code, _ := executeInternal(context.Background(), "test", append(base, "mcp", "import"), strings.NewReader(escapedPayload), &stdinOut, &stdinErr)
	if code != ExitUsage || stdinErr.Len() != 0 {
		t.Fatalf("mcp import stdin escaped bidi: code=%d stderr=%q stdout=%q", code, stdinErr.String(), stdinOut.String())
	}
	if _, statErr := os.Stat(filepath.Join(resourceRoot, "mcp", "mcp.json")); !os.IsNotExist(statErr) {
		t.Fatalf("rejected mcp import created mcp.json: %v", statErr)
	}

	// Empty stdin mcp import against an absent catalog must still fail with usage exit 2 (not exit 1).
	absentRes := filepath.Join(t.TempDir(), "no-resources")
	if _, _, err := runSplit(t, "--resources", absentRes, "mcp", "import"); ExitCode(err) != ExitUsage {
		t.Fatalf("mcp import empty stdin on absent catalog exited %d (err=%v), want %d", ExitCode(err), err, ExitUsage)
	}

	// Interior Unicode whitespace (U+2003 EM SPACE) in ID must fail with exit 2 invalid_input.
	stdout, _, err = runSplit(t, append(base, "skills", "show", "local-shared/grp/a\u2003b")...)
	if ExitCode(err) != ExitUsage {
		t.Fatalf("skills show Unicode whitespace exited %d (err=%v), want %d", ExitCode(err), err, ExitUsage)
	}
	cliErr, _ = decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeInvalidInput {
		t.Fatalf("Unicode whitespace error code = %q, want %q", cliErr.Code, ErrCodeInvalidInput)
	}

	// Unsupported MCP transport fails with exit 2 usage before catalog I/O.
	if _, _, err := runSplit(t, "--resources", absentRes, "mcp", "add", "sample", "--transport", "nonsense", "--command", "npx"); ExitCode(err) != ExitUsage {
		t.Fatalf("mcp add --transport nonsense exited %d (err=%v), want %d", ExitCode(err), err, ExitUsage)
	}

	// Missing explicit --project exits 4 not_found (not exit 1).
	if err := os.MkdirAll(filepath.Join(resourceRoot, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	missingProj := filepath.Join(t.TempDir(), "absent-project")
	stdout, _, err = runSplit(t, "--resources", resourceRoot, "--project", missingProj, "skills", "show", "local-shared/core/alpha")
	if ExitCode(err) != ExitNotFound {
		t.Fatalf("skills show --project <absent> exited %d (err=%v), want %d", ExitCode(err), err, ExitNotFound)
	}
	cliErr, _ = decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeNotFound {
		t.Fatalf("missing project error code = %q, want %q", cliErr.Code, ErrCodeNotFound)
	}
}

func TestHelpAndEarlyErrorFormatSelectionParity(t *testing.T) {
	// Piped --bad --pretty=true outputs plain error on stderr and empty stdout.
	stdout, stderr, err := runSplit(t, "version", "--bad", "--pretty=true")
	if ExitCode(err) != ExitUsage || stdout != "" || !strings.Contains(stderr, "unknown flag") {
		t.Fatalf("piped --bad --pretty=true: code=%d stdout=%q stderr=%q", ExitCode(err), stdout, stderr)
	}

	// --bad --json=true outputs JSON error on stdout and empty stderr.
	stdout, stderr, err = runSplit(t, "version", "--bad", "--json=true")
	if ExitCode(err) != ExitUsage || stderr != "" {
		t.Fatalf("--bad --json=true: code=%d stdout=%q stderr=%q", ExitCode(err), stdout, stderr)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeUsage {
		t.Fatalf("--bad --json=true code = %q, want usage", cliErr.Code)
	}

	// Piped `rig skills list --help` emits JSON schema (matching normal piped output).
	stdout, stderr, err = runSplit(t, "skills", "list", "--help")
	if err != nil || stderr != "" {
		t.Fatalf("piped skills list --help: err=%v stderr=%q", err, stderr)
	}
	cmdDoc := decodeJSON[schemaCommandSpec](t, []byte(stdout))
	if cmdDoc.Path != "rig skills list" || !cmdDoc.List {
		t.Fatalf("piped skills list --help schema = %+v", cmdDoc)
	}

	// Mutually exclusive --json --pretty with --help fails with exit 2.
	for _, bad := range [][]string{
		{"--json", "--pretty", "--help"},
		{"--json=true", "--pretty=true", "--help"},
		{"--fields", "path", "--pretty", "--help"},
		{"--fields", "../bad", "--help"},
	} {
		if _, _, err := runSplit(t, bad...); ExitCode(err) != ExitUsage {
			t.Fatalf("%v exited %d (err=%v), want %d", bad, ExitCode(err), err, ExitUsage)
		}
	}
}

func TestSkillsDeleteDryRunRunsRealRetirementPreflight(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	resourceRoot, projectRoot, base := mutationFixture(t)
	id := "local-shared/core/alpha"

	// Enable as Agy managed copy under .agents/skills/alpha.
	if _, _, err := runSplit(t, append(base, "skills", "enable", id, "--client", "agy")...); err != nil {
		t.Fatalf("enable agy: %v", err)
	}
	copyPath := filepath.Join(projectRoot, ".agents", "skills", "alpha")

	// Clean copy: --dry-run succeeds and reports planned retirement.
	stdout, stderr, err := runSplit(t, append(base, "skills", "delete", id, "--dry-run")...)
	if err != nil || stderr != "" {
		t.Fatalf("clean dry-run failed: err=%v stderr=%q", err, stderr)
	}
	dry := decodeJSON[skillDeleteOutput](t, []byte(stdout))
	if !dry.DryRun || dry.Changed || len(dry.Retirements) != 1 {
		t.Fatalf("clean dry-run output = %+v, want 1 planned retirement", dry)
	}

	// Modify the managed copy locally: --dry-run MUST reject with exit 5 conflict, matching confirmed delete.
	if err := os.WriteFile(filepath.Join(copyPath, "local-edit.txt"), []byte("user edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err = runSplit(t, append(base, "skills", "delete", id, "--dry-run")...)
	if ExitCode(err) != ExitConflict || stderr != "" {
		t.Fatalf("modified-copy dry-run: code=%d err=%v stderr=%q stdout=%q", ExitCode(err), err, stderr, stdout)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodeConflict {
		t.Fatalf("modified-copy dry-run error code = %q, want %q", cliErr.Code, ErrCodeConflict)
	}
	if _, statErr := os.Stat(filepath.Join(resourceRoot, "skills", "local", "shared", "core", "alpha")); statErr != nil {
		t.Fatalf("dry-run mutated SSOT: %v", statErr)
	}
}

func TestFieldsProjectsIncompletePartialData(t *testing.T) {
	f, base := auditFixture(t, true)
	// Point Claude settings at invalid JSON so hooks audit --client claude exits 6 incomplete.
	if err := os.WriteFile(filepath.Join(f.Home, ".claude", "settings.json"), []byte("{not-json"), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout, stderr, err := runSplit(t, append(base, "hooks", "audit", "--client", "claude", "--fields", "complete")...)
	if ExitCode(err) != ExitIncomplete || stderr != "" {
		t.Fatalf("incomplete audit --fields complete: code=%d err=%v stderr=%q stdout=%q", ExitCode(err), err, stderr, stdout)
	}
	cliErr, data := decodeFailureData[map[string]any](t, []byte(stdout))
	if cliErr.Code != ErrCodeIncomplete {
		t.Fatalf("error code = %q, want %q", cliErr.Code, ErrCodeIncomplete)
	}
	if len(data) != 1 || data["complete"] != false {
		t.Fatalf("projected partial data = %+v, want only {complete: false}", data)
	}
}

func TestSkillsListBoundsAndSanitizesUntrustedDescription(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	t.Setenv("HOME", t.TempDir())
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	longDesc := strings.Repeat("a", 22000) + "\x1b[31m\u202e"
	skillDir := filepath.Join(resourceRoot, "skills", "local", "shared", "grp", "noisy")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: noisy\ndescription: \"" + strings.Repeat("a", 22000) + "\\u001b[31m\\u202e\"\n---\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = longDesc

	stdout, stderr, err := runSplit(t, "--resources", resourceRoot, "--project", projectRoot, "skills", "list", "--scope", "global", "--limit", "1")
	if err != nil || stderr != "" {
		t.Fatalf("skills list: err=%v stderr=%q", err, stderr)
	}
	listed := decodeJSON[listOutput](t, []byte(stdout))
	if len(listed.Items) != 1 {
		t.Fatalf("items = %+v", listed.Items)
	}
	desc := listed.Items[0].Description
	if got := len([]rune(desc)); got > MaxListSnippetRunes {
		t.Fatalf("list description length = %d runes, want <= %d", got, MaxListSnippetRunes)
	}
	if !strings.HasSuffix(desc, "...") {
		t.Fatalf("truncated description missing ellipsis: %q", desc)
	}
	if strings.ContainsRune(desc, '\u202e') || strings.ContainsRune(desc, 0x1b) {
		t.Fatalf("list description retained bidi or ANSI escape: %q", desc)
	}
}

func TestIdempotentTogglesReportAuthoritativeChanged(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	resourceRoot, _, base := mutationFixture(t)
	writePluginTestFile(t, filepath.Join(resourceRoot, "commands", "shared", "build.md"), "# build\n")
	writePluginTestFile(t, filepath.Join(resourceRoot, "system-prompts", "claude-prompt", "CLAUDE.md"), "# prompt\n")

	// Skills enable: first changed=true, repeat changed=false.
	out1, _, err := runSplit(t, append(base, "skills", "enable", "local-shared/core/alpha", "--client", "claude")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[skillToggleOutput](t, []byte(out1)); !got.Changed {
		t.Fatalf("first skills enable changed=false: %+v", got)
	}
	out2, _, err := runSplit(t, append(base, "skills", "enable", "local-shared/core/alpha", "--client", "claude")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[skillToggleOutput](t, []byte(out2)); got.Changed {
		t.Fatalf("repeat skills enable changed=true: %+v", got)
	}

	// MCP enable: first changed=true, repeat changed=false.
	if _, _, err := runSplit(t, append(base, "mcp", "add", "docs", "--url", "https://mcp.example.com/mcp")...); err != nil {
		t.Fatal(err)
	}
	out1, _, err = runSplit(t, append(base, "mcp", "enable", "docs", "--client", "claude")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[resourceToggleOutput](t, []byte(out1)); !got.Changed {
		t.Fatalf("first mcp enable changed=false: %+v", got)
	}
	out2, _, err = runSplit(t, append(base, "mcp", "enable", "docs", "--client", "claude")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[resourceToggleOutput](t, []byte(out2)); got.Changed {
		t.Fatalf("repeat mcp enable changed=true: %+v", got)
	}

	// Commands enable: first changed=true, repeat changed=false.
	out1, _, err = runSplit(t, append(base, "commands", "enable", "shared/build.md", "--client", "claude")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[userResourceToggleOutput](t, []byte(out1)); !got.Changed {
		t.Fatalf("first commands enable changed=false: %+v", got)
	}
	out2, _, err = runSplit(t, append(base, "commands", "enable", "shared/build.md", "--client", "claude")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[userResourceToggleOutput](t, []byte(out2)); got.Changed {
		t.Fatalf("repeat commands enable changed=true: %+v", got)
	}

	// Prompts enable: first changed=true, repeat changed=false.
	out1, _, err = runSplit(t, append(base, "prompts", "enable", "claude-prompt")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[resourceToggleOutput](t, []byte(out1)); !got.Changed {
		t.Fatalf("first prompts enable changed=false: %+v", got)
	}
	out2, _, err = runSplit(t, append(base, "prompts", "enable", "claude-prompt")...)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeJSON[resourceToggleOutput](t, []byte(out2)); got.Changed {
		t.Fatalf("repeat prompts enable changed=true: %+v", got)
	}
}

func TestSchemaHooksRunAdvertisesMutating(t *testing.T) {
	stdout, stderr, err := runSplit(t, "schema", "hooks.run")
	if err != nil || stderr != "" {
		t.Fatalf("schema hooks.run: err=%v stderr=%q", err, stderr)
	}
	doc := decodeJSON[schemaCommandSpec](t, []byte(stdout))
	if !doc.Mutating || doc.Idempotent || !doc.RawPassthrough {
		t.Fatalf("schema hooks.run = %+v, want mutating=true idempotent=false raw_passthrough=true", doc)
	}
}

func TestFormatPreScanRespectsSeparateFlagValues(t *testing.T) {
	resourceRoot, _, base := mutationFixture(t)
	// `--arg --json` supplies "--json" as the value of --arg, not as a format flag.
	stdout, stderr, err := runSplit(t, append(base, "mcp", "add", "compat", "--command", "echo", "--arg", "--json", "--pretty")...)
	if err != nil || stderr != "" || !strings.Contains(stdout, "compat") {
		t.Fatalf("mcp add --arg --json --pretty: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	raw, err := os.ReadFile(filepath.Join(resourceRoot, "mcp", "mcp.json"))
	if err != nil || !strings.Contains(string(raw), `"--json"`) {
		t.Fatalf("mcp.json missing literal --json arg: err=%v\n%s", err, raw)
	}

	// Pre-leaf separate option values (`rig mcp --arg --json add ... --pretty` and mirrored `--arg --pretty ... --json`)
	// must resolve the leaf's flags rather than misclassifying the value as a format flag.
	stdout, stderr, err = runSplit(t, append(base, "mcp", "--arg", "--json", "add", "preleaf-json", "--command", "echo", "--pretty")...)
	if err != nil || stderr != "" || !strings.Contains(stdout, "preleaf-json") {
		t.Fatalf("pre-leaf --arg --json --pretty: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	stdout, stderr, err = runSplit(t, append(base, "mcp", "--arg", "--pretty", "add", "preleaf-pretty", "--command", "echo", "--json")...)
	if err != nil || stderr != "" {
		t.Fatalf("pre-leaf --arg --pretty --json: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
	added := decodeJSON[mcpAddOutput](t, []byte(stdout))
	if len(added.Added) != 1 || added.Added[0] != "preleaf-pretty" {
		t.Fatalf("pre-leaf added = %+v", added)
	}

	// `--project --json` supplies "--json" as the value of persistent flag --project.
	stdout, stderr, err = runSplit(t, "version", "--project", "--json", "--pretty")
	if err != nil || stderr != "" || !strings.HasPrefix(stdout, "rig test") {
		t.Fatalf("version --project --json --pretty: err=%v stdout=%q stderr=%q", err, stdout, stderr)
	}
}

func TestMalformedCredentialedURLNeverLeaksPasswordInValidationError(t *testing.T) {
	cases := []struct {
		name   string
		badURL string
		secret string
	}{
		{
			name:   "plain userinfo with traversal",
			badURL: "https://ci:synth-pw-777@example.invalid/owner/../repo.git",
			secret: "synth-pw-777",
		},
		{
			name:   "unescaped at-sign and space in password",
			badURL: "https://ci:synth-pw-111@suffix-leak-222 part@example.invalid/owner/../repo.git",
			secret: "suffix-leak-222",
		},
		{
			name:   "malformed percent escape with multiple at-signs",
			badURL: "https://ci:bad%ZZpw-333@second-secret-444@example.invalid/owner/../repo.git",
			secret: "second-secret-444",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, err := runSplit(t, "sources", "add", tc.badURL)
			if ExitCode(err) != ExitUsage || stderr != "" {
				t.Fatalf("malformed URL json: code=%d err=%v stderr=%q stdout=%q", ExitCode(err), err, stderr, stdout)
			}
			if strings.Contains(stdout, tc.secret) {
				t.Fatalf("malformed URL json leaked %q:\n%s", tc.secret, stdout)
			}
			cliErr, _ := decodeFailureData[any](t, []byte(stdout))
			if cliErr.Code != ErrCodeInvalidInput {
				t.Fatalf("error code = %q, want %q", cliErr.Code, ErrCodeInvalidInput)
			}

			stdout, stderr, err = runSplit(t, "sources", "add", tc.badURL, "--pretty")
			if ExitCode(err) != ExitUsage || stdout != "" || stderr == "" {
				t.Fatalf("malformed URL pretty: code=%d stdout=%q stderr=%q", ExitCode(err), stdout, stderr)
			}
			if strings.Contains(stderr, tc.secret) {
				t.Fatalf("malformed URL pretty stderr leaked %q:\n%s", tc.secret, stderr)
			}
		})
	}
}

type signalOnWriteWriter struct {
	buf      bytes.Buffer
	onWrite  func()
	signaled bool
}

func (w *signalOnWriteWriter) Write(p []byte) (int, error) {
	if !w.signaled && w.onWrite != nil {
		w.signaled = true
		w.onWrite()
	}
	return w.buf.Write(p)
}

func TestLateSignalAfterStdoutBeginsNeverAppendsSecondEnvelope(t *testing.T) {
	// 1. Signal arriving mid-write after stdout started emitting must NOT append a second JSON envelope.
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)

	sw := &signalOnWriteWriter{
		onWrite: func() {
			cancel(&signalError{sig: syscall.SIGINT})
		},
	}
	var stderr bytes.Buffer
	root, opts := newRootCommandWithOptions("test")
	code, _ := executeWithCommand(ctx, root, opts, []string{"schema"}, strings.NewReader(""), sw, &stderr)
	if code != ExitOK || stderr.Len() != 0 {
		t.Fatalf("late signal during stdout write: code=%d stderr=%q", code, stderr.String())
	}
	dec := json.NewDecoder(bytes.NewReader(sw.buf.Bytes()))
	var first map[string]any
	if err := dec.Decode(&first); err != nil {
		t.Fatalf("first JSON value invalid: %v", err)
	}
	if first["ok"] != true {
		t.Fatalf("first envelope ok = %v, want true", first["ok"])
	}
	var second any
	if err := dec.Decode(&second); err != io.EOF {
		t.Fatalf("unexpected trailing JSON value after late signal: err=%v val=%v", err, second)
	}

	// 2. Signal arriving BEFORE stdout starts emitting writes exactly one failure envelope and exits 130.
	ctx2, cancel2 := context.WithCancelCause(context.Background())
	cancel2(&signalError{sig: syscall.SIGINT})
	var out2, err2 bytes.Buffer
	root2, opts2 := newRootCommandWithOptions("test")
	code2, _ := executeWithCommand(ctx2, root2, opts2, []string{"schema"}, strings.NewReader(""), &out2, &err2)
	if code2 != ExitInterrupt || err2.Len() != 0 {
		t.Fatalf("pre-emit signal: code=%d stderr=%q stdout=%q", code2, err2.String(), out2.String())
	}
	dec2 := json.NewDecoder(bytes.NewReader(out2.Bytes()))
	var failEnv map[string]any
	if err := dec2.Decode(&failEnv); err != nil || failEnv["ok"] != false {
		t.Fatalf("pre-emit signal envelope = (%v, %v), want single ok=false envelope", failEnv, err)
	}
	var extra any
	if err := dec2.Decode(&extra); err != io.EOF {
		t.Fatalf("unexpected second JSON value on pre-emit signal: err=%v val=%v", err, extra)
	}
}

func TestSkillsDeleteDryRunChecksReadOnlyStagingParentPermission(t *testing.T) {
	if goruntime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("chmod 0555 permission enforcement requires non-root POSIX")
	}
	resourceRoot, _, base := mutationFixture(t)
	parentDir := filepath.Join(resourceRoot, "skills", "local", "shared", "core")
	if err := os.Chmod(parentDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parentDir, 0o755) })

	stdout, stderr, err := runSplit(t, append(base, "skills", "delete", "local-shared/core/alpha", "--dry-run")...)
	if ExitCode(err) != ExitAuth || stderr != "" {
		t.Fatalf("dry-run with 0555 staging parent: code=%d err=%v stderr=%q stdout=%q", ExitCode(err), err, stderr, stdout)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodePermissionDenied {
		t.Fatalf("error code = %q, want %q", cliErr.Code, ErrCodePermissionDenied)
	}

	// Restore staging parent and make the target skill directory itself 0555:
	// cross-parent staging rename updates target/.. and fails EACCES on POSIX,
	// so --dry-run must reject with exit 3 permission_denied too.
	if err := os.Chmod(parentDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetDir := filepath.Join(parentDir, "alpha")
	if err := os.Chmod(targetDir, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(targetDir, 0o755) })

	stdout, stderr, err = runSplit(t, append(base, "skills", "delete", "local-shared/core/alpha", "--dry-run")...)
	if ExitCode(err) != ExitAuth || stderr != "" {
		t.Fatalf("dry-run with 0555 target dir: code=%d err=%v stderr=%q stdout=%q", ExitCode(err), err, stderr, stdout)
	}
	cliErr, _ = decodeFailureData[any](t, []byte(stdout))
	if cliErr.Code != ErrCodePermissionDenied {
		t.Fatalf("0555 target dir error code = %q, want %q", cliErr.Code, ErrCodePermissionDenied)
	}
}
