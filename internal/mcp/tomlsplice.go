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
