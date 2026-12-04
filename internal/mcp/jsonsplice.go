package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"reflect"
	"sort"
	"strings"

	"github.com/matthewmueller/jsonc"
)

// A splice replaces original[start:end] with text. Every byte outside the
// spliced ranges is copied verbatim, so unrelated keys (e.g., ~/.claude.json's
// 100+ state keys), formatting, number literals, trailing newlines, and JSONC
// comments remain untouched.
type splice struct {
	start, end int
	text       []byte
}

func applySplices(original []byte, splices []splice) ([]byte, error) {
	sort.SliceStable(splices, func(i, j int) bool { return splices[i].start < splices[j].start })
	var out bytes.Buffer
	position := 0
	for _, s := range splices {
		if s.start < position || s.end < s.start || s.end > len(original) {
			return nil, errors.New("overlapping JSON edits")
		}
		out.Write(original[position:s.start])
		out.Write(s.text)
		position = s.end
	}
	out.Write(original[position:])
	return out.Bytes(), nil
}

// child is the byte span of one object member ("key": value).
type child struct{ start, end int }

func memberSpans(object *jsonc.Object) []child {
	spans := make([]child, len(object.Members))
	for index, member := range object.Members {
		spans[index] = child{member.Name.StartOffset, member.Value.EndOffset}
	}
	return spans
}

// findUniqueMember locates the single member named name in object, failing
// closed if duplicate keys exist.
func findUniqueMember(object *jsonc.Object, name string) (int, bool, error) {
	found := -1
	for index, member := range object.Members {
		key, ok := member.Name.Value.(jsonc.Literal)
		if !ok || key.String() != name {
			continue
		}
		if found >= 0 {
			return -1, false, fmt.Errorf("duplicate %q key", name)
		}
		found = index
	}
	return found, found >= 0, nil
}

// decodeJSONCObject standardizes JSONC to strict JSON and decodes a single
// object with json.Number preserved so no numeric literal loses precision.
func decodeJSONCObject(data []byte) (map[string]any, error) {
	standardized, err := jsonc.Standardize(append([]byte(nil), data...))
	if err != nil {
		return nil, err
	}
	decoder := json.NewDecoder(bytes.NewReader(standardized))
	decoder.UseNumber()
	var root map[string]any
	if err := decoder.Decode(&root); err != nil {
		return nil, err
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("unexpected data after the JSON value")
	}
	if root == nil {
		return nil, errors.New("must be a JSON object")
	}
	return root, nil
}

type jsonSpliceDoc struct {
	data []byte
	root jsonc.Value
}

func parseJSONSpliceDoc(data []byte) (jsonSpliceDoc, error) {
	root, err := jsonc.Parse(data)
	if err != nil {
		return jsonSpliceDoc{}, err
	}
	if _, ok := root.Value.(*jsonc.Object); !ok {
		return jsonSpliceDoc{}, errors.New("must be a JSON object")
	}
	return jsonSpliceDoc{data: data, root: root}, nil
}

