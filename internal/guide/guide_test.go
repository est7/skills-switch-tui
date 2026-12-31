package guide

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestEveryTopicFileIsEmbedded(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("topics", "*.md"))
	if err != nil {
		t.Fatal(err)
	}
	if len(paths) == 0 || len(paths) != len(Topics()) {
		t.Fatalf("%d topic files on disk, %d embedded", len(paths), len(Topics()))
	}
	slices.Sort(paths)
	for i, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		want, err := parse(string(raw))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if got := Topics()[i]; got != want {
			t.Errorf("%s: embedded topic %q differs from file on disk", p, got.Name)
		}
	}
	entries, err := os.ReadDir("topics")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".md" {
			t.Errorf("topics/%s is not a markdown topic", e.Name())
		}
	}
}

func TestTopicNamesAndLookup(t *testing.T) {
	want := []string{"resolve", "skills", "sources", "mcp", "resources", "hooks", "plugins", "ops"}
	if got := Names(); !slices.Equal(got, want) {
		t.Fatalf("Names() = %v, want %v", got, want)
	}
	for _, name := range want {
		tp, ok := Find(name)
		if !ok || tp.Name != name || tp.Summary == "" || strings.HasPrefix(tp.Markdown, "---") {
			t.Errorf("Find(%q) = %+v, %t", name, tp, ok)
		}
	}
	if _, ok := Find("nonexistent"); ok {
		t.Error(`Find("nonexistent") found a topic`)
	}
	// Topics returns a defensive copy.
	ts := Topics()
	ts[0] = Topic{}
	if Topics()[0].Name != want[0] {
		t.Error("Topics() exposed internal slice")
	}
}

func TestTopicAndIndexSizes(t *testing.T) {
	for _, tp := range Topics() {
		if tp.Size > MaxTopic {
			t.Errorf("topic %s is %d bytes, exceeds MaxTopic (%d)", tp.Name, tp.Size, MaxTopic)
		}
	}
	if idx := Index("rig"); len(idx) > MaxIndex {
		t.Errorf("Index is %d bytes, exceeds MaxIndex (%d):\n%s", len(idx), MaxIndex, idx)
	}
}

func TestIndexListsEveryTopic(t *testing.T) {
	idx := Index("rig")
	if !strings.Contains(idx, "rig skill show <topic> --text") {
		t.Fatalf("index missing `rig skill show <topic> --text`:\n%s", idx)
	}
	for _, tp := range Topics() {
		if line := "- `" + tp.Name + "`: " + tp.Summary + "\n"; !strings.Contains(idx, line) {
			t.Errorf("index missing %q", line)
		}
	}
}

func TestStubIsThinMarkedSOPAndIndexed(t *testing.T) {
	s := Stub("rig")
	head, body, ok := strings.Cut(strings.TrimPrefix(s, "---\n"), "\n---\n")
	if !strings.HasPrefix(s, "---\n") || !ok {
		t.Fatalf("stub lacks frontmatter:\n%s", s)
	}
	lines := strings.Split(head, "\n")
	if lines[0] != "name: rig" {
		t.Errorf("stub name line = %q, want name: rig", lines[0])
	}
	desc, ok := strings.CutPrefix(lines[1], "description: ")
	if !ok || !strings.HasPrefix(desc, `"`) || !strings.HasSuffix(desc, `"`) {
		t.Errorf("stub description line = %q", lines[1])
	}
	if n := utf8.RuneCountInString(StubDescription); n > 400 {
		t.Errorf("StubDescription is %d runes, exceeds 400", n)
	}
	for _, want := range []string{"rig", "SSOT", "ownership", "sources", "tags", "MCP", "hooks", "prompts", "commands", "agents", "plugins", "not skill prose authoring rules"} {
		if !strings.Contains(StubDescription, want) {
			t.Errorf("StubDescription missing %q", want)
		}
	}
	if !slices.Equal(lines[2:], []string{"metadata:", `  rig-stub: "1"`}) {
		t.Errorf("stub metadata = %q", lines[2:])
	}
	if !HasStubMarker(s) {
		t.Error("HasStubMarker returned false on generated Stub")
	}
	// Body-only mention of rig-stub must NOT pass HasStubMarker.
	if HasStubMarker("---\nname: rig\n---\nThis doc mentions rig-stub in prose.\n") {
		t.Error("HasStubMarker accepted body-only mention without frontmatter metadata")
	}
	// Stub front-loads locate-before-edit SOP before the topic index.
	sopIdx := strings.Index(body, "rig resolve <target>")
	idxPos := strings.Index(body, Index("rig"))
	if sopIdx < 0 || idxPos < 0 || sopIdx > idxPos {
		t.Errorf("stub must front-load locate-before-edit SOP before topic index:\n%s", body)
	}
	for _, want := range []string{"ownership", "editable", "sourcePath", "copy", "vendor", "rig sources update"} {
		if !strings.Contains(body, want) {
			t.Errorf("stub body missing SOP term %q", want)
		}
	}
	for _, tp := range Topics() {
		if strings.Contains(s, tp.Markdown) {
			t.Errorf("stub embeds topic %s body; it should only index it", tp.Name)
		}
	}
}

