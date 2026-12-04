package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	burnttoml "github.com/BurntSushi/toml"
	toml "github.com/neongreen/tomlsawyer"
)

type tomlSection struct {
	path        []string
	isArray     bool
	headerStart int
	headerEnd   int
	bodyEnd     int
	sectionEnd  int
}

type tomlStmt struct {
	sectionPath   []string
	keyPath       []string
	fullPath      []string
	start         int
	end           int
	valStart      int
	valEnd        int
	isInlineTable bool
}

type tomlLayout struct {
	sections   []tomlSection
	statements []tomlStmt
}

// scanTOML walks valid TOML bytes into top-level sections and key-value
// statements with exact byte spans. Multiline strings, arrays, inline tables,
// and comments are tracked lexically so text inside values is never mistaken
// for a table header or key-value statement.
func scanTOML(data []byte) (tomlLayout, error) {
	var layout tomlLayout
	var curSectionPath []string
	curSectionIdx := -1

	pos := 0
	// Skip optional UTF-8 BOM at file start.
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		pos = 3
	}

	for pos < len(data) {
		lineStart := pos
		cursor := skipTOMLHorizontalWS(data, pos)
		if cursor >= len(data) {
			break
		}
		if data[cursor] == '\r' || data[cursor] == '\n' {
			pos = advanceTOMLNewline(data, cursor)
			continue
		}
		if data[cursor] == '#' {
			pos = skipTOMLToNextLine(data, cursor)
			continue
		}
		if data[cursor] == '[' {
			isArray := cursor+1 < len(data) && data[cursor+1] == '['
			keyStart := cursor + 1
			if isArray {
				keyStart++
			}
			path, nextPos, err := parseTOMLKeyPath(data, keyStart)
			if err != nil {
				return tomlLayout{}, fmt.Errorf("parse TOML table header at offset %d: %w", lineStart, err)
			}
			nextPos = skipTOMLHorizontalWS(data, nextPos)
			if isArray {
				if nextPos+1 >= len(data) || data[nextPos] != ']' || data[nextPos+1] != ']' {
					return tomlLayout{}, fmt.Errorf("unterminated TOML array table header at offset %d", lineStart)
				}
				nextPos += 2
			} else {
				if nextPos >= len(data) || data[nextPos] != ']' {
					return tomlLayout{}, fmt.Errorf("unterminated TOML table header at offset %d", lineStart)
				}
				nextPos++
			}
			headerEnd := skipTOMLToNextLine(data, nextPos)
			if curSectionIdx >= 0 {
				layout.sections[curSectionIdx].sectionEnd = lineStart
			}
			layout.sections = append(layout.sections, tomlSection{
				path:        path,
				isArray:     isArray,
				headerStart: lineStart,
				headerEnd:   headerEnd,
				bodyEnd:     headerEnd,
				sectionEnd:  len(data),
			})
			curSectionIdx = len(layout.sections) - 1
			curSectionPath = path
			pos = headerEnd
			continue
		}

		// Key-value statement.
		keyPath, nextPos, err := parseTOMLKeyPath(data, cursor)
		if err != nil {
			return tomlLayout{}, fmt.Errorf("parse TOML key at offset %d: %w", lineStart, err)
		}
		nextPos = skipTOMLHorizontalWS(data, nextPos)
		if nextPos >= len(data) || data[nextPos] != '=' {
			return tomlLayout{}, fmt.Errorf("expected '=' after TOML key at offset %d", lineStart)
		}
		valStart := skipTOMLHorizontalWS(data, nextPos+1)
		if valStart >= len(data) {
			return tomlLayout{}, fmt.Errorf("missing TOML value at offset %d", lineStart)
		}
		valEnd, stmtEnd, err := scanTOMLValue(data, valStart)
		if err != nil {
			return tomlLayout{}, fmt.Errorf("parse TOML value at offset %d: %w", lineStart, err)
		}
		fullPath := make([]string, 0, len(curSectionPath)+len(keyPath))
		fullPath = append(fullPath, curSectionPath...)
		fullPath = append(fullPath, keyPath...)
		layout.statements = append(layout.statements, tomlStmt{
			sectionPath:   curSectionPath,
			keyPath:       keyPath,
			fullPath:      fullPath,
			start:         lineStart,
			end:           stmtEnd,
			valStart:      valStart,
			valEnd:        valEnd,
			isInlineTable: data[valStart] == '{',
		})
		if curSectionIdx >= 0 {
			layout.sections[curSectionIdx].bodyEnd = stmtEnd
		}
		pos = stmtEnd
	}
	return layout, nil
}

func skipTOMLHorizontalWS(data []byte, pos int) int {
	for pos < len(data) && (data[pos] == ' ' || data[pos] == '\t') {
		pos++
	}
	return pos
}

