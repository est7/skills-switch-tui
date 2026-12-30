package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/i18n"
	"github.com/est7/skills-switch-tui/internal/projection"
)

func writeTUITagSkill(t *testing.T, dir, name, desc string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	content := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTUITagGroupViewToggleSkipsGlobalAndSearchMatchesTags(t *testing.T) {
	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout", "Layout guide")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "motion"), "motion", "Motion guide")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "solo"), "solo", "Solo UI tool")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "writing"), "writing", "Prose polish")

	clients := client.DefaultRegistry()
	if _, err := catalog.AddTag(skillsRoot, clients, catalog.TagAddRequest{
		Name:           "ui",
		Description:    "UI polish skills",
		SetDescription: true,
		Sources:        []string{"local-shared/design"},
		Skills:         []string{"local-shared/solo/solo"},
	}); err != nil {
		t.Fatal(err)
	}

	loaded, err := catalog.Load(skillsRoot, clients)
	if err != nil {
		t.Fatal(err)
	}
	manager := projection.NewWithUserHome(projectRoot, userHome, loaded)
	solo, _ := loaded.Skill("local-shared/solo/solo")
	if err := manager.SetEnabledAt([]catalog.Skill{solo}, catalog.ClientCodex, true, projection.ScopeGlobal); err != nil {
		t.Fatal(err)
	}

	model := NewModel(loaded, projectRoot, manager, nil, i18n.New(i18n.English), Resources{UserHome: userHome})
	model.width = 100
	model.height = 30

	// Switch to By Tag view with 'g'.
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	if !model.showingTagGroups() {
		t.Fatal("expected groupByTag mode after pressing g")
	}

	rows := model.rows()
	if len(rows) != 2 || rows[0].kind != tagRow || rows[0].tagName != "ui" || !rows[1].untagged {
		t.Fatalf("unexpected tag rows: %#v", rows)
	}

	// Render check in 100-col width contains #ui and untagged without panic.
	viewStr := model.View().Content
	if !strings.Contains(viewStr, "#ui (3)") || !strings.Contains(viewStr, "(untagged) (1)") {
		t.Fatalf("tag view missing expected headers:\n%s", viewStr)
	}

	// Pressing Space on #ui enables the 2 project-eligible skills for codex while skipping global solo.
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("Space toggle on #ui failed: %v", model.err)
	}
	layout, _ := loaded.Skill("local-shared/design/layout")
	motion, _ := loaded.Skill("local-shared/design/motion")
	for _, skill := range []catalog.Skill{layout, motion} {
		state, stateErr := manager.StateAt(skill, catalog.ClientCodex, projection.ScopeProject)
		if stateErr != nil || state != projection.StateEnabled {
			t.Fatalf("%s codex project state = %q err=%v, want enabled", skill.ID, state, stateErr)
		}
	}
	if state, _ := manager.StateAt(solo, catalog.ClientCodex, projection.ScopeGlobal); state != projection.StateEnabled {
		t.Fatalf("global solo state = %q, want enabled", state)
	}

	// Pressing Enter expands #ui and shows all 3 skills.
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	expandedRows := model.rows()
	if len(expandedRows) != 5 {
		t.Fatalf("expanded tag rows = %d, want 5 (#ui + 3 skills + untagged)", len(expandedRows))
	}

	// Pressing Space again on #ui disables the 2 project skills and leaves global solo intact.
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("second Space toggle on #ui failed: %v", model.err)
	}
	for _, skill := range []catalog.Skill{layout, motion} {
		state, _ := manager.StateAt(skill, catalog.ClientCodex, projection.ScopeProject)
		if state != projection.StateDisabled {
			t.Fatalf("%s codex project state after disable = %q, want disabled", skill.ID, state)
		}
	}
	if state, _ := manager.StateAt(solo, catalog.ClientCodex, projection.ScopeGlobal); state != projection.StateEnabled {
		t.Fatalf("global solo should stay enabled after project tag disable, got %q", state)
	}

	// Pressing 'a' on #ui toggles all compatible clients atomically.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'a', Text: "a"})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("'a' toggle on #ui failed: %v", model.err)
	}
	if state, _ := manager.StateAt(layout, catalog.ClientClaude, projection.ScopeProject); state != projection.StateEnabled {
		t.Fatalf("layout claude project state after 'a' = %q, want enabled", state)
	}

	// Search in By Source mode also matches #tag.
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	model.search.SetValue("#ui")
	matched := model.rows()
	foundLayout := false
	foundWriting := false
	for _, r := range matched {
		if r.kind == skillRow {
			name := model.catalog.Sources[r.sourceIndex].Skills[r.skillIndex].Name
			if name == "layout" {
				foundLayout = true
			}
			if name == "writing" {
				foundWriting = true
			}
		}
	}
	if !foundLayout || foundWriting {
		t.Fatalf("#ui search mismatch: foundLayout=%v foundWriting=%v", foundLayout, foundWriting)
	}
}

