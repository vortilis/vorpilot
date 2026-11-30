// chart_upgrade.go compares the user's values with a new version of the
// chart before an upgrade to it: the paths the user sets that the old chart's
// defaults declared and the new chart's no longer do. Those are the settings
// a new major version tends to rename or drop; Helm would render without a
// word, the value simply ignored. Both sets of defaults are the chart's as a
// release stores them, its enabled subcharts' merged in. Below a key whose
// default is a leaf or an empty map (podAnnotations: {}) the shape is the
// user's, so only the key counts; paths the old defaults did not declare are
// not judged.
package helm

import (
	"sort"
	"strings"
)

// DroppedValuePaths lists, sorted, the leaf paths of user that oldDefaults
// declares and newDefaults does not.
func DroppedValuePaths(user, oldDefaults, newDefaults map[string]any) []string {
	leaves := map[string]any{}
	for key, value := range user {
		flatten(key, value, leaves)
	}
	var dropped []string
	for path := range leaves {
		if declared(oldDefaults, path) && !declared(newDefaults, path) {
			dropped = append(dropped, path)
		}
	}
	sort.Strings(dropped)
	return dropped
}

// declared: every step of the dotted path is a key of values (the last one
// may hold anything, nil included).
func declared(values map[string]any, path string) bool {
	current := values
	steps := strings.Split(path, ".")
	for i, step := range steps {
		value, ok := current[step]
		if !ok {
			return false
		}
		if i == len(steps)-1 {
			return true
		}
		next, ok := value.(map[string]any)
		if !ok || len(next) == 0 {
			// A leaf or an empty map where the user goes deeper: the key is
			// declared, what lies below it is the user's (podAnnotations: {}).
			return true
		}
		current = next
	}
	return false
}
