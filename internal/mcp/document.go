package mcp

import (
	"bytes"
	"errors"
	"fmt"
	"reflect"

	burnttoml "github.com/BurntSushi/toml"
	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/matthewmueller/jsonc"
)

type configDocument interface {
	validate() error
	server(name string) (map[string]any, bool, error)
	add(name string, definition map[string]any) error
	remove(name string) error
	bytes() ([]byte, error)
}

func isJSONFormat(format client.MCPFormat) bool {
	return format == client.MCPClaudeJSON || format == client.MCPAgyJSON || format == client.MCPPiJSON
}

func parseDocument(format client.MCPFormat, data []byte) (configDocument, error) {
	switch format {
	case client.MCPClaudeJSON, client.MCPAgyJSON, client.MCPPiJSON:
		return parseJSONDocument(data)
	case client.MCPCodexTOML:
		return parseTOMLDocument(data)
	default:
		return nil, fmt.Errorf("unsupported MCP format %q", format)
	}
}

type jsonDocument struct {
	doc             jsonSpliceDoc
	hasServersKey   bool
	serversInvalid  error
	servers         map[string]any
	originalServers map[string]bool
	added           map[string]map[string]any
	removed         map[string]bool
}

func parseJSONDocument(data []byte) (*jsonDocument, error) {
	if len(data) == 0 {
		data = []byte("{\n}\n")
	}
	copied := append([]byte(nil), data...)
	spliceDoc, err := parseJSONSpliceDoc(copied)
	if err != nil {
		return nil, fmt.Errorf("parse JSONC MCP config: %w", err)
	}
	rootObj := spliceDoc.root.Value.(*jsonc.Object)
	mcpIndex, hasServersKey, err := findUniqueMember(rootObj, "mcpServers")
	if err != nil {
		return nil, fmt.Errorf("parse JSONC MCP config: %w", err)
	}
	decoded, err := decodeJSONCObject(copied)
	if err != nil {
		return nil, fmt.Errorf("parse JSONC MCP config: %w", err)
	}

	doc := &jsonDocument{
		doc:             spliceDoc,
		hasServersKey:   hasServersKey,
		originalServers: make(map[string]bool),
		added:           make(map[string]map[string]any),
		removed:         make(map[string]bool),
	}
	if hasServersKey {
		mcpAST, astOK := rootObj.Members[mcpIndex].Value.Value.(*jsonc.Object)
		decodedServers, mapOK := decoded["mcpServers"].(map[string]any)
		if !astOK || !mapOK {
			doc.serversInvalid = fmt.Errorf("mcpServers must be an object")
			return doc, nil
		}
		doc.servers = make(map[string]any, len(decodedServers))
		for name, raw := range decodedServers {
			doc.servers[name] = raw
			doc.originalServers[name] = true
		}
		// Record every AST member name as well in case we need to guard against
		// duplicate server keys during lookup or mutation.
		for _, member := range mcpAST.Members {
			if key, ok := member.Name.Value.(jsonc.Literal); ok {
				doc.originalServers[key.String()] = true
			}
		}
	}
	return doc, nil
}

func (d *jsonDocument) checkUniqueServerInAST(name string) error {
	if !d.hasServersKey {
		return nil
	}
	rootObj := d.doc.root.Value.(*jsonc.Object)
	mcpIndex, ok, err := findUniqueMember(rootObj, "mcpServers")
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	mcpObj, ok := rootObj.Members[mcpIndex].Value.Value.(*jsonc.Object)
	if !ok {
		return fmt.Errorf("mcpServers must be an object")
	}
	_, _, err = findUniqueMember(mcpObj, name)
	return err
}

