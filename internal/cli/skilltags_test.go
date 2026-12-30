package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSkillsTagLifecycleListFilterAndBatchToggle(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillsRoot := filepath.Join(resourceRoot, "skills")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "motion"), "motion")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "solo"), "solo")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "other"), "other")

	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	// Add tag with source + direct skill + description.
	out, err := execute(t, append(base,
		"skills", "tag", "add", "ui",
		"--source", "local-shared/design",
		"--skill", "local-shared/solo/solo",
		"--description", "UI polish skills",
		"--json",
	)...)
	if err != nil {
		t.Fatalf("skills tag add: %v\n%s", err, out)
	}
	var added tagListItem
	if err := json.Unmarshal(out, &added); err != nil {
		t.Fatalf("decode tag add JSON: %v\n%s", err, out)
	}
	if added.Name != "ui" || added.SkillCount != 3 || added.Description != "UI polish skills" {
		t.Fatalf("added tag = %#v", added)
	}

	// List tags.
	listOut, err := execute(t, append(base, "skills", "tag", "list", "--json")...)
	if err != nil {
		t.Fatalf("skills tag list: %v", err)
	}
	var listed []tagListItem
	if err := json.Unmarshal(listOut, &listed); err != nil {
		t.Fatalf("decode tag list JSON: %v\n%s", err, listOut)
	}
	if len(listed) != 1 || listed[0].Name != "ui" || len(listed[0].Resolved) != 3 {
		t.Fatalf("tag list = %#v", listed)
	}

	// Show tag.
	showOut, err := execute(t, append(base, "skills", "tag", "show", "ui", "--json")...)
	if err != nil {
		t.Fatalf("skills tag show: %v", err)
	}
	var shown tagShowOutput
	if err := json.Unmarshal(showOut, &shown); err != nil {
		t.Fatalf("decode tag show JSON: %v\n%s", err, showOut)
	}
	if shown.Name != "ui" || len(shown.Resolved) != 3 {
		t.Fatalf("tag show = %#v", shown)
	}

	// Filter skills list by --tag.
	filteredOut, err := execute(t, append(base, "skills", "list", "--tag", "ui", "--json")...)
	if err != nil {
		t.Fatalf("skills list --tag ui: %v", err)
	}
	var skillsList listOutput
	if err := json.Unmarshal(filteredOut, &skillsList); err != nil {
		t.Fatalf("decode skills list JSON: %v\n%s", err, filteredOut)
	}
	if len(skillsList.Skills) != 3 {
		t.Fatalf("filtered skills count = %d, want 3: %#v", len(skillsList.Skills), skillsList.Skills)
	}
	for _, skill := range skillsList.Skills {
		if !slices.Contains(skill.Tags, "ui") {
			t.Fatalf("skill %s missing ui tag: %v", skill.ID, skill.Tags)
		}
	}

	// Enable solo globally first, then enable --tag ui at project scope:
	// solo should be skipped as already-global rather than failing the batch.
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/solo/solo", "--scope", "global", "--client", "codex")...); err != nil {
		t.Fatalf("enable global solo: %v", err)
	}
	enableOut, err := execute(t, append(base, "skills", "enable", "--tag", "ui", "--client", "codex", "--json")...)
	if err != nil {
		t.Fatalf("skills enable --tag ui: %v\n%s", err, enableOut)
	}
	var toggleOut skillToggleOutput
	if err := json.Unmarshal(enableOut, &toggleOut); err != nil {
		t.Fatalf("decode enable JSON: %v\n%s", err, enableOut)
	}
	if len(toggleOut.Applied) != 1 || len(toggleOut.Applied[0].Skills) != 2 {
		t.Fatalf("applied = %#v, want 2 project skills", toggleOut.Applied)
	}
	if len(toggleOut.SkippedGlobal) != 1 || !slices.Equal(toggleOut.SkippedGlobal[0].Skills, []string{"local-shared/solo/solo"}) {
		t.Fatalf("skippedGlobal = %#v, want [local-shared/solo/solo]", toggleOut.SkippedGlobal)
	}

	// Disable --tag ui at project scope removes the 2 project symlinks and leaves global solo intact.
	if _, err := execute(t, append(base, "skills", "disable", "--tag", "ui", "--client", "codex")...); err != nil {
		t.Fatalf("skills disable --tag ui: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(projectRoot, ".agents", "skills", "layout")); !os.IsNotExist(err) {
		t.Fatalf("expected project layout projection removed, err=%v", err)
	}
	if _, err := os.Lstat(filepath.Join(userHome, ".agents", "skills", "solo")); err != nil {
		t.Fatalf("global solo projection should remain intact: %v", err)
	}

	// Deleting a tagged local skill cleans its tag reference so doctor stays healthy.
	if _, err := execute(t, append(base, "skills", "delete", "local-shared/solo/solo", "--yes")...); err != nil {
		t.Fatalf("skills delete solo: %v", err)
	}
	if doctorOut, err := execute(t, append(base, "doctor", "--json")...); err != nil {
		t.Fatalf("doctor after deleting tagged skill: %v\n%s", err, doctorOut)
	}

	// Inject a dangling tag reference and verify doctor reports it.
	catalogPath := filepath.Join(skillsRoot, "catalog.yaml")
	raw, err := os.ReadFile(catalogPath)
	if err != nil {
		t.Fatal(err)
	}
	broken := string(raw) + "    ghost:\n        skills:\n            - local-shared/ghost/ghost\n"
	if err := os.WriteFile(catalogPath, []byte(broken), 0o644); err != nil {
		t.Fatal(err)
	}
	doctorOut, err := execute(t, append(base, "doctor", "--json")...)
	if err == nil {
		t.Fatalf("expected doctor failure for dangling tag reference:\n%s", doctorOut)
	}
	var report doctorOutput
	if err := json.Unmarshal(doctorOut, &report); err != nil {
		t.Fatalf("decode doctor JSON: %v\n%s", err, doctorOut)
	}
	foundGhost := false
	for _, issue := range report.Issues {
		if issue.Kind == "tag" && issue.Resource == "ghost" && issue.State == "missing-skill" {
			foundGhost = true
		}
	}
	if !foundGhost {
		t.Fatalf("doctor issues missing ghost tag reference: %#v", report.Issues)
	}

	// Remove ghost tag cleanly.
	if _, err := execute(t, append(base, "skills", "tag", "remove", "ghost", "--all")...); err != nil {
		t.Fatalf("remove ghost tag: %v", err)
	}
	if doctorOut, err := execute(t, append(base, "doctor", "--json")...); err != nil {
		t.Fatalf("doctor after removing ghost tag: %v\n%s", err, doctorOut)
	}
}

