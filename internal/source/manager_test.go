package source

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/catalog"
	"github.com/est7/skills-switch-tui/internal/client"
)

func TestUpdateHardResetsReadOnlySourceBeforeInspectingAndUpdating(t *testing.T) {
	agentsRoot := t.TempDir()
	target := filepath.Join(agentsRoot, "sources", "vendor", "shared", "modified")
	git := &recordingGit{responses: map[string]string{
		target + "|reset --hard HEAD":                "HEAD is now at aaaaaaaa current\n",
		target + "|clean -ffdx":                      "Removing local-only/\n",
		target + "|rev-parse HEAD":                   "aaaaaaaa\n",
		target + "|ls-remote origin refs/heads/main": "bbbbbbbb\trefs/heads/main\n",

		target + "|rev-parse --is-shallow-repository":      "false\n",
		target + "|fetch --no-tags origin refs/heads/main": "",
		target + "|reset --hard bbbbbbbb":                  "HEAD is now at bbbbbbbb remote\n",
		target + "|rev-parse --verify HEAD":                "bbbbbbbb\n",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "sources"), Git: git}
	sources := []catalog.Source{{ID: "vendor-shared/modified", Kind: catalog.SourceVendor, Scope: "shared", Path: target, Branch: "main"}}

	results, err := manager.Update(context.Background(), sources, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].SourceID != "vendor-shared/modified" {
		t.Fatalf("Update() results = %#v, want the updated source", results)
	}
	if len(git.calls) < 7 || git.calls[0] != "reset --hard HEAD" || git.calls[1] != "clean -ffdx" || git.calls[2] != "rev-parse HEAD" {
		t.Fatalf("Update() did not clean the read-only checkout before inspection: %v", git.calls)
	}
	if !git.called("rev-parse --is-shallow-repository") ||
		!git.called("fetch --no-tags origin refs/heads/main") ||
		!git.called("reset --hard bbbbbbbb") {
		t.Fatalf("Update() did not update the reset source; calls = %v", git.calls)
	}
	if git.called("status --porcelain") {
		t.Fatalf("Update() still treats local modifications as a blocking state: %v", git.calls)
	}
}

func TestUpdateContinuesAfterResetFailureAndIdentifiesRepository(t *testing.T) {
	agentsRoot := t.TempDir()
	brokenPath := filepath.Join(agentsRoot, "sources", "vendor", "shared", "broken")
	cleanPath := filepath.Join(agentsRoot, "sources", "vendor", "shared", "clean")
	git := &recordingGit{responses: map[string]string{
		cleanPath + "|reset --hard HEAD":                "HEAD is now at aaaaaaaa current\n",
		cleanPath + "|clean -ffdx":                      "",
		cleanPath + "|rev-parse HEAD":                   "aaaaaaaa\n",
		cleanPath + "|ls-remote origin refs/heads/main": "aaaaaaaa\trefs/heads/main\n",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "sources"), Git: git}

	results, err := manager.Update(context.Background(), []catalog.Source{{
		ID: "vendor-shared/broken", Kind: catalog.SourceVendor, Scope: "shared", Path: brokenPath, Branch: "main",
	}, {
		ID: "vendor-shared/clean", Kind: catalog.SourceVendor, Scope: "shared", Path: cleanPath, Branch: "main",
	}}, false)
	if err == nil {
		t.Fatal("Update() succeeded despite reset failure")
	}
	if len(results) != 1 || results[0].SourceID != "vendor-shared/clean" {
		t.Fatalf("Update() results = %#v, want the independent clean source", results)
	}
	for _, fragment := range []string{"vendor-shared/broken", brokenPath, "reset read-only checkout", "unexpected git call"} {
		if !strings.Contains(err.Error(), fragment) {
			t.Fatalf("Update() error %q does not contain %q", err, fragment)
		}
	}
}

