package hooks

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

// piFixture lays out a Pi agent directory modelled on the live shapes:
// auto-discovered user extensions (a file, a symlink, an index directory,
// and a package.json directory), a git package with a `pi` manifest, an npm
// package with a conventional extensions directory, and a trust store.
type piFixture struct {
	fixture
	agentDir     string
	userSettings string
	trustFile    string
	userExt      string
	gitPackage   string
	npmPackage   string
}

func newPiFixture(t *testing.T) piFixture {
	return newPiFixtureAt(piFixture{fixture: newFixture(t)})
}

func newPiFixtureAt(f piFixture) piFixture {
	f.agentDir = filepath.Join(f.home, ".pi", "agent")
	f.trustFile = filepath.Join(f.agentDir, "trust.json")
	f.userExt = filepath.Join(f.agentDir, "extensions")
	f.write(filepath.Join(f.userExt, "magpie.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.userExt, "rtk.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.userExt, "notes.md"), "not an extension\n")
	f.write(filepath.Join(f.userExt, ".hidden.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.userExt, "status", "index.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.userExt, "multi", "package.json"), `{"pi": {"extensions": ["./a.ts", "./missing.ts"]}}`)
	f.write(filepath.Join(f.userExt, "multi", "a.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.userExt, "multi", "b.ts"), "export default () => {}\n")
	linked := f.write(filepath.Join(f.home, "statusline", "idle-status.ts"), "export default () => {}\n")
	f.link(linked, filepath.Join(f.userExt, "idle-status.ts"))

	f.gitPackage = filepath.Join(f.agentDir, "git", "github.com", "est7", "1st-pi")
	f.write(filepath.Join(f.gitPackage, "package.json"), `{"name": "1st-pi", "version": "2.1.0", "pi": {"extensions": ["./extensions/packages/*.ts", "!extensions/packages/legacy.ts", "./extensions/header.ts"]}}`)
	for _, name := range []string{"packages/goal.ts", "packages/tidy.ts", "packages/legacy.ts", "header.ts", "unlisted.ts"} {
		f.write(filepath.Join(f.gitPackage, "extensions", name), "export default () => {}\n")
	}
	f.npmPackage = filepath.Join(f.agentDir, "npm", "node_modules", "nowledge-mem-pi")
	f.write(filepath.Join(f.npmPackage, "package.json"), `{"name": "nowledge-mem-pi", "version": "0.9.1"}`)
	f.write(filepath.Join(f.npmPackage, "extensions", "nowledge-mem.ts"), "export default () => {}\n")

	f.userSettings = f.write(filepath.Join(f.agentDir, "settings.json"), `{
  "packages": ["git:github.com/est7/1st-pi", "npm:nowledge-mem-pi@0.9.1"],
  "extensions": ["!rtk.ts"]
}`)
	return f
}

func (f piFixture) audit() Report {
	return f.fixture.audit(client.Pi)
}

func byPath(path string) func(Item) bool {
	return func(item Item) bool { return item.Source.Path == path }
}

func TestAuditPiDiscoversUserExtensionsLikePi(t *testing.T) {
	f := newPiFixture(t)
	report := f.audit()
	if !report.Complete {
		t.Fatalf("report incomplete: %+v", report.Sources)
	}

	magpie := find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "extension file")
	if magpie.Client != client.Pi || magpie.Scope != ScopeUser || magpie.Owner != OwnerExternal || magpie.Event != EventUnknown || magpie.Type != TypeModule || magpie.Source.Kind != "extensions" {
		t.Fatalf("user extension = %+v", magpie)
	}
	assertState(t, magpie, StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "idle-status.ts")), "symlinked extension file"), StateEnabled)
	find(t, report, byPath(filepath.Join(f.userExt, "status", "index.ts")), "subdirectory index entry")
	find(t, report, byPath(filepath.Join(f.userExt, "multi", "a.ts")), "subdirectory package.json entry")
	absent(t, report, byPath(filepath.Join(f.userExt, "multi", "b.ts")), "file the subdirectory manifest does not list")
	absent(t, report, byPath(filepath.Join(f.userExt, "notes.md")), "non-extension file")
	absent(t, report, byPath(filepath.Join(f.userExt, ".hidden.ts")), "dot file")
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "rtk.ts")), "extension a user glob excludes"), StateDisabled,
		Cause{Setting: "extensions", Value: "!rtk.ts", Path: f.userSettings})
}

