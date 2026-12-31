package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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
			panic("fatal leak API_TOKEN=super-secret-value Bearer eyJhbGciOi123456")
		},
	})

	var stdout, stderr bytes.Buffer
	code, _ := executeWithCommand(
		context.Background(),
		root,
		opts,
		[]string{"boom", "--resources", "PASSWORD=my-db-pass"},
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
	if env.OK || env.Error == nil || env.Error.Code != ErrCodeInternal || env.Meta.TraceID != "trace-panic-42" {
		t.Fatalf("panic envelope = %+v", env)
	}
	for _, secret := range []string{"super-secret-value", "eyJhbGciOi123456", "my-db-pass"} {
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
	if !strings.Contains(dumpStr, `"trace_id": "trace-panic-42"`) || !strings.Contains(dumpStr, "<redacted>") {
		t.Fatalf("crash dump missing trace_id or redaction marker:\n%s", dumpStr)
	}
	for _, secret := range []string{"super-secret-value", "eyJhbGciOi123456", "my-db-pass"} {
		if strings.Contains(dumpStr, secret) {
			t.Fatalf("crash dump leaked secret %q:\n%s", secret, dumpStr)
		}
	}
}
