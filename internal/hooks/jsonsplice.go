package hooks

import (
	"bytes"
	"encoding/json"
	"errors"
	"sort"
	"strings"

	"github.com/matthewmueller/jsonc"
)

// A splice edits a JSON document's bytes in place: it removes a value with
// one adjoining comma, or inserts a value after the last element of an
// array or the last member of an object. Every byte outside the spliced
// ranges is kept, so other groups keep their formatting, and Claude and
// Codex see no change to any rule they already have. jsonc.Patch and
// Value.Format would reformat the whole file instead.

// splice replaces original[start:end] with text.
type splice struct {
	start, end int
	text       []byte
}

// applySplices applies non-overlapping splices to original.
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

// jsonDocument is a parsed JSON file whose values carry their byte
// offsets.
type jsonDocument struct {
	data []byte
	root jsonc.Value
}

func parseJSONDocument(data []byte) (jsonDocument, error) {
	root, err := jsonc.Parse(data)
	if err != nil {
		return jsonDocument{}, err
	}
	if _, ok := root.Value.(*jsonc.Object); !ok {
		return jsonDocument{}, errors.New("must be a JSON object")
	}
	return jsonDocument{data: data, root: root}, nil
}

// member returns the last member of object named name, as encoding/json
// decodes the last of duplicate keys.
func (d jsonDocument) member(object *jsonc.Object, name string) (int, bool) {
	found := -1
	for index, member := range object.Members {
		if key, ok := member.Name.Value.(jsonc.Literal); ok && key.String() == name {
			found = index
		}
	}
	return found, found >= 0
}

// child is the byte span of one array element or object member.
type child struct{ start, end int }

func elementSpans(array *jsonc.Array) []child {
	spans := make([]child, len(array.Elements))
	for index, element := range array.Elements {
		spans[index] = child{element.StartOffset, element.EndOffset}
	}
	return spans
}

func memberSpans(object *jsonc.Object) []child {
	spans := make([]child, len(object.Members))
	for index, member := range object.Members {
		spans[index] = child{member.Name.StartOffset, member.Value.EndOffset}
	}
	return spans
}

// editComposite removes the children of an array or object marked in
// removed, each with one adjoining separator, and appends items after the
// last child. Into a composite without children the items are inserted
// right after its opening bracket, so every byte it held stays in place.
// A composite left without children keeps its brackets: the edit removes
// only the children, and the line breaks it wrote around them when they
// still look exactly as an insertion writes them.
func (d jsonDocument) editComposite(composite jsonc.Value, children []child, removed map[int]bool, items [][]byte) []splice {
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
	if kept == 0 {
		all := splice{start: children[0].start, end: children[len(children)-1].end}
		if len(items) > 0 {
			all.text = bytes.Join(items, []byte(separator))
			return []splice{all}
		}
		open, closing := composite.StartOffset+1, composite.EndOffset-1
		if string(d.data[open:all.start]) == "\n"+d.childIndent(composite, children) && string(d.data[all.end:closing]) == "\n"+lineIndent(d.data, composite.StartOffset) {
			all.start, all.end = open, closing
		}
		return []splice{all}
	}
	var splices []splice
	for first := 0; first < len(children); first++ {
		if !removed[first] {
			continue
		}
		last := first
		for last+1 < len(children) && removed[last+1] {
			last++
		}
		if first > 0 {
			splices = append(splices, splice{start: children[first-1].end, end: children[last].end})
		} else {
			splices = append(splices, splice{start: children[0].start, end: children[last+1].start})
		}
		first = last
	}
	if len(items) > 0 {
		var text bytes.Buffer
		for _, item := range items {
			text.WriteString(separator)
			text.Write(item)
		}
		end := children[len(children)-1].end
		splices = append(splices, splice{start: end, end: end, text: text.Bytes()})
	}
	return splices
}

// insertIntoEmpty inserts items right after a childless composite's
// opening bracket. Inside a composite that already spans lines each item
// gets its own line and the existing line break closes the last one; in a
// pretty document an empty one-line composite is opened up the same way;
// in a one-line document the items stay on the line.
func (d jsonDocument) insertIntoEmpty(composite jsonc.Value, items [][]byte) splice {
	open := composite.StartOffset + 1
	var text bytes.Buffer
	if !d.pretty(composite, nil) {
		text.Write(bytes.Join(items, []byte(", ")))
		return splice{start: open, end: open, text: text.Bytes()}
	}
	indent := d.childIndent(composite, nil)
	for index, item := range items {
		if index > 0 {
			text.WriteByte(',')
		}
		text.WriteString("\n" + indent)
		text.Write(item)
	}
	if !d.multiline(composite) {
		text.WriteString("\n" + lineIndent(d.data, composite.StartOffset))
	}
	return splice{start: open, end: open, text: text.Bytes()}
}