func advanceTOMLNewline(data []byte, pos int) int {
	if pos < len(data) && data[pos] == '\r' {
		pos++
	}
	if pos < len(data) && data[pos] == '\n' {
		pos++
	}
	return pos
}

func skipTOMLToNextLine(data []byte, pos int) int {
	for pos < len(data) && data[pos] != '\n' {
		pos++
	}
	if pos < len(data) && data[pos] == '\n' {
		pos++
	}
	return pos
}

func parseTOMLKeyPath(data []byte, pos int) ([]string, int, error) {
	var parts []string
	for {
		pos = skipTOMLHorizontalWS(data, pos)
		if pos >= len(data) {
			return nil, pos, errors.New("unexpected end of TOML key")
		}
		seg, nextPos, err := parseTOMLKeySegment(data, pos)
		if err != nil {
			return nil, pos, err
		}
		parts = append(parts, seg)
		pos = skipTOMLHorizontalWS(data, nextPos)
		if pos < len(data) && data[pos] == '.' {
			pos++
			continue
		}
		return parts, pos, nil
	}
}

func parseTOMLKeySegment(data []byte, pos int) (string, int, error) {
	switch data[pos] {
	case '"':
		return parseTOMLBasicString(data, pos)
	case '\'':
		return parseTOMLLiteralString(data, pos)
	default:
		start := pos
		for pos < len(data) && isTOMLBareKeyByte(data[pos]) {
			pos++
		}
		if pos == start {
			return "", pos, fmt.Errorf("unexpected character %q in TOML key", data[pos])
		}
		return string(data[start:pos]), pos, nil
	}
}