func TestAuditPiReportsPackageManifestsAndConventionDirs(t *testing.T) {
	f := newPiFixture(t)
	report := f.audit()

	goal := find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "packages", "goal.ts")), "manifest glob entry")
	if goal.Scope != ScopePackage || goal.Owner != OwnerNativePlugin || goal.Source.Package != "git:github.com/est7/1st-pi" || goal.Source.Version != "2.1.0" || goal.Source.Kind != "package" || goal.Type != TypeModule {
		t.Fatalf("package extension = %+v", goal)
	}
	assertState(t, goal, StateEnabled)
	find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "header.ts")), "manifest exact entry")
	absent(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "packages", "legacy.ts")), "file the manifest excludes")
	absent(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "unlisted.ts")), "file the manifest does not list")
	npm := find(t, report, byPath(filepath.Join(f.npmPackage, "extensions", "nowledge-mem.ts")), "conventional extensions dir entry")
	if npm.Source.Package != "npm:nowledge-mem-pi@0.9.1" || npm.Source.Version != "0.9.1" {
		t.Fatalf("npm package extension = %+v", npm.Source)
	}
}

func TestAuditPiPackageFilters(t *testing.T) {
	f := newPiFixture(t)
	f.write(f.userSettings, `{"packages": [
  {"source": "git:github.com/est7/1st-pi", "extensions": ["extensions/packages/*.ts", "!extensions/packages/tidy.ts", "+extensions/packages/tidy.ts", "-extensions/packages/goal.ts"]},
  {"source": "npm:nowledge-mem-pi", "extensions": []}
]}`)
	report := f.audit()

	setting := "packages[0].extensions"
	assertState(t, find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "packages", "tidy.ts")), "+path after !glob"), StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "packages", "goal.ts")), "-path"), StateDisabled,
		Cause{Setting: setting, Value: "-extensions/packages/goal.ts", Path: f.userSettings})
	assertState(t, find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "header.ts")), "manifest file no include matches"), StateDisabled,
		Cause{Setting: setting, Value: `["extensions/packages/*.ts"]`, Path: f.userSettings})
	absent(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "packages", "legacy.ts")), "file the manifest itself excludes")
	assertState(t, find(t, report, byPath(filepath.Join(f.npmPackage, "extensions", "nowledge-mem.ts")), "package with an empty filter"), StateDisabled,
		Cause{Setting: "packages[1].extensions", Value: "[]", Path: f.userSettings})
}

func TestAuditPiSettingsEntriesAndOverrides(t *testing.T) {
	f := newPiFixture(t)
	local := filepath.Join(f.home, "dev", "local-ext")
	f.write(filepath.Join(local, "one.ts"), "export default () => {}\n")
	f.write(filepath.Join(local, "two.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.home, "dev", "single.ts"), "export default () => {}\n")
	f.write(f.userSettings, `{"extensions": ["~/dev/local-ext", "../../dev/single.ts", "!**/two.ts", "-extensions/magpie.ts", "!extensions/status/*", "+extensions/status/index.ts"]}`)
	report := f.audit()

	one := find(t, report, byPath(filepath.Join(local, "one.ts")), "settings directory entry")
	if one.Source.Kind != "settings" || one.Scope != ScopeUser || one.Owner != OwnerExternal {
		t.Fatalf("settings entry = %+v", one)
	}
	assertState(t, one, StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(local, "two.ts")), "settings entry a glob excludes"), StateDisabled,
		Cause{Setting: "extensions", Value: "!**/two.ts", Path: f.userSettings})
	find(t, report, byPath(filepath.Join(f.home, "dev", "single.ts")), "relative settings file entry")
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "-path on a discovered extension"), StateDisabled,
		Cause{Setting: "extensions", Value: "-extensions/magpie.ts", Path: f.userSettings})
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "status", "index.ts")), "+path over !glob"), StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "rtk.ts")), "extension no filter matches"), StateEnabled)
}