func TestParseRejectsMalformedTopics(t *testing.T) {
	for name, text := range map[string]string{
		"no frontmatter":   "# Title\n",
		"unterminated":     "---\ntopic: a\nsummary: b\n# Title\n",
		"unknown key":      "---\ntopic: a\nsummary: b\nowner: c\n---\n# Title\n",
		"missing summary":  "---\ntopic: a\n---\n# Title\n",
		"missing topic":    "---\nsummary: b\n---\n# Title\n",
		"empty topic name": "---\ntopic:\nsummary: b\n---\n# Title\n",
	} {
		if _, err := parse(text); err == nil {
			t.Errorf("%s: parse accepted %q", name, text)
		}
	}
}

func TestInstallDryRunIdempotentOutdatedAndForeignRefusal(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skills")
	target := filepath.Join(dir, "rig", "SKILL.md")

	// Dry-run on missing dir creates nothing.
	res, err := Install(InstallOptions{Dir: dir, Bin: "rig", DryRun: true})
	if err != nil {
		t.Fatalf("dry-run install: %v", err)
	}
	if res.Path != target || res.State != "missing" || !res.Changed || !res.DryRun {
		t.Fatalf("dry-run result = %+v", res)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatalf("dry-run created %s (err=%v)", dir, err)
	}

	// Real install writes atomically.
	res, err = Install(InstallOptions{Dir: dir, Bin: "rig"})
	if err != nil {
		t.Fatalf("install: %v", err)
	}
	if res.State != "missing" || !res.Changed || res.DryRun {
		t.Fatalf("install result = %+v", res)
	}
	raw, err := os.ReadFile(target)
	if err != nil || string(raw) != Stub("rig") {
		t.Fatalf("installed stub mismatch (err=%v)", err)
	}

	// Repeat install is idempotent (changed=false).
	res, err = Install(InstallOptions{Dir: dir, Bin: "rig"})
	if err != nil || res.Changed || res.State != "current" {
		t.Fatalf("second install = (%+v, %v), want current/changed=false", res, err)
	}

	// Outdated rig-stub is upgraded.
	old := "---\nname: rig\nmetadata:\n  rig-stub: \"1\"\n---\nold body\n"
	if err := os.WriteFile(target, []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	res, err = Install(InstallOptions{Dir: dir, Bin: "rig", DryRun: true})
	if err != nil || res.State != "outdated" || !res.Changed {
		t.Fatalf("dry-run over outdated = (%+v, %v)", res, err)
	}
	if got, _ := os.ReadFile(target); string(got) != old {
		t.Fatal("dry-run modified outdated stub")
	}
	res, err = Install(InstallOptions{Dir: dir, Bin: "rig"})
	if err != nil || res.State != "outdated" || !res.Changed {
		t.Fatalf("upgrade over outdated = (%+v, %v)", res, err)
	}
	if got, _ := os.ReadFile(target); string(got) != Stub("rig") {
		t.Fatal("upgrade did not write current stub")
	}

	// Foreign SKILL.md without rig-stub marker is refused with ConflictError.
	foreign := "---\nname: rig\ndescription: custom\n---\n# hand-written (mentions rig-stub in body)\n"
	if err := os.WriteFile(target, []byte(foreign), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dryRun := range []bool{false, true} {
		var conflict *ConflictError
		if _, err := Install(InstallOptions{Dir: dir, Bin: "rig", DryRun: dryRun}); !errors.As(err, &conflict) {
			t.Fatalf("install(dryRun=%t) over foreign SKILL.md: err=%v, want *ConflictError", dryRun, err)
		}
	}
	if got, _ := os.ReadFile(target); string(got) != foreign {
		t.Fatal("install modified foreign SKILL.md")
	}

	// Symlink at SKILL.md is refused without touching target.
	elsewhere := filepath.Join(t.TempDir(), "other.md")
	if err := os.WriteFile(elsewhere, []byte(Stub("rig")+"extra"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(target); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(elsewhere, target); err != nil {
		t.Fatal(err)
	}
	var conflict *ConflictError
	if _, err := Install(InstallOptions{Dir: dir, Bin: "rig"}); !errors.As(err, &conflict) {
		t.Fatalf("install over symlink SKILL.md: err=%v, want *ConflictError", err)
	}
	if got, _ := os.ReadFile(elsewhere); string(got) != Stub("rig")+"extra" {
		t.Fatal("install wrote through symlink")
	}

	// Symlink at <dir>/rig directory itself is also refused.
	otherDir := filepath.Join(t.TempDir(), "elsewhere-dir")
	if err := os.MkdirAll(otherDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(filepath.Join(dir, "rig")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(otherDir, filepath.Join(dir, "rig")); err != nil {
		t.Fatal(err)
	}
	if _, err := Install(InstallOptions{Dir: dir, Bin: "rig"}); !errors.As(err, &conflict) {
		t.Fatalf("install over symlinked rig dir: err=%v, want *ConflictError", err)
	}
}

func TestDefaultDirChoosesCatalogWhenPresentElseAgentsSkills(t *testing.T) {
	home := t.TempDir()
	resRoot := filepath.Join(home, ".agents", "resources")
	got, isCat := DefaultDir(home, resRoot)
	if isCat || got != filepath.Join(home, ".agents", "skills") {
		t.Fatalf("without catalog: DefaultDir = (%q, %t)", got, isCat)
	}
	catDir := CatalogDir(resRoot)
	if err := os.MkdirAll(catDir, 0o755); err != nil {
		t.Fatal(err)
	}
	got, isCat = DefaultDir(home, resRoot)
	if !isCat || got != catDir {
		t.Fatalf("with catalog: DefaultDir = (%q, %t), want (%q, true)", got, isCat, catDir)
	}
}