func TestUpdateDryRunDoesNotResetReadOnlySource(t *testing.T) {
	agentsRoot := t.TempDir()
	target := filepath.Join(agentsRoot, "sources", "vendor", "shared", "preview")
	git := &recordingGit{responses: map[string]string{
		target + "|rev-parse HEAD":                   "aaaaaaaa\n",
		target + "|ls-remote origin refs/heads/main": "bbbbbbbb\trefs/heads/main\n",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "sources"), Git: git}

	if _, err := manager.Update(context.Background(), []catalog.Source{{
		ID: "vendor-shared/preview", Kind: catalog.SourceVendor, Scope: "shared", Path: target, Branch: "main",
	}}, true); err != nil {
		t.Fatal(err)
	}
	if git.called("reset --hard HEAD") {
		t.Fatalf("dry-run mutated the source: %v", git.calls)
	}
}

func TestUpdateInitializesConfiguredMissingCheckoutBeforeReset(t *testing.T) {
	repositoryRoot := t.TempDir()
	sourcesRoot := filepath.Join(repositoryRoot, "resources", "skills")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "missing")
	git := &recordingGit{responses: map[string]string{
		repositoryRoot + "|submodule update --init -- resources/skills/vendor/shared/missing": "",
		target + "|reset --hard HEAD":                "",
		target + "|clean -ffdx":                      "",
		target + "|rev-parse HEAD":                   "aaaaaaaa\n",
		target + "|ls-remote origin refs/heads/main": "aaaaaaaa\trefs/heads/main\n",
	}}
	manager := Manager{RepositoryRoot: repositoryRoot, SkillsRoot: sourcesRoot, Git: git}
	selected := catalog.Source{
		ID: "vendor-shared/missing", Kind: catalog.SourceVendor, Scope: "shared", Path: target, Branch: "main",
		Availability: catalog.SourceCheckoutMissing,
	}

	results, err := manager.Update(context.Background(), []catalog.Source{selected}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Changed {
		t.Fatalf("results = %#v", results)
	}
	if len(git.calls) < 3 || git.calls[0] != "submodule update --init -- resources/skills/vendor/shared/missing" || git.calls[1] != "reset --hard HEAD" {
		t.Fatalf("missing checkout was not initialized before reset: %v", git.calls)
	}
}

func TestRemoveSubmoduleGitdirRejectsPathOutsideCommonModules(t *testing.T) {
	repositoryRoot := t.TempDir()
	outside := filepath.Join(t.TempDir(), "must-survive")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	git := &recordingGit{responses: map[string]string{
		repositoryRoot + "|rev-parse --git-path modules/resources/skills/vendor/shared/repo": outside,
		repositoryRoot + "|rev-parse --git-common-dir":                                       ".git",
	}}
	manager := Manager{RepositoryRoot: repositoryRoot, Git: git}
	err := manager.removeSubmoduleGitdir(context.Background(), repositoryRoot, "resources/skills/vendor/shared/repo")
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("cleanup error = %v, want containment rejection", err)
	}
	if _, statErr := os.Stat(outside); statErr != nil {
		t.Fatalf("outside path was removed: %v", statErr)
	}
}

func TestUpdateRecomputesDerivedSparsePathsAfterManifestChanges(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "changing")
	writeSourceSkill(t, filepath.Join(target, "skills", "old"))
	writeSourceFile(t, filepath.Join(target, ".claude-plugin", "plugin.json"), `{
  "name": "changing",
  "skills": ["./skills/old"]
}`)
	git := &recordingGit{responses: map[string]string{
		target + "|reset --hard HEAD":                "HEAD is now at aaaaaaaa current\n",
		target + "|clean -ffdx":                      "",
		target + "|rev-parse HEAD":                   "aaaaaaaa\n",
		target + "|ls-remote origin refs/heads/main": "bbbbbbbb\trefs/heads/main\n",

		target + "|rev-parse --is-shallow-repository":             "false\n",
		target + "|fetch --no-tags origin refs/heads/main":        "",
		target + "|reset --hard bbbbbbbb":                         "",
		target + "|rev-parse --verify HEAD":                       "bbbbbbbb\n",
		target + "|sparse-checkout disable":                       "",
		target + "|sparse-checkout init --cone":                   "",
		target + "|sparse-checkout set .claude-plugin skills/new": "",
	}}
	git.onCall = func(key string) {
		if !strings.Contains(key, "|reset --hard bbbbbbbb") {
			return
		}
		writeSourceSkill(t, filepath.Join(target, "skills", "new"))
		writeSourceFile(t, filepath.Join(target, ".claude-plugin", "plugin.json"), `{
  "name": "changing",
  "skills": ["./skills/new"]
}`)
	}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}
	sources := []catalog.Source{{
		ID:     "vendor-shared/changing",
		Kind:   catalog.SourceVendor,
		Scope:  "shared",
		Path:   target,
		Branch: "main",
		DiscoveryPriority: []catalog.DiscoveryStrategy{
			catalog.DiscoveryClaudePlugin,
			catalog.DiscoverySkillsDir,
		},
	}}

	if _, err := manager.Update(context.Background(), sources, false); err != nil {
		t.Fatal(err)
	}
	var recomputed bool
	for _, call := range git.calls {
		if call == "sparse-checkout set .claude-plugin skills/new" {
			recomputed = true
		}
	}
	if !recomputed {
		t.Fatalf("Update() did not apply manifest-derived sparse paths: %v", git.calls)
	}
}