func TestTUIEditTagsCommitUpdatesInheritedSkillExclusion(t *testing.T) {
	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout", "Layout guide")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "motion"), "motion", "Motion guide")

	clients := client.DefaultRegistry()
	if _, err := catalog.AddTag(skillsRoot, clients, catalog.TagAddRequest{
		Name:    "ui",
		Sources: []string{"local-shared/design"},
	}); err != nil {
		t.Fatal(err)
	}
	loaded, err := catalog.Load(skillsRoot, clients)
	if err != nil {
		t.Fatal(err)
	}
	manager := projection.NewWithUserHome(projectRoot, userHome, loaded)
	model := NewModel(loaded, projectRoot, manager, nil, i18n.New(i18n.English), Resources{UserHome: userHome})

	// Expand source, select motion, open tag editor with 't', then commit unchecking ui + adding video-edit.
	updated, _ := model.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'j', Text: "j"})
	model = updated.(Model)
	updated, _ = model.Update(tea.KeyPressMsg{Code: 't', Text: "t"})
	model = updated.(Model)
	if model.active == nil || model.active.kind != formEditTags {
		t.Fatalf("expected formEditTags active, got %#v", model.active)
	}
	model.active.selectedTags = nil
	model.active.newTags = "video-edit"
	updated, _ = model.commitEditTags(model.active)
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("commitEditTags failed: %v", model.err)
	}
	motion, _ := model.catalog.Skill("local-shared/design/motion")
	if !slices.Equal(motion.Tags, []string{"video-edit"}) {
		t.Fatalf("motion tags = %v, want [video-edit]", motion.Tags)
	}
	layout, _ := model.catalog.Skill("local-shared/design/layout")
	if !slices.Equal(layout.Tags, []string{"ui"}) {
		t.Fatalf("layout tags = %v, want [ui]", layout.Tags)
	}
}

