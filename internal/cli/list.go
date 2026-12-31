package cli

import (
	"encoding/json"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"
	"github.com/spf13/cobra"
)

// DefaultListLimit bounds list responses to keep agent context windows small.
// Pass --limit 0 to return every item.
const DefaultListLimit = 100

// MaxListSnippetRunes caps untrusted text snippets (such as SKILL.md
// descriptions) in list views to protect agent context windows (R4).
const MaxListSnippetRunes = 200

// sanitizeListSnippet strips ANSI escapes, control characters, bidi
// overrides/isolates, tag characters, and zero-width characters, collapses
// whitespace, and bounds the result to at most maxRunes runes.
func sanitizeListSnippet(raw string, maxRunes int) string {
	if raw == "" || maxRunes <= 0 {
		return ""
	}
	cleaned := ansi.Strip(raw)
	var b strings.Builder
	b.Grow(min(len(cleaned), maxRunes*4))
	prevSpace := false
	for _, r := range cleaned {
		switch {
		case unicode.IsSpace(r):
			if !prevSpace && b.Len() > 0 {
				b.WriteByte(' ')
				prevSpace = true
			}
		case isControlRune(r) || isBidiRune(r) || isTagRune(r) || isZeroWidthRune(r):
			continue
		default:
			b.WriteRune(r)
			prevSpace = false
		}
	}
	s := strings.TrimSpace(b.String())
	runes := []rune(s)
	if len(runes) <= maxRunes {
		return s
	}
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return strings.TrimRight(string(runes[:maxRunes-3]), " ") + "..."
}

type listFlags struct {
	limit  int
	offset int
}

func registerListFlags(cmd *cobra.Command, lf *listFlags) {
	lf.limit = DefaultListLimit
	cmd.Flags().IntVar(&lf.limit, "limit", DefaultListLimit, "maximum number of items to return (0 for unlimited)")
	cmd.Flags().IntVar(&lf.offset, "offset", 0, "number of items to skip before returning results")
}

// paginate slices all using limit and offset and guarantees a non-nil slice.
// limit == 0 means unlimited.
func paginate[T any](all []T, limit, offset int) (items []T, total int, truncated bool) {
	total = len(all)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return []T{}, total, false
	}
	rest := all[offset:]
	if limit > 0 && len(rest) > limit {
		return append([]T(nil), rest[:limit]...), total, true
	}
	return append([]T(nil), rest...), total, false
}

// projectFields keeps only the requested fields on a JSON object, on every
// element of a JSON array, or on every element of data.items for list responses
// (preserving total, truncated, and sidecar keys such as project/scope/root).
func projectFields(data any, fields []string, isList bool) any {
	if len(fields) == 0 || data == nil {
		return data
	}
	raw, err := json.Marshal(data)
	if err != nil {
		return data
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return data
	}
	keep := func(elem any) any {
		m, ok := elem.(map[string]any)
		if !ok {
			return elem
		}
		projected := make(map[string]any, len(fields))
		for _, f := range fields {
			if val, exists := m[f]; exists {
				projected[f] = val
			}
		}
		return projected
	}
	projectSlice := func(xs []any) []any {
		out := make([]any, len(xs))
		for i, item := range xs {
			out[i] = keep(item)
		}
		return out
	}
	switch v := decoded.(type) {
	case []any:
		return projectSlice(v)
	case map[string]any:
		if isList {
			if items, ok := v["items"].([]any); ok {
				v["items"] = projectSlice(items)
			}
			return v
		}
		return keep(v)
	default:
		return data
	}
}
