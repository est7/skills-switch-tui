package hooks

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
)

func readFileBytes(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return data
}

func allFourBundleOps(bundle string, enabled bool) []BundleOperation {
	return []BundleOperation{
		{Bundle: bundle, Client: client.Claude, Enabled: enabled},
		{Bundle: bundle, Client: client.Codex, Enabled: enabled},
		{Bundle: bundle, Client: client.Agy, Enabled: enabled},
		{Bundle: bundle, Client: client.Pi, Enabled: enabled},
	}
}

func findAgyDisableBackups(t *testing.T, agyRoot, bundleID string) []string {
	t.Helper()
	prefix := ".skills-switch-disable-" + bundleID + "-"
	var found []string
	for _, dir := range []string{filepath.Dir(agyRoot), agyRoot} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			t.Fatalf("read %s: %v", dir, err)
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), prefix) {
				found = append(found, filepath.Join(dir, entry.Name()))
			}
		}
	}
	return found
}

func TestBundleManagerPrepareEnableRollbackAcrossAllFourClients(t *testing.T) {
	f := newFourClientFixture(t)
	manager := f.manager()

	origClaude := readFileBytes(t, f.claude)
	origCodex := readFileBytes(t, f.codex)

	prepared, result, err := manager.Prepare(allFourBundleOps("guard", true))
	if err != nil {
		t.Fatalf("Prepare(enable): %v", err)
	}
	if !result.Changed {
		t.Fatal("Prepare(enable) result.Changed = false, want true")
	}

	resolvedClaude, err := resolveTargetPath(f.claude)
	if err != nil {
		t.Fatal(err)
	}
	resolvedCodex, err := resolveTargetPath(f.codex)
	if err != nil {
		t.Fatal(err)
	}
	resolvedAgy, err := resolveCanonicalPath(f.agyRoot)
	if err != nil {
		t.Fatal(err)
	}
	resolvedPi, err := resolveCanonicalPath(f.piRoot)
	if err != nil {
		t.Fatal(err)
	}

	wantFiles := []string{resolvedClaude, resolvedCodex}
	sort.Strings(wantFiles)
	if got := prepared.TargetFiles(); !reflect.DeepEqual(got, wantFiles) {
		t.Fatalf("TargetFiles() = %v, want %v", got, wantFiles)
	}
	wantLocks := []string{resolvedClaude, resolvedCodex, resolvedAgy, resolvedPi}
	sort.Strings(wantLocks)
	if got := prepared.TargetLockPaths(); !reflect.DeepEqual(got, wantLocks) {
		t.Fatalf("TargetLockPaths() = %v, want %v", got, wantLocks)
	}

	// Prepare must not touch disk.
	if !bytes.Equal(readFileBytes(t, f.claude), origClaude) {
		t.Fatal("Prepare mutated Claude settings.json")
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Prepare created agy plugin dir: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Prepare created pi extension link: %v", err)
	}

	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	for _, clientID := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		if state, err := manager.State("guard", clientID); err != nil || state != BundleEnabled {
			t.Fatalf("state after Apply on %s = %q, %v; want enabled", clientID, state, err)
		}
	}

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(): %v", err)
	}
	if !bytes.Equal(readFileBytes(t, f.claude), origClaude) {
		t.Fatalf("Claude settings.json not restored byte-for-byte after Rollback")
	}
	if !bytes.Equal(readFileBytes(t, f.codex), origCodex) {
		t.Fatalf("Codex hooks.json not restored byte-for-byte after Rollback")
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("agy plugin dir still present after Rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.agyRoot, "me-guard", "plugin.json")); err != nil {
		t.Fatalf("unrelated agy plugin me-guard damaged: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pi extension symlink still present after Rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(f.piRoot, "existing.ts")); err != nil {
		t.Fatalf("unrelated pi extension existing.ts damaged: %v", err)
	}
	for _, clientID := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		if state, err := manager.State("guard", clientID); err != nil || state != BundleDisabled {
			t.Fatalf("state after Rollback on %s = %q, %v; want disabled", clientID, state, err)
		}
	}
}

