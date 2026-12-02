package hooks

import (
	"errors"
	"fmt"
	"regexp"
	"regexp/syntax"
	"strings"
	"unicode"
)

// matcherVerdict is whether Codex compiles a group matcher, and so loads
// the group's handlers.
type matcherVerdict int

const (
	matcherLoads matcherVerdict = iota
	matcherSkipped
	// matcherUnsure is a matcher the audit cannot settle: Go's RE2 rejects
	// it but Rust's regex crate may accept it, or it uses syntax the
	// audit does not model.
	matcherUnsure
)

var codexPlainMatcher = regexp.MustCompile(`^[A-Za-z0-9_|]+$`)

// codexMatcherVerdict decides whether Codex 0.172.0's HookMatcher::new
// accepts a matcher: "", "*", and plain name lists always; anything else
// must compile with Rust's regex crate. Go's RE2 stands in for it only on
// the syntax both read alike. The pattern is scanned first: a construct
// the regex crate rejects while RE2 accepts it settles the matcher as
// skipped, Rust-only flags (u, R) are dropped for the RE2 check, and
// syntax the scan does not model leaves it unsure. The returned reason
// explains a verdict other than matcherLoads.
//
// The verdicts are pinned against codex-cli 0.172.0 hooks/list in
// TestCodexMatcherVerdictMatchesCodex.
func codexMatcherVerdict(matcher string) (matcherVerdict, string) {
	if matcher == "" || matcher == "*" || codexPlainMatcher.MatchString(matcher) {
		return matcherLoads, ""
	}
	scan := rustPatternScan{names: map[string]bool{}}
	pattern, verdict, reason := scan.translate(matcher)
	if verdict != matcherLoads {
		return verdict, reason
	}
	_, err := regexp.Compile(pattern)
	if err == nil {
		return matcherLoads, ""
	}
	var parseErr *syntax.Error
	if errors.As(err, &parseErr) {
		switch parseErr.Code {
		case syntax.ErrMissingParen, syntax.ErrUnexpectedParen, syntax.ErrMissingBracket, syntax.ErrTrailingBackslash:
			return matcherSkipped, err.Error()
		case syntax.ErrInvalidCharRange:
			// RE2 also reports unknown \p names and POSIX classes this
			// way, which the regex crate may know.
			if !strings.Contains(matcher, `\p`) && !strings.Contains(matcher, `\P`) && !strings.Contains(matcher, "[:") {
				return matcherSkipped, err.Error()
			}
		}
	}
	return matcherUnsure, err.Error()
}

// rustPatternScan rewrites a regex-crate pattern into the RE2 pattern with
// the same acceptance, or settles its verdict without RE2.
type rustPatternScan struct {
	names     map[string]bool
	noUnicode bool
}

// rustCountedRepeat is a regex-crate counted repetition, which allows
// ASCII whitespace around its numbers and comma.
var rustCountedRepeat = regexp.MustCompile(`^\{[ \t\n\v\f\r]*[0-9]+[ \t\n\v\f\r]*(,[ \t\n\v\f\r]*([0-9]+[ \t\n\v\f\r]*)?)?\}`)

var rustRepeatSpace = regexp.MustCompile(`[ \t\n\v\f\r]+`)

func (s *rustPatternScan) translate(pattern string) (string, matcherVerdict, string) {
	var out strings.Builder
	for index := 0; index < len(pattern); {
		rest := pattern[index:]
		var length int
		var verdict matcherVerdict
		var reason string
		written := ""
		switch rest[0] {
		case '\\':
			length, verdict, reason = rustEscape(rest)
		case '{':
			length = len(rustCountedRepeat.FindString(rest))
			switch {
			case length > 0:
			case containsNonASCII(rest[:repeatEnd(rest)]):
				// The regex crate allows any Unicode whitespace around the
				// numbers, which the ASCII scan does not model.
				verdict, reason = matcherUnsure, "a { with non-ASCII text is not modeled"
			default:
				verdict, reason = matcherSkipped, "a { that does not start a counted repetition"
			}
			written = rustRepeatSpace.ReplaceAllString(rest[:length], "")
		case '[':
			length, verdict, reason = rustClass(rest, s.noUnicode)
		case '(':
			if strings.HasPrefix(rest, "(?") {
				length, written, verdict, reason = s.group(rest)
			} else {
				length = 1
			}
		default:
			length = 1
		}
		if verdict != matcherLoads {
			return "", verdict, reason
		}
		if written == "" {
			written = rest[:length]
		}
		out.WriteString(written)
		index += length
	}
	if s.noUnicode && containsAny(pattern, ".", "[^", `\W`, `\S`, `\D`, `\p`, `\P`, `\x`, "[:^") {
		return "", matcherUnsure, "with Unicode off (-u) the regex crate rejects anything that can match invalid UTF-8"
	}
	return out.String(), matcherLoads, ""
}