func isTOMLBareKeyByte(b byte) bool {
	return (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

func parseTOMLLiteralString(data []byte, pos int) (string, int, error) {
	pos++ // opening '\''
	start := pos
	for pos < len(data) && data[pos] != '\'' && data[pos] != '\n' && data[pos] != '\r' {
		pos++
	}
	if pos >= len(data) || data[pos] != '\'' {
		return "", pos, errors.New("unterminated literal string key")
	}
	return string(data[start:pos]), pos + 1, nil
}

func parseTOMLBasicString(data []byte, pos int) (string, int, error) {
	pos++ // opening '"'
	var out strings.Builder
	for pos < len(data) {
		ch := data[pos]
		if ch == '"' {
			return out.String(), pos + 1, nil
		}
		if ch == '\n' || ch == '\r' {
			return "", pos, errors.New("unterminated basic string key")
		}
		if ch != '\\' {
			out.WriteByte(ch)
			pos++
			continue
		}
		pos++
		if pos >= len(data) {
			return "", pos, errors.New("unterminated escape in basic string key")
		}
		switch data[pos] {
		case 'b':
			out.WriteByte('\b')
			pos++
		case 't':
			out.WriteByte('\t')
			pos++
		case 'n':
			out.WriteByte('\n')
			pos++
		case 'f':
			out.WriteByte('\f')
			pos++
		case 'r':
			out.WriteByte('\r')
			pos++
		case '"':
			out.WriteByte('"')
			pos++
		case '\\':
			out.WriteByte('\\')
			pos++
		case 'e':
			out.WriteByte(0x1b)
			pos++
		case 'x':
			if pos+3 > len(data) {
				return "", pos, errors.New("invalid \\x escape")
			}
			v, err := strconv.ParseUint(string(data[pos+1:pos+3]), 16, 8)
			if err != nil {
				return "", pos, err
			}
			out.WriteRune(rune(v))
			pos += 3
		case 'u':
			if pos+5 > len(data) {
				return "", pos, errors.New("invalid \\u escape")
			}
			v, err := strconv.ParseUint(string(data[pos+1:pos+5]), 16, 32)
			if err != nil {
				return "", pos, err
			}
			out.WriteRune(rune(v))
			pos += 5
		case 'U':
			if pos+9 > len(data) {
				return "", pos, errors.New("invalid \\U escape")
			}
			v, err := strconv.ParseUint(string(data[pos+1:pos+9]), 16, 32)
			if err != nil {
				return "", pos, err
			}
			out.WriteRune(rune(v))
			pos += 9
		default:
			return "", pos, fmt.Errorf("unknown escape \\%c", data[pos])
		}
	}
	return "", pos, errors.New("unterminated basic string key")
}

// scanTOMLValue scans a TOML RHS value starting at valStart and returns
// (valEnd, stmtEnd, nil), where valEnd excludes trailing spaces/comments/newline
// and stmtEnd is the byte offset right after the statement's terminating newline.
func scanTOMLValue(data []byte, valStart int) (int, int, error) {
	pos := valStart
	bracketDepth := 0
	braceDepth := 0
	lastTokenEnd := valStart

	for pos < len(data) {
		ch := data[pos]
		switch ch {
		case '"':
			if pos+2 < len(data) && data[pos+1] == '"' && data[pos+2] == '"' {
				next, err := skipTOMLMultilineBasicString(data, pos)
				if err != nil {
					return 0, 0, err
				}
				pos = next
				lastTokenEnd = pos
			} else {
				next, err := skipTOMLBasicString(data, pos)
				if err != nil {
					return 0, 0, err
				}
				pos = next
				lastTokenEnd = pos
			}
		case '\'':
			if pos+2 < len(data) && data[pos+1] == '\'' && data[pos+2] == '\'' {
				next, err := skipTOMLMultilineLiteralString(data, pos)
				if err != nil {
					return 0, 0, err
				}
				pos = next
				lastTokenEnd = pos
			} else {
				next, err := skipTOMLLiteralString(data, pos)
				if err != nil {
					return 0, 0, err
				}
				pos = next
				lastTokenEnd = pos
			}
		case '[':
			bracketDepth++
			pos++
			lastTokenEnd = pos
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
			pos++
			lastTokenEnd = pos
		case '{':
			braceDepth++
			pos++
			lastTokenEnd = pos
		case '}':
			if braceDepth > 0 {
				braceDepth--
			}
			pos++
			lastTokenEnd = pos
		case '#':
			next := skipTOMLToNextLine(data, pos)
			if bracketDepth == 0 && braceDepth == 0 {
				return lastTokenEnd, next, nil
			}
			pos = next
		case '\r', '\n':
			next := advanceTOMLNewline(data, pos)
			if bracketDepth == 0 && braceDepth == 0 {
				return lastTokenEnd, next, nil
			}
			pos = next
		case ' ', '\t':
			pos++
		default:
			pos++
			lastTokenEnd = pos
		}
	}
	if bracketDepth != 0 || braceDepth != 0 {
		return 0, 0, errors.New("unterminated composite TOML value")
	}
	return lastTokenEnd, pos, nil
}

func skipTOMLBasicString(data []byte, pos int) (int, error) {
	pos++
	for pos < len(data) {
		switch data[pos] {
		case '\\':
			pos += 2
		case '"':
			return pos + 1, nil
		case '\n', '\r':
			return pos, errors.New("unterminated basic string")
		default:
			pos++
		}
	}
	return pos, errors.New("unterminated basic string")
}

func skipTOMLLiteralString(data []byte, pos int) (int, error) {
	pos++
	for pos < len(data) {
		if data[pos] == '\'' {
			return pos + 1, nil
		}
		if data[pos] == '\n' || data[pos] == '\r' {
			return pos, errors.New("unterminated literal string")
		}
		pos++
	}
	return pos, errors.New("unterminated literal string")
}

func skipTOMLMultilineBasicString(data []byte, pos int) (int, error) {
	pos += 3
	for pos < len(data) {
		if data[pos] == '\\' {
			pos += 2
			continue
		}
		if data[pos] == '"' && pos+2 < len(data) && data[pos+1] == '"' && data[pos+2] == '"' {
			// Up to two extra quotes may belong to the string body immediately
			// before the closing triple-quote delimiter.
			quotes := 3
			for quotes < 5 && pos+quotes < len(data) && data[pos+quotes] == '"' {
				quotes++
			}
			return pos + quotes, nil
		}
		pos++
	}
	return pos, errors.New("unterminated multiline basic string")
}

func skipTOMLMultilineLiteralString(data []byte, pos int) (int, error) {
	pos += 3
	for pos < len(data) {
		if data[pos] == '\'' && pos+2 < len(data) && data[pos+1] == '\'' && data[pos+2] == '\'' {
			quotes := 3
			for quotes < 5 && pos+quotes < len(data) && data[pos+quotes] == '\'' {
				quotes++
			}
			return pos + quotes, nil
		}
		pos++
	}
	return pos, errors.New("unterminated multiline literal string")
}

func isBlankTOMLLine(data []byte, start int) (int, bool) {
	if start >= len(data) {
		return start, false
	}
	cursor := skipTOMLHorizontalWS(data, start)
	if cursor < len(data) && (data[cursor] == '\r' || data[cursor] == '\n') {
		return advanceTOMLNewline(data, cursor), true
	}
	return start, false
}

func trimPrecedingBlankTOMLLine(data []byte, pos int) int {
	if pos <= 0 {
		return pos
	}
	end := pos
	if end > 0 && data[end-1] == '\n' {
		end--
	}
	if end > 0 && data[end-1] == '\r' {
		end--
	}
	lineStart := bytes.LastIndexByte(data[:end], '\n') + 1
	if len(bytes.Trim(data[lineStart:end], " \t")) == 0 {
		return lineStart
	}
	return pos
}

func formatTOMLKey(key string) string {
	if len(key) > 0 {
		bare := true
		for i := 0; i < len(key); i++ {
			if !isTOMLBareKeyByte(key[i]) {
				bare = false
				break
			}
		}
		if bare {
			return key
		}
	}
	return formatTOMLBasicString(key)
}

func formatTOMLBasicString(s string) string {
	var out strings.Builder
	out.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			out.WriteString(`\\`)
		case '"':
			out.WriteString(`\"`)
		case '\b':
			out.WriteString(`\b`)
		case '\t':
			out.WriteString(`\t`)
		case '\n':
			out.WriteString(`\n`)
		case '\f':
			out.WriteString(`\f`)
		case '\r':
			out.WriteString(`\r`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&out, `\u%04X`, r)
			} else if !utf8.ValidRune(r) {
				fmt.Fprintf(&out, `\u%04X`, utf8.RuneError)
			} else {
				out.WriteRune(r)
			}
		}
	}
	out.WriteByte('"')
	return out.String()
}

