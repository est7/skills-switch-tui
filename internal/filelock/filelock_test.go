package filelock

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The lock keys on the absolute target path, and both platform
// implementations lock a distinct open file description per call, so two
// in-process calls contend exactly like two processes do.
func TestWithExclusiveSerializesConcurrentCriticalSections(t *testing.T) {
	target := filepath.Join(t.TempDir(), "catalog.yaml")
	holderIn := make(chan struct{})
	holderRelease := make(chan struct{})
	holderDone := make(chan error, 1)
	waiterIn := make(chan struct{})
	waiterDone := make(chan error, 1)

	go func() {
		holderDone <- WithExclusive(target, func() error {
			close(holderIn)
			<-holderRelease
			return nil
		})
	}()
	<-holderIn
	go func() {
		waiterDone <- WithExclusive(target, func() error {
			close(waiterIn)
			return nil
		})
	}()

	select {
	case <-waiterIn:
		t.Fatal("second WithExclusive entered the critical section while the first still held the lock")
	case <-time.After(100 * time.Millisecond):
	}

	close(holderRelease)
	for _, done := range []chan error{holderDone, waiterDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("WithExclusive: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("WithExclusive did not finish after the lock was released")
		}
	}
	select {
	case <-waiterIn:
	default:
		t.Fatal("second WithExclusive never ran its operation")
	}
}

func TestWithExclusiveDistinctTargetsDoNotContend(t *testing.T) {
	directory := t.TempDir()
	holderIn := make(chan struct{})
	holderRelease := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- WithExclusive(filepath.Join(directory, "a.yaml"), func() error {
			close(holderIn)
			<-holderRelease
			return nil
		})
	}()
	<-holderIn

	otherDone := make(chan error, 1)
	go func() {
		otherDone <- WithExclusive(filepath.Join(directory, "b.yaml"), func() error { return nil })
	}()
	select {
	case err := <-otherDone:
		if err != nil {
			t.Fatalf("WithExclusive on a distinct target: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a distinct target blocked behind an unrelated lock")
	}

	close(holderRelease)
	if err := <-holderDone; err != nil {
		t.Fatalf("WithExclusive: %v", err)
	}
}

func TestWithExclusivePropagatesOperationErrorAndReleasesLock(t *testing.T) {
	target := filepath.Join(t.TempDir(), "catalog.yaml")
	sentinel := errors.New("operation failed")
	if err := WithExclusive(target, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("WithExclusive error = %v, want %v", err, sentinel)
	}
	// The failed operation must not leave the target locked.
	done := make(chan error, 1)
	go func() {
		done <- WithExclusive(target, func() error { return nil })
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("relock after failure: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("lock was not released after a failed operation")
	}
}

func TestWithExclusiveSetEmptyAndInvalidTargets(t *testing.T) {
	ran := false
	if err := WithExclusiveSet(nil, func() error {
		ran = true
		return nil
	}); err != nil {
		t.Fatalf("WithExclusiveSet(nil): %v", err)
	}
	if !ran {
		t.Fatal("WithExclusiveSet(nil) did not run operation")
	}

	if err := WithExclusiveSet([]string{""}, func() error { return nil }); err == nil {
		t.Fatal("WithExclusiveSet accepted an empty target path")
	}
}

func TestWithExclusiveSetDeduplicatesAndCanonicalizesSymlinkAliases(t *testing.T) {
	root := t.TempDir()
	realDir := filepath.Join(root, "real")
	if err := os.MkdirAll(realDir, 0o755); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(realDir, "config.json")
	if err := os.WriteFile(realFile, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	linkFile := filepath.Join(root, "link.json")
	if err := os.Symlink(realFile, linkFile); err != nil {
		t.Fatal(err)
	}
	linkDir := filepath.Join(root, "dirlink")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Fatal(err)
	}
	nonexistentViaReal := filepath.Join(realDir, "future", "mcp.json")
	nonexistentViaLink := filepath.Join(linkDir, "future", "mcp.json")

	// Passing duplicate aliases of both existing and not-yet-created paths in one
	// call must deduplicate to the canonical paths instead of self-deadlocking.
	holderIn := make(chan struct{})
	holderRelease := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- WithExclusiveSet([]string{
			realFile,
			linkFile,
			filepath.Join(linkDir, "config.json"),
			nonexistentViaReal,
			nonexistentViaLink,
		}, func() error {
			close(holderIn)
			<-holderRelease
			return nil
		})
	}()
	select {
	case <-holderIn:
	case err := <-holderDone:
		t.Fatalf("WithExclusiveSet failed before entering critical section: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("WithExclusiveSet self-deadlocked on symlink aliases")
	}

	// A concurrent caller locking through the symlink alias must block until released.
	waiterIn := make(chan struct{})
	waiterDone := make(chan error, 1)
	go func() {
		waiterDone <- WithExclusive(linkFile, func() error {
			close(waiterIn)
			return nil
		})
	}()
	select {
	case <-waiterIn:
		t.Fatal("WithExclusive via symlink alias did not contend with canonical WithExclusiveSet")
	case <-time.After(100 * time.Millisecond):
	}

	close(holderRelease)
	for _, done := range []chan error{holderDone, waiterDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("lock call failed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("lock call did not finish after release")
		}
	}
}

func TestWithExclusiveSetDanglingSymlinkSharesLockWithDestination(t *testing.T) {
	root := t.TempDir()
	destination := filepath.Join(root, "dotfiles", "claude.json")
	danglingLink := filepath.Join(root, ".claude.json")
	if err := os.Symlink(destination, danglingLink); err != nil {
		t.Fatal(err)
	}

	holderIn := make(chan struct{})
	holderRelease := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- WithExclusiveSet([]string{danglingLink, destination}, func() error {
			close(holderIn)
			<-holderRelease
			return nil
		})
	}()
	select {
	case <-holderIn:
	case <-time.After(5 * time.Second):
		t.Fatal("WithExclusiveSet self-deadlocked on dangling symlink + destination")
	}

	waiterIn := make(chan struct{})
	waiterDone := make(chan error, 1)
	go func() {
		waiterDone <- WithExclusive(destination, func() error {
			close(waiterIn)
			return nil
		})
	}()
	select {
	case <-waiterIn:
		t.Fatal("destination lock did not contend with dangling symlink lock")
	case <-time.After(100 * time.Millisecond):
	}

	close(holderRelease)
	for _, done := range []chan error{holderDone, waiterDone} {
		if err := <-done; err != nil {
			t.Fatalf("lock failed: %v", err)
		}
	}
}