func containsAny(text string, parts ...string) bool {
	for _, part := range parts {
		if strings.Contains(text, part) {
			return true
		}
	}
	return false
}

// rustEscape measures the escape at the start of pattern.
func rustEscape(pattern string) (int, matcherVerdict, string) {
	if len(pattern) < 2 {
		return 1, matcherLoads, "" // RE2 reports the trailing backslash
	}
	c := pattern[1]
	switch {
	case c >= '0' && c <= '9':
		return 0, matcherSkipped, "the regex crate has no backreferences or octal escapes"
	case c < 0x80 && !isASCIIAlnum(c):
		return 2, matcherLoads, ""
	case strings.IndexByte("dDwWsSAzntrfva", c) >= 0:
		return 2, matcherLoads, ""
	case c == 'b' || c == 'B':
		if len(pattern) > 2 && pattern[2] == '{' {
			for _, special := range []string{`\b{start}`, `\b{end}`, `\b{start-half}`, `\b{end-half}`} {
				if strings.HasPrefix(pattern, special) {
					return len(special), matcherLoads, ""
				}
			}
			return 0, matcherSkipped, `the regex crate knows only \b{start}, \b{end}, \b{start-half}, and \b{end-half}`
		}
		return 2, matcherLoads, ""
	case c == 'p' || c == 'P':
		if len(pattern) > 2 && pattern[2] == '{' {
			end := strings.IndexByte(pattern, '}')
			if end < 0 {
				return 2, matcherLoads, ""
			}
			if strings.HasPrefix(pattern[3:end], "^") {
				return 0, matcherSkipped, `the regex crate does not negate \p{...} with ^`
			}
			return end + 1, matcherLoads, ""
		}
		return min(3, len(pattern)), matcherLoads, ""
	case c == 'x':
		if len(pattern) > 2 && pattern[2] == '{' {
			if end := strings.IndexByte(pattern, '}'); end > 0 {
				return end + 1, matcherLoads, ""
			}
		}
		return min(4, len(pattern)), matcherLoads, ""
	default:
		return 0, matcherUnsure, `the escape \` + string(c) + " is not modeled"
	}
}

var rustPOSIXClasses = map[string]bool{
	"alnum": true, "alpha": true, "ascii": true, "blank": true, "cntrl": true, "digit": true, "graph": true,
	"lower": true, "print": true, "punct": true, "space": true, "upper": true, "word": true, "xdigit": true,
}

// rustClass measures the bracketed class at the start of pattern. Nested
// classes and set operations (&&, --, ~~), which RE2 reads as literals,
// leave the matcher unsure.
func rustClass(pattern string, noUnicode bool) (int, matcherVerdict, string) {
	index := 1
	if index < len(pattern) && pattern[index] == '^' {
		index++
	}
	if index < len(pattern) && pattern[index] == ']' {
		index++
	}
	for index < len(pattern) {
		rest := pattern[index:]
		switch {
		case rest[0] == ']':
			return index + 1, matcherLoads, ""
		case strings.HasPrefix(rest, "[:"):
			end := strings.Index(rest, ":]")
			if end < 0 || !rustPOSIXClasses[strings.TrimPrefix(rest[2:end], "^")] {
				return 0, matcherUnsure, "nested classes are not modeled"
			}
			index += end + 2
		case rest[0] == '[':
			return 0, matcherUnsure, "nested classes are not modeled"
		case rest[0] >= 0x80 && noUnicode:
			return 0, matcherUnsure, "a non-ASCII class member with Unicode off (-u) is not modeled"
		case strings.HasPrefix(rest, "&&"), strings.HasPrefix(rest, "--"), strings.HasPrefix(rest, "~~"):
			return 0, matcherUnsure, "class set operations are not modeled"
		case rest[0] == '\\':
			length, verdict, reason := rustEscape(rest)
			if verdict != matcherLoads {
				return 0, verdict, reason
			}
			index += length
			classEscape := length >= 2 && strings.IndexByte("dDwWsSpP", rest[1]) >= 0
			if classEscape && index+1 < len(pattern) && pattern[index] == '-' && pattern[index+1] != ']' && pattern[index+1] != '-' {
				return 0, matcherSkipped, "a class escape cannot bound a range"
			}
		default:
			index++
		}
	}
	return len(pattern), matcherLoads, "" // RE2 reports the missing ]
}

// group measures the (? group opener at the start of pattern and returns
// its RE2 spelling: named groups become plain groups, and the u and R
// flags, which RE2 lacks and which change no acceptance, are dropped.
func (s *rustPatternScan) group(pattern string) (int, string, matcherVerdict, string) {
	for _, opener := range []string{"(?P<", "(?<"} {
		if !strings.HasPrefix(pattern, opener) {
			continue
		}
		end := strings.IndexByte(pattern[len(opener):], '>')
		if end < 0 {
			return 0, "", matcherSkipped, "unterminated group name"
		}
		name := pattern[len(opener) : len(opener)+end]
		if !rustGroupName(name) {
			if !rustGroupNameASCII(name) {
				return 0, "", matcherSkipped, "invalid group name " + name
			}
			// Only non-ASCII runes fail, and Go's Unicode tables may lag
			// the regex crate's.
			return 0, "", matcherUnsure, "group name " + name + " uses Unicode the audit does not model"
		}
		if s.names[name] {
			return 0, "", matcherSkipped, "duplicate group name " + name
		}
		s.names[name] = true
		// RE2 accepts only ASCII names, so a valid name goes in as a
		// placeholder.
		return len(opener) + end + 1, fmt.Sprintf("(?P<g%d>", len(s.names)), matcherLoads, ""
	}
	var on, off strings.Builder
	seen := map[byte]bool{}
	negated, dangling := false, false
	index := 2
	for ; index < len(pattern) && pattern[index] != ':' && pattern[index] != ')'; index++ {
		c := pattern[index]
		switch {
		case c == '-':
			if negated {
				return 0, "", matcherSkipped, "repeated flag negation"
			}
			negated, dangling = true, true
			continue
		case strings.IndexByte("imsUuRx", c) < 0:
			return 0, "", matcherSkipped, "unknown group flag " + string(c)
		case seen[c]:
			return 0, "", matcherSkipped, "duplicate flag " + string(c)
		case c == 'x':
			return 0, "", matcherUnsure, "verbose mode (x) is not modeled"
		}
		seen[c], dangling = true, false
		switch {
		case c == 'u' && negated:
			s.noUnicode = true
		case c == 'u' || c == 'R':
		case negated:
			off.WriteByte(c)
		default:
			on.WriteByte(c)
		}
	}
	if index >= len(pattern) {
		return len(pattern), pattern, matcherLoads, "" // RE2 reports the missing )
	}
	terminator := pattern[index]
	switch {
	case terminator == ')' && index == 2:
		return 0, "", matcherSkipped, "empty flag group"
	case dangling:
		return 0, "", matcherSkipped, "dangling flag negation"
	}
	flags := on.String()
	if off.Len() > 0 {
		flags += "-" + off.String()
	}
	switch {
	case flags != "":
		return index + 1, "(?" + flags + string(terminator), matcherLoads, ""
	case terminator == ':':
		return index + 1, "(?:", matcherLoads, ""
	default:
		// A group of only dropped flags, such as (?u), sets nothing RE2
		// needs; an empty group keeps the output non-empty.
		return index + 1, "(?:)", matcherLoads, ""
	}
}

// rustGroupName is the regex crate's capture name rule (is_capture_char):
// _ or an alphabetic rune first, then alphanumeric runes, _, ., [, or ].
// Rust's char::is_alphabetic is the Unicode Alphabetic property: letters,
// letter numbers (Nl), and Other_Alphabetic, which holds combining vowel
// signs such as U+093F; is_alphanumeric adds every number.
func rustGroupName(name string) bool {
	if name == "" {
		return false
	}
	for index, r := range name {
		alphabetic := r == '_' || unicode.In(r, unicode.Letter, unicode.Nl, unicode.Other_Alphabetic)
		if index == 0 && !alphabetic {
			return false
		}
		if !alphabetic && !unicode.IsNumber(r) && r != '.' && r != '[' && r != ']' {
			return false
		}
	}
	return true
}

// rustGroupNameASCII applies the capture name rule to the ASCII runes of
// name only, where Go and the regex crate agree exactly.
func rustGroupNameASCII(name string) bool {
	if name == "" {
		return false
	}
	for index := 0; index < len(name); index++ {
		c := name[index]
		if c >= 0x80 {
			continue
		}
		letter := c == '_' || (c|0x20 >= 'a' && c|0x20 <= 'z')
		if index == 0 && !letter {
			return false
		}
		if !letter && (c < '0' || c > '9') && c != '.' && c != '[' && c != ']' {
			return false
		}
	}
	return true
}

// repeatEnd is the length of the {...} candidate at the start of pattern:
// through its first }, or the whole pattern when none closes it.
func repeatEnd(pattern string) int {
	if end := strings.IndexByte(pattern, '}'); end >= 0 {
		return end + 1
	}
	return len(pattern)
}

func containsNonASCII(text string) bool {
	for index := 0; index < len(text); index++ {
		if text[index] >= 0x80 {
			return true
		}
	}
	return false
}