func TestTUITagRegressionsDuplicateLockSameNameDisableStatusCountAndFilters(t *testing.T) {
	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	soloDir := filepath.Join(skillsRoot, "local", "shared", "solo")
	writeTUITagSkill(t, soloDir, "solo", "Solo UI tool")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout", "Layout guide")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "alpha", "apple"), "apple", "Alpha apple")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "beta", "apple"), "apple", "Beta apple")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "archived", "shared", "old", "legacy"), "legacy", "Archived")

	clients := client.DefaultRegistry()
	if _, err := catalog.AddTag(skillsRoot, clients, catalog.TagAddRequest{
		Name:           "ui",
		Description:    "UI skills",
		SetDescription: true,
		Sources:        []string{"local-shared/design"},
		Skills:         []string{"local-shared/solo/solo"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.AddTag(skillsRoot, clients, catalog.TagAddRequest{
		Name:   "dups",
		Skills: []string{"local-shared/alpha/apple", "local-shared/beta/apple"},
	}); err != nil {
		t.Fatal(err)
	}

	loaded, err := catalog.Load(skillsRoot, clients)
	if err != nil {
		t.Fatal(err)
	}
	manager := projection.NewWithUserHome(projectRoot, userHome, loaded)
	solo, _ := loaded.Skill("local-shared/solo/solo")
	layout, _ := loaded.Skill("local-shared/design/layout")
	alphaApple, _ := loaded.Skill("local-shared/alpha/apple")
	betaApple, _ := loaded.Skill("local-shared/beta/apple")

	// Set up StateDuplicate for solo on codex (both global and project symlinks).
	if err := manager.SetEnabledAt([]catalog.Skill{solo}, catalog.ClientCodex, true, projection.ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	dupLink := filepath.Join(projectRoot, ".agents", "skills", "solo")
	if err := os.MkdirAll(filepath.Dir(dupLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(soloDir, dupLink); err != nil {
		t.Fatal(err)
	}

	// Enable alpha/apple globally and beta/apple in project on codex.
	if err := manager.SetEnabledAt([]catalog.Skill{alphaApple}, catalog.ClientCodex, true, projection.ScopeGlobal); err != nil {
		t.Fatal(err)
	}
	if err := manager.SetEnabledAt([]catalog.Skill{betaApple}, catalog.ClientCodex, true, projection.ScopeProject); err != nil {
		t.Fatal(err)
	}

	model := NewModel(loaded, projectRoot, manager, nil, i18n.New(i18n.English), Resources{UserHome: userHome})
	model.width = 100
	model.height = 30

	// 1. Switch to By Tag view with 'g', then switch filter to Archive, then press 'g' ONCE:
	// must return to Tag view in a single 'g' press.
	updated, _ := model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	if !model.showingTagGroups() {
		t.Fatal("expected Tag view")
	}
	model.filter = filterArchive
	if model.showingTagGroups() {
		t.Fatal("archive filter should fall back out of Tag view")
	}
	updated, _ = model.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	model = updated.(Model)
	if !model.showingTagGroups() || model.filter != filterAll {
		t.Fatalf("single 'g' from archive should return to Tag view: showingTagGroups=%v filter=%v", model.showingTagGroups(), model.filter)
	}

	// 2. With filterIssues + search "dups" (#dups has only global/enabled skills,
	// 0 issue members) -> must NOT render an empty #dups header!
	model.filter = filterIssues
	model.search.SetValue("dups")
	for _, r := range model.rows() {
		if r.kind == tagRow && r.tagName == "dups" {
			t.Fatalf("empty #dups tag header rendered under filterIssues + search: %#v", model.rows())
		}
	}
	model.filter = filterAll
	model.search.SetValue("")

	// 3. Space on #dups (row 0, alphabetically before #ui) disables beta/apple without same-name conflict.
	rows := model.rows()
	if len(rows) < 2 || rows[0].tagName != "dups" || rows[1].tagName != "ui" {
		t.Fatalf("unexpected tag row order: %#v", rows)
	}
	model.cursor = 0
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("Space disable on same-named #dups failed: %v", model.err)
	}
	if state, _ := manager.StateAt(betaApple, catalog.ClientCodex, projection.ScopeProject); state != projection.StateDisabled {
		t.Fatalf("betaApple project state = %q, want disabled", state)
	}
	if !strings.Contains(model.status, "Disabled 1 skill(s)") {
		t.Fatalf("expected Disabled 1 skill(s) (excluding untouched global alpha), got %q", model.status)
	}

	// 4. Space on #ui for codex skips StateDuplicate solo and enables layout cleanly.
	model.cursor = 1
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("Space enable on #ui with StateDuplicate codex failed: %v", model.err)
	}
	if state, _ := manager.StateAt(layout, catalog.ClientCodex, projection.ScopeProject); state != projection.StateEnabled {
		t.Fatalf("layout codex project state = %q, want enabled", state)
	}

	// 5. Switch client to agy (copy-mode peer of codex) and press Space on #ui:
	// peerGloballyLocked must treat codex's StateDuplicate solo as locked and enable layout for agy.
	clientsList := model.clientsForTab()
	agyIdx := -1
	for idx, c := range clientsList {
		if c == catalog.ClientAgy {
			agyIdx = idx
			break
		}
	}
	if agyIdx < 0 {
		t.Fatal("agy client not found in tab")
	}
	model.clientIndex = agyIdx
	updated, _ = model.Update(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
	model = updated.(Model)
	if model.err != nil {
		t.Fatalf("Space enable on #ui for agy with codex StateDuplicate failed: %v", model.err)
	}
	if state, _ := manager.StateAt(layout, catalog.ClientAgy, projection.ScopeProject); state != projection.StateEnabled {
		t.Fatalf("layout agy project state = %q, want enabled", state)
	}

	// 6. Chinese detail panel localizes tag sources label (no raw "sources: ").
	zhModel := NewModel(loaded, projectRoot, manager, nil, i18n.New(i18n.Chinese), Resources{UserHome: userHome})
	zhModel.width = 100
	zhModel.height = 30
	zhUpdated, _ := zhModel.Update(tea.KeyPressMsg{Code: 'g', Text: "g"})
	zhModel = zhUpdated.(Model)
	zhModel.cursor = 1 // #ui
	zhView := zhModel.View().Content
	if !strings.Contains(zhView, "来源：local-shared/design") || strings.Contains(zhView, "sources: local-shared/design") {
		t.Fatalf("Chinese tag detail panel did not localize sources label:\n%s", zhView)
	}
}

func TestTUIDeleteStandaloneAndLastGroupLocalSkillPrunesTagSource(t *testing.T) {
	skillsRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "solo"), "solo", "Solo")
	writeTUITagSkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout", "Layout")

	clients := client.DefaultRegistry()
	if _, err := catalog.AddTag(skillsRoot, clients, catalog.TagAddRequest{
		Name:    "solo-tag",
		Sources: []string{"local-shared/solo"},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.AddTag(skillsRoot, clients, catalog.TagAddRequest{
		Name:    "group-tag",
		Sources: []string{"local-shared/design"},
	}); err != nil {
		t.Fatal(err)
	}

	loaded, err := catalog.Load(skillsRoot, clients)
	if err != nil {
		t.Fatal(err)
	}
	manager := projection.NewWithUserHome(projectRoot, userHome, loaded)
	model := NewModel(loaded, projectRoot, manager, nil, i18n.New(i18n.English), Resources{UserHome: userHome})

	deleteLocalSkillByID := func(skillID string) {
		t.Helper()
		skill, ok := model.catalog.Skill(skillID)
		if !ok {
			t.Fatalf("missing skill %s", skillID)
		}
		src, ok := model.catalog.Source(skill.SourceID)
		if !ok {
			t.Fatalf("missing source %s", skill.SourceID)
		}
		model.pendingDelete = &deletionPlan{
			kind:   deleteLocalSkill,
			source: src,
			skills: []catalog.Skill{skill},
			path:   skill.Path,
			label:  skill.ID,
		}
		updated, cmd := model.executeDelete()
		model = updated.(Model)
		if cmd == nil {
			t.Fatal("expected delete command")
		}
		// Run batch or single cmd until deleteFinishedMsg.
		var finished deleteFinishedMsg
		var runCmd func(tea.Cmd)
		runCmd = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			switch typed := msg.(type) {
			case deleteFinishedMsg:
				finished = typed
			case tea.BatchMsg:
				for _, sub := range typed {
					runCmd(sub)
				}
			}
		}
		runCmd(cmd)
		if finished.err != nil {
			t.Fatalf("delete %s failed: %v", skillID, finished.err)
		}
		if err := model.reloadCatalog(); err != nil {
			t.Fatalf("reloadCatalog after deleting %s: %v", skillID, err)
		}
	}

	deleteLocalSkillByID("local-shared/solo/solo")
	deleteLocalSkillByID("local-shared/design/layout")

	if issues := model.catalog.TagIssues(); len(issues) != 0 {
		t.Fatalf("expected 0 tag issues after TUI deleting standalone and last-group local skills, got %#v", issues)
	}
	if len(model.catalog.Tags) != 0 {
		t.Fatalf("expected both empty tags pruned, got %#v", model.catalog.Tags)
	}
}
