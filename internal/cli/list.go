package cli

import (
	"encoding/json"

	"github.com/spf13/cobra"
)

// DefaultListLimit bounds list responses to keep agent context windows small.
// Pass --limit 0 to return every item.
const DefaultListLimit = 100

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