func TestAddRejectsUnknownClientScopeBeforeGitMutation(t *testing.T) {
	agentsRoot := t.TempDir()
	git := &recordingGit{responses: map[string]string{}}
	manager := Manager{
		RepositoryRoot: agentsRoot,
		SkillsRoot:     filepath.Join(agentsRoot, "sources"),
		Git:            git,
		Clients:        client.DefaultRegistry(),
	}

	err := manager.Add(context.Background(), AddRequest{
		Name:  "pi-tools",
		URL:   "https://example.invalid/pi-tools.git",
		Scope: "cursor",
	})
	if err == nil || !strings.Contains(err.Error(), `unknown client "cursor"`) {
		t.Fatalf("Add() error = %v, want unknown client rejection", err)
	}
	if len(git.calls) != 0 {
		t.Fatalf("Add() called git before client validation: %v", git.calls)
	}
}

func TestRemoveRejectsDirtyVendorBeforeGitMutation(t *testing.T) {
	agentsRoot := t.TempDir()
	target := filepath.Join(agentsRoot, "resources", "skills", "vendor", "shared", "dirty")
	git := &recordingGit{responses: map[string]string{
		agentsRoot + "|ls-files --stage -- resources/skills/vendor/shared/dirty": "160000 0000000000000000000000000000000000000000 0\tresources/skills/vendor/shared/dirty\n",
		target + "|status --porcelain":                                           " M SKILL.md\n",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "resources", "skills"), Git: git}

	err := manager.Remove(context.Background(), catalog.Source{
		ID: "vendor-shared/dirty", Kind: catalog.SourceVendor, Scope: "shared", Path: target,
	})
	var dirty *DirtyError
	if !errors.As(err, &dirty) {
		t.Fatalf("Remove() error = %v, want DirtyError", err)
	}
	for _, call := range git.calls {
		if strings.HasPrefix(call, "rm ") {
			t.Fatalf("dirty remove mutated git: %v", git.calls)
		}
	}
	if !git.called("status --porcelain") {
		t.Fatalf("dirty remove skipped the status guard: %v", git.calls)
	}
}

func TestRemoveUsesGitRMAndUnregistersCatalogPolicy(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "resources", "skills")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "clean")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	config := "version: 1\nsources:\n  vendor-shared/clean:\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	git := &recordingGit{responses: map[string]string{
		agentsRoot + "|ls-files --stage -- resources/skills/vendor/shared/clean":          "160000 0000000000000000000000000000000000000000 0\tresources/skills/vendor/shared/clean\n",
		target + "|status --porcelain":                                                    "",
		agentsRoot + "|rm -f -- resources/skills/vendor/shared/clean":                     "",
		agentsRoot + "|rev-parse --git-path modules/resources/skills/vendor/shared/clean": ".git/modules/resources/skills/vendor/shared/clean",
		agentsRoot + "|rev-parse --git-common-dir":                                        ".git",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	if err := manager.Remove(context.Background(), catalog.Source{
		ID: "vendor-shared/clean", Kind: catalog.SourceVendor, Scope: "shared", Path: target,
	}); err != nil {
		t.Fatal(err)
	}
	if !git.called("rm -f -- resources/skills/vendor/shared/clean") {
		t.Fatalf("unexpected remove calls: %v", git.calls)
	}
	updated, err := os.ReadFile(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(updated), "vendor-shared/clean") {
		t.Fatalf("catalog policy was not removed:\n%s", updated)
	}
}