// editObject computes non-overlapping byte splices that delete members marked
// in removed and append items at the tail of composite. Comments around kept
// siblings and trailing commas in JSONC are handled without losing comments or
// leaving dangling commas.
func (d jsonSpliceDoc) editObject(composite jsonc.Value, children []child, removed map[int]bool, items [][]byte) []splice {
	if len(children) == 0 {
		if len(items) == 0 {
			return nil
		}
		return []splice{d.insertIntoEmpty(composite, items)}
	}

	kept := 0
	for index := range children {
		if !removed[index] {
			kept++
		}
	}

	separator := d.separator(composite, children)
	trailingComma := d.findComma(children[len(children)-1].end, composite.EndOffset-1)

	if kept == 0 {
		removeEnd := children[len(children)-1].end
		if trailingComma >= 0 {
			removeEnd = trailingComma + 1
		}
		all := splice{start: children[0].start, end: removeEnd}
		if len(items) > 0 {
			all.text = bytes.Join(items, []byte(separator))
			return []splice{all}
		}
		open, closing := composite.StartOffset+1, composite.EndOffset-1
		nl := d.newline()
		// Collapse an empty object back to {} only when it contains no comments
		// and still matches the indentation layout produced by insertIntoEmpty.
		if !hasComment(d.data[open:all.start]) && !hasComment(d.data[all.end:closing]) &&
			string(d.data[open:all.start]) == nl+d.childIndent(composite, children) &&
			string(d.data[all.end:closing]) == nl+lineIndent(d.data, composite.StartOffset) {
			all.start, all.end = open, closing
			return []splice{all}
		}
		// If there is a comment before children[0] or after children[last],
		// delete only the removed children's lines/spans so comments survive.
		if hasComment(d.data[open:children[0].start]) || hasComment(d.data[removeEnd:closing]) {
			all.start, all.end = d.expandLineRemoval(children[0].start, removeEnd, open, closing)
		}
		return []splice{all}
	}

	var splices []splice
	appending := len(items) > 0
	for first := 0; first < len(children); first++ {
		if !removed[first] {
			continue
		}
		last := first
		for last+1 < len(children) && removed[last+1] {
			last++
		}
		if first == 0 {
			splices = append(splices, d.removeLeadingRun(composite, children, last)...)
		} else {
			tailSplices, placedItems := d.removeMiddleOrTailRun(composite, children, first, last, trailingComma, items, separator)
			splices = append(splices, tailSplices...)
			if placedItems {
				items = nil
				appending = false
			}
		}
		first = last
	}

	if appending {
		lastIdx := len(children) - 1
		lastEnd := children[lastIdx].end
		if removed[lastIdx] {
			var text bytes.Buffer
			for _, item := range items {
				text.WriteString(separator)
				text.Write(item)
			}
			splices = append(splices, splice{start: lastEnd, end: lastEnd, text: text.Bytes()})
		} else {
			splices = append(splices, d.appendAfterKeptTail(composite, lastEnd, trailingComma, items, separator)...)
		}
	}
	return splices
}

