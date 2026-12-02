package hooks

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/est7/skills-switch-tui/internal/client"
)

func boolPtr(v bool) *bool { return &v }

func TestSavePolicyRoundTripIdempotentAndNeverTouchesClientConfigs(t *testing.T) {
	f := newFourClientFixture(t)
	f.mustApply("guard", true, client.Claude, client.Codex, client.Agy, client.Pi)
	homeBefore := treeDigest(t, f.home)

	bundles, err := LoadBundles(f.resources)
	if err != nil {
		t.Fatal(err)
	}

	// Note: guard/pre-bash binds agy PreToolUse (which has no native abstention),
	// so top-level skip/open/repos would fail unless guard/pre-bash overrides them;
	// verify that overriding guard/pre-bash with enabled:true, unattended:run,
	// repos:{}, failMode:closed, timeout:15s makes the whole policy valid AND
	// round-trips `repos: {}` cleanly!
	policy := Policy{
		Rules: Rules{
			Enabled:    boolPtr(true),
			Unattended: UnattendedSkip,
			Repos:      &RepoScope{Include: []string{"/work/*"}, Exclude: []string{"/work/vendor"}},
			Timeout:    &Timeout{Duration: 2 * time.Second},
			FailMode:   FailOpen,
		},
		Overrides: map[string]Rules{
			"guard/pre-bash": {
				Enabled:    boolPtr(true),
				Unattended: UnattendedRun,
				Repos:      &RepoScope{},
				Timeout:    &Timeout{Duration: 15 * time.Second},
				FailMode:   FailClosed,
			},
			"guard/notify": {
				Enabled: boolPtr(false),
			},
		},
	}

	changed, err := SavePolicy(f.resources, policy, bundles)
	if err != nil {
		t.Fatalf("SavePolicy() error = %v", err)
	}
	if !changed {
		t.Fatal("first SavePolicy() changed = false, want true")
	}

	// Repeat save with identical policy is a no-op (changed:false).
	rawFirst := readBytes(t, PolicyPath(f.resources))
	changedAgain, err := SavePolicy(f.resources, policy, bundles)
	if err != nil {
		t.Fatalf("second SavePolicy() error = %v", err)
	}
	if changedAgain {
		t.Fatal("second SavePolicy() changed = true, want false")
	}
	if !bytes.Equal(readBytes(t, PolicyPath(f.resources)), rawFirst) {
		t.Fatal("second SavePolicy() rewrote policy.yaml bytes")
	}

	// Reloading policy.yaml yields the exact policy including empty override repos: {}.
	loaded, err := LoadPolicy(f.resources)
	if err != nil {
		t.Fatalf("LoadPolicy() error = %v", err)
	}
	if !reflect.DeepEqual(loaded, policy) {
		t.Fatalf("reloaded policy =\n%#v\nwant:\n%#v\nyaml:\n%s", loaded, policy, rawFirst)
	}
	if loaded.Overrides["guard/pre-bash"].Repos == nil {
		t.Fatalf("empty override repos: {} collapsed to nil:\n%s", rawFirst)
	}
	if err := ValidatePolicy(loaded, bundles); err != nil {
		t.Fatalf("ValidatePolicy(reloaded) error = %v", err)
	}

	// Zero bytes changed anywhere in HOME client configs.
	if after := treeDigest(t, f.home); after != homeBefore {
		t.Fatalf("SavePolicy touched client configs:\nbefore:\n%s\nafter:\n%s", homeBefore, after)
	}
}

func TestSavePolicyRejectsInvalidAndUnsupportedPairsBeforeWriting(t *testing.T) {
	f := newFourClientFixture(t)
	bundles, err := LoadBundles(f.resources)
	if err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name   string
		policy Policy
		want   string
	}{
		{
			name:   "agy PreToolUse skip rejected",
			policy: Policy{Overrides: map[string]Rules{"guard/pre-bash": {Unattended: UnattendedSkip}}},
			want:   "no native abstention",
		},
		{
			name:   "agy PreToolUse failMode open rejected",
			policy: Policy{Overrides: map[string]Rules{"guard/pre-bash": {FailMode: FailOpen}}},
			want:   "native abstention",
		},
		{
			name:   "non-enforcing failMode closed rejected",
			policy: Policy{Overrides: map[string]Rules{"guard/notify": {FailMode: FailClosed}}},
			want:   "failMode: closed needs an enforcing pair",
		},
		{
			name:   "oversized timeout rejected (Codex SessionEnd max 2.7s)",
			policy: Policy{Overrides: map[string]Rules{"guard/notify": {Timeout: &Timeout{Duration: 5 * time.Second}}}},
			want:   "does not fit inside the host's",
		},
		{
			name:   "relative repo pattern rejected",
			policy: Policy{Overrides: map[string]Rules{"guard/notify": {Repos: &RepoScope{Include: []string{"relative/path"}}}}},
			want:   "must be an absolute path",
		},
		{
			name:   "unknown bundle override rejected",
			policy: Policy{Overrides: map[string]Rules{"nonexistent": {Enabled: boolPtr(false)}}},
			want:   `no hook bundle "nonexistent"`,
		},
		{
			name:   "unknown handler override rejected",
			policy: Policy{Overrides: map[string]Rules{"guard/missing": {Enabled: boolPtr(false)}}},
			want:   `bundle guard has no handler "missing"`,
		},
		{
			name:   "invalid failMode enum rejected",
			policy: Policy{Overrides: map[string]Rules{"guard/notify": {FailMode: "bogus"}}},
			want:   `failMode must be "open" or "closed"`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			changed, err := SavePolicy(f.resources, tc.policy, bundles)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("SavePolicy() = (%t, %v), want error containing %q", changed, err, tc.want)
			}
			if _, statErr := os.Stat(PolicyPath(f.resources)); !os.IsNotExist(statErr) {
				t.Fatalf("rejected SavePolicy created policy.yaml: %v", statErr)
			}
		})
	}
}

