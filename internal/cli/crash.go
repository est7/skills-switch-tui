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
	"github.com/est7/agentrig/internal/source"
	"github.com/spf13/cobra"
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

func redactCrashStack(s string) string {
	s = ansi.Strip(s)
	s = source.SanitizeOutput(s)
	s = bearerPattern.ReplaceAllString(s, "$1 <redacted>")
	s = secretKVPattern.ReplaceAllString(s, "$1$2<redacted>")
	return s
}

// redactCrashArgs retains ONLY recognized subcommand names from root's command
// tree and recognized flag names (without values). Every positional argument
// and flag value is replaced with "<redacted>" so structured payloads such as
// inline MCP JSON never reach crash reports.
func redactCrashArgs(root *cobra.Command, args []string) []string {
	knownBoolFlags := map[string]bool{}
	knownValueFlags := map[string]bool{}
	if root != nil {
		collectKnownFlags(root, knownBoolFlags, knownValueFlags)
	}

	cur := root
	out := make([]string, 0, len(args))
	expectValue := false
	afterDoubleDash := false

	for _, arg := range args {
		if afterDoubleDash {
			out = append(out, "<redacted>")
			continue
		}
		if expectValue {
			out = append(out, "<redacted>")
			expectValue = false
			continue
		}
		if arg == "--" {
			out = append(out, "--")
			afterDoubleDash = true
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name, _, hasEq := strings.Cut(arg, "=")
			flagName := strings.TrimPrefix(name, "--")
			switch {
			case knownBoolFlags[flagName]:
				out = append(out, name)
			case knownValueFlags[flagName]:
				out = append(out, name)
				if hasEq {
					out = append(out, "<redacted>")
				} else {
					expectValue = true
				}
			default:
				out = append(out, "<redacted>")
			}
			continue
		}
		if strings.HasPrefix(arg, "-") && len(arg) > 1 {
			if arg == "-h" || arg == "-y" {
				out = append(out, arg)
			} else {
				out = append(out, "<redacted>")
			}
			continue
		}
		if cur != nil {
			if child := findDirectSubcommand(cur, arg); child != nil {
				out = append(out, child.Name())
				cur = child
				continue
			}
		}
		out = append(out, "<redacted>")
	}
	return out
}

func collectKnownFlags(cmd *cobra.Command, boolFlags, valueFlags map[string]bool) {
	record := func(name, typ string) {
		if typ == "bool" {
			boolFlags[name] = true
		} else {
			valueFlags[name] = true
		}
	}
	cmd.PersistentFlags().VisitAll(func(f *pflagFlag) { record(f.Name, f.Value.Type()) })
	cmd.Flags().VisitAll(func(f *pflagFlag) { record(f.Name, f.Value.Type()) })
	boolFlags["help"] = true
	for _, child := range cmd.Commands() {
		collectKnownFlags(child, boolFlags, valueFlags)
	}
}

func findDirectSubcommand(parent *cobra.Command, token string) *cobra.Command {
	for _, child := range parent.Commands() {
		if child.Name() == token {
			return child
		}
		for _, alias := range child.Aliases {
			if alias == token {
				return child
			}
		}
	}
	return nil
}

func isKnownBoolFlag(flag string) bool {
	switch flag {
	case "--json", "--pretty", "--help", "--version", "--dry-run", "--archive", "--yes", "--all", "--clear-repos", "--repos", "--text":
		return true
	default:
		return false
	}
}

// writeCrashDump writes a redacted JSON crash report to
// $RIG_STATE_DIR/crashes/crash-<ts>-<pid>.json with 0600 permissions.
// Raw panic values and arbitrary argv payloads are intentionally excluded.
func writeCrashDump(root *cobra.Command, args []string, panicVal any, stack []byte) (string, error) {
	crashesDir := filepath.Join(resolveStateDir(), "crashes")
	if err := os.MkdirAll(crashesDir, 0o700); err != nil {
		return "", err
	}
	now := time.Now().UTC()
	filename := fmt.Sprintf("crash-%s-%d.json", now.Format("20060102T150405.000Z"), os.Getpid())
	path := filepath.Join(crashesDir, filename)
	dump := map[string]any{
		"ts":         now.Format(time.RFC3339Nano),
		"args":       redactCrashArgs(root, args),
		"panic_type": fmt.Sprintf("%T", panicVal),
		"stack":      redactCrashStack(string(stack)),
		"trace_id":   traceID(),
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
