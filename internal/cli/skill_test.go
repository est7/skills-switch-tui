package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/loaful/agentrig/internal/guide"
)

func TestSkillOutputFitsSizeBounds(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RIG_RESOURCES", "")
	t.Setenv("RIG_STATE_DIR", filepath.Join(t.TempDir(), "state"))

	for _, tp := range guide.Topics() {
		out, stderr, err := runSplit(t, "skill", "show", tp.Name, "--text")
		if err != nil || stderr != "" || out != tp.Markdown || len(out) > guide.MaxTopic {
			t.Errorf("skill show %s --text: err=%v stderr=%q len=%d", tp.Name, err, stderr, len(out))
		}
		out, stderr, err = runSplit(t, "skill", "show", tp.Name, "--json")
		if err != nil || stderr != "" {
			t.Fatalf("skill show %s --json: err=%v stderr=%q", tp.Name, err, stderr)
		}
		got := decodeJSON[skillShowOutput](t, []byte(out))
		if got.Topic != tp.Name || got.Markdown != tp.Markdown {
			t.Errorf("skill show %s --json mismatch: %+v", tp.Name, got)
		}
		if len(out) > guide.MaxTopic {
			t.Errorf("skill show %s --json envelope is %d bytes, exceeds MaxTopic (%d)", tp.Name, len(out), guide.MaxTopic)
		}
	}

	for _, args := range [][]string{{"skill", "list"}, {"skill", "show"}} {
		out, stderr, err := runSplit(t, append(args, "--text")...)
		if err != nil || stderr != "" || out != guide.Index("rig") || len(out) > guide.MaxIndex || !strings.Contains(out, "rig skill show") {
			t.Errorf("%v --text: err=%v stderr=%q len=%d out=%q", args, err, stderr, len(out), out)
		}
		out, stderr, err = runSplit(t, append(args, "--json")...)
		if err != nil || stderr != "" || !json.Valid([]byte(out)) || len(out) > guide.MaxIndex {
			t.Errorf("%v --json: err=%v stderr=%q len=%d (max %d)", args, err, stderr, len(out), guide.MaxIndex)
		}
	}
}

func TestSkillListShowAndFlagValidation(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RIG_RESOURCES", "")

	// List JSON + pagination + fields projection.
	out, stderr, err := runSplit(t, "skill", "list", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("skill list --json: err=%v stderr=%q", err, stderr)
	}
	list := decodeJSON[skillListOutput](t, []byte(out))
	topics := guide.Topics()
	if list.Total != len(topics) || len(list.Items) != len(topics) || list.Truncated {
		t.Fatalf("skill list = %+v, want %d topics", list, len(topics))
	}

	limitedOut, stderr, err := runSplit(t, "skill", "list", "--limit", "2", "--fields", "topic")
	if err != nil || stderr != "" {
		t.Fatalf("skill list --limit 2 --fields topic: err=%v stderr=%q", err, stderr)
	}
	limited := decodeJSON[map[string]any](t, []byte(limitedOut))
	if limited["truncated"] != true {
		t.Fatalf("expected truncated=true, got %+v", limited)
	}

	// Pretty mode prints markdown index cleanly.
	prettyOut, stderr, err := runSplit(t, "--pretty", "skill", "list")
	if err != nil || stderr != "" || prettyOut != guide.Index("rig") {
		t.Fatalf("skill list --pretty: err=%v stderr=%q out=%q", err, stderr, prettyOut)
	}

	// Show without args prints topic index in JSON and --pretty.
	idxOut, stderr, err := runSplit(t, "skill", "show", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("skill show --json: err=%v stderr=%q", err, stderr)
	}
	idx := decodeJSON[skillShowOutput](t, []byte(idxOut))
	if idx.Topic != "" || strings.Join(idx.Topics, ",") != strings.Join(guide.Names(), ",") || idx.Markdown != guide.Index("rig") {
		t.Fatalf("skill show --json = %+v", idx)
	}

	// Unknown topic exits 4 not_found with every available topic named.
	errOut, stderr, err := runSplit(t, "skill", "show", "nonexistent")
	if ExitCode(err) != ExitNotFound || stderr != "" {
		t.Fatalf("skill show nonexistent: code=%d err=%v stderr=%q", ExitCode(err), err, stderr)
	}
	cliErr, _ := decodeFailureData[any](t, []byte(errOut))
	if cliErr.Code != ErrCodeNotFound || cliErr.NextAction != "rig skill list" {
		t.Fatalf("skill show nonexistent error = %+v", cliErr)
	}
	for _, name := range guide.Names() {
		if !strings.Contains(cliErr.Message, name) {
			t.Errorf("not_found message %q missing topic %q", cliErr.Message, name)
		}
	}

	// Extra arg, hostile ID, and conflicting --text flag combinations exit 2.
	for _, badArgs := range [][]string{
		{"skill", "show", "resolve", "ops"},
		{"skill", "show", "../etc/passwd"},
		{"skill", "list", "--text", "--json"},
		{"skill", "list", "--text", "--fields", "topic"},
		{"skill", "list", "--text", "--limit", "1"},
		{"skill", "show", "resolve", "--text", "--json"},
		{"skill", "show", "resolve", "--text", "--fields", "topic"},
	} {
		if _, _, err := runSplit(t, badArgs...); ExitCode(err) != ExitUsage {
			t.Errorf("args %v exited %d, want %d", badArgs, ExitCode(err), ExitUsage)
		}
	}

	// Localized zh help covers skill subcommand.
	zhHelp, err := execute(t, "--lang", "zh", "--pretty", "skill", "--help")
	if err != nil || !strings.Contains(string(zhHelp), "内嵌") {
		t.Fatalf("zh skill --help = (%s, %v)", zhHelp, err)
	}
}