func addShallowSubmoduleResponses(responses map[string]string, repositoryRoot, branch, url, relativePath string) map[string]string {
	responses[repositoryRoot+"|rev-parse --git-path modules/"+relativePath] = ".git/modules/" + relativePath
	responses[repositoryRoot+"|rev-parse --git-common-dir"] = ".git"
	responses[repositoryRoot+"|clone --depth 1 --branch "+branch+" --single-branch -- "+url+" "+relativePath] = ""
	responses[repositoryRoot+"|submodule add -b "+branch+" -- "+url+" "+relativePath] = ""
	responses[repositoryRoot+"|submodule absorbgitdirs -- "+relativePath] = ""
	responses[repositoryRoot+"|config --file .gitmodules submodule."+relativePath+".shallow true"] = ""
	responses[repositoryRoot+"|add -- .gitmodules"] = ""
	return responses
}

func TestAddRegistersMainTrackingSparseSubmodule(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		target + "|sparse-checkout init --cone": "",
		target + "|sparse-checkout set skills":  "",
	}, agentsRoot, "main", "https://github.com/max-sixty/worktrunk.git", "sources/vendor/shared/worktrunk")}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	if err := manager.Add(context.Background(), AddRequest{
		Name:        "worktrunk",
		URL:         "https://github.com/max-sixty/worktrunk.git",
		Branch:      "main",
		SparsePaths: []string{"skills"},
	}); err != nil {
		t.Fatal(err)
	}
	if !git.called("clone --depth 1 --branch main --single-branch -- https://github.com/max-sixty/worktrunk.git sources/vendor/shared/worktrunk") {
		t.Fatalf("Add() did not shallow-clone the repository: %v", git.calls)
	}
	if !git.called("config --file .gitmodules submodule.sources/vendor/shared/worktrunk.shallow true") ||
		!git.called("add -- .gitmodules") {
		t.Fatalf("Add() did not persist and stage shallow=true in .gitmodules: %v", git.calls)
	}
	config, err := os.ReadFile(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"vendor-shared/worktrunk", "branch: main", "- skills"} {
		if !strings.Contains(string(config), fragment) {
			t.Fatalf("catalog config does not contain %q:\n%s", fragment, config)
		}
	}
}

func TestAddDerivesRepositoryRootForNestedResourceCatalog(t *testing.T) {
	repositoryRoot := t.TempDir()
	sourcesRoot := filepath.Join(repositoryRoot, "resources", "skills")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "worktrunk")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		sourcesRoot + "|rev-parse --show-toplevel": repositoryRoot + "\n",
		target + "|sparse-checkout init --cone":    "",
		target + "|sparse-checkout set skills":     "",
	}, repositoryRoot, "main", "https://github.com/max-sixty/worktrunk.git", "resources/skills/vendor/shared/worktrunk")}
	git.onCall = func(key string) {
		if strings.Contains(key, "|clone ") {
			writeSourceSkill(t, filepath.Join(target, "skills", "worktrunk"))
		}
	}
	manager := Manager{SkillsRoot: sourcesRoot, Git: git, Clients: client.DefaultRegistry()}

	if err := manager.Add(context.Background(), AddRequest{
		Name:        "worktrunk",
		URL:         "https://github.com/max-sixty/worktrunk.git",
		SparsePaths: []string{"skills"},
	}); err != nil {
		t.Fatal(err)
	}
}

func TestAddDerivesSparseCheckoutFromDiscoveryPriority(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "mattpocock-skills")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		target + "|sparse-checkout init --cone":                          "",
		target + "|sparse-checkout set .claude-plugin skills/registered": "",
	}, agentsRoot, "main", "https://github.com/mattpocock/skills.git", "sources/vendor/shared/mattpocock-skills")}
	git.onCall = func(key string) {
		if !strings.Contains(key, "|clone ") {
			return
		}
		writeSourceSkill(t, filepath.Join(target, "skills", "registered"))
		writeSourceSkill(t, filepath.Join(target, "skills", "unregistered"))
		writeSourceFile(t, filepath.Join(target, ".claude-plugin", "plugin.json"), `{
  "name": "mattpocock-skills",
  "skills": ["./skills/registered"]
}`)
	}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	if err := manager.Add(context.Background(), AddRequest{
		Name:   "mattpocock-skills",
		URL:    "https://github.com/mattpocock/skills.git",
		Branch: "main",
		DiscoveryPriority: []catalog.DiscoveryStrategy{
			catalog.DiscoveryClaudePlugin,
			catalog.DiscoverySkillsDir,
		},
	}); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"discoveryPriority:", "- claude-plugin", "- skills-dir"} {
		if !strings.Contains(string(config), fragment) {
			t.Fatalf("catalog config does not contain %q:\n%s", fragment, config)
		}
	}
}