func formatTOMLValue(value any) (string, error) {
	switch typed := value.(type) {
	case string:
		return formatTOMLBasicString(typed), nil
	case map[string]any:
		keys := sortedKeys(typed)
		parts := make([]string, 0, len(keys))
		for _, key := range keys {
			formatted, err := formatTOMLValue(typed[key])
			if err != nil {
				return "", err
			}
			parts = append(parts, formatTOMLKey(key)+" = "+formatted)
		}
		return "{" + strings.Join(parts, ", ") + "}", nil
	case map[string]string:
		converted := make(map[string]any, len(typed))
		for k, v := range typed {
			converted[k] = v
		}
		return formatTOMLValue(converted)
	case []any:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			formatted, err := formatTOMLValue(item)
			if err != nil {
				return "", err
			}
			parts = append(parts, formatted)
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case []string:
		parts := make([]string, 0, len(typed))
		for _, item := range typed {
			parts = append(parts, formatTOMLBasicString(item))
		}
		return "[" + strings.Join(parts, ", ") + "]", nil
	case time.Time:
		return typed.Format(time.RFC3339Nano), nil
	default:
		return toml.FormatValueToString(typed)
	}
}

func formatTOMLHeader(path []string) string {
	parts := make([]string, len(path))
	for i, seg := range path {
		parts[i] = formatTOMLKey(seg)
	}
	return "[" + strings.Join(parts, ".") + "]"
}

func renderTOMLTable(path []string, values map[string]any, nl string) (string, error) {
	keys := sortedKeys(values)
	var scalars []string
	var subtables []string
	for _, key := range keys {
		if sub, ok := values[key].(map[string]any); ok && len(sub) > 0 {
			subtables = append(subtables, key)
			continue
		}
		if sub, ok := values[key].(map[string]string); ok && len(sub) > 0 {
			subtables = append(subtables, key)
			continue
		}
		scalars = append(scalars, key)
	}

	var out strings.Builder
	out.WriteString(formatTOMLHeader(path))
	out.WriteString(nl)
	for _, key := range scalars {
		formatted, err := formatTOMLValue(values[key])
		if err != nil {
			return "", fmt.Errorf("format TOML key %s: %w", key, err)
		}
		out.WriteString(formatTOMLKey(key))
		out.WriteString(" = ")
		out.WriteString(formatted)
		out.WriteString(nl)
	}
	for _, key := range subtables {
		subMap, ok := values[key].(map[string]any)
		if !ok {
			strMap := values[key].(map[string]string)
			subMap = make(map[string]any, len(strMap))
			for k, v := range strMap {
				subMap[k] = v
			}
		}
		subPath := make([]string, 0, len(path)+1)
		subPath = append(subPath, path...)
		subPath = append(subPath, key)
		rendered, err := renderTOMLTable(subPath, subMap, nl)
		if err != nil {
			return "", err
		}
		out.WriteString(nl)
		out.WriteString(rendered)
	}
	return out.String(), nil
}

