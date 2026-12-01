package hooks

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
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

func TestAuditPiNpmInstallMustSatisfyTheConfiguredSpec(t *testing.T) {
	demo := func(f piFixture) string {
		root := filepath.Join(f.agentDir, "npm", "node_modules", "@scope", "demo")
		f.write(filepath.Join(root, "extensions", "demo.ts"), "export default () => {}\n")
		return root
	}
	for name, test := range map[string]struct {
		spec     string
		manifest *string
		loads    bool
	}{
		"exact match":                 {"npm:@scope/demo@2.0.0", strPtr(`{"version": "2.0.0"}`), true},
		"range match":                 {"npm:@scope/demo@^2.0.0", strPtr(`{"version": "2.3.1"}`), true},
		"no spec":                     {"npm:@scope/demo", strPtr(`{"version": "0.0.1"}`), true},
		"dist tag":                    {"npm:@scope/demo@latest", strPtr(`{"version": "9.9.9"}`), true},
		"older than exact":            {"npm:@scope/demo@2.0.0", strPtr(`{"version": "1.0.0"}`), false},
		"outside the range":           {"npm:@scope/demo@^2.0.0", strPtr(`{"version": "3.0.0"}`), false},
		"prerelease":                  {"npm:@scope/demo@^2.0.0", strPtr(`{"version": "2.1.0-beta.1"}`), false},
		"v-prefixed version":          {"npm:@scope/demo@<2.0.0", strPtr(`{"version": "v1.9.0"}`), true},
		"prerelease of another tuple": {"npm:@scope/demo@>=1.2.3-alpha <=1.3.0-rc", strPtr(`{"version": "1.2.5-beta"}`), false},
		"no version":                  {"npm:@scope/demo@2.0.0", strPtr(`{"name": "demo"}`), false},
		"malformed":                   {"npm:@scope/demo@2.0.0", strPtr(`{"version": `), false},
		"no package.json":             {"npm:@scope/demo@2.0.0", nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			f := newPiFixture(t)
			root := demo(f)
			if test.manifest != nil {
				f.write(filepath.Join(root, "package.json"), *test.manifest)
			}
			f.write(f.userSettings, `{"packages": ["`+test.spec+`"]}`)
			report := f.audit()

			extension := filepath.Join(root, "extensions", "demo.ts")
			source := sourceState(t, report, root)
			if test.loads {
				if source.State != SourceRead || !report.Complete {
					t.Fatalf("source = %+v complete=%v, want read", source, report.Complete)
				}
				find(t, report, byPath(extension), "extension of a satisfying install")
				return
			}
			if source.State != SourceError || source.Error == "" || report.Complete {
				t.Fatalf("source = %+v complete=%v, want an error", source, report.Complete)
			}
			absent(t, report, byPath(extension), "extension of an install Pi would replace")
			find(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "surviving user extension")
		})
	}
}

func strPtr(value string) *string { return &value }

func TestAuditPiFindsGitPackagesUnderTheirNativeCachePath(t *testing.T) {
	for _, source := range []string{
		"https://github.com/example/demo.git#v1",
		"https://github.com/example/demo@v1",
		"git:github.com/example/demo@v1",
		"git:github.com/example/demo#v1",
		"git:git@github.com:example/demo.git@main",
		"ssh://git@github.com/example/demo.git",
	} {
		t.Run(source, func(t *testing.T) {
			f := newPiFixture(t)
			root := filepath.Join(f.agentDir, "git", "github.com", "example", "demo")
			f.write(filepath.Join(root, "extensions", "demo.ts"), "export default () => {}\n")
			f.write(f.userSettings, `{"packages": ["`+source+`"]}`)
			report := f.audit()

			if !report.Complete {
				t.Fatalf("report incomplete: %+v", report.Sources)
			}
			item := find(t, report, byPath(filepath.Join(root, "extensions", "demo.ts")), "git package extension")
			if item.Source.Package != source {
				t.Fatalf("package = %q, want %q", item.Source.Package, source)
			}
		})
	}
}

