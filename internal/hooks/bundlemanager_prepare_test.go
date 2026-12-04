package hooks

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/filelock"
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

func TestConcurrentStandaloneApplyWithNoticeSerializesWithoutClobber(t *testing.T) {
	f := newFourClientFixture(t)
	bundleIDs := []string{"alpha", "beta", "gamma", "delta"}
	for _, id := range bundleIDs {
		dir := filepath.Join(BundlesRoot(f.resources), id)
		writeFile(t, filepath.Join(dir, BundleFile), fmt.Sprintf(`id: %s
description: concurrent bundle %s
handlers:
  - id: run
    argv: ["./run.sh"]
    fallback: run
fragments:
  claude-json: claude.json
`, id, id))
		writeFile(t, filepath.Join(dir, "claude.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "./run.sh"}]}]}}`)
	}

	manager := f.manager()
	start := make(chan struct{})
	errCh := make(chan error, len(bundleIDs))
	var wg sync.WaitGroup
	for _, id := range bundleIDs {
		wg.Add(1)
		go func(bundleID string) {
			defer wg.Done()
			<-start
			_, err := manager.ApplyWithNotice([]BundleOperation{
				{Bundle: bundleID, Client: client.Claude, Enabled: true},
			}, func(ApplyResult) error {
				return nil
			})
			errCh <- err
		}(id)
	}
	close(start)
	wg.Wait()
	close(errCh)

	for err := range errCh {
		if err != nil {
			t.Fatalf("concurrent ApplyWithNotice() error = %v", err)
		}
	}
	for _, id := range bundleIDs {
		if state, err := manager.State(id, client.Claude); err != nil || state != BundleEnabled {
			t.Fatalf("bundle %s state after concurrent ApplyWithNotice = %q, %v; want enabled", id, state, err)
		}
	}

	// Verify PreparedApply stays lock-free under an outer filelock.WithExclusiveSet
	// (preserving plugin.Manager.Apply's composition invariant without self-deadlock).
	lockPaths, err := manager.lockPaths([]BundleOperation{{Bundle: "alpha", Client: client.Claude, Enabled: false}})
	if err != nil {
		t.Fatalf("lockPaths(): %v", err)
	}
	if err := filelock.WithExclusiveSet(lockPaths, func() error {
		prepared, _, prepErr := manager.Prepare([]BundleOperation{{Bundle: "alpha", Client: client.Claude, Enabled: false}})
		if prepErr != nil {
			return prepErr
		}
		if err := prepared.Verify(); err != nil {
			return err
		}
		if err := prepared.Apply(); err != nil {
			return err
		}
		return prepared.Rollback()
	}); err != nil {
		t.Fatalf("lock-free PreparedApply under outer filelock failed: %v", err)
	}
}

func TestInspectStatesSkipsUnparseableConfigForIncompatibleClients(t *testing.T) {
	f := newFourClientFixture(t)
	claudeOnlyDir := filepath.Join(BundlesRoot(f.resources), "claude-only")
	writeFile(t, filepath.Join(claudeOnlyDir, BundleFile), `id: claude-only
description: claude-only bundle
handlers:
  - id: check
    argv: ["./check.sh"]
    fallback: run
fragments:
  claude-json: claude.json
`)
	writeFile(t, filepath.Join(claudeOnlyDir, "claude.json"), `{"hooks": {"Stop": [{"hooks": [{"type": "command", "command": "./check.sh"}]}]}}`)

	claudeOnly, err := LoadBundle(f.resources, "claude-only")
	if err != nil {
		t.Fatalf("LoadBundle(claude-only): %v", err)
	}
	guardBundle, err := LoadBundle(f.resources, "guard")
	if err != nil {
		t.Fatalf("LoadBundle(guard): %v", err)
	}

	// Corrupt Codex hooks.json and turn Agy's plugins path into a regular file.
	writeFile(t, f.codex, "{broken json")
	if err := os.RemoveAll(f.agyRoot); err != nil {
		t.Fatal(err)
	}
	writeFile(t, f.agyRoot, "not-a-directory")

	allClients := []client.ID{client.Claude, client.Codex, client.Agy, client.Pi}
	states, err := InspectStates(f.home, f.resources, client.DefaultRegistry(), testProgram, []Bundle{claudeOnly}, allClients)
	if err != nil {
		t.Fatalf("InspectStates(claude-only) with corrupt incompatible configs error = %v", err)
	}
	want := map[client.ID]BundleState{
		client.Claude: BundleDisabled,
		client.Codex:  BundleIncompatible,
		client.Agy:    BundleIncompatible,
		client.Pi:     BundleIncompatible,
	}
	for id, wantState := range want {
		if got := states["claude-only"][id]; got != wantState {
			t.Fatalf("states[claude-only][%s] = %q, want %q", id, got, wantState)
		}
	}

	// When an incompatible client's target opens cleanly and holds a rogue
	// on-disk projection for the bundle, InspectStates MUST still surface BundleConflict.
	if err := os.Remove(f.agyRoot); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.agyRoot, "skills-switch-claude-only", "plugin.json"), "{}\n")
	statesWithRogue, err := InspectStates(f.home, f.resources, client.DefaultRegistry(), testProgram, []Bundle{claudeOnly}, allClients)
	if err != nil {
		t.Fatalf("InspectStates(claude-only) with rogue agy dir error = %v", err)
	}
	if got := statesWithRogue["claude-only"][client.Agy]; got != BundleConflict {
		t.Fatalf("statesWithRogue[claude-only][agy] = %q, want conflict", got)
	}

	// When a bundle IS applicable to Codex, the corrupt Codex config MUST still fail inspection.
	if _, err := InspectStates(f.home, f.resources, client.DefaultRegistry(), testProgram, []Bundle{claudeOnly, guardBundle}, []client.ID{client.Claude, client.Codex}); err == nil {
		t.Fatal("InspectStates with applicable bundle on corrupt Codex config = nil, want parse error")
	}

	// Corrupting Claude's settings.json (where claude-only IS applicable) MUST still fail inspection.
	writeFile(t, f.claude, "{broken claude")
	if _, err := InspectStates(f.home, f.resources, client.DefaultRegistry(), testProgram, []Bundle{claudeOnly}, allClients); err == nil {
		t.Fatal("InspectStates on corrupt applicable Claude config = nil, want parse error")
	}
}