func TestSkillsTagHelpIsLocalized(t *testing.T) {
	help, err := execute(t, "--lang", "zh", "skills", "tag", "--help")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"按领域标签分组管理 Skills", "列出已配置的 Skill 标签", "创建标签或向标签添加"} {
		if !strings.Contains(string(help), want) {
			t.Fatalf("Chinese skills tag help omitted %q:\n%s", want, help)
		}
	}

	// Verify remove --exclude help describes lifting exclusions (not adding exclusions) in EN & ZH.
	enRemoveHelp, err := execute(t, "--lang", "en", "skills", "tag", "remove", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(enRemoveHelp), "skill ID to remove from exclusions") || strings.Contains(string(enRemoveHelp), "exclude from source inheritance") {
		t.Fatalf("EN skills tag remove --help has wrong --exclude text:\n%s", enRemoveHelp)
	}
	zhRemoveHelp, err := execute(t, "--lang", "zh", "skills", "tag", "remove", "--help")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(zhRemoveHelp), "要取消排除的 Skill ID") || strings.Contains(string(zhRemoveHelp), "从来源继承中排除") {
		t.Fatalf("ZH skills tag remove --help has wrong --exclude text:\n%s", zhRemoveHelp)
	}

	// Verify skills enable/disable --help mention tag in EN & ZH.
	for _, tc := range []struct {
		lang string
		verb string
		want string
	}{
		{"en", "enable", "skill, source, or tag"},
		{"en", "disable", "skill, source, or tag"},
		{"zh", "enable", "Skill、来源或标签"},
		{"zh", "disable", "Skill、来源或标签"},
	} {
		out, err := execute(t, "--lang", tc.lang, "skills", tc.verb, "--help")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(out), tc.want) {
			t.Fatalf("%s skills %s --help missing %q:\n%s", tc.lang, tc.verb, tc.want, out)
		}
	}
}