func TestUpdatePolicySerializesConcurrentEditsAndPrunesEmptyOverrides(t *testing.T) {
	f := newFourClientFixture(t)
	var wg sync.WaitGroup
	errs := make(chan error, 2)

	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _, err := UpdatePolicy(f.resources, func(p *Policy) error {
			if p.Overrides == nil {
				p.Overrides = map[string]Rules{}
			}
			r := p.Overrides["guard/notify"]
			r.Enabled = boolPtr(false)
			p.Overrides["guard/notify"] = r
			return nil
		})
		errs <- err
	}()
	go func() {
		defer wg.Done()
		_, _, err := UpdatePolicy(f.resources, func(p *Policy) error {
			if p.Overrides == nil {
				p.Overrides = map[string]Rules{}
			}
			r := p.Overrides["guard/pre-bash"]
			r.Timeout = &Timeout{Duration: 12 * time.Second}
			p.Overrides["guard/pre-bash"] = r
			return nil
		})
		errs <- err
	}()
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent UpdatePolicy error = %v", err)
		}
	}

	loaded, err := LoadPolicy(f.resources)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Overrides["guard/notify"].Enabled == nil || *loaded.Overrides["guard/notify"].Enabled {
		t.Fatalf("lost concurrent notify update: %+v", loaded.Overrides)
	}
	if loaded.Overrides["guard/pre-bash"].Timeout == nil || loaded.Overrides["guard/pre-bash"].Timeout.Duration != 12*time.Second {
		t.Fatalf("lost concurrent pre-bash update: %+v", loaded.Overrides)
	}

	// Clearing all fields from an override prunes its key.
	updated, changed, err := UpdatePolicy(f.resources, func(p *Policy) error {
		p.Overrides["guard/notify"] = Rules{}
		return nil
	})
	if err != nil || !changed {
		t.Fatalf("prune UpdatePolicy = (%+v, %t, %v)", updated, changed, err)
	}
	if _, exists := updated.Overrides["guard/notify"]; exists {
		t.Fatalf("empty override key was not pruned: %+v", updated.Overrides)
	}

	// Saving an empty policy when policy.yaml does not exist creates no file.
	emptyResources := filepath.Join(t.TempDir(), "resources")
	changed, err = SavePolicy(emptyResources, Policy{}, nil)
	if err != nil || changed {
		t.Fatalf("SavePolicy(empty on missing file) = (%t, %v), want (false, nil)", changed, err)
	}
	if _, err := os.Stat(PolicyPath(emptyResources)); !os.IsNotExist(err) {
		t.Fatalf("empty SavePolicy created policy.yaml: %v", err)
	}
}

func TestParseTimeout(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want time.Duration
	}{
		{"20s", 20 * time.Second},
		{"30", 30 * time.Second},
		{"500ms", 500 * time.Millisecond},
		{"1m30s", 90 * time.Second},
	} {
		got, err := ParseTimeout(tc.in)
		if err != nil || got.Duration != tc.want {
			t.Fatalf("ParseTimeout(%q) = (%v, %v), want %v", tc.in, got, err, tc.want)
		}
	}
	for _, bad := range []string{"", "0", "-5", "0s", "-1s", "bogus"} {
		if _, err := ParseTimeout(bad); err == nil {
			t.Fatalf("ParseTimeout(%q) succeeded, want error", bad)
		}
	}
}