func TestBundleManagerPrepareDisableRetainsAgyBackupForRollbackAndCleansOnFinalize(t *testing.T) {
	f := newFourClientFixture(t)
	manager := f.manager()

	if _, err := manager.Apply(allFourBundleOps("guard", true)); err != nil {
		t.Fatalf("setup enable: %v", err)
	}

	enabledClaude := readFileBytes(t, f.claude)
	enabledCodex := readFileBytes(t, f.codex)
	agyDir := filepath.Join(f.agyRoot, "skills-switch-guard")
	enabledAgyPlugin := readFileBytes(t, filepath.Join(agyDir, agyPluginManifestFile))
	enabledAgyHooks := readFileBytes(t, filepath.Join(agyDir, agyPluginHooksFile))
	enabledAgyMarker := readFileBytes(t, filepath.Join(agyDir, managedMarkerFile))
	piLink := filepath.Join(f.piRoot, "skills-switch-guard.ts")
	enabledPiTarget, err := os.Readlink(piLink)
	if err != nil {
		t.Fatalf("read pi link: %v", err)
	}

	// 1. Disable via 2PC -> backup must remain on disk until Finalize, and
	// Rollback must restore every client byte-for-byte including Agy backup.
	prepared, _, err := manager.Prepare(allFourBundleOps("guard", false))
	if err != nil {
		t.Fatalf("Prepare(disable): %v", err)
	}
	if !prepared.Changed() {
		t.Fatal("Prepare(disable).Changed() = false, want true")
	}
	if err := prepared.Verify(); err != nil {
		t.Fatalf("Verify(disable): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(disable): %v", err)
	}

	backups := findAgyDisableBackups(t, f.agyRoot, "guard")
	if len(backups) != 1 {
		t.Fatalf("quarantine backups after Apply(disable) = %v, want 1 retained backup", backups)
	}
	for _, clientID := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		if state, err := manager.State("guard", clientID); err != nil || state != BundleDisabled {
			t.Fatalf("state after Apply(disable) on %s = %q, %v; want disabled", clientID, state, err)
		}
	}

	if err := prepared.Rollback(); err != nil {
		t.Fatalf("Rollback(disable): %v", err)
	}
	if backups := findAgyDisableBackups(t, f.agyRoot, "guard"); len(backups) != 0 {
		t.Fatalf("quarantine backups remained after Rollback: %v", backups)
	}
	if !bytes.Equal(readFileBytes(t, f.claude), enabledClaude) {
		t.Fatal("Claude settings.json not restored byte-for-byte after disable Rollback")
	}
	if !bytes.Equal(readFileBytes(t, f.codex), enabledCodex) {
		t.Fatal("Codex hooks.json not restored byte-for-byte after disable Rollback")
	}
	if !bytes.Equal(readFileBytes(t, filepath.Join(agyDir, agyPluginManifestFile)), enabledAgyPlugin) ||
		!bytes.Equal(readFileBytes(t, filepath.Join(agyDir, agyPluginHooksFile)), enabledAgyHooks) ||
		!bytes.Equal(readFileBytes(t, filepath.Join(agyDir, managedMarkerFile)), enabledAgyMarker) {
		t.Fatal("Agy plugin files not restored byte-for-byte after disable Rollback")
	}
	if gotPiTarget, err := os.Readlink(piLink); err != nil || gotPiTarget != enabledPiTarget {
		t.Fatalf("Pi symlink after disable Rollback = %q, %v; want %q", gotPiTarget, err, enabledPiTarget)
	}

	// 2. Disable via 2PC -> Finalize must remove the quarantine backup cleanly.
	prepared2, _, err := manager.Prepare(allFourBundleOps("guard", false))
	if err != nil {
		t.Fatalf("Prepare(disable 2): %v", err)
	}
	if err := prepared2.Apply(); err != nil {
		t.Fatalf("Apply(disable 2): %v", err)
	}
	if backups := findAgyDisableBackups(t, f.agyRoot, "guard"); len(backups) != 1 {
		t.Fatalf("quarantine backups before Finalize = %v, want 1", backups)
	}
	if warnings := prepared2.Finalize(); len(warnings) != 0 {
		t.Fatalf("Finalize() warnings = %v, want none", warnings)
	}
	if backups := findAgyDisableBackups(t, f.agyRoot, "guard"); len(backups) != 0 {
		t.Fatalf("quarantine backups after Finalize = %v, want none", backups)
	}
	if err := prepared2.Rollback(); err == nil {
		t.Fatal("Rollback() after Finalize() = nil, want error")
	}

	// No-op Prepare (disabling an already-disabled bundle) reports Changed() == false.
	noop, _, err := manager.Prepare(allFourBundleOps("guard", false))
	if err != nil {
		t.Fatalf("Prepare(no-op): %v", err)
	}
	if noop.Changed() {
		t.Fatal("noop.Changed() = true, want false")
	}
	var nilPrepared *PreparedApply
	if nilPrepared.Changed() {
		t.Fatal("nil PreparedApply.Changed() = true, want false")
	}
}