func (d *jsonDocument) validate() error {
	if d.serversInvalid != nil {
		return d.serversInvalid
	}
	if !d.hasServersKey {
		return nil
	}
	rootObj := d.doc.root.Value.(*jsonc.Object)
	mcpIndex, ok, err := findUniqueMember(rootObj, "mcpServers")
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	mcpObj, ok := rootObj.Members[mcpIndex].Value.Value.(*jsonc.Object)
	if !ok {
		return fmt.Errorf("mcpServers must be an object")
	}
	for _, member := range mcpObj.Members {
		key, ok := member.Name.Value.(jsonc.Literal)
		if !ok {
			continue
		}
		if _, _, err := findUniqueMember(mcpObj, key.String()); err != nil {
			return err
		}
	}
	for _, name := range sortedKeys(d.servers) {
		if _, ok := d.servers[name].(map[string]any); !ok {
			return fmt.Errorf("MCP server %q must be an object", name)
		}
	}
	return nil
}

func (d *jsonDocument) server(name string) (map[string]any, bool, error) {
	if d.serversInvalid != nil {
		return nil, false, d.serversInvalid
	}
	if err := d.checkUniqueServerInAST(name); err != nil {
		return nil, false, err
	}
	if d.servers == nil {
		return nil, false, nil
	}
	raw, ok := d.servers[name]
	if !ok {
		return nil, false, nil
	}
	definition, ok := raw.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("MCP server %q must be an object", name)
	}
	return normalizeValue(definition).(map[string]any), true, nil
}

func (d *jsonDocument) add(name string, definition map[string]any) error {
	if d.serversInvalid != nil {
		return d.serversInvalid
	}
	if err := d.checkUniqueServerInAST(name); err != nil {
		return err
	}
	if d.servers == nil {
		d.servers = make(map[string]any)
	}
	d.servers[name] = definition
	d.added[name] = definition
	return nil
}

func (d *jsonDocument) remove(name string) error {
	if d.serversInvalid != nil {
		return d.serversInvalid
	}
	if err := d.checkUniqueServerInAST(name); err != nil {
		return err
	}
	delete(d.added, name)
	delete(d.servers, name)
	if d.originalServers[name] {
		d.removed[name] = true
	}
	return nil
}

func (d *jsonDocument) bytes() ([]byte, error) {
	if d.serversInvalid != nil {
		return nil, d.serversInvalid
	}
	if len(d.added) == 0 && len(d.removed) == 0 {
		return append([]byte(nil), d.doc.data...), nil
	}

	rootObj := d.doc.root.Value.(*jsonc.Object)
	var splices []splice

	if !d.hasServersKey {
		if len(d.added) == 0 {
			return append([]byte(nil), d.doc.data...), nil
		}
		rootChildren := memberSpans(rootObj)
		serversMap := make(map[string]any, len(d.added))
		for _, name := range sortedKeys(d.added) {
			serversMap[name] = d.added[name]
		}
		item, err := d.doc.memberItem(d.doc.root, rootChildren, "mcpServers", serversMap)
		if err != nil {
			return nil, fmt.Errorf("encode mcpServers: %w", err)
		}
		splices = d.doc.editObject(d.doc.root, rootChildren, nil, [][]byte{item})
	} else {
		mcpIndex, ok, err := findUniqueMember(rootObj, "mcpServers")
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, errors.New("mcpServers key disappeared from AST")
		}
		mcpValue := rootObj.Members[mcpIndex].Value
		mcpObj := mcpValue.Value.(*jsonc.Object)
		children := memberSpans(mcpObj)

		removedIndices := make(map[int]bool)
		for index, member := range mcpObj.Members {
			key, ok := member.Name.Value.(jsonc.Literal)
			if !ok {
				continue
			}
			name := key.String()
			if d.removed[name] || d.added[name] != nil {
				removedIndices[index] = true
			}
		}

		items := make([][]byte, 0, len(d.added))
		for _, name := range sortedKeys(d.added) {
			item, err := d.doc.memberItem(mcpValue, children, name, d.added[name])
			if err != nil {
				return nil, fmt.Errorf("encode MCP server %q: %w", name, err)
			}
			items = append(items, item)
		}
		splices = d.doc.editObject(mcpValue, children, removedIndices, items)
	}

	result, err := applySplices(d.doc.data, splices)
	if err != nil {
		return nil, err
	}
	expectKey := d.hasServersKey || len(d.added) > 0
	if err := verifySplicedMCPServers(result, d.servers, expectKey); err != nil {
		return nil, err
	}
	return result, nil
}