func TestSkillsDeleteStandaloneAndLastGroupSkillPrunesTagSource(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillsRoot := filepath.Join(resourceRoot, "skills")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "solo"), "solo")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout")

	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	if _, err := execute(t, append(base, "skills", "tag", "add", "solo-tag", "--source", "local-shared/solo")...); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, append(base, "skills", "tag", "add", "group-tag", "--source", "local-shared/design")...); err != nil {
		t.Fatal(err)
	}

	// Delete standalone local skill -> source disappears -> tag source ref must be pruned.
	if _, err := execute(t, append(base, "skills", "delete", "local-shared/solo/solo", "--yes")...); err != nil {
		t.Fatalf("delete standalone local skill: %v", err)
	}
	if doctorOut, err := execute(t, append(base, "doctor", "--json")...); err != nil {
		t.Fatalf("doctor after deleting standalone local skill: %v\n%s", err, doctorOut)
	}

	// Delete last skill in a 1-skill local group -> empty group disappears -> tag source ref must be pruned.
	if _, err := execute(t, append(base, "skills", "delete", "local-shared/design/layout", "--yes")...); err != nil {
		t.Fatalf("delete last group skill: %v", err)
	}
	if doctorOut, err := execute(t, append(base, "doctor", "--json")...); err != nil {
		t.Fatalf("doctor after deleting last group skill: %v\n%s", err, doctorOut)
	}
}