// appendAfterKeptTail appends items after a kept final child while preserving
// any trailing line or block comment attached to that child. When the child has
// no trailing comma, the separating comma is placed immediately after lastEnd
// (before the trailing comment) and the new entries begin after the comment.
func (d jsonSpliceDoc) appendAfterKeptTail(composite jsonc.Value, lastEnd, trailingComma int, items [][]byte, separator string) []splice {
	itemPrefix := strings.TrimPrefix(separator, ",")
	if trailingComma >= 0 {
		insertAt := d.trailingSameLineCommentEnd(trailingComma+1, composite.EndOffset-1)
		var text bytes.Buffer
		text.WriteString(itemPrefix)
		text.Write(bytes.Join(items, []byte(separator)))
		return []splice{{start: insertAt, end: insertAt, text: text.Bytes()}}
	}
	afterComment := d.trailingSameLineCommentEnd(lastEnd, composite.EndOffset-1)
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

// trailingSameLineCommentEnd returns the byte offset immediately after any
// line or block comment(s) trailing on the same line after start (up to
// limit), or start itself if no comment follows on that line.
func (d jsonSpliceDoc) trailingSameLineCommentEnd(start, limit int) int {
	cursor := start
	lastCommentEnd := start
	for cursor < limit {
		for cursor < limit && (d.data[cursor] == ' ' || d.data[cursor] == '\t') {
			cursor++
		}
		if cursor+1 < limit && d.data[cursor] == '/' && d.data[cursor+1] == '/' {
			cursor += 2
			for cursor < limit && d.data[cursor] != '\n' && d.data[cursor] != '\r' {
				cursor++
			}
			return cursor
		}
		if cursor+1 < limit && d.data[cursor] == '/' && d.data[cursor+1] == '*' {
			cursor += 2
			for cursor+1 < limit && (d.data[cursor] != '*' || d.data[cursor+1] != '/') {
				cursor++
			}
			if cursor+1 < limit {
				cursor += 2
				lastCommentEnd = cursor
				continue
			}
			return limit
		}
		break
	}
	return lastCommentEnd
}

// removeLeadingRun deletes children[0..last] along with the comma separating
// children[last] from children[last+1], preserving any comment that belongs to
// children[last+1].
func (d jsonSpliceDoc) removeLeadingRun(composite jsonc.Value, children []child, last int) []splice {
	nextStart := children[last+1].start
	comma := d.findComma(children[last].end, nextStart)
	if comma < 0 {
		return []splice{{start: children[0].start, end: nextStart}}
	}
	if !hasComment(d.data[children[last].end:nextStart]) {
		return []splice{{start: children[0].start, end: nextStart}}
	}
	start, end := d.expandLineRemoval(children[0].start, comma+1, composite.StartOffset+1, nextStart)
	return []splice{{start: start, end: end}}
}

// removeMiddleOrTailRun deletes children[first..last] (where first > 0).
// When no comment sits between children[first-1] and children[first], one splice
// from children[first-1].end to children[last].end removes the preceding comma
// and the entries cleanly. When a comment sits there, the comment is preserved
// intact; if we are replacing the tail while also appending new items, the new
// items are placed directly in [firstStart:lastEnd] to avoid overlapping edits.
func (d jsonSpliceDoc) removeMiddleOrTailRun(composite jsonc.Value, children []child, first, last, trailingComma int, items [][]byte, separator string) ([]splice, bool) {
	prevEnd := children[first-1].end
	firstStart := children[first].start
	lastEnd := children[last].end
	isTail := last == len(children)-1
	appending := len(items) > 0

	if !hasComment(d.data[prevEnd:firstStart]) {
		end := lastEnd
		if isTail && !appending && trailingComma >= 0 && !hasComment(d.data[lastEnd:trailingComma]) {
			end = trailingComma + 1
		}
		return []splice{{start: prevEnd, end: end}}, false
	}

	// There is a comment between children[first-1] and children[first].
	if !isTail {
		// Keep the comma after children[first-1] (it now separates
		// children[first-1] from children[last+1]) and remove children[first..last]
		// plus the comma following children[last].
		nextStart := children[last+1].start
		comma := d.findComma(lastEnd, nextStart)
		if comma < 0 {
			return []splice{{start: firstStart, end: nextStart}}, false
		}
		if !hasComment(d.data[lastEnd:nextStart]) {
			return []splice{{start: firstStart, end: nextStart}}, false
		}
		start, end := d.expandLineRemoval(firstStart, comma+1, prevEnd, nextStart)
		return []splice{{start: start, end: end}}, false
	}

	if appending {
		// Keep the comma and comment after children[first-1] and place the
		// appended items directly where the removed tail stood.
		return []splice{{start: firstStart, end: lastEnd, text: bytes.Join(items, []byte(separator))}}, true
	}

	// Tail run with a comment between children[first-1] and children[first]:
	// remove the comma after children[first-1] in its own 1-byte splice (so the
	// comment after that comma is preserved), then remove children[first..last]
	// and any trailing comma after children[last].
	var splices []splice
	if comma := d.findComma(prevEnd, firstStart); comma >= 0 {
		splices = append(splices, splice{start: comma, end: comma + 1})
	}
	removeEnd := lastEnd
	if trailingComma >= 0 && !hasComment(d.data[lastEnd:trailingComma]) {
		removeEnd = trailingComma + 1
	}
	start, end := d.expandLineRemoval(firstStart, removeEnd, prevEnd, composite.EndOffset-1)
	splices = append(splices, splice{start: start, end: end})
	return splices, false
}

// expandLineRemoval expands [start:end] to cover the entry's own leading
// horizontal indent and trailing newline (within [minStart, maxEnd]) when the
// entry occupies full lines, leaving surrounding comments cleanly aligned.
func (d jsonSpliceDoc) expandLineRemoval(start, end, minStart, maxEnd int) (int, int) {
	cursor := end
	for cursor < maxEnd && (d.data[cursor] == ' ' || d.data[cursor] == '\t') {
		cursor++
	}
	if cursor < maxEnd && d.data[cursor] == '\r' {
		cursor++
	}
	if cursor < maxEnd && d.data[cursor] == '\n' {
		lineStart := bytes.LastIndexByte(d.data[:start], '\n') + 1
		if lineStart >= minStart && strings.TrimSpace(string(d.data[lineStart:start])) == "" {
			start = lineStart
		}
		end = cursor + 1
	} else {
		// Single-line object: consume horizontal spaces after comma.
		end = cursor
	}
	return start, end
}

// findComma returns the byte offset of the first ',' in d.data[start:end] that
// lies outside JSONC line/block comments, or -1 if none exists.
func (d jsonSpliceDoc) findComma(start, end int) int {
	for i := start; i < end; i++ {
		if i+1 < end && d.data[i] == '/' && d.data[i+1] == '/' {
			i += 2
			for i < end && d.data[i] != '\n' {
				i++
			}
			continue
		}
		if i+1 < end && d.data[i] == '/' && d.data[i+1] == '*' {
			i += 2
			for i+1 < end && (d.data[i] != '*' || d.data[i+1] != '/') {
				i++
			}
			i++
			continue
		}
		if d.data[i] == ',' {
			return i
		}
	}
	return -1
}

func hasComment(segment []byte) bool {
	for i := 0; i+1 < len(segment); i++ {
		if segment[i] == '/' && (segment[i+1] == '/' || segment[i+1] == '*') {
			return true
		}
	}
	return false
}

func (d jsonSpliceDoc) newline() string {
	if bytes.Contains(d.data, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

func (d jsonSpliceDoc) insertIntoEmpty(composite jsonc.Value, items [][]byte) splice {
	open := composite.StartOffset + 1
	var text bytes.Buffer
	if !d.pretty(composite, nil) {
		text.Write(bytes.Join(items, []byte(", ")))
		return splice{start: open, end: open, text: text.Bytes()}
	}
	nl := d.newline()
	indent := d.childIndent(composite, nil)
	for index, item := range items {
		if index > 0 {
			text.WriteByte(',')
		}
		text.WriteString(nl + indent)
		text.Write(item)
	}
	if !d.multiline(composite) {
		text.WriteString(nl + lineIndent(d.data, composite.StartOffset))
	}
	return splice{start: open, end: open, text: text.Bytes()}
}

func (d jsonSpliceDoc) separator(composite jsonc.Value, children []child) string {
	if d.multiline(composite) {
		return "," + d.newline() + d.childIndent(composite, children)
	}
	return d.inlineSeparator(children)
}

func (d jsonSpliceDoc) pretty(composite jsonc.Value, children []child) bool {
	return d.multiline(composite) || (len(children) == 0 && bytes.ContainsRune(bytes.TrimSpace(d.data), '\n'))
}

func (d jsonSpliceDoc) multiline(composite jsonc.Value) bool {
	return bytes.ContainsRune(d.data[composite.StartOffset:composite.EndOffset], '\n')
}

func (d jsonSpliceDoc) inlineSeparator(children []child) string {
	if len(children) >= 2 {
		if between := d.data[children[0].end:children[1].start]; strings.TrimSpace(string(between)) == "," {
			return string(between)
		}
	}
	return ", "
}

func (d jsonSpliceDoc) item(composite jsonc.Value, children []child, value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if d.pretty(composite, children) {
		encoder.SetIndent(d.childIndent(composite, children), d.indentUnit())
	}
	if err := encoder.Encode(nativeMCPOrder(value)); err != nil {
		return nil, err
	}
	encoded := bytes.TrimSuffix(buffer.Bytes(), []byte("\n"))
	if nl := d.newline(); nl != "\n" {
		encoded = bytes.ReplaceAll(encoded, []byte("\n"), []byte(nl))
	}
	return encoded, nil
}

func (d jsonSpliceDoc) memberItem(object jsonc.Value, children []child, name string, value any) ([]byte, error) {
	text, err := d.item(object, children, value)
	if err != nil {
		return nil, err
	}
	key, err := marshalUnescapedString(name)
	if err != nil {
		return nil, err
	}
	return append(append(key, ':', ' '), text...), nil
}

func (d jsonSpliceDoc) childIndent(composite jsonc.Value, children []child) string {
	if len(children) > 0 {
		start := children[0].start
		lineStart := bytes.LastIndexByte(d.data[:start], '\n') + 1
		if lineStart > composite.StartOffset && strings.TrimSpace(string(d.data[lineStart:start])) == "" {
			return string(d.data[lineStart:start])
		}
	}
	return lineIndent(d.data, composite.StartOffset) + d.indentUnit()
}

func (d jsonSpliceDoc) indentUnit() string {
	unit := ""
	for _, line := range bytes.Split(d.data, []byte("\n")) {
		line = bytes.TrimSuffix(line, []byte("\r"))
		indent := line[:len(line)-len(bytes.TrimLeft(line, " \t"))]
		if len(indent) > 0 && len(indent) < len(line) && (unit == "" || len(indent) < len(unit)) {
			unit = string(indent)
		}
	}
	if unit == "" {
		return "  "
	}
	return unit
}

func lineIndent(data []byte, offset int) string {
	start := bytes.LastIndexByte(data[:offset], '\n') + 1
	line := data[start:offset]
	return string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
}

// leadingMCPKeys orders common MCP server fields naturally while keeping any
// other keys sorted alphabetically for deterministic output.
var leadingMCPKeys = []string{"type", "command", "args", "cwd", "env", "url", "serverUrl", "headers"}

type orderedMCPObject map[string]any

func (o orderedMCPObject) MarshalJSON() ([]byte, error) {
	keys := make([]string, 0, len(o))
	for key := range o {
		keys = append(keys, key)
	}
	rank := func(key string) int {
		for index, leading := range leadingMCPKeys {
			if key == leading {
				return index
			}
		}
		return len(leadingMCPKeys)
	}
	sort.Slice(keys, func(i, j int) bool {
		if rank(keys[i]) != rank(keys[j]) {
			return rank(keys[i]) < rank(keys[j])
		}
		return keys[i] < keys[j]
	})
	var buffer bytes.Buffer
	buffer.WriteByte('{')
	for index, key := range keys {
		if index > 0 {
			buffer.WriteByte(',')
		}
		name, err := marshalUnescapedString(key)
		if err != nil {
			return nil, err
		}
		value, err := marshalUnescapedValue(o[key])
		if err != nil {
			return nil, err
		}
		buffer.Write(name)
		buffer.WriteByte(':')
		buffer.Write(value)
	}
	buffer.WriteByte('}')
	return buffer.Bytes(), nil
}

func marshalUnescapedString(s string) ([]byte, error) {
	return marshalUnescapedValue(s)
}

func marshalUnescapedValue(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

func nativeMCPOrder(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		ordered := make(orderedMCPObject, len(typed))
		for key, child := range typed {
			ordered[key] = nativeMCPOrder(child)
		}
		return ordered
	case []any:
		list := make([]any, len(typed))
		for index, child := range typed {
			list[index] = nativeMCPOrder(child)
		}
		return list
	default:
		return value
	}
}

// verifySplicedMCPServers proves that result parses cleanly as JSONC and strict
// JSON (preserving numbers via UseNumber), has no duplicate top-level
// mcpServers key, and holds the exact planned mcpServers map.
func verifySplicedMCPServers(result []byte, expectedServers map[string]any, expectKey bool) error {
	doc, err := parseJSONSpliceDoc(result)
	if err != nil {
		return fmt.Errorf("spliced config is not valid JSONC: %w", err)
	}
	rootObj := doc.root.Value.(*jsonc.Object)
	if _, _, err := findUniqueMember(rootObj, "mcpServers"); err != nil {
		return fmt.Errorf("spliced config: %w", err)
	}
	decoded, err := decodeJSONCObject(result)
	if err != nil {
		return fmt.Errorf("spliced config is not valid JSON: %w", err)
	}
	raw, exists := decoded["mcpServers"]
	if !expectKey {
		if exists {
			return errors.New("spliced config unexpectedly created mcpServers")
		}
		return nil
	}
	if !exists {
		return errors.New("spliced config lost mcpServers key")
	}
	gotServers, ok := raw.(map[string]any)
	if !ok {
		return errors.New("spliced config mcpServers is not an object")
	}
	if !reflect.DeepEqual(normalizeForVerify(gotServers), normalizeForVerify(expectedServers)) {
		return errors.New("spliced config mcpServers does not match planned entries")
	}
	return nil
}

// normalizeForVerify converts typed maps/slices to plain JSON-decoded shapes
// without stripping empty collections so exact structural equality holds.
func normalizeForVerify(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = normalizeForVerify(v)
		}
		return out
	case map[string]string:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = v
		}
		return out
	case []string:
		out := make([]any, len(typed))
		for i, v := range typed {
			out[i] = v
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, v := range typed {
			out[i] = normalizeForVerify(v)
		}
		return out
	default:
		return value
	}
}