func TestAuditPiMissingConfiguredPackageIsIncompleteWithSurvivingRows(t *testing.T) {
	f := newPiFixture(t)
	f.write(f.userSettings, `{"packages": ["git:github.com/est7/1st-pi", "npm:gone-pkg", "./vendor/missing-local"]}`)
	report := f.audit()

	if report.Complete {
		t.Fatal("report complete despite a configured package that is not installed")
	}
	for _, path := range []string{
		filepath.Join(f.agentDir, "npm", "node_modules", "gone-pkg"),
		filepath.Join(f.agentDir, "vendor", "missing-local"),
	} {
		if source := sourceState(t, report, path); source.State != SourceError || source.Error == "" {
			t.Fatalf("missing package source %s = %+v, want an error", path, source)
		}
	}
	find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "packages", "goal.ts")), "surviving package extension")
	find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "surviving user extension")
}

func TestAuditPiReportsManagedExtensionLinks(t *testing.T) {
	f := newPiFixture(t)
	bundle := f.write(filepath.Join(f.resources, "hooks", ".bundles", "guard", "pi.ts"), "export default () => {}\n")
	f.link(bundle, filepath.Join(f.userExt, "skills-switch-guard.ts"))
	outside := f.write(filepath.Join(f.home, "elsewhere.ts"), "export default () => {}\n")
	f.link(outside, filepath.Join(f.userExt, "skills-switch-foreign.ts"))
	report := f.audit()

	if managed := find(t, report, byPath(filepath.Join(f.userExt, "skills-switch-guard.ts")), "managed link"); managed.Owner != OwnerManaged {
		t.Fatalf("managed link owner = %q", managed.Owner)
	}
	if foreign := find(t, report, byPath(filepath.Join(f.userExt, "skills-switch-foreign.ts")), "prefixed link outside the bundles"); foreign.Owner != OwnerExternal {
		t.Fatalf("foreign link owner = %q", foreign.Owner)
	}
}

// piProject adds project extensions, settings that filter them, a project
// package, and a project filter that must not reach user extensions.
func (f piFixture) piProject() (string, string) {
	projectSettings := f.write(filepath.Join(f.project, ".pi", "settings.json"), `{
  "extensions": ["!skip.ts", "!magpie.ts"],
  "packages": ["./tools/project-pkg"]
}`)
	f.write(filepath.Join(f.project, ".pi", "extensions", "project.ts"), "export default () => {}\n")
	f.write(filepath.Join(f.project, ".pi", "extensions", "skip.ts"), "export default () => {}\n")
	pkg := filepath.Join(f.project, ".pi", "tools", "project-pkg")
	f.write(filepath.Join(pkg, "extensions", "pkg.ts"), "export default () => {}\n")
	return projectSettings, pkg
}

func TestAuditPiProjectFiltersApplyOnlyToProjectExtensions(t *testing.T) {
	f := newPiFixture(t)
	projectSettings, pkg := f.piProject()
	f.write(f.trustFile, `{"`+canonical(f.project)+`": true}`)
	report := f.audit()

	project := find(t, report, byPath(filepath.Join(f.project, ".pi", "extensions", "project.ts")), "project extension")
	if project.Scope != ScopeProject || project.Source.Kind != "extensions" {
		t.Fatalf("project extension = %+v", project)
	}
	assertState(t, project, StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(f.project, ".pi", "extensions", "skip.ts")), "project extension a project glob excludes"), StateDisabled,
		Cause{Setting: "extensions", Value: "!skip.ts", Path: projectSettings})
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "user extension a project glob names"), StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(pkg, "extensions", "pkg.ts")), "project package extension"), StateEnabled)
}

