package catalog

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

func writeTestSkill(t *testing.T, dir, name, desc string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	body := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTagsAddResolveExcludeRemoveAndLifecycle(t *testing.T) {
	root := t.TempDir()
	clients := client.DefaultRegistry()

	writeTestSkill(t, filepath.Join(root, "local", "shared", "design", "layout"), "layout", "Layout guide")
	writeTestSkill(t, filepath.Join(root, "local", "shared", "design", "motion"), "motion", "Motion guide")
	writeTestSkill(t, filepath.Join(root, "local", "shared", "solo"), "solo", "Solo UI tool")
	writeTestSkill(t, filepath.Join(root, "vendor", "shared", "ui-repo", "skills", "apple-design"), "apple-design", "Vendor Apple UI")
	writeTestSkill(t, filepath.Join(root, "vendor", "shared", "other-repo", "skills", "apple-design"), "apple-design", "Other Apple UI")
	writeTestSkill(t, filepath.Join(root, "archived", "shared", "old", "legacy"), "legacy", "Archived skill")
	if err := RegisterSource(root, "vendor-shared/ui-repo", SourcePolicy{Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if err := RegisterSource(root, "vendor-shared/other-repo", SourcePolicy{Branch: "main"}); err != nil {
		t.Fatal(err)
	}

	// Reject archived source/skill tagging.
	if _, err := AddTag(root, clients, TagAddRequest{Name: "ui", Sources: []string{"archived-shared/old"}}); err == nil {
		t.Fatal("expected archived source tagging to fail")
	}

	// Add whole source + individual skill + description (with uppercase input normalized).
	tag, err := AddTag(root, clients, TagAddRequest{
		Name:           "UI",
		Description:    "UI polish and visual design skills",
		SetDescription: true,
		Sources:        []string{"local-shared/design", "vendor-shared/ui-repo"},
		Skills:         []string{"local-shared/solo/solo"},
	})
	if err != nil {
		t.Fatalf("AddTag: %v", err)
	}
	if tag.Name != "ui" {
		t.Fatalf("tag name = %q, want ui", tag.Name)
	}
	wantIDs := []string{
		"local-shared/design/layout",
		"local-shared/design/motion",
		"local-shared/solo/solo",
		"vendor-shared/ui-repo/skills/apple-design",
	}
	gotIDs := make([]string, 0, len(tag.Resolved))
	for _, skill := range tag.Resolved {
		gotIDs = append(gotIDs, skill.ID)
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("resolved = %v, want %v", gotIDs, wantIDs)
	}

	// Same-named skills from different sources coexist cleanly in a tag without doctor issues.
	if _, err = AddTag(root, clients, TagAddRequest{
		Name:   "ui",
		Skills: []string{"vendor-shared/other-repo/skills/apple-design"},
	}); err != nil {
		t.Fatalf("AddTag second same-named skill: %v", err)
	}
	loaded, err := Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	if issues := loaded.TagIssues(); len(issues) != 0 {
		t.Fatalf("expected 0 tag issues for same-named skills from different sources, got %#v", issues)
	}

	// Removing an inherited skill records it in Exclude.
	tag, exists, err := RemoveTag(root, clients, TagRemoveRequest{
		Name:   "ui",
		Skills: []string{"vendor-shared/ui-repo/skills/apple-design"},
	})
	if err != nil || !exists {
		t.Fatalf("RemoveTag inherited skill: exists=%v err=%v", exists, err)
	}
	if !slices.Equal(tag.Exclude, []string{"vendor-shared/ui-repo/skills/apple-design"}) {
		t.Fatalf("exclude = %v, want [vendor-shared/ui-repo/skills/apple-design]", tag.Exclude)
	}

	loaded, err = Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	if issues := loaded.TagIssues(); len(issues) != 0 {
		t.Fatalf("expected 0 tag issues after excluding skill, got %#v", issues)
	}
	if skill, _ := loaded.Skill("vendor-shared/ui-repo/skills/apple-design"); skill.HasTag("ui") {
		t.Fatalf("excluded skill should not carry ui tag: %v", skill.Tags)
	}
	if skill, _ := loaded.Skill("local-shared/design/layout"); !skill.HasTag("ui") {
		t.Fatalf("inherited skill should carry ui tag: %v", skill.Tags)
	}

	// RenameSource rewrites Sources, Skills, and Exclude entries.
	if err := RenameSource(root, "vendor-shared/ui-repo", "vendor-shared/acme/ui-repo"); err != nil {
		t.Fatalf("RenameSource: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(root, "vendor", "shared", "acme"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "vendor", "shared", "ui-repo"), filepath.Join(root, "vendor", "shared", "acme", "ui-repo")); err != nil {
		t.Fatal(err)
	}
	loaded, err = Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	uiTag, ok := loaded.Tag("ui")
	if !ok {
		t.Fatal("ui tag lost after RenameSource")
	}
	if !slices.Contains(uiTag.Sources, "vendor-shared/acme/ui-repo") {
		t.Fatalf("renamed source missing from tag.Sources: %v", uiTag.Sources)
	}
	if !slices.Contains(uiTag.Exclude, "vendor-shared/acme/ui-repo/skills/apple-design") {
		t.Fatalf("renamed exclude missing from tag.Exclude: %v", uiTag.Exclude)
	}

	// SetSkillTags toggles inherited tag off (via Exclude) and adds new tag atomically.
	if err := SetSkillTags(root, clients, "local-shared/design/motion", []string{"animation"}); err != nil {
		t.Fatalf("SetSkillTags: %v", err)
	}
	loaded, err = Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	motion, _ := loaded.Skill("local-shared/design/motion")
	if !slices.Equal(motion.Tags, []string{"animation"}) {
		t.Fatalf("motion tags = %v, want [animation]", motion.Tags)
	}

	// CleanupTagReferences removes deleted local skill/group cleanly.
	if err := CleanupTagReferences(root, []string{"local-shared/design"}, []string{"local-shared/solo/solo"}); err != nil {
		t.Fatalf("CleanupTagReferences: %v", err)
	}
	loaded, err = Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	if _, stillHasAnimation := loaded.Tag("animation"); stillHasAnimation {
		t.Fatal("expected empty animation tag to be pruned after deleting local-shared/design")
	}
	uiTag, _ = loaded.Tag("ui")
	if slices.Contains(uiTag.Sources, "local-shared/design") || slices.Contains(uiTag.Skills, "local-shared/solo/solo") {
		t.Fatalf("deleted references remained in ui tag: %#v", uiTag)
	}

	// Remove entire tag.
	_, exists, err = RemoveTag(root, clients, TagRemoveRequest{Name: "ui", All: true})
	if err != nil || exists {
		t.Fatalf("RemoveTag --all: exists=%v err=%v", exists, err)
	}
}

func TestTagIssuesDetectsDanglingReferences(t *testing.T) {
	root := t.TempDir()
	clients := client.DefaultRegistry()
	raw := `version: 1
tags:
  ui:
    sources:
      - local-shared/missing-group
    skills:
      - local-shared/missing/skill
    exclude:
      - local-shared/missing/excluded
`
	if err := os.WriteFile(filepath.Join(root, "catalog.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	issues := loaded.TagIssues()
	if len(issues) != 3 {
		t.Fatalf("issues = %#v, want 3 dangling reference issues", issues)
	}
	for _, issue := range issues {
		if !strings.Contains(issue.Detail, "ui") {
			t.Fatalf("issue detail missing tag name: %#v", issue)
		}
	}
}

func TestRemoveTagSkillRejectsNonexistentAndAlreadyExcludedButRemovesDanglingDirect(t *testing.T) {
	root := t.TempDir()
	clients := client.DefaultRegistry()
	writeTestSkill(t, filepath.Join(root, "local", "shared", "design", "layout"), "layout", "Layout guide")
	writeTestSkill(t, filepath.Join(root, "local", "shared", "design", "motion"), "motion", "Motion guide")

	raw := `version: 1
tags:
  ui:
    sources:
      - local-shared/design
    skills:
      - local-shared/gone/dangling
`
	if err := os.WriteFile(filepath.Join(root, "catalog.yaml"), []byte(raw), 0o644); err != nil {
		t.Fatal(err)
	}

	// Nonexistent skill under attached source must fail and NOT pollute exclude.
	if _, _, err := RemoveTag(root, clients, TagRemoveRequest{
		Name:   "ui",
		Skills: []string{"local-shared/design/typo"},
	}); err == nil {
		t.Fatal("expected RemoveTag --skill typo under attached source to fail")
	}
	loaded, err := Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	uiTag, _ := loaded.Tag("ui")
	if len(uiTag.Exclude) != 0 {
		t.Fatalf("typo leaked into exclude: %v", uiTag.Exclude)
	}

	// Valid inherited skill can be removed once (into exclude), but removing a second time fails.
	if _, _, err := RemoveTag(root, clients, TagRemoveRequest{
		Name:   "ui",
		Skills: []string{"local-shared/design/layout"},
	}); err != nil {
		t.Fatalf("RemoveTag inherited skill first time: %v", err)
	}
	if _, _, err := RemoveTag(root, clients, TagRemoveRequest{
		Name:   "ui",
		Skills: []string{"local-shared/design/layout"},
	}); err == nil {
		t.Fatal("expected second RemoveTag on already-excluded inherited skill to fail")
	}

	// Dangling direct skill remains removable via RemoveTag --skill.
	tag, exists, err := RemoveTag(root, clients, TagRemoveRequest{
		Name:   "ui",
		Skills: []string{"local-shared/gone/dangling"},
	})
	if err != nil || !exists {
		t.Fatalf("RemoveTag dangling direct skill: exists=%v err=%v", exists, err)
	}
	if slices.Contains(tag.Skills, "local-shared/gone/dangling") {
		t.Fatalf("dangling direct skill not removed: %v", tag.Skills)
	}
	loaded, err = Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	if issues := loaded.TagIssues(); len(issues) != 0 {
		t.Fatalf("expected 0 tag issues after removing dangling direct skill, got %#v", issues)
	}
}

func TestAddTagRejectsOrphanExcludeAndEmptyDescription(t *testing.T) {
	root := t.TempDir()
	clients := client.DefaultRegistry()
	writeTestSkill(t, filepath.Join(root, "local", "shared", "design", "layout"), "layout", "Layout guide")
	writeTestSkill(t, filepath.Join(root, "local", "shared", "design", "motion"), "motion", "Motion guide")

	// Reject orphan exclude when its source is not attached to the tag.
	if _, err := AddTag(root, clients, TagAddRequest{
		Name:    "ui",
		Exclude: []string{"local-shared/design/layout"},
	}); err == nil {
		t.Fatal("expected AddTag --exclude for unattached source to fail")
	}
	loaded, err := Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := loaded.Tag("ui"); ok {
		t.Fatal("ghost tag persisted after rejected orphan exclude")
	}

	// Reject empty tag via --description "" on a new tag.
	if _, err := AddTag(root, clients, TagAddRequest{
		Name:           "empty",
		Description:    "   ",
		SetDescription: true,
	}); err == nil {
		t.Fatal("expected AddTag --description '' on new tag to fail")
	}

	// Reject clearing description on an otherwise empty tag.
	if _, err := AddTag(root, clients, TagAddRequest{
		Name:           "desc-only",
		Description:    "Initial description",
		SetDescription: true,
	}); err != nil {
		t.Fatalf("AddTag description-only: %v", err)
	}
	if _, err := AddTag(root, clients, TagAddRequest{
		Name:           "desc-only",
		Description:    "",
		SetDescription: true,
	}); err == nil {
		t.Fatal("expected clearing description on empty tag to fail")
	}

	// Adding source + exclude in one call succeeds, and clearing description on
	// a non-empty tag also succeeds.
	tag, err := AddTag(root, clients, TagAddRequest{
		Name:           "ui",
		Description:    "UI skills",
		SetDescription: true,
		Sources:        []string{"local-shared/design"},
		Exclude:        []string{"local-shared/design/layout"},
	})
	if err != nil {
		t.Fatalf("AddTag source + exclude: %v", err)
	}
	if !slices.Equal(tag.Exclude, []string{"local-shared/design/layout"}) {
		t.Fatalf("exclude = %v, want [local-shared/design/layout]", tag.Exclude)
	}
	tag, err = AddTag(root, clients, TagAddRequest{
		Name:           "ui",
		Description:    "",
		SetDescription: true,
	})
	if err != nil {
		t.Fatalf("clear description on non-empty tag: %v", err)
	}
	if tag.Description != "" || len(tag.Sources) != 1 {
		t.Fatalf("unexpected tag after clearing description: %#v", tag)
	}
}

func TestUnregisterSourceAtomicallyPrunesTagReferences(t *testing.T) {
	root := t.TempDir()
	clients := client.DefaultRegistry()
	writeTestSkill(t, filepath.Join(root, "vendor", "shared", "ui-repo", "skills", "apple"), "apple", "Apple")
	writeTestSkill(t, filepath.Join(root, "vendor", "shared", "ui-repo", "skills", "beta"), "beta", "Beta")
	writeTestSkill(t, filepath.Join(root, "local", "shared", "solo"), "solo", "Solo")
	if err := RegisterSource(root, "vendor-shared/ui-repo", SourcePolicy{Branch: "main"}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddTag(root, clients, TagAddRequest{
		Name:    "ui",
		Sources: []string{"vendor-shared/ui-repo"},
		Skills:  []string{"local-shared/solo/solo"},
		Exclude: []string{"vendor-shared/ui-repo/skills/beta"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := AddTag(root, clients, TagAddRequest{
		Name:    "vendor-only",
		Sources: []string{"vendor-shared/ui-repo"},
	}); err != nil {
		t.Fatal(err)
	}

	if err := UnregisterSource(root, "vendor-shared/ui-repo"); err != nil {
		t.Fatalf("UnregisterSource: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "vendor", "shared", "ui-repo")); err != nil {
		t.Fatal(err)
	}

	loaded, err := Load(root, clients)
	if err != nil {
		t.Fatal(err)
	}
	if issues := loaded.TagIssues(); len(issues) != 0 {
		t.Fatalf("expected 0 tag issues after UnregisterSource, got %#v", issues)
	}
	if _, ok := loaded.Tag("vendor-only"); ok {
		t.Fatal("expected empty vendor-only tag to be pruned by UnregisterSource")
	}
	uiTag, ok := loaded.Tag("ui")
	if !ok {
		t.Fatal("ui tag unexpectedly removed")
	}
	if len(uiTag.Sources) != 0 || len(uiTag.Exclude) != 0 || !slices.Equal(uiTag.Skills, []string{"local-shared/solo/solo"}) {
		t.Fatalf("ui tag after UnregisterSource = %#v", uiTag)
	}
}

func TestCleanupTagReferencesMissingCatalogAndNoOp(t *testing.T) {
	emptyRoot := t.TempDir()
	if err := CleanupTagReferences(emptyRoot, []string{"local-shared/gone"}, nil); err != nil {
		t.Fatalf("CleanupTagReferences on missing catalog.yaml: %v", err)
	}
	if _, err := os.Stat(filepath.Join(emptyRoot, "catalog.yaml")); !os.IsNotExist(err) {
		t.Fatalf("CleanupTagReferences should not create catalog.yaml, stat err=%v", err)
	}

	root := t.TempDir()
	configPath := filepath.Join(root, "catalog.yaml")
	original := "version: 1\ntags:\n  ui:\n    skills:\n      - local-shared/keep/keep\n"
	if err := os.WriteFile(configPath, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := CleanupTagReferences(root, []string{"local-shared/unrelated"}, nil); err != nil {
		t.Fatalf("CleanupTagReferences no-op: %v", err)
	}
	after, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != original {
		t.Fatalf("no-op CleanupTagReferences rewrote catalog.yaml:\n%s", after)
	}
}