func TestAddRegistersExplicitSkillPathsAndChecksOutOnlyThosePaths(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "spellbook")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		target + "|sparse-checkout init --cone":               "",
		target + "|sparse-checkout set skills/codebase-audit": "",
	}, agentsRoot, "main", "https://github.com/majiayu000/spellbook.git", "sources/vendor/shared/spellbook")}
	git.onCall = func(key string) {
		if strings.Contains(key, "|clone ") {
			writeSourceSkill(t, filepath.Join(target, "skills", "codebase-audit"))
		}
	}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	if err := manager.Add(context.Background(), AddRequest{
		Name:       "spellbook",
		URL:        "https://github.com/majiayu000/spellbook.git",
		Branch:     "main",
		SkillPaths: []string{"skills/codebase-audit"},
	}); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"skillPaths:", "- skills/codebase-audit"} {
		if !strings.Contains(string(config), fragment) {
			t.Fatalf("catalog config does not contain %q:\n%s", fragment, config)
		}
	}
}

func TestAddAcceptsContainerSkillPathPointingAtAPluginDir(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "android-cc-plugin")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		target + "|sparse-checkout init --cone":                     "",
		target + "|sparse-checkout set plugins/android-debug-tools": "",
	}, agentsRoot, "main", "ssh://git@host:1022/lihang/android-cc-plugin.git", "sources/vendor/shared/android-cc-plugin")}
	git.onCall = func(key string) {
		if strings.Contains(key, "|clone ") {
			// A tree URL points at a plugin directory, not a leaf skill.
			writeSourceSkill(t, filepath.Join(target, "plugins", "android-debug-tools", "skills", "adb-logcat"))
			writeSourceFile(t, filepath.Join(target, "plugins", "android-debug-tools", ".claude-plugin", "plugin.json"), `{"name":"android-debug-tools"}`)
		}
	}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	if err := manager.Add(context.Background(), AddRequest{
		Name:       "android-cc-plugin",
		URL:        "ssh://git@host:1022/lihang/android-cc-plugin.git",
		Branch:     "main",
		SkillPaths: []string{"plugins/android-debug-tools"},
	}); err != nil {
		t.Fatalf("Add with a container skill path: %v", err)
	}
	config, err := os.ReadFile(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, fragment := range []string{"skillPaths:", "- plugins/android-debug-tools"} {
		if !strings.Contains(string(config), fragment) {
			t.Fatalf("catalog config does not contain %q:\n%s", fragment, config)
		}
	}
}

