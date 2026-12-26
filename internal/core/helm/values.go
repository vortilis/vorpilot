// values.go coalesces a release's values as Helm does for `helm get values
// --all`: the user's values over the chart's defaults, maps merged key by key,
// a key the user set to null removed. The stored chart carries no subchart
// objects (Helm does not serialise them), so no globals are copied into
// subcharts — exactly what Helm itself computes from a stored release.
package helm

import (
	"vortilis.com/vorpilot/internal/core/yamltext"
)

// Coalesce returns user over defaults. Neither input is changed.
func Coalesce(defaults, user map[string]any) map[string]any {
	out := deepCopyMap(user)
	if out == nil {
		out = map[string]any{}
	}
	coalesceInto(out, defaults)
	dropNulls(out)
	return out
}

// coalesceInto fills dst with what src has and dst lacks; a nil in dst (the
// user's null) stays to be dropped, a map in both merges.
func coalesceInto(dst, src map[string]any) {
	for key, srcValue := range src {
		dstValue, ok := dst[key]
		if !ok {
			dst[key] = deepCopyValue(srcValue)
			continue
		}
		if dstValue == nil {
			continue
		}
		dstMap, dstIsMap := dstValue.(map[string]any)
		srcMap, srcIsMap := srcValue.(map[string]any)
		if dstIsMap && srcIsMap {
			coalesceInto(dstMap, srcMap)
		}
	}
}

// dropNulls removes nil values from maps, at every depth.
func dropNulls(m map[string]any) {
	for key, value := range m {
		switch v := value.(type) {
		case nil:
			delete(m, key)
		case map[string]any:
			dropNulls(v)
		}
	}
}

func deepCopyMap(m map[string]any) map[string]any {
	if m == nil {
		return nil
	}
	out := make(map[string]any, len(m))
	for key, value := range m {
		out[key] = deepCopyValue(value)
	}
	return out
}

func deepCopyValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return deepCopyMap(v)
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = deepCopyValue(item)
		}
		return out
	default:
		return v
	}
}

// ValuesYAML renders values as YAML, "" for none (an empty map included).
func ValuesYAML(values map[string]any) (string, error) {
	if len(values) == 0 {
		return "", nil
	}
	out, err := yamltext.Marshal(values)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

// SubValues is the map under key, nil when absent or not a map.
func SubValues(values map[string]any, key string) map[string]any {
	if values == nil {
		return nil
	}
	sub, _ := values[key].(map[string]any)
	return sub
}
