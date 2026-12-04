package mcp

import (
	"errors"
	"fmt"
	"reflect"
	"strconv"

	"github.com/est7/skills-switch-tui/internal/client"
	"github.com/matthewmueller/jsonc"
	toml "github.com/neongreen/tomlsawyer"
)

type configDocument interface {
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
	doc *toml.Document
}

func parseTOMLDocument(data []byte) (*tomlDocument, error) {
	doc, err := toml.Parse(data)
	if err != nil {
		return nil, fmt.Errorf("parse TOML MCP config: %w", err)
	}
	return &tomlDocument{doc: doc}, nil
}

func (d *tomlDocument) server(name string) (map[string]any, bool, error) {
	path := tomlPath("mcp_servers", name)
	value, exists, err := d.node(path)
	if errors.Is(err, toml.ErrNotValue) {
		err = nil
	}
	if err != nil || !exists {
		return nil, exists, err
	}
	definition, ok := value.(map[string]any)
	if !ok {
		return nil, false, fmt.Errorf("MCP server %q must be a table", name)
	}
	return normalizeValue(definition).(map[string]any), true, nil
}

func (d *tomlDocument) node(path string) (any, bool, error) {
	value, exists, err := d.doc.Get(path)
	if err == nil && exists {
		return normalizeValue(value), true, nil
	}
	if err != nil && !errors.Is(err, toml.ErrNotValue) {
		return nil, false, err
	}
	keys, keysErr := d.doc.Keys(path)
	if keysErr != nil {
		return nil, false, keysErr
	}
	if len(keys) == 0 {
		return nil, false, nil
	}
	result := make(map[string]any, len(keys))
	for _, key := range keys {
		child, childExists, childErr := d.node(path + "." + quoteTOMLKey(key))
		if childErr != nil {
			return nil, false, childErr
		}
		if childExists {
			result[key] = child
		}
	}
	return result, true, nil
}

func (d *tomlDocument) add(name string, definition map[string]any) error {
	return d.setNode(tomlPath("mcp_servers", name), definition)
}

func (d *tomlDocument) setNode(path string, value any) error {
	if object, ok := value.(map[string]any); ok {
		for _, key := range sortedKeys(object) {
			if err := d.setNode(path+"."+quoteTOMLKey(key), object[key]); err != nil {
				return err
			}
		}
		return nil
	}
	return d.doc.Set(path, value)
}

// remove deletes only [mcp_servers.<name>] and its subtables via post-order
// targeted deletion. It intentionally avoids tomlsawyer.Document.Prune(), which
// removes unrelated empty or comment-only tables (such as [hooks.state]) across
// the entire ~/.codex/config.toml file.
func (d *tomlDocument) remove(name string) error {
	return d.removeNode(tomlPath("mcp_servers", name))
}

func (d *tomlDocument) removeNode(path string) error {
	if _, exists, err := d.doc.Get(path); err == nil && exists {
		return d.doc.Delete(path)
	} else if err != nil && !errors.Is(err, toml.ErrNotValue) {
		return err
	}
	keys, err := d.doc.Keys(path)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := d.removeNode(path + "." + quoteTOMLKey(key)); err != nil {
			return err
		}
	}
	return d.doc.Delete(path)
}

func (d *tomlDocument) bytes() ([]byte, error) {
	return d.doc.Bytes(), nil
}

func tomlPath(parts ...string) string {
	result := ""
	for _, part := range parts {
		if result != "" {
			result += "."
		}
		result += quoteTOMLKey(part)
	}
	return result
}

func quoteTOMLKey(key string) string {
	return strconv.Quote(key)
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
