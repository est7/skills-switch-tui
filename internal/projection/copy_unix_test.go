//go:build !windows

package projection

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/est7/skills-switch-tui/internal/catalog"
)

func TestFIFOCopyDoesNotCrashMaintenance(t *testing.T) {
	_, projectRoot, _, loaded, manager := setupCopyTestCatalog(t, "good", "damaged")
	var good, damaged catalog.Skill
	for _, src := range loaded.Sources {
		for _, s := range src.Skills {
			if s.Name == "good" {
				good = s
			} else {
				damaged = s
			}
		}
	}
	if err := manager.SetEnabled([]catalog.Skill{good, damaged}, catalog.ClientAgy, true); err != nil {
		t.Fatal(err)
	}

	// Plant a FIFO inside damaged copy so hashSkillDir returns an unsupported-file-type error.
	damagedCopy := filepath.Join(projectRoot, ".agents", "skills", "damaged")
	fifoPath := filepath.Join(damagedCopy, "pipe.fifo")
	if err := syscall.Mkfifo(fifoPath, 0o644); err != nil {
		t.Skipf("mkfifo unavailable: %v", err)
	}
	if state, err := manager.State(damaged, catalog.ClientAgy); err != nil || state != StateConflict {
		t.Fatalf("FIFO-tampered copy state = %q, %v; want conflict without error", state, err)
	}

	// Edit good's SSOT and verify RefreshCopies refreshes good without aborting on damaged.
	if err := os.WriteFile(filepath.Join(good.Path, "SKILL.md"), []byte("---\nname: good\ndescription: v2\n---\n# v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	refreshed, err := manager.RefreshCopies(loaded.Sources, ScopeProject)
	if err != nil || len(refreshed) != 1 || refreshed[0].Name != "good" {
		t.Fatalf("RefreshCopies with sibling FIFO copy = %#v, %v; want only good refreshed", refreshed, err)
	}
}
