package hooks

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

type fixture struct {
	t         *testing.T
	home      string
	project   string
	resources string
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	root := t.TempDir()
	f := fixture{
		t:         t,
		home:      filepath.Join(root, "home"),
		project:   filepath.Join(root, "project"),
		resources: filepath.Join(root, "resources"),
	}
	for _, dir := range []string{f.home, f.project, f.resources} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func (f fixture) write(path, contents string) string {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		f.t.Fatal(err)
	}
	return path
}

func (f fixture) link(target, path string) {
	f.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		f.t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		f.t.Fatal(err)
	}
}

func (f fixture) audit(only ...client.ID) Report {
	f.t.Helper()
	report, err := Audit(Options{
		UserHome:      f.home,
		ProjectRoot:   f.project,
		ResourcesRoot: f.resources,
		Clients:       client.DefaultRegistry(),
		Only:          only,
	})
	if err != nil {
		f.t.Fatalf("Audit() error = %v", err)
	}
	return report
}

// find returns the one item match accepts, and fails unless exactly one does.
func find(t *testing.T, report Report, match func(Item) bool, what string) Item {
	t.Helper()
	var found []Item
	for _, item := range report.Items {
		if match(item) {
			found = append(found, item)
		}
	}
	if len(found) != 1 {
		t.Fatalf("want exactly one %s, found %d in %+v", what, len(found), report.Items)
	}
	return found[0]
}

func absent(t *testing.T, report Report, match func(Item) bool, what string) {
	t.Helper()
	for _, item := range report.Items {
		if match(item) {
			t.Fatalf("unexpected %s: %+v", what, item)
		}
	}
}

func sourceState(t *testing.T, report Report, path string) Source {
	t.Helper()
	for _, source := range report.Sources {
		if source.Path == path {
			return source
		}
	}
	t.Fatalf("no source recorded for %s in %+v", path, report.Sources)
	return Source{}
}

func byCommand(command string) func(Item) bool {
	return func(item Item) bool { return item.Command == command }
}

func assertState(t *testing.T, item Item, state State, causes ...Cause) {
	t.Helper()
	if item.State != state {
		t.Fatalf("%s state = %q, want %q (disabledBy %+v)", item.Command, item.State, state, item.DisabledBy)
	}
	if len(item.DisabledBy) != len(causes) {
		t.Fatalf("%s disabledBy = %+v, want %+v", item.Command, item.DisabledBy, causes)
	}
	for index, cause := range causes {
		if item.DisabledBy[index] != cause {
			t.Fatalf("%s disabledBy[%d] = %+v, want %+v", item.Command, index, item.DisabledBy[index], cause)
		}
	}
}

func TestAuditRejectsMissingHomeAndUnknownClient(t *testing.T) {
	if _, err := Audit(Options{Clients: client.DefaultRegistry()}); err == nil {
		t.Fatal("Audit() accepted an empty user home")
	}
	f := newFixture(t)
	if _, err := Audit(Options{UserHome: f.home, Clients: client.DefaultRegistry(), Only: []client.ID{"cursor"}}); err == nil || !strings.Contains(err.Error(), `unknown client "cursor"`) {
		t.Fatalf("Audit() error = %v, want unknown client", err)
	}
}

func TestAuditOnEmptyHomeIsCompleteAndReportsSourcesAbsent(t *testing.T) {
	f := newFixture(t)
	report := f.audit()
	if !report.Complete || report.Version != ReportVersion {
		t.Fatalf("report = %+v, want complete version %d", report, ReportVersion)
	}
	if len(report.Items) != 0 {
		t.Fatalf("items = %+v, want none", report.Items)
	}
	for _, path := range []string{
		filepath.Join(f.home, ".claude", "settings.json"),
		filepath.Join(f.home, ".codex", "hooks.json"),
		filepath.Join(f.home, ".codex", "config.toml"),
	} {
		if got := sourceState(t, report, path); got.State != SourceAbsent {
			t.Fatalf("%s state = %q, want absent", path, got.State)
		}
	}
}

func TestAuditReadsEveryBuiltinAdapter(t *testing.T) {
	f := newFixture(t)
	report := f.audit(client.Agy, client.Pi)
	if !report.Complete {
		t.Fatalf("empty agy and Pi homes made the report incomplete: %+v", report.Sources)
	}
	for _, want := range []struct {
		id   client.ID
		path string
	}{
		{client.Agy, filepath.Join(f.home, ".gemini", "config", "plugins")},
		{client.Pi, filepath.Join(f.home, ".pi", "agent", "extensions")},
	} {
		source := sourceState(t, report, want.path)
		if source.State != SourceAbsent || source.Client != want.id {
			t.Fatalf("%s source = %+v, want a reader that finds it absent", want.id, source)
		}
	}
}