type tomlDocument struct {
	original        []byte
	decoded         map[string]any
	serversInvalid  error
	servers         map[string]any
	originalServers map[string]bool
	added           map[string]map[string]any
	removed         map[string]bool
}

func parseTOMLDocument(data []byte) (*tomlDocument, error) {
	copied := append([]byte(nil), data...)
	var decoded map[string]any
	if _, err := burnttoml.Decode(string(copied), &decoded); err != nil {
		return nil, fmt.Errorf("parse TOML MCP config: %w", err)
	}
	if decoded == nil {
		decoded = make(map[string]any)
	}
	doc := &tomlDocument{
		original:        copied,
		decoded:         decoded,
		originalServers: make(map[string]bool),
		added:           make(map[string]map[string]any),
		removed:         make(map[string]bool),
	}
	if rawServers, exists := decoded["mcp_servers"]; exists {
		serversMap, ok := rawServers.(map[string]any)
		if !ok {
			doc.serversInvalid = errors.New("mcp_servers must be a table")
			return doc, nil
		}
		doc.servers = make(map[string]any, len(serversMap))
		for name, raw := range serversMap {
			doc.servers[name] = raw
			doc.originalServers[name] = true
		}
	}
	return doc, nil
}

func (d *tomlDocument) validate() error {
	if d.serversInvalid != nil {
		return d.serversInvalid
	}
	for _, name := range sortedKeys(d.servers) {
		if _, ok := d.servers[name].(map[string]any); !ok {
			return fmt.Errorf("MCP server %q must be a table", name)
		}
	}
	return nil
}

func (d *tomlDocument) server(name string) (map[string]any, bool, error) {
	if d.serversInvalid != nil {
		return nil, false, d.serversInvalid
	}
	if d.servers == nil {
		return nil, false, nil
	}
	raw, ok := d.servers[name]
	if !ok {
		return nil, false, nil
	}
	definition, ok := raw.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("MCP server %q must be a table", name)
	}
	return normalizeValue(definition).(map[string]any), true, nil
}

func (d *tomlDocument) add(name string, definition map[string]any) error {
	if d.serversInvalid != nil {
		return d.serversInvalid
	}
	if d.servers == nil {
		d.servers = make(map[string]any)
	}
	d.servers[name] = definition
	d.added[name] = definition
	delete(d.removed, name)
	return nil
}

// remove deletes only [mcp_servers.<name>], its subtables, or matching
// mcp_servers.<name>.* dotted/inline entries, preserving unrelated empty or
// comment-only tables (such as [hooks.state]) and any standalone comments
// introducing following sections.
func (d *tomlDocument) remove(name string) error {
	if d.serversInvalid != nil {
		return d.serversInvalid
	}
	delete(d.added, name)
	delete(d.servers, name)
	if d.originalServers[name] {
		d.removed[name] = true
	}
	return nil
}