func TestAddRejectsExistingCatalogPolicyBeforeGitMutation(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	if err := os.MkdirAll(sourcesRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	config := "version: 1\nsources:\n  vendor-shared/worktrunk:\n    branch: main\n"
	if err := os.WriteFile(filepath.Join(sourcesRoot, "catalog.yaml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	git := &recordingGit{responses: map[string]string{}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	err := manager.Add(context.Background(), AddRequest{Name: "worktrunk", URL: "https://example.invalid/worktrunk.git"})
	if err == nil {
		t.Fatal("Add() accepted an existing source policy")
	}
	if len(git.calls) != 0 {
		t.Fatalf("Add() called git before catalog preflight: %v", git.calls)
	}
}

func TestAddRollsBackSubmoduleWhenDiscoveryFails(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "resources", "skills")
	target := filepath.Join(sourcesRoot, "vendor", "shared", "empty")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		agentsRoot + "|ls-files --stage -- resources/skills/vendor/shared/empty": "160000 0000000000000000000000000000000000000000 0\tresources/skills/vendor/shared/empty\n",
		agentsRoot + "|rm -f -- resources/skills/vendor/shared/empty":            "",
	}, agentsRoot, "main", "https://example.invalid/empty.git", "resources/skills/vendor/shared/empty")}
	git.onCall = func(key string) {
		if strings.Contains(key, "|clone ") {
			if err := os.MkdirAll(target, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git, Clients: client.DefaultRegistry()}

	err := manager.Add(context.Background(), AddRequest{
		Name: "empty", URL: "https://example.invalid/empty.git", SparsePaths: []string{"skills"},
	})
	if err == nil {
		t.Fatal("empty source unexpectedly succeeded")
	}
	if !git.called("rm -f -- resources/skills/vendor/shared/empty") {
		t.Fatalf("failed add did not roll back submodule: %v", git.calls)
	}
}

func TestAddRegistersClientScopedVendorSource(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "sources")
	target := filepath.Join(sourcesRoot, "vendor", "pi", "pi-tools")
	git := &recordingGit{responses: addShallowSubmoduleResponses(map[string]string{
		target + "|sparse-checkout init --cone": "",
		target + "|sparse-checkout set skills":  "",
	}, agentsRoot, "main", "https://example.invalid/pi-tools.git", "sources/vendor/pi/pi-tools")}
	git.onCall = func(key string) {
		if strings.Contains(key, "|clone ") {
			writeSourceSkill(t, filepath.Join(target, "skills", "pi-tool"))
		}
	}
	registry, err := client.NewRegistry(map[client.ID]client.Definition{
		"pi": {ProjectSkillsDir: ".pi/skills"},
	})
	if err != nil {
		t.Fatal(err)
	}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git, Clients: registry}

	if err := manager.Add(context.Background(), AddRequest{
		Name:   "pi-tools",
		URL:    "https://example.invalid/pi-tools.git",
		Branch: "main",
		Scope:  "pi",
	}); err != nil {
		t.Fatal(err)
	}
	config, err := os.ReadFile(filepath.Join(sourcesRoot, "catalog.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(config), "vendor-pi-only/pi-tools") {
		t.Fatalf("catalog config omitted scoped logical source id:\n%s", config)
	}
}

func TestUpdateFetchesShallowSubmoduleWithDepthOne(t *testing.T) {
	agentsRoot := t.TempDir()
	target := filepath.Join(agentsRoot, "sources", "vendor", "shared", "shallow")
	git := &recordingGit{responses: map[string]string{
		target + "|reset --hard HEAD":                                "HEAD is now at aaaaaaaa current\n",
		target + "|clean -ffdx":                                      "",
		target + "|rev-parse HEAD":                                   "aaaaaaaa\n",
		target + "|ls-remote origin refs/heads/main":                 "bbbbbbbb\trefs/heads/main\n",
		target + "|rev-parse --is-shallow-repository":                "true\n",
		target + "|fetch --no-tags --depth 1 origin refs/heads/main": "",
		target + "|reset --hard bbbbbbbb":                            "",
		target + "|rev-parse --verify HEAD":                          "bbbbbbbb\n",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "sources"), Git: git}

	results, err := manager.Update(context.Background(), []catalog.Source{{
		ID: "vendor-shared/shallow", Kind: catalog.SourceVendor, Scope: "shared", Path: target, Branch: "main",
	}}, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].Changed {
		t.Fatalf("Update() results = %#v, want one changed source", results)
	}
	if !git.called("fetch --no-tags --depth 1 origin refs/heads/main") {
		t.Fatalf("Update() did not fetch shallow submodule with --depth 1: %v", git.calls)
	}
}

func TestUpdateFailsWhenShallowStateInspectionFails(t *testing.T) {
	agentsRoot := t.TempDir()
	target := filepath.Join(agentsRoot, "sources", "vendor", "shared", "broken-shallow")
	git := &recordingGit{responses: map[string]string{
		target + "|reset --hard HEAD":                 "",
		target + "|clean -ffdx":                       "",
		target + "|rev-parse HEAD":                    "aaaaaaaa\n",
		target + "|ls-remote origin refs/heads/main":  "bbbbbbbb\trefs/heads/main\n",
		target + "|rev-parse --is-shallow-repository": "unexpected\n",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "sources"), Git: git}

	results, err := manager.Update(context.Background(), []catalog.Source{{
		ID: "vendor-shared/broken-shallow", Kind: catalog.SourceVendor, Scope: "shared", Path: target, Branch: "main",
	}}, false)
	if err == nil || !strings.Contains(err.Error(), "inspect shallow state") {
		t.Fatalf("Update() error = %v, want inspect shallow state failure", err)
	}
	if len(results) != 0 {
		t.Fatalf("Update() results = %#v, want none when shallow inspection fails", results)
	}
}

