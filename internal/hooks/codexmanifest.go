package hooks

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode/utf8"
)

// codexManifestPaths are where Codex looks for a plugin's manifest when the
// plugin's root holds no Agent Plugins manifest, in this order (pinned Codex
// exec-server-protocol/src/protocol.rs DISCOVERABLE_PLUGIN_MANIFEST_PATHS).
var codexManifestPaths = []string{
	".codex-plugin/plugin.json",
	".claude-plugin/plugin.json",
	".cursor-plugin/plugin.json",
}

const (
	codexAgentManifestPath  = "plugin.json"
	codexAgentSchemaPrefix  = "https://agent-plugins.org/schemas/"
	codexAgentSchema        = codexAgentSchemaPrefix + "1.0.0/plugin.schema.json"
	codexAgentExtension     = "com.openai"
	codexAgentNameMaxLength = 64
)

// findCodexManifest finds the manifest Codex takes the plugin at root from,
// as pinned Codex utils/plugins/src/plugin_namespace.rs
// find_plugin_manifest_path does, and reports whether it is an Agent Plugins
// manifest. An entry of the wrong kind in the way ends the search: Codex then
// loads nothing of the plugin, as without a manifest, and the error says why.
func findCodexManifest(root string) (path string, agent bool, err error) {
	path = filepath.Join(root, codexAgentManifestPath)
	switch info, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", false, err
	case !info.Mode().IsRegular():
		return "", false, fmt.Errorf("%s is not a regular file", path)
	default:
		if data, err := os.ReadFile(path); err == nil && strings.HasPrefix(codexManifestSchema(data), codexAgentSchemaPrefix) {
			return path, true, nil
		}
	}
	for _, relative := range codexManifestPaths {
		path := filepath.Join(root, filepath.FromSlash(relative))
		switch info, err := os.Lstat(filepath.Dir(path)); {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return "", false, err
		case !info.IsDir():
			return "", false, fmt.Errorf("%s is not a directory", filepath.Dir(path))
		}
		switch info, err := os.Lstat(path); {
		case errors.Is(err, fs.ErrNotExist):
		case err != nil:
			return "", false, err
		case !info.Mode().IsRegular():
			return "", false, fmt.Errorf("%s is not a regular file", path)
		default:
			return path, false, nil
		}
	}
	return "", false, errors.New("it has no plugin.json")
}

// codexManifestSchema is a manifest's $schema, or empty when it has none.
func codexManifestSchema(data []byte) string {
	var schema string
	if fields, err := codexManifestObject(data); err != nil || json.Unmarshal(fields["$schema"], &schema) != nil {
		return ""
	}
	return schema
}

// codexManifestObject decodes a JSON object by its exact keys; decoding into
// a struct would also take a key in another case.
func codexManifestObject(data []byte) (map[string]json.RawMessage, error) {
	if !utf8.Valid(data) {
		return nil, errors.New("the file is not UTF-8")
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	if fields == nil {
		return nil, errors.New("it must be an object")
	}
	return fields, nil
}

// decodeCodexManifest returns the "hooks" value of a manifest outside the
// Agent Plugins format, or an error when Codex refuses the manifest: a field
// that pinned Codex plugin-materialization/src/manifest.rs RawPluginManifest
// gives a type has another one. Codex takes skills, mcpServers, hooks, and the
// interface's defaultPrompt in any shape and ignores what it cannot use.
func decodeCodexManifest(data []byte) (json.RawMessage, error) {
	fields, err := codexManifestObject(data)
	if err != nil {
		return nil, err
	}
	var name string
	var interfaceFields map[string]json.RawMessage
	errs := []error{
		defaultedField(fields, "name", &name),
		optionalStrings(fields, "version", "description", "apps"),
		stringLists(fields, "keywords"),
		optionalField(fields, "interface", &interfaceFields),
	}
	if err := errors.Join(append(errs,
		optionalStrings(interfaceFields,
			"displayName", "shortDescription", "longDescription", "developerName", "category",
			"websiteUrl", "websiteURL", "privacyPolicyUrl", "privacyPolicyURL", "termsOfServiceUrl", "termsOfServiceURL",
			"brandColor", "composerIcon", "logo", "logoDark"),
		stringLists(interfaceFields, "capabilities", "screenshots"),
	)...); err != nil {
		return nil, err
	}
	return fields["hooks"], nil
}

// decodeCodexAgentManifest returns the hooks value of an Agent Plugins
// manifest, which only its com.openai extension can hold, or an error when
// Codex refuses the manifest (pinned Codex
// plugin-materialization/src/agent_plugin_manifest.rs
// parse_agent_plugin_manifest_uri).
func decodeCodexAgentManifest(data []byte) (json.RawMessage, error) {
	fields, err := codexManifestObject(data)
	if err != nil {
		return nil, err
	}
	if schema := codexManifestSchema(data); schema != codexAgentSchema {
		return nil, fmt.Errorf("unsupported Agent Plugins schema %q", schema)
	}
	var name string
	errs := []error{
		requiredField(fields, "name", &name),
		strictStrings(fields, "version", "description", "homepage", "repository", "license"),
		stringLists(fields, "keywords"),
	}
	if raw, ok := fields["author"]; ok {
		var author map[string]json.RawMessage
		errs = append(errs, requiredField(fields, "author", &author), strictStrings(author, "name", "email", "url"))
		for field := range author {
			if field != "name" && field != "email" && field != "url" {
				errs = append(errs, fmt.Errorf("author: unknown field %q in %s", field, raw))
			}
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	if !validCodexAgentName(name) {
		return nil, fmt.Errorf("invalid Agent Plugins name %q", name)
	}
	// An extensions value or extension that is not an object is ignored.
	var extensions, extension map[string]json.RawMessage
	if json.Unmarshal(fields["extensions"], &extensions) != nil ||
		json.Unmarshal(extensions[codexAgentExtension], &extension) != nil || extension == nil {
		return nil, nil
	}
	hooks, err := decodeCodexManifest(extensions[codexAgentExtension])
	if err != nil {
		return nil, fmt.Errorf("extensions.%s: %w", codexAgentExtension, err)
	}
	return hooks, nil
}

var codexAgentName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

func validCodexAgentName(name string) bool {
	return len(name) <= codexAgentNameMaxLength && codexAgentName.MatchString(name) &&
		!strings.Contains(name, "--") && !strings.Contains(name, "..")
}

// optionalStrings checks fields that may be missing, null, or a string.
func optionalStrings(fields map[string]json.RawMessage, names ...string) error {
	var errs []error
	for _, name := range names {
		var value *string
		errs = append(errs, optionalField(fields, name, &value))
	}
	return errors.Join(errs...)
}

// strictStrings checks fields that may be missing or a string, but not null.
func strictStrings(fields map[string]json.RawMessage, names ...string) error {
	var errs []error
	for _, name := range names {
		var value string
		errs = append(errs, defaultedField(fields, name, &value))
	}
	return errors.Join(errs...)
}

// stringLists checks fields that may be missing or a list of strings.
func stringLists(fields map[string]json.RawMessage, names ...string) error {
	var errs []error
	for _, name := range names {
		var values []*string
		err := defaultedField(fields, name, &values)
		for _, value := range values {
			if value == nil {
				err = fmt.Errorf("%s: null is not a string", name)
			}
		}
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}