func TestParsePiGitMatchesPi(t *testing.T) {
	for source, want := range map[string]string{
		"https://github.com/example/demo.git#v1": "github.com/example/demo",
		"git:example.org/team/repo#v1":           "example.org/team/repo#v1",
		"https://example.org/team/repo.git#v1":   "example.org/team/repo",
		"https://user@example.org/team/repo.git": "example.org/team/repo",
		"git:gitlab.com/g/sub/r@v1":              "gitlab.com/g/sub/r",
		"http://example.org:8080/t/r":            "example.org/t/r",
		"git:localhost/t/r":                      "localhost/t/r",
		"git:git@example.org:u/r#v2":             "example.org/u/r#v2",
		"git@github.com:u/r":                     "",
		"https://github.com/u":                   "",
		"git:a/b/c":                              "",
		"./local/pkg":                            "",
	} {
		parsed, ok := parsePiGit(source)
		got := ""
		if ok {
			got = parsed.host + "/" + parsed.path
		}
		if got != want {
			t.Errorf("parsePiGit(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestAuditPiHonoursIgnoreFilesWhileDiscovering(t *testing.T) {
	f := newPiFixture(t)
	f.write(filepath.Join(f.userExt, ".gitignore"), "ignored.ts\n# comment\n")
	f.write(filepath.Join(f.userExt, ".ignore"), "skipped/\n")
	f.write(filepath.Join(f.userExt, ".fdignore"), "*.js\n!kept.js\n")
	for _, name := range []string{"ignored.ts", "keep.ts", "drop.js", "kept.js", "skipped/index.ts"} {
		f.write(filepath.Join(f.userExt, name), "export default () => {}\n")
	}
	f.write(filepath.Join(f.home, "listed", ".gitignore"), "index.ts\n")
	f.write(filepath.Join(f.home, "listed", "index.ts"), "export default () => {}\n")
	f.write(f.userSettings, `{"extensions": ["~/listed"]}`)
	report := f.audit()

	find(t, report, byPath(filepath.Join(f.userExt, "keep.ts")), "extension no rule ignores")
	find(t, report, byPath(filepath.Join(f.userExt, "kept.js")), "extension a negated rule re-includes")
	absent(t, report, byPath(filepath.Join(f.userExt, "ignored.ts")), ".gitignore-d extension")
	absent(t, report, byPath(filepath.Join(f.userExt, "drop.js")), ".fdignore-d extension")
	absent(t, report, byPath(filepath.Join(f.userExt, "skipped", "index.ts")), "index of an .ignore-d directory")
	find(t, report, byPath(filepath.Join(f.home, "listed", "index.ts")), "index entry point a directory's own ignore file names")
}

func TestPiIgnoreMatchesPi(t *testing.T) {
	for _, test := range []struct {
		lines   string
		path    string
		dir     bool
		ignored bool
	}{
		{"ignored.ts", "ignored.ts", false, true},
		{"ignored.ts", "keep.ts", false, false},
		{"sub/", "sub", true, true},
		{"sub/", "sub", false, false},
		{"/x.ts", "x.ts", false, true},
		{"**/y.ts", "y.ts", false, true},
		{"*.ts\n!keep.ts", "keep.ts", false, false},
		{"*.ts\n!keep.ts", "drop.ts", false, true},
		{"a/b.ts", "b.ts", false, false},
		{"x.ts", "sub/x.ts", false, true},
		{"sub/*.ts", "sub/d/a.ts", false, false},
		{"sub", "sub/a.ts", false, true},
		{"x.ts ", "x.ts", false, true},
		{"#c", "#c", false, false},
		{`\#h.ts`, "#h.ts", false, true},
		{"d/\n!d/keep.ts", "d/keep.ts", false, true},
		{"UPPER.ts", "upper.ts", false, true},
		{"brace{1,2}.ts", "brace{1,2}.ts", false, true},
		{"brace{1,2}.ts", "brace1.ts", false, false},
		{"a/**/b.ts", "a/b.ts", false, true},
		{"a/**/b.ts", "a/x/y/b.ts", false, true},
		{"a/**", "a/x", false, true},
		{"a/**", "a", false, false},
		{"d/*", "d/e/x", false, true},
		{"[!a].ts", "b.ts", false, true},
		{"[!a].ts", "a.ts", false, false},
		{"[^a].ts", "b.ts", false, true},
		{"x?.ts", "x/.ts", false, false},
		{`\*.ts`, "*.ts", false, true},
		{`\*.ts`, "a.ts", false, false},
		{"a**b", "axyb", false, true},
		{"a**b", "ax/yb", false, false},
		{"[A-C].ts", "b.ts", false, true},
		{"*.JS", "x.js", false, true},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(test.lines+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		matcher := &piIgnore{}
		matcher.add(dir, "")
		if got := matcher.ignores(test.path, test.dir); got != test.ignored {
			t.Errorf("rules %q ignore %q (dir %v) = %v, want %v", test.lines, test.path, test.dir, got, test.ignored)
		}
	}
}

func TestAuditPiDiscoversTheRegistryUserHooksTarget(t *testing.T) {
	f := newPiFixture(t)
	target := filepath.Join(f.home, ".custom", "user-extensions")
	f.write(filepath.Join(target, "custom.ts"), "export default () => {}\n")
	settings := f.write(filepath.Join(f.home, ".custom", "settings.json"), `{"extensions": ["!skip.ts"]}`)
	f.write(filepath.Join(target, "skip.ts"), "export default () => {}\n")
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		client.Pi: {ID: client.Pi, UserHooksTarget: ".custom/user-extensions", UserHooksAdapter: client.UserHooksPiExtension},
	})
	if err != nil {
		t.Fatal(err)
	}
	report, err := Audit(Options{UserHome: f.home, Clients: registry, Only: []client.ID{client.Pi}})
	if err != nil {
		t.Fatal(err)
	}

	custom := find(t, report, byPath(filepath.Join(target, "custom.ts")), "extension in the registry target")
	assertState(t, custom, StateEnabled)
	assertState(t, find(t, report, byPath(filepath.Join(target, "skip.ts")), "extension the target's settings exclude"), StateDisabled,
		Cause{Setting: "extensions", Value: "!skip.ts", Path: settings})
	absent(t, report, byPath(filepath.Join(f.userExt, "magpie.ts")), "extension of the default directory")
}

func TestAuditPiMalformedPackageJSONIsASourceError(t *testing.T) {
	f := newPiFixture(t)
	manifest := f.write(filepath.Join(f.gitPackage, "package.json"), `{"pi": `)
	report := f.audit()

	if source := sourceState(t, report, manifest); source.State != SourceError || report.Complete {
		t.Fatalf("manifest source = %+v complete=%v, want an error", source, report.Complete)
	}
	find(t, report, byPath(filepath.Join(f.gitPackage, "extensions", "unlisted.ts")), "extension Pi finds by convention without a manifest")
}

// TestNpmSatisfiesMatchesNodeSemver pins node-semver 7 satisfies(version,
// range) answers, as Pi 0.84.2 calls it (Node REPL against the semver
// Pi ships).
func TestNpmSatisfiesMatchesNodeSemver(t *testing.T) {
	for _, test := range []struct {
		spec, installed string
		want            bool
	}{
		{">=1.2.3-alpha <=1.3.0-rc", "1.2.5-beta", false},
		{">=1.2.3-alpha <=1.3.0-rc", "1.2.3-beta", true},
		{"<2.0.0", "v1.9.0", true},
		{"<2.0.0", " 1.9.0 ", true},
		{"<2.0.0", "=1.9.0", false},
		{"<2.0.0", "1.9", false},
		{">=1.0.0", "V1.0.0", false},
		{"^1.2.3-beta.2", "1.2.4-beta", false},
		{"^1.2.3-beta.2", "1.2.3-beta.3", true},
		{"^1.2.3", "2.0.0-alpha", false},
		{"1.x || >=2.5.0-rc.1", "2.5.0-rc.2", true},
		{"1.x || >=2.5.0-rc.1", "2.6.0-rc.1", false},
		{"*", "1.0.0-pre", false},
		{"1.2.3 - 2.3.4", "2.3.4", true},
		{"~1.2.3-beta", "1.2.3-rc", true},
		{"^2.0.0", "2.3.1", true},
		{"2.0.0", "2.0.1", false},
	} {
		got, known := npmSatisfies(test.installed, test.spec)
		if !known || got != test.want {
			t.Errorf("npmSatisfies(%q, %q) = %v (known %v), want %v", test.installed, test.spec, got, known, test.want)
		}
	}
	if _, known := npmSatisfies("1.0.0", "latest"); known {
		t.Error("a dist tag is treated as a semver range")
	}
}

func TestParsePiGitReadsHostedShortcuts(t *testing.T) {
	for source, want := range map[string]string{
		"git:github:example/demo#v1": "github.com/example/demo",
		"git:gitlab:g/r@v2":          "gitlab.com/g/r",
		"git:bitbucket:u/r":          "bitbucket.org/u/r",
		"git:GitHub.com/u/r":         "github.com/u/r",
		"github:example/demo":        "",
	} {
		parsed, ok := parsePiGit(source)
		got := ""
		if ok {
			got = parsed.host + "/" + parsed.path
		}
		if got != want {
			t.Errorf("parsePiGit(%q) = %q, want %q", source, got, want)
		}
	}
}

func TestAuditPiIgnoreFilesAreCaseInsensitiveAndBraceLiteral(t *testing.T) {
	f := newPiFixture(t)
	dir := filepath.Join(f.home, "pi-ext")
	f.write(filepath.Join(dir, ".gitignore"), "UPPER.ts\nbrace{1,2}.ts\n")
	for _, name := range []string{"upper.ts", "brace{1,2}.ts", "brace1.ts", "keep.ts"} {
		f.write(filepath.Join(dir, name), "export default () => {}\n")
	}
	f.write(f.userSettings, `{"extensions": ["~/pi-ext"]}`)
	report := f.audit()

	var found []string
	for _, item := range report.Items {
		if filepath.Dir(item.Source.Path) == dir {
			found = append(found, filepath.Base(item.Source.Path))
		}
	}
	sort.Strings(found)
	if want := []string{"brace1.ts", "keep.ts"}; !reflect.DeepEqual(found, want) {
		t.Fatalf("extensions = %v, want %v (Pi 0.84.2 with ignore defaults)", found, want)
	}
}

func TestAuditPiIgnoreFilesMatchNonASCIINames(t *testing.T) {
	f := newPiFixture(t)
	f.write(filepath.Join(f.userExt, ".gitignore"), "旧版.ts\n\\é*.ts\n")
	for _, name := range []string{"旧版.ts", "保留.ts", "étape.ts"} {
		f.write(filepath.Join(f.userExt, name), "export default () => {}\n")
	}
	report := f.audit()

	find(t, report, byPath(filepath.Join(f.userExt, "保留.ts")), "extension no rule ignores")
	absent(t, report, byPath(filepath.Join(f.userExt, "旧版.ts")), "extension a non-ASCII rule ignores")
	absent(t, report, byPath(filepath.Join(f.userExt, "étape.ts")), "extension an escaped non-ASCII rule ignores")
}