// R9-S5: JSON hooks rollback and failed-write cleanup must surface non-NotExist,
// non-NotEmpty directory removal errors (such as EACCES when parent is 0o555).
func TestJSONHooksRollbackSurfacesDirectoryRemovalErrorR9S5(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only directory permission test requires non-root Unix")
	}

	t.Run("rollback after Apply", func(t *testing.T) {
		f := newFourClientFixture(t)
		codexDir := filepath.Dir(f.codex)
		if err := os.RemoveAll(codexDir); err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		prepared, _, err := manager.Prepare([]BundleOperation{{Bundle: "guard", Client: client.Codex, Enabled: true}})
		if err != nil {
			t.Fatalf("Prepare(): %v", err)
		}
		if err := prepared.Apply(); err != nil {
			t.Fatalf("Apply(): %v", err)
		}

		if err := os.Chmod(f.home, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(f.home, 0o755) })

		rbErr := prepared.Rollback()
		if !errors.Is(rbErr, os.ErrPermission) {
			t.Fatalf("Rollback() error = %v, want permission error from RemoveDirectoriesStrict", rbErr)
		}
	})

	t.Run("failed write cleanup", func(t *testing.T) {
		f := newFourClientFixture(t)
		codexDir := filepath.Dir(f.codex)
		if err := os.RemoveAll(codexDir); err != nil {
			t.Fatal(err)
		}

		manager := f.manager()
		writeSentinel := errors.New("injected codex write failure")
		manager.writeFile = func(path string, data []byte, mode os.FileMode) error {
			if path == f.codex {
				if err := os.Chmod(f.home, 0o555); err != nil {
					t.Fatal(err)
				}
				return writeSentinel
			}
			return os.WriteFile(path, data, mode)
		}
		t.Cleanup(func() { _ = os.Chmod(f.home, 0o755) })

		_, err := manager.Apply([]BundleOperation{{Bundle: "guard", Client: client.Codex, Enabled: true}})
		if !errors.Is(err, writeSentinel) || !errors.Is(err, os.ErrPermission) {
			t.Fatalf("Apply() error = %v, want both writeSentinel and permission error", err)
		}
	})
}