// S3-1 regression: policy.yaml and its hooks/.bundles ancestors must stay
// confined inside resourcesRoot; symlinking policy.yaml to a native client
// config must be rejected by LoadPolicy, SavePolicy, and UpdatePolicy without
// modifying the target file.
func TestSaveAndUpdatePolicyRejectSymlinkedPolicyOrBundlesDir(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	t.Run("policy.yaml symlink to Claude settings is rejected", func(t *testing.T) {
		f := newFourClientFixture(t)
		writeFile(t, f.claude, "{}\n")
		claudeBefore := readBytes(t, f.claude)
		if err := os.Symlink(f.claude, PolicyPath(f.resources)); err != nil {
			t.Fatal(err)
		}
		bundles, err := LoadBundles(f.resources)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(f.resources); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("LoadPolicy on symlinked policy.yaml = %v, want symlink refusal", err)
		}
		if _, err := SavePolicy(f.resources, Policy{Overrides: map[string]Rules{"guard/notify": {Enabled: boolPtr(false)}}}, bundles); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("SavePolicy on symlinked policy.yaml = %v, want symlink refusal", err)
		}
		if _, _, err := UpdatePolicy(f.resources, func(p *Policy) error {
			p.Overrides = map[string]Rules{"guard/notify": {Enabled: boolPtr(false)}}
			return nil
		}); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("UpdatePolicy on symlinked policy.yaml = %v, want symlink refusal", err)
		}
		if after := readBytes(t, f.claude); !bytes.Equal(after, claudeBefore) {
			t.Fatalf("Claude settings were overwritten through policy.yaml symlink:\n%s", after)
		}
	})

	t.Run(".bundles symlink outside resourcesRoot is rejected", func(t *testing.T) {
		root := tempResources(t)
		resources := filepath.Join(root, "resources")
		outside := filepath.Join(root, "outside")
		if err := os.MkdirAll(filepath.Join(resources, "hooks"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(outside, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, BundlesRoot(resources)); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadPolicy(resources); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("LoadPolicy on symlinked .bundles = %v, want symlink refusal", err)
		}
		if _, err := SavePolicy(resources, Policy{Rules: Rules{Timeout: &Timeout{Duration: 5 * time.Second}}}, nil); err == nil || !strings.Contains(err.Error(), "symlink") {
			t.Fatalf("SavePolicy on symlinked .bundles = %v, want symlink refusal", err)
		}
		if _, statErr := os.Stat(filepath.Join(outside, PolicyFile)); !os.IsNotExist(statErr) {
			t.Fatalf("SavePolicy wrote outside resourcesRoot through .bundles symlink: %v", statErr)
		}
	})

	t.Run("aliased resourcesRoot symlink resolves to the real catalog cleanly", func(t *testing.T) {
		f := newFourClientFixture(t)
		aliased := filepath.Join(f.root, "resources-alias")
		if err := os.Symlink(f.resources, aliased); err != nil {
			t.Fatal(err)
		}
		_, changed, err := UpdatePolicy(aliased, func(p *Policy) error {
			p.Overrides = map[string]Rules{"guard/notify": {Enabled: boolPtr(false)}}
			return nil
		})
		if err != nil || !changed {
			t.Fatalf("UpdatePolicy via aliased resourcesRoot = (%t, %v), want (true, nil)", changed, err)
		}
		loaded, err := LoadPolicy(f.resources)
		if err != nil || loaded.Overrides["guard/notify"].Enabled == nil || *loaded.Overrides["guard/notify"].Enabled {
			t.Fatalf("LoadPolicy from real root after aliased write = %+v, %v", loaded, err)
		}
	})
}

// S3-1 Round 2 regression: if a symlinked resourcesRoot alias is retargeted
// from catalog A to catalog B between locking/reading and writing, UpdatePolicy
// must refuse the stale operation and leave both catalogs byte-identical.
func TestUpdatePolicyRefusesConcurrentResourcesAliasRetarget(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks need privileges on Windows")
	}
	root := tempResources(t)
	catalogA := filepath.Join(root, "catalog-a")
	catalogB := filepath.Join(root, "catalog-b")
	writeFile(t, PolicyPath(catalogA), "unattended: skip\n")
	writeFile(t, PolicyPath(catalogB), "timeout: 8s\n")

	alias := filepath.Join(root, "resources-alias")
	if err := os.Symlink(catalogA, alias); err != nil {
		t.Fatal(err)
	}

	_, changed, err := UpdatePolicy(alias, func(p *Policy) error {
		swapSymlink(t, alias, catalogB)
		p.Enabled = boolPtr(false)
		return nil
	})
	if err == nil || !strings.Contains(err.Error(), "changed during operation") {
		t.Fatalf("UpdatePolicy after alias retarget = (changed=%t, err=%v), want concurrent retarget error", changed, err)
	}
	if got := string(readBytes(t, PolicyPath(catalogA))); got != "unattended: skip\n" {
		t.Fatalf("catalog-a policy changed:\n%s", got)
	}
	if got := string(readBytes(t, PolicyPath(catalogB))); got != "timeout: 8s\n" {
		t.Fatalf("catalog-b policy was overwritten:\n%s", got)
	}
}
