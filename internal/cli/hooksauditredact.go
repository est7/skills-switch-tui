package cli

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// The human `hooks audit` view prints strings read from client config,
// which can carry credentials and terminal control sequences. These helpers
// make such a string safe to print; the --json report keeps the raw values.

// shellPlaceholder stands in for a command whose executable cannot be
// named without evaluating the shell.
const shellPlaceholder = "<shell>"

// shellExecutable returns the program a POSIX shell command line runs: the
// first word after any leading NAME=value assignments, with its quoting
// removed, and nothing after it. It reports false when that word's
// boundary depends on shell evaluation it does not model: an unclosed
// quote, a newline, a parameter expansion or command substitution, a
// comment, or a control operator.
func shellExecutable(command string) (string, bool) {
	runes := []rune(command)
	var word strings.Builder
	inWord, nameSoFar, assignment := false, true, false
	quoted := func() { inWord, nameSoFar = true, false }
	for i := 0; i < len(runes); i++ {
		r := runes[i]
		switch {
		case r == '\n' || r == '`' || r == '$' || strings.ContainsRune(";|&<>()", r):
			return "", false
		case r == '#' && !inWord:
			return "", false
		case r == '\'':
			end := indexRune(runes, i+1, '\'')
			if end < 0 {
				return "", false
			}
			word.WriteString(string(runes[i+1 : end]))
			i = end
			quoted()
		case r == '"':
			end, ok := readDoubleQuoted(runes, i+1, &word)
			if !ok {
				return "", false
			}
			i = end
			quoted()
		case r == '\\':
			if i+1 >= len(runes) || runes[i+1] == '\n' {
				return "", false
			}
			i++
			word.WriteRune(runes[i])
			quoted()
		case r == ' ' || r == '\t':
			if !inWord {
				continue
			}
			if !assignment {
				return word.String(), word.Len() > 0
			}
			word.Reset()
			inWord, nameSoFar, assignment = false, true, false
		case r == '=' && nameSoFar && inWord:
			assignment, nameSoFar = true, false
			word.WriteRune(r)
		default:
			if nameSoFar && !isShellNameRune(r, !inWord) {
				nameSoFar = false
			}
			word.WriteRune(r)
			inWord = true
		}
	}
	if !inWord || assignment {
		return "", false
	}
	return word.String(), word.Len() > 0
}

// readDoubleQuoted copies a double-quoted string starting after its opening
// quote into word and returns the index of the closing quote. A backslash
// escapes only ", \, $, and `, as in the shell; an expansion or command
// substitution inside makes the word unknown.
func readDoubleQuoted(runes []rune, start int, word *strings.Builder) (int, bool) {
	for j := start; j < len(runes); j++ {
		switch c := runes[j]; {
		case c == '"':
			return j, true
		case c == '$' || c == '`':
			return 0, false
		case c == '\\' && j+1 < len(runes) && strings.ContainsRune("\"\\$`", runes[j+1]):
			j++
			word.WriteRune(runes[j])
		case c == '\\' && j+1 < len(runes) && runes[j+1] == '\n':
			return 0, false
		default:
			word.WriteRune(c)
		}
	}
	return 0, false
}

func indexRune(runes []rune, start int, target rune) int {
	for j := start; j < len(runes); j++ {
		if runes[j] == target {
			return j
		}
	}
	return -1
}

func isShellNameRune(r rune, first bool) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (!first && r >= '0' && r <= '9')
}

var (
	schemeURL = regexp.MustCompile(`[A-Za-z][A-Za-z0-9+.-]*://[^\s"'<>]+`)
	// userInfo is a user:password@ prefix before a host without a scheme,
	// as in a git:user:token@host/path package source.
	userInfo         = regexp.MustCompile(`[^\s/@:"'<>]+:[^\s/@:"'<>]+@([^\s/@:"'<>]+\.[^\s/@:"'<>]+[/:])`)
	quotedLiteral    = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)
	redactedLiteral  = `"…"`
	strippedURLParts = "<url>"
)

// humanText makes a config-derived string safe for the terminal: it drops
// ANSI sequences, escapes the remaining control characters, and removes
// URL credentials, queries, and fragments.
func humanText(value string) string {
	value = ansi.Strip(value)
	var escaped strings.Builder
	for _, r := range value {
		if r < 0x20 || (r >= 0x7f && r <= 0x9f) {
			fmt.Fprintf(&escaped, `\x%02x`, r)
			continue
		}
		escaped.WriteRune(r)
	}
	value = schemeURL.ReplaceAllStringFunc(escaped.String(), func(raw string) string {
		parsed, err := url.Parse(raw)
		if err != nil || parsed.Host == "" {
			return strippedURLParts
		}
		return parsed.Scheme + "://" + parsed.Host + parsed.EscapedPath()
	})
	return userInfo.ReplaceAllString(value, "$1")
}

// humanError is humanText for a source error, which may quote the input a
// parser rejected; every quoted literal is redacted so a malformed secret
// is never echoed, keeping the error's structure.
func humanError(message string) string {
	return quotedLiteral.ReplaceAllString(humanText(message), redactedLiteral)
}