func TestAddRejectsExistingSubmoduleGitdirBeforeClone(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "resources", "skills")
	rel := "resources/skills/vendor/shared/stale"
	existingGitdir := filepath.Join(agentsRoot, ".git", "modules", filepath.FromSlash(rel))
	if err := os.MkdirAll(existingGitdir, 0o755); err != nil {
		t.Fatal(err)
	}
	git := &recordingGit{responses: map[string]string{
		agentsRoot + "|rev-parse --git-path modules/" + rel: ".git/modules/" + rel,
		agentsRoot + "|rev-parse --git-common-dir":          ".git",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	err := manager.Add(context.Background(), AddRequest{Name: "stale", URL: "https://example.invalid/stale.git"})
	if err == nil || !strings.Contains(err.Error(), "submodule gitdir already exists") {
		t.Fatalf("Add() error = %v, want existing submodule gitdir rejection", err)
	}
	for _, call := range git.calls {
		if strings.HasPrefix(call, "clone ") {
			t.Fatalf("Add() cloned despite pre-existing submodule gitdir: %v", git.calls)
		}
	}
	if _, statErr := os.Stat(existingGitdir); statErr != nil {
		t.Fatalf("preflight failure disturbed pre-existing gitdir: %v", statErr)
	}
}

func TestAddRollbackUnsetsUnstagedShallowConfigBeforeRemovingSubmodule(t *testing.T) {
	agentsRoot := t.TempDir()
	sourcesRoot := filepath.Join(agentsRoot, "resources", "skills")
	rel := "resources/skills/vendor/shared/unstage"
	git := &recordingGit{responses: map[string]string{
		agentsRoot + "|rev-parse --git-path modules/" + rel:                                                   ".git/modules/" + rel,
		agentsRoot + "|rev-parse --git-common-dir":                                                            ".git",
		agentsRoot + "|clone --depth 1 --branch main --single-branch -- https://example.invalid/u.git " + rel: "",
		agentsRoot + "|submodule add -b main -- https://example.invalid/u.git " + rel:                         "",
		agentsRoot + "|submodule absorbgitdirs -- " + rel:                                                     "",
		agentsRoot + "|config --file .gitmodules submodule." + rel + ".shallow true":                          "",
		// `add -- .gitmodules` is deliberately omitted so it fails and triggers rollback.
		agentsRoot + "|config --file .gitmodules --unset submodule." + rel + ".shallow": "",
		agentsRoot + "|ls-files --stage -- " + rel:                                      "160000 0000000000000000000000000000000000000000 0\t" + rel + "\n",
		agentsRoot + "|rm -f -- " + rel:                                                 "",
	}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: sourcesRoot, Git: git}

	err := manager.Add(context.Background(), AddRequest{Name: "unstage", URL: "https://example.invalid/u.git"})
	if err == nil {
		t.Fatal("Add() succeeded despite failing to stage .gitmodules")
	}
	unsetIdx, rmIdx := -1, -1
	for i, call := range git.calls {
		if call == "config --file .gitmodules --unset submodule."+rel+".shallow" {
			unsetIdx = i
		}
		if call == "rm -f -- "+rel {
			rmIdx = i
		}
	}
	if unsetIdx < 0 || rmIdx < 0 || unsetIdx > rmIdx {
		t.Fatalf("rollback did not unset unstaged shallow config before git rm: %v", git.calls)
	}
}

func TestAddRejectsFlagLikeBranchName(t *testing.T) {
	agentsRoot := t.TempDir()
	git := &recordingGit{responses: map[string]string{}}
	manager := Manager{RepositoryRoot: agentsRoot, SkillsRoot: filepath.Join(agentsRoot, "sources"), Git: git}

	err := manager.Add(context.Background(), AddRequest{
		Name:   "repo",
		URL:    "https://example.invalid/repo.git",
		Branch: "--upload-pack=evil",
	})
	if err == nil || !strings.Contains(err.Error(), "invalid branch name") {
		t.Fatalf("Add() error = %v, want invalid branch name rejection", err)
	}
	if len(git.calls) != 0 {
		t.Fatalf("Add() called git with invalid branch name: %v", git.calls)
	}
}

type recordingGit struct {
	responses map[string]string
	calls     []string
	onCall    func(key string)
}

func (g *recordingGit) called(expected string) bool {
	for _, call := range g.calls {
		if call == expected {
			return true
		}
	}
	return false
}

func (g *recordingGit) Output(_ context.Context, directory string, arguments ...string) ([]byte, error) {
	key := directory + "|" + strings.Join(arguments, " ")
	g.calls = append(g.calls, strings.Join(arguments, " "))
	if g.onCall != nil {
		g.onCall(key)
	}
	response, ok := g.responses[key]
	if !ok {
		return nil, errors.New("unexpected git call: " + key)
	}
	return []byte(response), nil
}

func writeSourceSkill(t *testing.T, directory string) {
	t.Helper()
	writeSourceFile(t, filepath.Join(directory, "SKILL.md"), "---\nname: "+filepath.Base(directory)+"\ndescription: test\n---\n")
}

func writeSourceFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCanonicalRemoteIdentity(t *testing.T) {
	// Same repository across scheme, credentials, and .git suffix.
	same := [][2]string{
		{"https://github.com/owner/repo.git", "https://github.com/owner/repo"},
		{"https://GitHub.com/owner/repo.git", "https://github.com/owner/repo.git"},
		{"git@github.com:owner/repo.git", "https://github.com/owner/repo"},
		{"github.com:owner/repo.git", "https://github.com/owner/repo"},
		{"ssh://git@github.com:22/owner/repo.git", "https://github.com/owner/repo"},
		{"https://token@github.com/owner/repo.git", "https://github.com/owner/repo"},
		{"file:///tmp/mirrors/owner/repo.git", "/tmp/mirrors/owner/repo.git"},
		// Git ignores a file URL's authority and clones the local path, so an
		// authority cannot make two identities out of one repository.
		{"file://server-a/tmp/mirrors/owner/repo.git", "/tmp/mirrors/owner/repo.git"},
		{"file://server-a/tmp/mirrors/owner/repo.git", "file://server-b/tmp/mirrors/owner/repo.git"},
		{"ssh://git@[2001:db8::1]:22/o/r.git", "git@[2001:db8::1]:o/r.git"},
	}
	for _, pair := range same {
		left, right := canonicalRemote(pair[0]), canonicalRemote(pair[1])
		if left == "" || left != right {
			t.Errorf("canonicalRemote(%q) = %q, canonicalRemote(%q) = %q; want one identity", pair[0], left, pair[1], right)
		}
	}
	// Distinct repositories that must never be collapsed into one identity.
	distinct := [][2]string{
		{"ssh://git@host:2222/o/r.git", "ssh://git@host:2200/o/r.git"},
		{"https://github.com/owner/Repo.git", "https://github.com/owner/repo.git"},
		{"https://github.com/owner/repo.git", "https://gitlab.com/owner/repo.git"},
		{"https://github.com/owner/one.git", "https://github.com/owner/two.git"},
		// A local path keeps .git: two directories, not one repository written
		// two ways.
		{"/tmp/mirrors/repo.git", "/tmp/mirrors/repo"},
		// An IPv6 literal must keep its brackets, or a host/port pair and a
		// longer address read as the same server.
		{"ssh://git@[2001:db8::1]:2222/o/r.git", "ssh://git@[2001:db8::1:2222]:22/o/r.git"},
	}
	for _, pair := range distinct {
		left, right := canonicalRemote(pair[0]), canonicalRemote(pair[1])
		if left == right {
			t.Errorf("canonicalRemote(%q) and canonicalRemote(%q) both = %q; want distinct identities", pair[0], pair[1], left)
		}
	}
	for _, empty := range []string{"", "   ", "https://github.com/"} {
		if identity := canonicalRemote(empty); identity != "" {
			t.Errorf("canonicalRemote(%q) = %q, want no identity", empty, identity)
		}
	}
}