func TestBundleManagerPrepareVerifyDetectsConcurrentEdit(t *testing.T) {
	f := newFourClientFixture(t)
	manager := f.manager()
	origCodex := readFileBytes(t, f.codex)

	prepared, _, err := manager.Prepare(allFourBundleOps("guard", true))
	if err != nil {
		t.Fatalf("Prepare(): %v", err)
	}

	// External edit to Claude settings after Prepare.
	writeFile(t, f.claude, "{\"theme\":\"external\"}\n")

	if err := prepared.Verify(); err == nil || !strings.Contains(err.Error(), "changed during operation") {
		t.Fatalf("Verify() error = %v, want changed-during-operation error", err)
	}
	if err := prepared.Apply(); err == nil || !strings.Contains(err.Error(), "changed during operation") {
		t.Fatalf("Apply() error = %v, want changed-during-operation error", err)
	}
	if !bytes.Equal(readFileBytes(t, f.codex), origCodex) {
		t.Fatal("Codex hooks.json mutated after failed Verify/Apply")
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("agy plugin dir created after failed Apply: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pi link created after failed Apply: %v", err)
	}
}

func TestBundleManagerPrepareRollbackPreservesConcurrentExternalEdit(t *testing.T) {
	f := newFourClientFixture(t)
	manager := f.manager()
	origCodex := readFileBytes(t, f.codex)

	prepared, _, err := manager.Prepare(allFourBundleOps("guard", true))
	if err != nil {
		t.Fatalf("Prepare(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}

	// External actor edits Claude settings after Apply succeeds.
	externalClaude := "{\"external\":\"keep-me\"}\n"
	writeFile(t, f.claude, externalClaude)

	err = prepared.Rollback()
	if err == nil || !strings.Contains(err.Error(), "refuse to overwrite concurrently changed hook config during rollback") {
		t.Fatalf("Rollback() error = %v, want concurrent-change rollback refusal", err)
	}
	// External Claude edit is preserved, while Codex, Agy, and Pi still roll back.
	if got := string(readFileBytes(t, f.claude)); got != externalClaude {
		t.Fatalf("Claude settings.json clobbered during rollback: got %q, want %q", got, externalClaude)
	}
	if !bytes.Equal(readFileBytes(t, f.codex), origCodex) {
		t.Fatal("Codex hooks.json was not rolled back despite Claude refusal")
	}
	if _, err := os.Lstat(filepath.Join(f.agyRoot, "skills-switch-guard")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("agy plugin dir was not rolled back: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(f.piRoot, "skills-switch-guard.ts")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("pi link was not rolled back: %v", err)
	}
}

func TestBundleManagerPrepareStateMachineAndFinalizeWarnings(t *testing.T) {
	f := newFourClientFixture(t)
	manager := f.manager()
	if _, err := manager.Apply(allFourBundleOps("guard", true)); err != nil {
		t.Fatalf("setup enable: %v", err)
	}

	// Inject a non-fatal backup cleanup failure so Finalize returns a warning
	// while still completing idempotently.
	manager.removeBackup = func(string) error { return errors.New("permission denied") }
	prepared, _, err := manager.Prepare(allFourBundleOps("guard", false))
	if err != nil {
		t.Fatalf("Prepare(): %v", err)
	}
	if err := prepared.Apply(); err != nil {
		t.Fatalf("Apply(): %v", err)
	}
	if err := prepared.Apply(); err == nil {
		t.Fatal("second Apply() = nil, want error")
	}
	if err := prepared.Verify(); err == nil {
		t.Fatal("Verify() after Apply() = nil, want error")
	}
	warnings := prepared.Finalize()
	if len(warnings) != 1 || !strings.Contains(warnings[0], "permission denied") {
		t.Fatalf("Finalize() warnings = %v, want 1 warning containing permission denied", warnings)
	}
	if again := prepared.Finalize(); len(again) != 0 {
		t.Fatalf("second Finalize() warnings = %v, want empty", again)
	}
	// Clean up retained test quarantine backup so TempDir stays spotless.
	for _, backup := range findAgyDisableBackups(t, f.agyRoot, "guard") {
		_ = removeTreeWritable(backup)
	}
}
