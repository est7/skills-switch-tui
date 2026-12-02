package hooks

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/est7/skills-switch-tui/internal/hooks/hookstest"
)

var update = flag.Bool("update", false, "rewrite golden files")

// TestAuditFourClientGolden pins the whole audit report of a fixture that
// holds every client's sources (spec §4 acceptance 1-3): with one malformed
// agy hooks file the report is incomplete and keeps every surviving row;
// without it the same report is complete. Neither run may write to the
// fixture or run a hook, even with every fixture directory read-only.
func TestAuditFourClientGolden(t *testing.T) {
	for _, tt := range []struct {
		name      string
		malformed bool
		golden    string
	}{
		{name: "malformed", malformed: true, golden: "audit-four-client-incomplete.golden.json"},
		{name: "clean", malformed: false, golden: "audit-four-client-complete.golden.json"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			f := hookstest.Build(t, tt.malformed)
			f.ReadOnly(t)
			before := f.TreeHash(t)
			report, err := Audit(Options{
				UserHome:      f.Home,
				ProjectRoot:   f.Project,
				ResourcesRoot: f.Resources,
				Clients:       client.DefaultRegistry(),
			})
			if err != nil {
				t.Fatalf("Audit() error = %v", err)
			}
			if after := f.TreeHash(t); after != before {
				t.Fatal("Audit() changed the fixture tree")
			}
			if f.Fired() {
				t.Fatal("Audit() ran a hook")
			}
			if report.Complete == tt.malformed {
				t.Fatalf("report complete = %t with malformed = %t", report.Complete, tt.malformed)
			}
			data, err := json.MarshalIndent(report, "", "  ")
			if err != nil {
				t.Fatal(err)
			}
			assertGolden(t, filepath.Join("testdata", tt.golden), f.Normalize(append(data, '\n')))
		})
	}
}

// TestAuditFourClientMalformedSourceKeepsSurvivingRows reads the
// incomplete report for what the golden alone does not say: the malformed
// file is the one source error, and every other client's rows survive.
func TestAuditFourClientMalformedSourceKeepsSurvivingRows(t *testing.T) {
	f := hookstest.Build(t, true)
	report, err := Audit(Options{UserHome: f.Home, ProjectRoot: f.Project, ResourcesRoot: f.Resources, Clients: client.DefaultRegistry()})
	if err != nil {
		t.Fatal(err)
	}
	var errored []string
	for _, source := range report.Sources {
		if source.State == SourceError {
			errored = append(errored, source.Path)
		}
	}
	if len(errored) != 1 || errored[0] != f.Malformed {
		t.Fatalf("error sources = %v, want only %s", errored, f.Malformed)
	}
	clients := map[client.ID]bool{}
	for _, item := range report.Items {
		clients[item.Client] = true
	}
	for _, id := range []client.ID{client.Claude, client.Codex, client.Agy, client.Pi} {
		if !clients[id] {
			t.Fatalf("no surviving %s rows in %+v", id, report.Items)
		}
	}
	trust := map[string]TrustStatus{}
	for _, item := range report.Items {
		if item.Trust != nil {
			trust[item.Command] = item.Trust.Status
		}
	}
	for command, want := range map[string]TrustStatus{"codex-trusted": TrustTrusted, "codex-untrusted": TrustUntrusted, "codex-modified": TrustModified} {
		if trust[command] != want {
			t.Fatalf("%s trust = %q, want %q", command, trust[command], want)
		}
	}
}

func assertGolden(t *testing.T, path string, got []byte) {
	t.Helper()
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read golden %s (run with -update to create it): %v", path, err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("%s differs from the report (run with -update after checking the diff):\n%s", path, got)
	}
}