// teaches reports whether text shows `rig <name>` as a whole command: a longer
// command sharing the prefix does not count.
func teaches(text, name string) bool {
	return regexp.MustCompile(`rig ` + regexp.QuoteMeta(name) + `(?:[^a-z0-9-]|$)`).MatchString(text)
}

func TestTeachesMatchesWholeCommandsOnly(t *testing.T) {
	for _, tc := range []struct {
		text, name string
		want       bool
	}{
		{"run `rig skills tag list`", "skills tag list", true},
		{"rig resolve demo", "resolve", true},
		{"rig skill list", "skills list", false},
		{"rig hooks policy show", "hooks policy", true},
		{"rig hooks policy-extra", "hooks policy", false},
	} {
		if got := teaches(tc.text, tc.name); got != tc.want {
			t.Errorf("teaches(%q, %q) = %t, want %t", tc.text, tc.name, got, tc.want)
		}
	}
}

func collectSchemaLeafCommands(specs []schemaCommandSpec) []schemaCommandSpec {
	var out []schemaCommandSpec
	for _, s := range specs {
		if s.Group {
			// Include runnable group commands that carry a command contract (e.g. `hooks policy`).
			if strings.TrimPrefix(s.Path, "rig ") == "hooks policy" {
				out = append(out, s)
			}
			out = append(out, collectSchemaLeafCommands(s.Subcommands)...)
			continue
		}
		out = append(out, s)
	}
	return out
}

// Every command registered in `rig schema` must be taught in at least one
// embedded guide topic so adding a CLI command without updating the guide fails CI.
func TestSkillTopicsTeachEveryRegisteredCommand(t *testing.T) {
	out, stderr, err := runSplit(t, "schema", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("schema --json: err=%v stderr=%q", err, stderr)
	}
	schema := decodeJSON[schemaRootOutput](t, []byte(out))
	leaves := collectSchemaLeafCommands(schema.Commands)
	if len(leaves) < 50 {
		t.Fatalf("expected >= 50 registered commands in schema, got %d", len(leaves))
	}

	var all strings.Builder
	for _, tp := range guide.Topics() {
		all.WriteString(tp.Markdown)
		all.WriteString("\n")
	}
	text := all.String()
	for _, c := range leaves {
		name := strings.TrimPrefix(c.Path, "rig ")
		if !teaches(text, name) {
			t.Errorf("no embedded guide topic teaches `rig %s`", name)
		}
	}
}