func TestAuditOnlyNarrowsToSelectedClients(t *testing.T) {
	f := newFixture(t)
	f.write(filepath.Join(f.home, ".claude", "settings.json"), `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"claude-stop"}]}]}}`)
	f.write(filepath.Join(f.home, ".codex", "hooks.json"), `{"hooks":{"Stop":[{"hooks":[{"type":"command","command":"codex-stop"}]}]}}`)
	report := f.audit(client.Codex)
	find(t, report, byCommand("codex-stop"), "codex hook")
	absent(t, report, byCommand("claude-stop"), "claude hook outside the filter")
	for _, source := range report.Sources {
		if source.Client != client.Codex {
			t.Fatalf("source %+v read outside the client filter", source)
		}
	}
}

func TestAuditReportsLegacyProjectionsIntoTheResourcesCatalog(t *testing.T) {
	f := newFixture(t)
	ssot := f.write(filepath.Join(f.resources, "hooks", "shared", "guard.sh"), "#!/bin/sh\n")
	f.link(ssot, filepath.Join(f.project, ".claude", "hooks", "guard.sh"))
	f.link(ssot, filepath.Join(f.project, ".codex", "hooks", "guard.sh"))
	outside := f.write(filepath.Join(f.home, "elsewhere.sh"), "#!/bin/sh\n")
	f.link(outside, filepath.Join(f.project, ".claude", "hooks", "foreign.sh"))
	f.write(filepath.Join(f.project, ".claude", "hooks", "handwritten.sh"), "#!/bin/sh\n")
	f.link(filepath.Join(f.resources, "hooks", "shared", "gone.sh"), filepath.Join(f.project, ".codex", "hooks", "gone.sh"))

	report := f.audit()
	for _, id := range []client.ID{client.Claude, client.Codex} {
		path := filepath.Join(f.project, "."+string(id), "hooks", "guard.sh")
		item := find(t, report, func(item Item) bool { return item.Source.Path == path }, string(id)+" legacy projection")
		if item.Owner != OwnerLegacyProjection || item.Client != id || item.Scope != ScopeProject || item.Event != EventUnknown {
			t.Fatalf("legacy projection = %+v", item)
		}
		if item.Source.Target != canonical(ssot) {
			t.Fatalf("legacy projection target = %q, want %q", item.Source.Target, canonical(ssot))
		}
	}
	absent(t, report, func(item Item) bool { return strings.HasSuffix(item.Source.Path, "foreign.sh") }, "link outside the catalog")
	absent(t, report, func(item Item) bool { return strings.HasSuffix(item.Source.Path, "handwritten.sh") }, "plain file")
	var broken bool
	for _, diagnostic := range report.Diagnostics {
		if diagnostic.Code == "broken-legacy-projection" && strings.HasSuffix(diagnostic.Path, "gone.sh") {
			broken = true
		}
	}
	if !broken {
		t.Fatalf("diagnostics = %+v, want broken-legacy-projection for gone.sh", report.Diagnostics)
	}
	if !report.Complete {
		t.Fatal("a broken projection link made the report incomplete")
	}
}

// TestReportJSONUsesTheAuditContractKeys pins the wire names spec §3.4 gives
// the audit JSON, which the CLI emits unchanged.
func TestReportJSONUsesTheAuditContractKeys(t *testing.T) {
	f := newCodexFixture(t)
	f.write(f.userConfig, "[features]\nhooks = false\n")
	report := f.audit(client.Codex)
	data, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	var decoded struct {
		Version     *int              `json:"version"`
		Complete    *bool             `json:"complete"`
		Sources     []map[string]any  `json:"sources"`
		Items       []map[string]any  `json:"items"`
		Diagnostics *[]map[string]any `json:"diagnostics"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded.Version == nil || decoded.Complete == nil || decoded.Diagnostics == nil || len(decoded.Sources) == 0 {
		t.Fatalf("report JSON lacks a top-level key: %s", data)
	}
	for _, key := range []string{"client", "kind", "path", "state"} {
		if _, ok := decoded.Sources[0][key]; !ok {
			t.Fatalf("source JSON lacks %q: %v", key, decoded.Sources[0])
		}
	}
	var hook map[string]any
	for _, item := range decoded.Items {
		if item["command"] == "rtk hook codex" {
			hook = item
		}
	}
	if hook == nil {
		t.Fatalf("no rtk item in %s", data)
	}
	for _, key := range []string{"client", "scope", "source", "event", "matcher", "position", "type", "command", "owner", "state", "disabledBy", "trust"} {
		if _, ok := hook[key]; !ok {
			t.Fatalf("item JSON lacks %q: %v", key, hook)
		}
	}
	position, _ := hook["position"].(map[string]any)
	trust, _ := hook["trust"].(map[string]any)
	causes, _ := hook["disabledBy"].([]any)
	cause, _ := causes[0].(map[string]any)
	if _, ok := position["group"]; !ok || trust["key"] == nil || trust["status"] == nil || cause["setting"] != "features.hooks" || cause["value"] != "false" {
		t.Fatalf("nested item JSON = position %v trust %v disabledBy %v", position, trust, causes)
	}
}