func TestWithExclusiveSetOrdersLocksToPreventDeadlock(t *testing.T) {
	dir := t.TempDir()
	first := filepath.Join(dir, "a.json")
	second := filepath.Join(dir, "b.json")
	third := filepath.Join(dir, "c.json")

	var wg sync.WaitGroup
	errs := make(chan error, 2)
	run := func(order []string) {
		defer wg.Done()
		for range 25 {
			if err := WithExclusiveSet(order, func() error {
				time.Sleep(time.Millisecond)
				return nil
			}); err != nil {
				errs <- err
				return
			}
		}
	}
	wg.Add(2)
	go run([]string{first, second, third})
	go run([]string{third, second, first})

	finished := make(chan struct{})
	go func() {
		wg.Wait()
		close(finished)
	}()
	select {
	case <-finished:
	case <-time.After(10 * time.Second):
		t.Fatal("concurrent WithExclusiveSet calls deadlocked")
	}
	close(errs)
	for err := range errs {
		t.Fatalf("WithExclusiveSet error: %v", err)
	}
}

func TestWithExclusiveSetReleasesAllLocksOnOperationError(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	sentinel := errors.New("boom")

	if err := WithExclusiveSet([]string{b, a}, func() error { return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("WithExclusiveSet error = %v, want %v", err, sentinel)
	}
	if err := WithExclusiveSet([]string{a, b}, func() error { return nil }); err != nil {
		t.Fatalf("relock after failure: %v", err)
	}
}

func TestWithExclusiveSetDeduplicatesCaseInsensitiveAliases(t *testing.T) {
	root := t.TempDir()
	probe := filepath.Join(root, "CaseProbe")
	if err := os.WriteFile(probe, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "caseprobe")); err != nil {
		t.Skip("temp directory is on a case-sensitive filesystem")
	}

	existingUpper := filepath.Join(root, "SubDir", "Config.json")
	if err := os.MkdirAll(filepath.Dir(existingUpper), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(existingUpper, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	existingLower := filepath.Join(root, "subdir", "config.json")
	missingUpper := filepath.Join(root, "Future", "MCP.json")
	missingLower := filepath.Join(root, "future", "mcp.json")

	holderIn := make(chan struct{})
	holderRelease := make(chan struct{})
	holderDone := make(chan error, 1)
	go func() {
		holderDone <- WithExclusiveSet([]string{
			existingUpper,
			existingLower,
			missingUpper,
			missingLower,
		}, func() error {
			// Also create missingUpper while holding the lock to confirm
			// pre-create and post-create canonical keys stay identical.
			if err := os.MkdirAll(filepath.Dir(missingUpper), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(missingUpper, []byte("{}\n"), 0o644); err != nil {
				return err
			}
			close(holderIn)
			<-holderRelease
			return nil
		})
	}()
	select {
	case <-holderIn:
	case err := <-holderDone:
		t.Fatalf("WithExclusiveSet failed on case-variant aliases: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("WithExclusiveSet self-deadlocked on case-variant aliases")
	}

	waiterIn := make(chan struct{})
	waiterDone := make(chan error, 1)
	go func() {
		waiterDone <- WithExclusive(missingLower, func() error {
			close(waiterIn)
			return nil
		})
	}()
	select {
	case <-waiterIn:
		t.Fatal("WithExclusive via alternate case did not contend after file creation")
	case <-time.After(100 * time.Millisecond):
	}

	close(holderRelease)
	for _, done := range []chan error{holderDone, waiterDone} {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("lock call failed: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("lock call did not finish after release")
		}
	}
}