// Every `--flag` shown on a `rig <cmd>` example in the embedded topics must
// exist on that command (or as a global flag) so renamed/removed flags cannot drift.
func TestSkillTopicsShowFlagsThatExist(t *testing.T) {
	out, stderr, err := runSplit(t, "schema", "--json")
	if err != nil || stderr != "" {
		t.Fatalf("schema --json: err=%v stderr=%q", err, stderr)
	}
	schema := decodeJSON[schemaRootOutput](t, []byte(out))

	globalFlags := map[string]bool{"help": true, "version": true}
	for _, f := range schema.GlobalFlags {
		globalFlags[f.Name] = true
	}

	cmdFlags := map[string]map[string]bool{}
	for _, c := range collectSchemaLeafCommands(schema.Commands) {
		name := strings.TrimPrefix(c.Path, "rig ")
		m := make(map[string]bool, len(globalFlags)+len(c.Flags))
		for k, v := range globalFlags {
			m[k] = v
		}
		for _, f := range c.Flags {
			m[f.Name] = true
		}
		cmdFlags[name] = m
	}

	quoted := regexp.MustCompile(`'[^']*'|"[^"]*"`)
	inline := regexp.MustCompile("`(rig [^`]+)`")
	flagName := regexp.MustCompile(`(?:^|\s)--([a-z][a-z0-9-]*)`)

	checked := 0
	for _, tp := range guide.Topics() {
		var lines []string
		for i, part := range strings.Split(tp.Markdown, "```") {
			if i%2 == 1 {
				lines = append(lines, strings.Split(part, "\n")...)
				continue
			}
			for _, m := range inline.FindAllStringSubmatch(strings.Join(strings.Fields(part), " "), -1) {
				lines = append(lines, m[1])
			}
		}
		for _, line := range lines {
			_, call, ok := strings.Cut(" "+line, " rig ")
			if !ok {
				continue
			}
			call, _, _ = strings.Cut(quoted.ReplaceAllString(call, "X"), " # ")
			call, _, _ = strings.Cut(call, " -- ")

			// Strip leading global flags like `--project <dir>` or `--resources <dir>` before matching command path.
			tokens := strings.Fields(call)
			idx := 0
			for idx < len(tokens) && strings.HasPrefix(tokens[idx], "--") {
				flagTok := strings.TrimPrefix(tokens[idx], "--")
				fname, _, hasEq := strings.Cut(flagTok, "=")
				if !globalFlags[fname] {
					break
				}
				idx++
				if !hasEq && fname != "json" && fname != "pretty" && fname != "version" && fname != "help" && idx < len(tokens) {
					idx++
				}
			}
			rest := strings.Join(tokens[idx:], " ")

			matchedCmd := ""
			for name := range cmdFlags {
				if len(name) > len(matchedCmd) && strings.HasPrefix(rest+" ", name+" ") {
					matchedCmd = name
				}
			}
			if matchedCmd == "" {
				continue
			}
			checked++
			for _, m := range flagName.FindAllStringSubmatch(call, -1) {
				if !cmdFlags[matchedCmd][m[1]] {
					t.Errorf("topic %s shows `rig %s --%s`, which is not a registered flag: %s", tp.Name, matchedCmd, m[1], line)
				}
			}
		}
	}
	if checked < 50 {
		t.Errorf("only %d topic command examples were validated; expected >= 50", checked)
	}
}

func TestSkillCommandsRunOfflineWithEmptyHome(t *testing.T) {
	root := t.TempDir()
	emptyHome := filepath.Join(root, "home")
	stateDir := filepath.Join(root, "state")
	outDir := filepath.Join(root, "out")
	t.Setenv("HOME", emptyHome)
	t.Setenv("RIG_RESOURCES", "")
	t.Setenv("RIG_STATE_DIR", stateDir)

	for _, args := range [][]string{
		{"skill"},
		{"skill", "list"},
		{"skill", "list", "--text"},
		{"skill", "show"},
		{"skill", "show", "resolve", "--text"},
		{"skill", "install", "--dir", outDir, "--dry-run"},
	} {
		if _, stderr, err := runSplit(t, args...); err != nil || stderr != "" {
			t.Errorf("offline %v failed: err=%v stderr=%q", args, err, stderr)
		}
	}

	for _, absent := range []string{emptyHome, stateDir, outDir} {
		if _, err := os.Lstat(absent); !os.IsNotExist(err) {
			t.Errorf("offline skill commands created %s (err=%v)", absent, err)
		}
	}
}

