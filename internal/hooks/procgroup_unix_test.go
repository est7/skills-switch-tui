//go:build !windows

package hooks

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A handler that starts processes at the moment of its timeout must not leave
// one behind: a single signal to the group misses a process being forked.
func TestRunChildLeavesNoProcessOfABusyHandler(t *testing.T) {
	dir := t.TempDir()
	survivors := filepath.Join(dir, "survivors")
	// It writes all the time, so it also ends when this test is killed.
	script := `#!/bin/sh
i=0
while [ $i -lt 400 ] && echo; do
  (sleep 2 && echo left >> survivors) &
  i=$((i + 1))
done
while echo; do sleep 1; done
`
	if err := os.WriteFile(filepath.Join(dir, "busy.sh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	const runs = 30
	for range runs {
		_, why, err := runChild(context.Background(), dir, Handler{Argv: []string{"./busy.sh"}}, nil, os.Environ(), 60*time.Millisecond)
		if err != nil || !strings.HasPrefix(why, "timed out") {
			t.Fatalf("run = %q, %v, want a timeout", why, err)
		}
	}
	time.Sleep(2500 * time.Millisecond)
	if data, err := os.ReadFile(survivors); err == nil {
		t.Fatalf("%d processes outlived %d timed-out handlers", strings.Count(string(data), "\n"), runs)
	}
}
