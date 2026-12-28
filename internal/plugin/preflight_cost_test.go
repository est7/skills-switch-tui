package plugin

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestPreflightCostDoesNotGrowWithCatalog holds the preflight to one walk up
// the parents of each config path. A walk ends at the root folder, and nothing
// else in an Apply looks at the root once per catalog entry, so the count of
// those looks must be the same for a small catalog and a large one. It was once
// a walk per config path and catalog entry: millions of calls, and 10 seconds
// for one plugin.
//
// Only the test log sees the calls, so the test runs itself with one.
func TestPreflightCostDoesNotGrowWithCatalog(t *testing.T) {
	const extraSkills = "PREFLIGHT_COST_EXTRA_SKILLS"
	if value := os.Getenv(extraSkills); value != "" {
		count, err := strconv.Atoi(value)
		if err != nil {
			t.Fatal(err)
		}
		f := newTestFixture(t)
		f.seedExistingClientConfigs()
		for index := range count {
			name := "extra-" + strconv.Itoa(index)
			f.writeFile(filepath.Join(f.layout.SkillsRoot(), "local", "shared", name, "SKILL.md"), "---\nname: "+name+"\ndescription: Not in the plugin\n---\n", 0o644)
		}
		f.reload()
		f.writePlugin("full-suite", fullSuiteManifest)
		if _, err := f.manager().Apply(ApplyRequest{PluginID: "full-suite", Enabled: true, DryRun: true}); err != nil {
			t.Fatal(err)
		}
		return
	}

	root := t.TempDir()
	for parent := filepath.Dir(root); parent != root; parent = filepath.Dir(root) {
		root = parent
	}
	looksAtRoot := func(count string) int {
		log := filepath.Join(t.TempDir(), "log")
		command := exec.Command(os.Args[0], "-test.run=^"+t.Name()+"$", "-test.testlogfile="+log)
		command.Env = append(os.Environ(), extraSkills+"="+count)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("Apply with %s extra skills: %v\n%s", count, err, output)
		}
		data, err := os.ReadFile(log)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(data), "\nstat "+root+"\n")
	}
	small, large := looksAtRoot("0"), looksAtRoot("10")
	if small == 0 {
		t.Fatal("the preflight did not walk up to the root folder at all")
	}
	if small != large {
		t.Fatalf("one Apply looked at %s %d times with a small catalog and %d times with 10 more skills in it", root, small, large)
	}
}