func TestSkillsTagStateDuplicateDisableSymmetryBrokenPeerAndEmptyListJSON(t *testing.T) {
	resourceRoot := t.TempDir()
	projectRoot := t.TempDir()
	userHome := t.TempDir()
	t.Setenv("HOME", userHome)
	if err := os.Mkdir(filepath.Join(projectRoot, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	skillsRoot := filepath.Join(resourceRoot, "skills")
	soloDir := filepath.Join(skillsRoot, "local", "shared", "solo")
	writeCLISkill(t, soloDir, "solo")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "layout"), "layout")
	writeCLISkill(t, filepath.Join(skillsRoot, "local", "shared", "design", "motion"), "motion")

	base := []string{"--resources", resourceRoot, "--project", projectRoot}

	if _, err := execute(t, append(base,
		"skills", "tag", "add", "ui",
		"--source", "local-shared/design",
		"--exclude", "local-shared/design/motion",
		"--skill", "local-shared/solo/solo",
	)...); err != nil {
		t.Fatal(err)
	}
	if _, err := execute(t, append(base, "skills", "tag", "add", "other", "--skill", "local-shared/design/motion")...); err != nil {
		t.Fatal(err)
	}

	// Empty --tag intersection JSON must emit "skills": [] instead of null.
	emptyJSON, err := execute(t, append(base, "skills", "list", "--tag", "ui", "--tag", "other", "--json")...)
	if err != nil {
		t.Fatalf("skills list empty intersection: %v", err)
	}
	if strings.Contains(string(emptyJSON), `"skills": null`) || !strings.Contains(string(emptyJSON), `"skills": []`) {
		t.Fatalf("expected empty skills array [], got:\n%s", emptyJSON)
	}

	// Chinese tag show localizes sources/exclude labels.
	zhShow, err := execute(t, append(base, "--lang", "zh", "skills", "tag", "show", "ui")...)
	if err != nil {
		t.Fatalf("zh skills tag show: %v", err)
	}
	if !strings.Contains(string(zhShow), "来源：local-shared/design") || !strings.Contains(string(zhShow), "排除：local-shared/design/motion") {
		t.Fatalf("zh skills tag show missing localized labels:\n%s", zhShow)
	}

	// Create StateDuplicate on codex for solo (both global and project symlinks).
	if _, err := execute(t, append(base, "skills", "enable", "local-shared/solo/solo", "--scope", "global", "--client", "codex")...); err != nil {
		t.Fatal(err)
	}
	dupProjectLink := filepath.Join(projectRoot, ".agents", "skills", "solo")
	if err := os.MkdirAll(filepath.Dir(dupProjectLink), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(soloDir, dupProjectLink); err != nil {
		t.Fatal(err)
	}

	// Enabling --tag ui on codex + agy must skip StateDuplicate solo on BOTH codex and agy.
	enableOut, err := execute(t, append(base, "skills", "enable", "--tag", "ui", "--client", "codex", "--client", "agy", "--json")...)
	if err != nil {
		t.Fatalf("enable --tag with StateDuplicate failed: %v\n%s", err, enableOut)
	}
	var enableRes skillToggleOutput
	if err := json.Unmarshal(enableOut, &enableRes); err != nil {
		t.Fatal(err)
	}
	if len(enableRes.SkippedGlobal) != 2 {
		t.Fatalf("expected solo skippedGlobal on both codex and agy, got %#v", enableRes.SkippedGlobal)
	}
	if len(enableRes.Applied) != 2 || !slices.Equal(enableRes.Applied[0].Skills, []string{"local-shared/design/layout"}) {
		t.Fatalf("expected only layout applied per client, got %#v", enableRes.Applied)
	}

	// Disable --tag ui on codex + agy removes duplicate solo project link AND layout.
	disableDupOut, err := execute(t, append(base, "skills", "disable", "--tag", "ui", "--client", "codex", "--client", "agy", "--json")...)
	if err != nil {
		t.Fatalf("disable --tag with StateDuplicate failed: %v\n%s", err, disableDupOut)
	}
	var disableDupRes skillToggleOutput
	if err := json.Unmarshal(disableDupOut, &disableDupRes); err != nil {
		t.Fatal(err)
	}
	// On codex, solo was StateDuplicate so it IS disabled in project scope (2 skills).
	if len(disableDupRes.Applied) == 0 || !slices.Contains(disableDupRes.Applied[0].Skills, "local-shared/solo/solo") {
		t.Fatalf("expected duplicate solo included in codex disable applied, got %#v", disableDupRes.Applied)
	}

	// Now solo is global-only (StateGlobal on codex); re-enable layout via --tag ui, then disable --tag ui:
	// disable applied & human count must omit global-only solo (symmetric with enable).
	if _, err := execute(t, append(base, "skills", "enable", "--tag", "ui", "--client", "codex")...); err != nil {
		t.Fatal(err)
	}
	disableSymJSON, err := execute(t, append(base, "skills", "disable", "--tag", "ui", "--client", "codex", "--json")...)
	if err != nil {
		t.Fatalf("disable --tag global-only symmetry JSON: %v\n%s", err, disableSymJSON)
	}
	var disableSymRes skillToggleOutput
	if err := json.Unmarshal(disableSymJSON, &disableSymRes); err != nil {
		t.Fatal(err)
	}
	if len(disableSymRes.Applied) != 1 || !slices.Equal(disableSymRes.Applied[0].Skills, []string{"local-shared/design/layout"}) {
		t.Fatalf("disable --tag should omit global-only solo from applied, got %#v", disableSymRes.Applied)
	}

	if _, err := execute(t, append(base, "skills", "enable", "--tag", "ui", "--client", "codex")...); err != nil {
		t.Fatal(err)
	}
	disableHuman, err := execute(t, append(base, "--lang", "en", "skills", "disable", "--tag", "ui", "--client", "codex")...)
	if err != nil {
		t.Fatalf("disable --tag human: %v", err)
	}
	if !strings.Contains(string(disableHuman), "disabled 1 skill(s) for codex") {
		t.Fatalf("expected symmetric disabled 1 skill(s) count, got: %q", string(disableHuman))
	}

	// Replace codex global solo with an unmanaged directory (StateConflict);
	// enabling --tag ui on agy must NOT silently skip solo as global.
	codexGlobalSolo := filepath.Join(userHome, ".agents", "skills", "solo")
	if err := os.Remove(codexGlobalSolo); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexGlobalSolo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := execute(t, append(base, "skills", "enable", "--tag", "ui", "--client", "agy", "--json")...); err == nil {
		t.Fatalf("expected conflict error when peer global slot is unmanaged directory, got success:\n%s", out)
	}
}