func (d *tomlDocument) bytes() ([]byte, error) {
	if d.serversInvalid != nil {
		return nil, d.serversInvalid
	}
	if len(d.added) == 0 && len(d.removed) == 0 {
		return append([]byte(nil), d.original...), nil
	}

	layout, err := scanTOML(d.original)
	if err != nil {
		return nil, fmt.Errorf("scan TOML MCP config: %w", err)
	}
	nl := detectTOMLNewline(d.original)

	var inlineRoot *tomlStmt
	for index := range layout.statements {
		stmt := &layout.statements[index]
		if len(stmt.fullPath) == 1 && stmt.fullPath[0] == "mcp_servers" && stmt.isInlineTable {
			inlineRoot = stmt
			break
		}
	}

	var result []byte
	if inlineRoot != nil {
		hasTrailingComment := bytes.Contains(d.original[inlineRoot.valEnd:inlineRoot.end], []byte("#"))
		hasInnerComment := bytes.Contains(d.original[inlineRoot.valStart:inlineRoot.valEnd], []byte("#"))
		if len(d.originalServers) == 0 && len(d.added) > 0 && !hasTrailingComment && !hasInnerComment {
			delStart, delEnd := inlineRoot.start, inlineRoot.end
			if delStart == 0 || trimPrecedingBlankTOMLLine(d.original, delStart) < delStart {
				if nextEnd, blank := isBlankTOMLLine(d.original, delEnd); blank {
					delEnd = nextEnd
				}
			}
			stripped, spliceErr := applySplices(d.original, []splice{{start: delStart, end: delEnd}})
			if spliceErr != nil {
				return nil, spliceErr
			}
			result, err = appendTOMLServers(stripped, d.added, nl)
			if err != nil {
				return nil, err
			}
		} else {
			members, parseErr := parseTOMLInlineMembers(d.original, inlineRoot.valStart, inlineRoot.valEnd-1)
			if parseErr != nil {
				return nil, fmt.Errorf("parse inline mcp_servers table: %w", parseErr)
			}
			toDelete := make(map[string]bool, len(d.removed)+len(d.added))
			for name := range d.removed {
				toDelete[name] = true
			}
			for name := range d.added {
				if d.originalServers[name] {
					toDelete[name] = true
				}
			}
			removedIndices := make(map[int]bool, len(members))
			for index, member := range members {
				if toDelete[member.serverName] {
					removedIndices[index] = true
				}
			}
			items := make([][]byte, 0, len(d.added))
			for _, name := range sortedKeys(d.added) {
				formatted, formatErr := formatTOMLValue(d.added[name])
				if formatErr != nil {
					return nil, fmt.Errorf("format inline MCP server %q: %w", name, formatErr)
				}
				items = append(items, []byte(formatTOMLKey(name)+" = "+formatted))
			}
			splices := editTOMLInlineTable(d.original, inlineRoot.valStart, inlineRoot.valEnd-1, members, removedIndices, items, nl)
			result, err = applySplices(d.original, splices)
			if err != nil {
				return nil, err
			}
		}
	} else {
		toDelete := make(map[string]bool, len(d.removed)+len(d.added))
		for name := range d.removed {
			toDelete[name] = true
		}
		for name := range d.added {
			if d.originalServers[name] {
				toDelete[name] = true
			}
		}

		var spans []splice
		for _, sec := range layout.sections {
			if len(sec.path) >= 2 && sec.path[0] == "mcp_servers" && toDelete[sec.path[1]] {
				delStart, delEnd := sec.headerStart, sec.bodyEnd
				if delEnd < sec.sectionEnd {
					if nextEnd, blank := isBlankTOMLLine(d.original, delEnd); blank {
						delEnd = nextEnd
					}
				}
				spans = append(spans, splice{start: delStart, end: delEnd})
			}
		}
		for _, stmt := range layout.statements {
			if len(stmt.sectionPath) >= 2 && stmt.sectionPath[0] == "mcp_servers" && toDelete[stmt.sectionPath[1]] {
				continue
			}
			if len(stmt.fullPath) >= 2 && stmt.fullPath[0] == "mcp_servers" && toDelete[stmt.fullPath[1]] {
				spans = append(spans, splice{start: stmt.start, end: stmt.end})
			}
		}

		spans = mergeByteSpans(spans)
		if len(spans) > 0 {
			last := &spans[len(spans)-1]
			if last.end == len(d.original) && last.start > 0 {
				minStart := 0
				if len(spans) >= 2 {
					minStart = spans[len(spans)-2].end
				}
				if trimmed := trimPrecedingBlankTOMLLine(d.original, last.start); trimmed >= minStart {
					last.start = trimmed
				}
			}
		}

		stripped, spliceErr := applySplices(d.original, spans)
		if spliceErr != nil {
			return nil, spliceErr
		}
		result, err = appendTOMLServers(stripped, d.added, nl)
		if err != nil {
			return nil, err
		}
	}

	if err := verifyTOMLMCPServers(result, d.decoded, d.servers); err != nil {
		return nil, err
	}
	return result, nil
}