func TestSkillInstallCLIDryRunIdempotentForeignAndDefaultDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("RIG_RESOURCES", "")
	t.Setenv("RIG_STATE_DIR", filepath.Join(t.TempDir(), "state"))

	dir := filepath.Join(t.TempDir(), "custom-skills")
	target := filepath.Join(dir, "rig", "SKILL.md")

	// 1. Dry-run creates nothing.
	out, stderr, err := runSplit(t, "skill", "install", "--dir", dir, "--dry-run")
	if err != nil || stderr != "" {
		t.Fatalf("dry-run install: err=%v stderr=%q", err, stderr)
	}
	res := decodeJSON[guide.InstallResult](t, []byte(out))
	if res.Path != target || res.State != "missing" || !res.Changed || !res.DryRun {
		t.Fatalf("dry-run result = %+v", res)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("dry-run created %s", dir)
	}

	// 2. Real install writes atomically.
	out, stderr, err = runSplit(t, "skill", "install", "--dir", dir)
	if err != nil || stderr != "" {
		t.Fatalf("install: err=%v stderr=%q", err, stderr)
	}
	res = decodeJSON[guide.InstallResult](t, []byte(out))
	if res.Path != target || res.State != "missing" || !res.Changed || res.DryRun {
		t.Fatalf("install result = %+v", res)
	}
	if b, err := os.ReadFile(target); err != nil || string(b) != guide.Stub("rig") {
		t.Fatalf("installed stub mismatch (err=%v)", err)
	}

	// 3. Idempotent re-run returns changed=false.
	out, stderr, err = runSplit(t, "skill", "install", "--dir", dir)
	if err != nil || stderr != "" {
		t.Fatalf("repeat install: err=%v stderr=%q", err, stderr)
	}
	res = decodeJSON[guide.InstallResult](t, []byte(out))
	if res.Changed || res.State != "current" {
		t.Fatalf("repeat install = %+v, want current/changed=false", res)
	}

	// 4. Foreign SKILL.md without rig-stub marker fails with exit 5 conflict.
	foreign := "---\nname: rig\ndescription: hand-written\n---\n# custom\n"
	if err := os.WriteFile(target, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"skill", "install", "--dir", dir},
		{"skill", "install", "--dir", dir, "--dry-run"},
	} {
		errOut, stderr, err := runSplit(t, args...)
		if ExitCode(err) != ExitConflict || stderr != "" {
			t.Fatalf("%v over foreign SKILL.md: code=%d err=%v stderr=%q", args, ExitCode(err), err, stderr)
		}
		cliErr, _ := decodeFailureData[any](t, []byte(errOut))
		if cliErr.Code != ErrCodeConflict {
			t.Fatalf("%v error code = %q, want conflict", args, cliErr.Code)
		}
	}
	if b, _ := os.ReadFile(target); string(b) != foreign {
		t.Fatal("install modified foreign SKILL.md")
	}

	// 5. Default --dir chooses ~/.agents/skills when catalog absent, else local/shared with enable next_action.
	out, stderr, err = runSplit(t, "skill", "install")
	if err != nil || stderr != "" {
		t.Fatalf("default install without catalog: err=%v stderr=%q", err, stderr)
	}
	res = decodeJSON[guide.InstallResult](t, []byte(out))
	wantFallback := filepath.Join(home, ".agents", "skills", "rig", "SKILL.md")
	if res.Path != wantFallback || res.NextAction != "" {
		t.Fatalf("default install without catalog = %+v, want path %q", res, wantFallback)
	}

	catLocalShared := filepath.Join(home, ".agents", "resources", "skills", "local", "shared")
	if err := os.MkdirAll(catLocalShared, 0o755); err != nil {
		t.Fatal(err)
	}
	out, stderr, err = runSplit(t, "skill", "install", "--dry-run")
	if err != nil || stderr != "" {
		t.Fatalf("default dry-run with catalog: err=%v stderr=%q", err, stderr)
	}
	res = decodeJSON[guide.InstallResult](t, []byte(out))
	wantCat := filepath.Join(catLocalShared, "rig", "SKILL.md")
	if res.Path != wantCat || !strings.Contains(res.NextAction, "rig skills enable local-shared/rig/rig --scope global") {
		t.Fatalf("default dry-run with catalog = %+v", res)
	}

	// Real install into catalog makes local-shared/rig/rig discoverable by both `skills list` and `resolve`.
	out, stderr, err = runSplit(t, "skill", "install")
	if err != nil || stderr != "" {
		t.Fatalf("default install with catalog: err=%v stderr=%q", err, stderr)
	}
	res = decodeJSON[guide.InstallResult](t, []byte(out))
	if res.Path != wantCat || !res.Changed || res.State != "missing" {
		t.Fatalf("default install with catalog = %+v", res)
	}
	listOut, stderr, err := runSplit(t, "skills", "list", "--scope", "global")
	if err != nil || stderr != "" || !strings.Contains(listOut, `"local-shared/rig/rig"`) {
		t.Fatalf("skills list after catalog install: err=%v stderr=%q out=%s", err, stderr, listOut)
	}
	resolveOut, stderr, err := runSplit(t, "resolve", "rig")
	if err != nil || stderr != "" || !strings.Contains(resolveOut, `"local-shared/rig/rig"`) {
		t.Fatalf("resolve rig after catalog install: err=%v stderr=%q out=%s", err, stderr, resolveOut)
	}

	// 6. Reject empty or flag-swallowing --dir with exit 2 without touching disk.
	for _, bad := range [][]string{
		{"skill", "install", "--dir", ""},
		{"skill", "install", "--dir", "   "},
		{"skill", "install", "--dir=", "--dry-run"},
		{"skill", "install", "--dir", "--dry-run"},
	} {
		if _, _, err := runSplit(t, bad...); ExitCode(err) != ExitUsage {
			t.Errorf("%v exited %d, want %d", bad, ExitCode(err), ExitUsage)
		}
	}
}