// separator is what goes before each child appended after existing ones:
// a comma and a line break at the children's indentation in a composite
// that spans lines, else a comma spaced as its first two children are.
func (d jsonDocument) separator(composite jsonc.Value, children []child) string {
	if d.multiline(composite) {
		return ",\n" + d.childIndent(composite, children)
	}
	return d.inlineSeparator(children)
}

// pretty reports whether children of composite are written indented on
// lines of their own: in a composite that spans lines, or in an empty one
// of a document that does.
func (d jsonDocument) pretty(composite jsonc.Value, children []child) bool {
	return d.multiline(composite) || (len(children) == 0 && bytes.ContainsRune(bytes.TrimSpace(d.data), '\n'))
}

func (d jsonDocument) multiline(composite jsonc.Value) bool {
	return bytes.ContainsRune(d.data[composite.StartOffset:composite.EndOffset], '\n')
}

// inlineSeparator is the comma and spacing between a one-line composite's
// children, as its first two children are separated, or ", ".
func (d jsonDocument) inlineSeparator(children []child) string {
	if len(children) >= 2 {
		if between := d.data[children[0].end:children[1].start]; strings.TrimSpace(string(between)) == "," {
			return string(between)
		}
	}
	return ", "
}

// item renders value as a composite's child: indented past the children
// where they are pretty, else compact; keys in native order and HTML
// characters left unescaped.
func (d jsonDocument) item(composite jsonc.Value, children []child, value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if d.pretty(composite, children) {
		encoder.SetIndent(d.childIndent(composite, children), d.indentUnit())
	}
	if err := encoder.Encode(nativeOrder(value)); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// leadingKeys come first in a written object, in this order, as Claude
// and Codex document their hook entries; other keys follow by name.
var leadingKeys = []string{"matcher", "hooks", "type", "command"}

// orderedObject marshals a JSON object with its keys in native order.
type orderedObject map[string]any

func (o orderedObject) MarshalJSON() ([]byte, error) {
	keys := make([]string, 0, len(o))
	for key := range o {
		keys = append(keys, key)
	}
	rank := func(key string) int {
		for index, leading := range leadingKeys {
			if key == leading {
				return index
			}
		}
		return len(leadingKeys)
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
		name, err := json.Marshal(key)
		if err != nil {
			return nil, err
		}
		value, err := marshalUnescaped(o[key])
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

func marshalUnescaped(value any) ([]byte, error) {
	var buffer bytes.Buffer
	encoder := json.NewEncoder(&buffer)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buffer.Bytes(), []byte("\n")), nil
}

// nativeOrder wraps every object in value so it marshals in native order.
func nativeOrder(value any) any {
	switch value := value.(type) {
	case map[string]any:
		ordered := make(orderedObject, len(value))
		for key, child := range value {
			ordered[key] = nativeOrder(child)
		}
		return ordered
	case []any:
		list := make([]any, len(value))
		for index, child := range value {
			list[index] = nativeOrder(child)
		}
		return list
	}
	return value
}

// member renders "name": value as an object child.
func (d jsonDocument) memberItem(object jsonc.Value, children []child, name string, value any) ([]byte, error) {
	text, err := d.item(object, children, value)
	if err != nil {
		return nil, err
	}
	key, err := json.Marshal(name)
	if err != nil {
		return nil, err
	}
	return append(append(key, ':', ' '), text...), nil
}

// childIndent is the indentation of a composite's children: that of its
// first child when it starts a line, else the composite's own line
// indentation plus one level of the document's indent unit.
func (d jsonDocument) childIndent(composite jsonc.Value, children []child) string {
	if len(children) > 0 {
		start := children[0].start
		lineStart := bytes.LastIndexByte(d.data[:start], '\n') + 1
		if lineStart > composite.StartOffset && strings.TrimSpace(string(d.data[lineStart:start])) == "" {
			return string(d.data[lineStart:start])
		}
	}
	return lineIndent(d.data, composite.StartOffset) + d.indentUnit()
}

// indentUnit is the smallest indentation of any line, or two spaces.
func (d jsonDocument) indentUnit() string {
	unit := ""
	for _, line := range bytes.Split(d.data, []byte("\n")) {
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

// lineIndent is the leading whitespace of the line holding offset.
func lineIndent(data []byte, offset int) string {
	start := bytes.LastIndexByte(data[:offset], '\n') + 1
	line := data[start:offset]
	return string(line[:len(line)-len(bytes.TrimLeft(line, " \t"))])
}
