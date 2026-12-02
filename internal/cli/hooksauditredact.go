package cli

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
)

// The human `hooks audit` view prints strings read from client config,
// which can carry credentials and terminal control sequences. These helpers
// make such a string safe to print; the --json report keeps the raw values.

// shellPlaceholder stands in for a command whose executable cannot be
// named without evaluating the shell.
const shellPlaceholder = "<shell>"

// shellExecutable returns the program a POSIX shell command line runs: the
// first word after any leading NAME=value or NAME+=value assignments, with
// its quoting removed, and nothing after it. It reports false when that
// word's boundary depends on shell evaluation it does not model: an
// unclosed quote, a newline, a parameter expansion or command
// substitution, a comment, a control operator, or a program word holding
// '=' (an assignment form it does not parse).
func shellExecutable(command string) (string, bool) {
	runes := []rune(command)
	var word strings.Builder
	// sawEquals marks a word holding '=' anywhere; a program word that
	// does is some assignment syntax this scanner does not model.
	inWord, nameSoFar, assignment, sawEquals := false, true, false, false
	quoted := func() { inWord, nameSoFar = true, false }
	program := func() (string, bool) {
		if sawEquals || word.Len() == 0 || strings.ContainsRune(word.String(), '=') {
			return "", false
		}
		return word.String(), true
	}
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
				return program()
			}
			word.Reset()
			inWord, nameSoFar, assignment, sawEquals = false, true, false, false
		case r == '=' && nameSoFar && inWord:
			assignment, nameSoFar, sawEquals = true, false, true
			word.WriteRune(r)
		case r == '+' && nameSoFar && inWord && i+1 < len(runes) && runes[i+1] == '=':
			// NAME+=value appends in bash, and assigns all the same.
			i++
			assignment, nameSoFar, sawEquals = true, false, true
			word.WriteString("+=")
		default:
			if r == '=' {
				sawEquals = true
			}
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
	return program()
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
	token           = regexp.MustCompile(`\S+`)
	quotedLiteral   = regexp.MustCompile(`"(?:[^"\\]|\\.)*"|'(?:[^'\\]|\\.)*'`)
	redactedLiteral = `"…"`
	redactedURL     = "<redacted-url>"
	// urlHost is a host[:port] a URL may keep; anything else left in the
	// authority after its last '@' is a credential the token split cut.
	urlHost = regexp.MustCompile(`^(?:[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)*|\[[0-9A-Fa-f:.]+\])(?::[0-9]+)?$`)
)

// humanText makes a config-derived string safe for the terminal: it drops
// ANSI sequences, escapes the remaining control, bidi, and format
// characters, and strips credentials, queries, and fragments from every
// whitespace-delimited token that is a URL or carries user:password@.
func humanText(value string) string {
	return token.ReplaceAllStringFunc(escapeControls(ansi.Strip(value)), redactLocator)
}

// humanError is humanText for a source error, which may quote the input a
// parser rejected: every quoted literal is redacted first, whole, so a
// malformed secret is never echoed, and the error keeps its structure.
func humanError(message string) string {
	return humanText(quotedLiteral.ReplaceAllString(message, redactedLiteral))
}

func escapeControls(value string) string {
	var escaped strings.Builder
	for _, r := range value {
		switch {
		case r < 0x20 || (r >= 0x7f && r <= 0x9f):
			fmt.Fprintf(&escaped, `\x%02x`, r)
		case unicode.Is(unicode.Bidi_Control, r) || unicode.Is(unicode.Cf, r):
			if r > 0xffff {
				fmt.Fprintf(&escaped, `\U%08x`, r)
			} else {
				fmt.Fprintf(&escaped, `\u%04x`, r)
			}
		default:
			escaped.WriteRune(r)
		}
	}
	return escaped.String()
}

// redactLocator strips what can carry a secret from one token: for a
// scheme://… URL, everything up to the last '@' after the scheme and
// everything from the first '?' or '#'; for a scheme-less
// user:password@host locator, everything up to the last '@'. It keeps
// what precedes the scheme (a quote or a git: wrapper) and a closing quote
// matching an opening one. Other tokens pass unchanged, so plugin@market
// names and npm:@scope/name@version specs stay readable.
func redactLocator(field string) string {
	if strings.HasPrefix(field, "npm:") && !strings.ContainsAny(field, "?#") && !strings.Contains(field, "://") {
		return field
	}
	if at := strings.Index(field, "://"); at >= 0 {
		start := at
		for start > 0 && isSchemeRune(rune(field[start-1])) {
			start--
		}
		if start == at {
			return redactedURL
		}
		prefix, rest := field[:at+3], field[at+3:]
		rest = cutQuery(rest)
		if index := strings.LastIndex(rest, "@"); index >= 0 {
			rest = rest[index+1:]
		}
		host, _, _ := strings.Cut(rest, "/")
		if !urlHost.MatchString(strings.TrimRight(host, `"'`)) {
			return prefix[:start] + redactedURL
		}
		return prefix + rest + closingQuote(prefix, field)
	}
	wrapper, locator := "", field
	if rest, ok := strings.CutPrefix(field, "git:"); ok {
		wrapper, locator = "git:", rest
	}
	colon, at := strings.Index(locator, ":"), strings.LastIndex(locator, "@")
	if colon < 0 || at < colon {
		return field
	}
	rest := cutQuery(locator[at+1:])
	host, _, _ := strings.Cut(rest, "/")
	host, _, _ = strings.Cut(host, ":")
	if !urlHost.MatchString(host) {
		return wrapper + redactedURL
	}
	return wrapper + rest
}

func cutQuery(value string) string {
	if index := strings.IndexAny(value, "?#"); index >= 0 {
		return value[:index]
	}
	return value
}

// closingQuote returns the quote that closed a token opened with one, so
// a quoted URL whose tail was cut still reads as quoted.
func closingQuote(prefix, field string) string {
	for _, quote := range []string{`"`, "'"} {
		if strings.HasPrefix(prefix, quote) && strings.HasSuffix(field, quote) && len(field) > 1 {
			return quote
		}
	}
	return ""
}

func isSchemeRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '+' || r == '.' || r == '-'
}

// packageLabel names a Pi package source in the human view. The source is
// sanitized as one field, spaces included, so no part of a credential can
// fall outside the token that is redacted; a label still holding '@' or
// whitespace afterwards, other than an npm spec's, becomes a placeholder.
func packageLabel(source string) string {
	label := redactLocator(source)
	if strings.HasPrefix(label, "npm:") {
		return label
	}
	if strings.ContainsAny(label, "@ \t") || strings.Contains(label, redactedURL) {
		return "<package>"
	}
	return label
}
