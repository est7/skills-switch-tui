package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"
)

// resolveStateDir returns AgentRig's single runtime state directory:
// $RIG_STATE_DIR when set, else ~/.rig. It never creates the directory on disk.
func resolveStateDir() string {
	if env := strings.TrimSpace(os.Getenv("RIG_STATE_DIR")); env != "" {
		return env
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join(os.TempDir(), ".rig")
	}
	return filepath.Join(home, ".rig")
}

// traceID reads the optional caller trace identifier strictly from the environment.
func traceID() string {
	if v := strings.TrimSpace(os.Getenv("RIG_TRACE_ID")); v != "" {
		return v
	}
	return strings.TrimSpace(os.Getenv("AGENT_TRACE_ID"))
}

var secretKVPattern = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:TOKEN|SECRET|PASSWORD|PASSWD|API_KEY|APIKEY|AUTH|COOKIE|PRIVATE_KEY)[A-Z0-9_]*)\s*([=:])\s*([^\s"',;]+)`)
var bearerPattern = regexp.MustCompile(`(?i)\b(Bearer|Basic)\s+[A-Za-z0-9._~+/=-]+`)

func redactCrashText(s string) string {
	s = bearerPattern.ReplaceAllString(s, "$1 <redacted>")
	s = secretKVPattern.ReplaceAllString(s, "$1$2<redacted>")
	return humanText(s)
}

func redactCrashStack(s string) string {
	s = ansi.Strip(s)
	s = bearerPattern.ReplaceAllString(s, "$1 <redacted>")
	s = secretKVPattern.ReplaceAllString(s, "$1$2<redacted>")
	return s
}

// redactCrashArgs keeps command words and flag names while redacting all flag
// values and positional arguments that might carry secrets or user content.
func redactCrashArgs(args []string) []string {
	out := make([]string, 0, len(args))
	expectValue := false
	for i, arg := range args {
		if expectValue {
			out = append(out, "<redacted>")
			expectValue = false
			continue
		}
		switch {
		case arg == "--":
			out = append(out, "--")
			for range args[i+1:] {
				out = append(out, "<redacted>")
			}
			return out
		case strings.HasPrefix(arg, "--"):
			name, _, hasEq := strings.Cut(arg, "=")
			out = append(out, name)
			if !hasEq && !isKnownBoolFlag(name) {
				expectValue = true
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			out = append(out, arg)
		case i < 3:
			out = append(out, redactCrashText(arg))
		default:
			out = append(out, "<redacted>")
		}
	}
	return out
}

func isKnownBoolFlag(flag string) bool {
	switch flag {
	case "--json", "--pretty", "--help", "--version", "--dry-run", "--archive", "--yes", "--all", "--clear-repos", "--enabled", "--repos", "--timeout", "--fail-mode", "--text":
		return true
	default:
		return false
	}
}

// writeCrashDump writes a redacted JSON crash report to
// $RIG_STATE_DIR/crashes/crash-<ts>-<pid>.json with restricted permissions.
func writeCrashDump(args []string, panicVal any, stack []byte) (string, error) {
	crashesDir := filepath.Join(resolveStateDir(), "crashes")
	if err := os.MkdirAll(crashesDir, 0o700); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	filename := fmt.Sprintf("crash-%s-%d.json", now.Format("20060102T150405.000Z"), os.Getpid())
	path := filepath.Join(crashesDir, filename)
	dump := map[string]any{
		"ts":       now.Format(time.RFC3339Nano),
		"args":     redactCrashArgs(args),
		"panic":    redactCrashText(fmt.Sprint(panicVal)),
		"stack":    redactCrashStack(string(stack)),
		"trace_id": traceID(),
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(dump); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil {
		return "", err
	}
	return path, nil
}