func detectTOMLNewline(data []byte) string {
	if bytes.Contains(data, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func mergeByteSpans(spans []splice) []splice {
	if len(spans) <= 1 {
		return spans
	}
	sort.SliceStable(spans, func(i, j int) bool { return spans[i].start < spans[j].start })
	merged := make([]splice, 0, len(spans))
	for _, span := range spans {
		if len(merged) > 0 && len(merged[len(merged)-1].text) == 0 && len(span.text) == 0 && span.start <= merged[len(merged)-1].end {
			if span.end > merged[len(merged)-1].end {
				merged[len(merged)-1].end = span.end
			}
			continue
		}
		merged = append(merged, span)
	}
	return merged
}

type tomlInlineMember struct {
	serverName string
	start      int
	end        int
}

func parseTOMLInlineMembers(data []byte, openBrace, closeBrace int) ([]tomlInlineMember, error) {
	if openBrace < 0 || closeBrace <= openBrace || closeBrace >= len(data) || data[openBrace] != '{' || data[closeBrace] != '}' {
		return nil, errors.New("invalid TOML inline table bounds")
	}
	var members []tomlInlineMember
	pos := openBrace + 1
	for {
		pos = skipTOMLInlineSpaceAndComments(data, pos, closeBrace)
		if pos >= closeBrace {
			break
		}
		memberStart := pos
		keyPath, nextPos, err := parseTOMLKeyPath(data, pos)
		if err != nil {
			return nil, fmt.Errorf("parse TOML inline table key at offset %d: %w", memberStart, err)
		}
		pos = skipTOMLInlineSpaceAndComments(data, nextPos, closeBrace)
		if pos >= closeBrace || data[pos] != '=' {
			return nil, fmt.Errorf("expected '=' after TOML inline table key at offset %d", memberStart)
		}
		pos = skipTOMLInlineSpaceAndComments(data, pos+1, closeBrace)
		valEnd, nextAfterVal, commaPos, err := scanTOMLInlineValue(data, pos, closeBrace)
		if err != nil {
			return nil, fmt.Errorf("parse TOML inline table value at offset %d: %w", memberStart, err)
		}
		members = append(members, tomlInlineMember{
			serverName: keyPath[0],
			start:      memberStart,
			end:        valEnd,
		})
		if commaPos >= 0 {
			pos = commaPos + 1
			continue
		}
		pos = skipTOMLInlineSpaceAndComments(data, nextAfterVal, closeBrace)
		if pos < closeBrace {
			return nil, fmt.Errorf("expected ',' or '}' in TOML inline table at offset %d", pos)
		}
		break
	}
	return members, nil
}

func skipTOMLInlineSpaceAndComments(data []byte, pos, limit int) int {
	for pos < limit {
		switch data[pos] {
		case ' ', '\t', '\r', '\n':
			pos++
		case '#':
			for pos < limit && data[pos] != '\n' {
				pos++
			}
		default:
			return pos
		}
	}
	return pos
}

func scanTOMLInlineValue(data []byte, start, closeBrace int) (valEnd int, nextPos int, commaPos int, err error) {
	pos := start
	bracketDepth := 0
	braceDepth := 0
	lastTokenEnd := start

	for pos < closeBrace {
		ch := data[pos]
		switch ch {
		case '"':
			if pos+2 < closeBrace && data[pos+1] == '"' && data[pos+2] == '"' {
				next, skipErr := skipTOMLMultilineBasicString(data, pos)
				if skipErr != nil {
					return 0, 0, -1, skipErr
				}
				pos = next
				lastTokenEnd = pos
			} else {
				next, skipErr := skipTOMLBasicString(data, pos)
				if skipErr != nil {
					return 0, 0, -1, skipErr
				}
				pos = next
				lastTokenEnd = pos
			}
		case '\'':
			if pos+2 < closeBrace && data[pos+1] == '\'' && data[pos+2] == '\'' {
				next, skipErr := skipTOMLMultilineLiteralString(data, pos)
				if skipErr != nil {
					return 0, 0, -1, skipErr
				}
				pos = next
				lastTokenEnd = pos
			} else {
				next, skipErr := skipTOMLLiteralString(data, pos)
				if skipErr != nil {
					return 0, 0, -1, skipErr
				}
				pos = next
				lastTokenEnd = pos
			}
		case '[':
			bracketDepth++
			pos++
			lastTokenEnd = pos
		case ']':
			if bracketDepth > 0 {
				bracketDepth--
			}
			pos++
			lastTokenEnd = pos
		case '{':
			braceDepth++
			pos++
			lastTokenEnd = pos
		case '}':
			if braceDepth == 0 {
				return 0, 0, -1, errors.New("unexpected '}' in TOML inline table value")
			}
			braceDepth--
			pos++
			lastTokenEnd = pos
		case ',':
			if bracketDepth == 0 && braceDepth == 0 {
				if lastTokenEnd == start {
					return 0, 0, -1, errors.New("missing value in TOML inline table")
				}
				return lastTokenEnd, pos + 1, pos, nil
			}
			pos++
			lastTokenEnd = pos
		case '#':
			for pos < closeBrace && data[pos] != '\n' {
				pos++
			}
		case ' ', '\t', '\r', '\n':
			pos++
		default:
			pos++
			lastTokenEnd = pos
		}
	}
	if bracketDepth != 0 || braceDepth != 0 {
		return 0, 0, -1, errors.New("unterminated composite value in TOML inline table")
	}
	if lastTokenEnd == start {
		return 0, 0, -1, errors.New("missing value in TOML inline table")
	}
	return lastTokenEnd, pos, -1, nil
}

func editTOMLInlineTable(data []byte, openBrace, closeBrace int, members []tomlInlineMember, removed map[int]bool, items [][]byte, nl string) []splice {
	if len(members) == 0 {
		if len(items) == 0 {
			return nil
		}
		if !bytes.ContainsRune(data[openBrace:closeBrace], '\n') {
			return []splice{{
				start: openBrace + 1,
				end:   closeBrace,
				text:  []byte(" " + string(bytes.Join(items, []byte(", "))) + " "),
			}}
		}
		indent := tomlInlineChildIndent(data, openBrace, nil)
		lineStart := bytes.LastIndexByte(data[:closeBrace], '\n') + 1
		if lineStart > openBrace && strings.TrimSpace(string(data[lineStart:closeBrace])) == "" {
			var text bytes.Buffer
			for index, item := range items {
				if index > 0 {
					text.WriteByte(',')
					text.WriteString(nl)
				}
				text.WriteString(indent)
				text.Write(item)
			}
			text.WriteString(nl)
			return []splice{{start: lineStart, end: lineStart, text: text.Bytes()}}
		}
		var text bytes.Buffer
		for index, item := range items {
			if index > 0 {
				text.WriteByte(',')
			}
			text.WriteString(nl + indent)
			text.Write(item)
		}
		return []splice{{start: closeBrace, end: closeBrace, text: text.Bytes()}}
	}

	kept := 0
	lastKept := -1
	for index := range members {
		if !removed[index] {
			kept++
			lastKept = index
		}
	}

	separator := tomlInlineSeparator(data, openBrace, closeBrace, members, nl)
	commas := make([]int, len(members))
	for index, member := range members {
		limit := closeBrace
		if index+1 < len(members) {
			limit = members[index+1].start
		}
		commas[index] = findTOMLComma(data, member.end, limit)
	}
	trailingComma := commas[len(members)-1]

	if kept == 0 {
		if len(items) == 0 {
			if !bytes.ContainsRune(data[openBrace+1:closeBrace], '#') {
				return []splice{{start: openBrace + 1, end: closeBrace}}
			}
			return deleteTOMLMembersRange(data, members, commas, 0, len(members), closeBrace, openBrace+1)
		}

		if !hasCommentBetweenTOMLMembers(data, members) {
			open, closing := openBrace+1, closeBrace
			lastEnd := members[len(members)-1].end
			if bytes.ContainsRune(data[open:members[0].start], '#') ||
				bytes.ContainsRune(data[lastEnd:closing], '#') {
				splices := []splice{{
					start: members[0].start,
					end:   lastEnd,
					text:  bytes.Join(items, []byte(separator)),
				}}
				if trailingComma >= 0 && bytes.ContainsRune(data[lastEnd:trailingComma], '#') {
					tailCursor := lastEnd
					splices = append(splices, deleteTOMLCommaOnly(data, trailingComma, tailCursor, closing, &tailCursor))
				}
				return splices
			}
			removeEnd := lastEnd
			if trailingComma >= 0 {
				removeEnd = trailingComma + 1
			}
			return []splice{{
				start: members[0].start,
				end:   removeEnd,
				text:  bytes.Join(items, []byte(separator)),
			}}
		}

		return replaceRemovedTOMLTailWithItems(data, members, commas, 0, closeBrace, openBrace+1, items, separator)
	}

	var splices []splice
	cursor := openBrace + 1
	for i := 0; i < lastKept; i++ {
		if !removed[i] {
			if commas[i] >= 0 && commas[i]+1 > cursor {
				cursor = commas[i] + 1
			}
			continue
		}
		splices = append(splices, deleteTOMLMemberWithOptionalComma(data, members[i].start, members[i].end, commas[i], members[i+1].start, &cursor)...)
	}

	if lastKept == len(members)-1 {
		if len(items) > 0 {
			splices = append(splices, appendTOMLAfterKeptTail(data, closeBrace, members[lastKept].end, trailingComma, items, separator)...)
		}
		return splices
	}

	if len(items) == 0 {
		if !bytes.ContainsRune(data[members[lastKept].end:closeBrace], '#') {
			end := members[len(members)-1].end
			if trailingComma >= 0 {
				end = trailingComma + 1
			}
			splices = append(splices, splice{start: members[lastKept].end, end: end})
			return splices
		}
		cursor = members[lastKept].end
		splices = append(splices, deleteTOMLCommaOnly(data, commas[lastKept], members[lastKept].end, members[lastKept+1].start, &cursor))
		splices = append(splices, deleteTOMLMembersRange(data, members, commas, lastKept+1, len(members), closeBrace, cursor)...)
		return splices
	}

	splices = append(splices, replaceRemovedTOMLTailWithItems(data, members, commas, lastKept+1, closeBrace, commas[lastKept]+1, items, separator)...)
	return splices
}

func deleteTOMLMembersRange(data []byte, members []tomlInlineMember, commas []int, from, to, closeBrace, cursor int) []splice {
	var splices []splice
	for i := from; i < to; i++ {
		limit := closeBrace
		if i+1 < len(members) {
			limit = members[i+1].start
		}
		splices = append(splices, deleteTOMLMemberWithOptionalComma(data, members[i].start, members[i].end, commas[i], limit, &cursor)...)
	}
	return splices
}

func replaceRemovedTOMLTailWithItems(data []byte, members []tomlInlineMember, commas []int, from, closeBrace, cursor int, items [][]byte, separator string) []splice {
	lastIdx := len(members) - 1
	splices := deleteTOMLMembersRange(data, members, commas, from, lastIdx, closeBrace, cursor)
	lastMember := members[lastIdx]
	splices = append(splices, splice{
		start: lastMember.start,
		end:   lastMember.end,
		text:  bytes.Join(items, []byte(separator)),
	})
	if trailingComma := commas[lastIdx]; trailingComma >= 0 && bytes.ContainsRune(data[lastMember.end:trailingComma], '#') {
		tailCursor := lastMember.end
		splices = append(splices, deleteTOMLCommaOnly(data, trailingComma, tailCursor, closeBrace, &tailCursor))
	}
	return splices
}

func hasCommentBetweenTOMLMembers(data []byte, members []tomlInlineMember) bool {
	for i := 0; i+1 < len(members); i++ {
		if bytes.ContainsRune(data[members[i].end:members[i+1].start], '#') {
			return true
		}
	}
	return false
}

func deleteTOMLMemberWithOptionalComma(data []byte, memberStart, memberEnd, commaPos, maxEnd int, cursor *int) []splice {
	if commaPos < 0 {
		start, end := expandTOMLLineRemoval(data, memberStart, memberEnd, *cursor, maxEnd)
		*cursor = end
		return []splice{{start: start, end: end}}
	}
	if !bytes.ContainsRune(data[memberEnd:commaPos], '#') {
		start, end := expandTOMLLineRemoval(data, memberStart, commaPos+1, *cursor, maxEnd)
		*cursor = end
		return []splice{{start: start, end: end}}
	}
	mStart, mEnd := expandTOMLLineRemoval(data, memberStart, memberEnd, *cursor, commaPos)
	*cursor = mEnd
	cSplice := deleteTOMLCommaOnly(data, commaPos, *cursor, maxEnd, cursor)
	return []splice{{start: mStart, end: mEnd}, cSplice}
}

func deleteTOMLCommaOnly(data []byte, commaPos, minStart, maxEnd int, cursor *int) splice {
	if minStart < *cursor {
		minStart = *cursor
	}
	lineStart := bytes.LastIndexByte(data[:commaPos], '\n') + 1
	if lineStart >= minStart && strings.TrimSpace(string(data[lineStart:commaPos])) == "" {
		after := commaPos + 1
		for after < maxEnd && (data[after] == ' ' || data[after] == '\t') {
			after++
		}
		if after < maxEnd && data[after] == '\r' {
			after++
		}
		if after < maxEnd && data[after] == '\n' {
			*cursor = after + 1
			return splice{start: lineStart, end: after + 1}
		}
	}
	*cursor = commaPos + 1
	return splice{start: commaPos, end: commaPos + 1}
}

func appendTOMLAfterKeptTail(data []byte, closeBrace, lastEnd, trailingComma int, items [][]byte, separator string) []splice {
	itemPrefix := separator
	if _, afterComma, ok := strings.Cut(separator, ","); ok {
		itemPrefix = afterComma
	}
	if trailingComma >= 0 {
		insertAt := trailingSameLineTOMLCommentEnd(data, trailingComma+1, closeBrace)
		var text bytes.Buffer
		text.WriteString(itemPrefix)
		text.Write(bytes.Join(items, []byte(separator)))
		return []splice{{start: insertAt, end: insertAt, text: text.Bytes()}}
	}
	afterComment := trailingSameLineTOMLCommentEnd(data, lastEnd, closeBrace)
	if afterComment == lastEnd {
		var text bytes.Buffer
		for _, item := range items {
			text.WriteString(separator)
			text.Write(item)
		}
		return []splice{{start: lastEnd, end: lastEnd, text: text.Bytes()}}
	}
	var text bytes.Buffer
	text.WriteString(itemPrefix)
	text.Write(bytes.Join(items, []byte(separator)))
	return []splice{
		{start: lastEnd, end: lastEnd, text: []byte(",")},
		{start: afterComment, end: afterComment, text: text.Bytes()},
	}
}

func trailingSameLineTOMLCommentEnd(data []byte, start, limit int) int {
	cursor := start
	for cursor < limit && (data[cursor] == ' ' || data[cursor] == '\t') {
		cursor++
	}
	if cursor < limit && data[cursor] == '#' {
		cursor++
		for cursor < limit && data[cursor] != '\n' && data[cursor] != '\r' {
			cursor++
		}
		return cursor
	}
	return start
}

func expandTOMLLineRemoval(data []byte, start, end, minStart, maxEnd int) (int, int) {
	cursor := end
	for cursor < maxEnd && (data[cursor] == ' ' || data[cursor] == '\t') {
		cursor++
	}
	if cursor < maxEnd && data[cursor] == '\r' {
		cursor++
	}
	if cursor < maxEnd && data[cursor] == '\n' {
		lineStart := bytes.LastIndexByte(data[:start], '\n') + 1
		if lineStart >= minStart && strings.TrimSpace(string(data[lineStart:start])) == "" {
			start = lineStart
		}
		end = cursor + 1
	} else {
		end = cursor
	}
	return start, end
}

func findTOMLComma(data []byte, start, end int) int {
	for i := start; i < end; i++ {
		if data[i] == '#' {
			for i < end && data[i] != '\n' {
				i++
			}
			continue
		}
		if data[i] == ',' {
			return i
		}
	}
	return -1
}

func tomlInlineSeparator(data []byte, openBrace, closeBrace int, members []tomlInlineMember, nl string) string {
	if bytes.ContainsRune(data[openBrace:closeBrace], '\n') {
		return "," + nl + tomlInlineChildIndent(data, openBrace, members)
	}
	if len(members) >= 2 {
		if between := data[members[0].end:members[1].start]; strings.TrimSpace(string(between)) == "," {
			return string(between)
		}
	}
	return ", "
}

func tomlInlineChildIndent(data []byte, openBrace int, members []tomlInlineMember) string {
	if len(members) > 0 {
		start := members[0].start
		lineStart := bytes.LastIndexByte(data[:start], '\n') + 1
		if lineStart > openBrace && strings.TrimSpace(string(data[lineStart:start])) == "" {
			return string(data[lineStart:start])
		}
	}
	return lineIndent(data, openBrace) + "  "
}

// verifyTOMLMCPServers strictly parses rendered TOML with BurntSushi/toml and
// proves both that mcp_servers matches expectedServers semantically and that
// every unrelated top-level key/table matches originalDecoded.
func verifyTOMLMCPServers(rendered []byte, originalDecoded, expectedServers map[string]any) error {
	var got map[string]any
	if _, err := burnttoml.Decode(string(rendered), &got); err != nil {
		return fmt.Errorf("rendered TOML MCP config is not valid TOML: %w", err)
	}
	if got == nil {
		got = make(map[string]any)
	}

	rawGotServers, hasGotServers := got["mcp_servers"]
	if len(expectedServers) == 0 {
		if hasGotServers {
			gotMap, ok := rawGotServers.(map[string]any)
			if !ok {
				return errors.New("rendered TOML mcp_servers is not a table")
			}
			if len(gotMap) != 0 {
				return errors.New("rendered TOML mcp_servers unexpectedly retained entries")
			}
		}
	} else {
		if !hasGotServers {
			return errors.New("rendered TOML lost mcp_servers table")
		}
		gotMap, ok := rawGotServers.(map[string]any)
		if !ok {
			return errors.New("rendered TOML mcp_servers is not a table")
		}
		if !tomlValuesEqual(normalizeForVerify(gotMap), normalizeForVerify(expectedServers)) {
			return errors.New("rendered TOML mcp_servers does not match planned entries")
		}
	}

	origOther := make(map[string]any, len(originalDecoded))
	for k, v := range originalDecoded {
		if k != "mcp_servers" {
			origOther[k] = v
		}
	}
	gotOther := make(map[string]any, len(got))
	for k, v := range got {
		if k != "mcp_servers" {
			gotOther[k] = v
		}
	}
	if !tomlValuesEqual(origOther, gotOther) {
		return errors.New("rendered TOML altered unrelated configuration entries")
	}
	return nil
}

func tomlValuesEqual(a, b any) bool {
	if ia, ok := a.(int); ok {
		a = int64(ia)
	}
	if ib, ok := b.(int); ok {
		b = int64(ib)
	}
	if fa, ok := a.(float64); ok {
		fb, ok := b.(float64)
		if !ok {
			return false
		}
		if math.IsNaN(fa) && math.IsNaN(fb) {
			return true
		}
		return fa == fb
	}
	switch va := a.(type) {
	case map[string]any:
		vb, ok := b.(map[string]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for k, item := range va {
			other, exists := vb[k]
			if !exists || !tomlValuesEqual(item, other) {
				return false
			}
		}
		return true
	case []any:
		vb, ok := b.([]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if !tomlValuesEqual(va[i], vb[i]) {
				return false
			}
		}
		return true
	case []map[string]any:
		vb, ok := b.([]map[string]any)
		if !ok || len(va) != len(vb) {
			return false
		}
		for i := range va {
			if !tomlValuesEqual(va[i], vb[i]) {
				return false
			}
		}
		return true
	default:
		return reflect.DeepEqual(a, b)
	}
}