func appendTOMLServers(base []byte, added map[string]map[string]any, nl string) ([]byte, error) {
	if len(added) == 0 {
		return base, nil
	}
	var out bytes.Buffer
	out.Write(base)
	names := sortedKeys(added)
	for _, name := range names {
		block, err := renderTOMLTable([]string{"mcp_servers", name}, added[name], nl)
		if err != nil {
			return nil, err
		}
		if out.Len() > 0 {
			current := out.Bytes()
			if !bytes.HasSuffix(current, []byte("\n")) {
				out.WriteString(nl)
			}
			if !bytes.HasSuffix(out.Bytes(), []byte(nl+nl)) {
				out.WriteString(nl)
			}
		}
		out.WriteString(block)
	}
	return out.Bytes(), nil
}

func normalizeValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			normalized := normalizeValue(item)
			if isEmptyCollection(normalized) {
				continue
			}
			result[key] = normalized
		}
		return result
	case map[string]string:
		result := make(map[string]any, len(typed))
		for key, item := range typed {
			result[key] = item
		}
		return result
	case []string:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = item
		}
		return result
	case []any:
		result := make([]any, len(typed))
		for index, item := range typed {
			result[index] = normalizeValue(item)
		}
		return result
	default:
		return value
	}
}

func isEmptyCollection(value any) bool {
	reflected := reflect.ValueOf(value)
	return reflected.IsValid() && (reflected.Kind() == reflect.Map || reflected.Kind() == reflect.Slice) && reflected.Len() == 0
}

func definitionsEqual(format client.MCPFormat, existing, expected map[string]any) bool {
	existing = normalizeValue(existing).(map[string]any)
	expected = normalizeValue(expected).(map[string]any)
	if format == client.MCPClaudeJSON {
		if _, ok := existing["type"]; !ok {
			if _, hasCommand := existing["command"]; hasCommand {
				existing["type"] = "stdio"
			} else if _, hasURL := existing["url"]; hasURL {
				existing["type"] = "http"
			}
		}
		if existing["type"] == "streamable-http" {
			existing["type"] = "http"
		}
	}
	if format == client.MCPAgyJSON {
		// `agy mcp disable` writes a boolean runtime disabled flag beside the
		// managed entry; ignore it so disabling in agy does not report a conflict.
		if _, isBool := existing["disabled"].(bool); isBool {
			delete(existing, "disabled")
		}
		if _, hasServerURL := existing["serverUrl"]; !hasServerURL {
			if rawURL, hasURL := existing["url"]; hasURL {
				existing["serverUrl"] = rawURL
				delete(existing, "url")
			}
		}
	}
	if format == client.MCPPiJSON {
		// Pi's `/mcp` toggle writes a boolean `enabled` flag beside the managed
		// entry; ignore it so runtime toggles do not report a conflict.
		if _, isBool := existing["enabled"].(bool); isBool {
			delete(existing, "enabled")
		}
		if rawType, ok := existing["type"].(string); ok {
			if (rawType == "http" || rawType == "streamable-http") && existing["url"] != nil {
				delete(existing, "type")
			} else if rawType == "stdio" && existing["command"] != nil {
				delete(existing, "type")
			}
		}
	}
	return reflect.DeepEqual(existing, expected)
}