func TestAuditPiGatesProjectResourcesInAnUntrustedProject(t *testing.T) {
	f := newPiFixture(t)
	projectSettings, pkg := f.piProject()
	f.write(f.trustFile, `{"`+canonical(f.project)+`": false}`)
	report := f.audit()

	gate := Cause{Setting: `"` + canonical(f.project) + `"`, Value: "false", Path: f.trustFile}
	assertState(t, find(t, report, byPath(filepath.Join(f.project, ".pi", "extensions", "project.ts")), "project extension"), StateGated, gate)
	assertState(t, find(t, report, byPath(filepath.Join(pkg, "extensions", "pkg.ts")), "project package extension"), StateGated, gate)
	assertState(t, find(t, report, byPath(filepath.Join(f.project, ".pi", "extensions", "skip.ts")), "disabled project extension"), StateDisabled,
		Cause{Setting: "extensions", Value: "!skip.ts", Path: projectSettings}, gate)
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "user extension"), StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(f.userExt, "rtk.ts")), "user-disabled extension"), StateDisabled,
		Cause{Setting: "extensions", Value: "!rtk.ts", Path: f.userSettings})
}

func TestAuditPiProjectTrustFallbacks(t *testing.T) {
	f := newPiFixture(t)
	f.piProject()
	project := filepath.Join(f.project, ".pi", "extensions", "project.ts")

	f.write(f.trustFile, `{"`+filepath.Dir(canonical(f.project))+`": true}`)
	assertState(t, find(t, f.audit(), byPath(project), "project under a trusted parent"), StateEnabled)

	if err := os.Remove(f.trustFile); err != nil {
		t.Fatal(err)
	}
	assertState(t, find(t, f.audit(), byPath(project), "project with no decision"), StateGated,
		Cause{Setting: `"` + canonical(f.project) + `"`, Value: "unset", Path: f.trustFile})

	f.write(f.userSettings, `{"defaultProjectTrust": "always"}`)
	assertState(t, find(t, f.audit(), byPath(project), "project under defaultProjectTrust always"), StateEnabled)
	f.write(f.userSettings, `{"defaultProjectTrust": "never"}`)
	assertState(t, find(t, f.audit(), byPath(project), "project under defaultProjectTrust never"), StateGated,
		Cause{Setting: "defaultProjectTrust", Value: "never", Path: f.userSettings})

	f.write(f.trustFile, `{"`+canonical(f.project)+`": "yes"}`)
	report := f.audit()
	if item := find(t, report, byPath(project), "project with an invalid trust store"); item.State != StateUnknown || report.Complete {
		t.Fatalf("state = %q complete=%v, want unknown and incomplete", item.State, report.Complete)
	}
}

func TestAuditPiMalformedSettingsKeepsSurvivingRows(t *testing.T) {
	f := newPiFixture(t)
	f.write(f.userSettings, `{"packages": [`)
	report := f.audit()

	if report.Complete {
		t.Fatal("report complete despite malformed settings")
	}
	if item := find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "surviving extension"); item.State != StateUnknown {
		t.Fatalf("extension with unreadable settings = %q, want unknown", item.State)
	}
}

func TestPiPatternsMatchLikePi(t *testing.T) {
	base := "/home/u/.pi/agent"
	path := "/home/u/.pi/agent/extensions/dir/a.ts"
	for _, test := range []struct {
		entries []string
		enabled bool
	}{
		{nil, true},
		{[]string{"!a.ts"}, false},
		{[]string{"!extensions/**"}, false},
		{[]string{"!/home/u/.pi/agent/extensions/dir/*.ts"}, false},
		{[]string{"!b.ts"}, true},
		{[]string{"!a.ts", "+extensions/dir/a.ts"}, true},
		{[]string{"!a.ts", "+./extensions/dir/a.ts"}, true},
		{[]string{"!a.ts", "+a.ts"}, false},
		{[]string{"+extensions/dir/a.ts", "-extensions/dir/a.ts"}, false},
		{[]string{"-/home/u/.pi/agent/extensions/dir/a.ts"}, false},
		{[]string{"-~/.pi/agent/extensions/dir/a.ts"}, false},
		{[]string{"extensions/other/*.ts"}, false},
		{[]string{"extensions/dir/*.ts"}, true},
		// Pi's minimatch does not match a glob with a leading "./" against
		// the relative path, so Pi 0.84.2 still loads the file.
		{[]string{"!./extensions/dir/a.ts"}, true},
	} {
		got := splitPiPatterns(test.entries, "/home/u").apply(path, base)
		if got.enabled != test.enabled {
			t.Errorf("apply(%q) enabled = %v, want %v (by %q)", test.entries, got.enabled, test.enabled, got.by)
		}
	}
}
