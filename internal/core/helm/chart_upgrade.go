// chart_upgrade.go compares the user's values with a new version of the
// chart before an upgrade to it: the paths the user sets that the old chart's
// defaults declared and the new chart's no longer do. Those are the settings
// a new major version tends to rename or drop; Helm would render without a
// word, the value simply ignored. Both sets of defaults are the chart's as a
// release stores them, its enabled subcharts' merged in. Below a key whose
// default is a leaf or an empty map (podAnnotations: {}) the shape is the
// user's, so only the key counts; paths the old defaults did not declare are
// not judged.
//
// ChangedDefaults lists the other side: the defaults the new version changes,
// adds or drops for values the user does not set, which Helm applies as the
// new defaults — a switch turned off (crds.enabled: false) takes what it
// installed with it.
package helm

import (
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"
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

// ChangedDefault is a default a new chart version changes: From and To as
// one line, "" when that version does not declare the path.
type ChangedDefault struct {
	Path     string
	From, To string
}

// Bounds of ChangedDefaults.
const (
	maxChangedDefaults = 50
	maxDefaultRunes    = 80
)

// ChangedDefaults lists the leaves of oldDefaults and newDefaults that differ
// (changed, added, dropped) and that user does not set — neither the path
// nor an ancestor holding a value other than a map — switches (booleans)
// first, then by path; at most maxChangedDefaults, more counting the rest.
func ChangedDefaults(user, oldDefaults, newDefaults map[string]any) (changes []ChangedDefault, more int) {
	before, after := map[string]defaultLeaf{}, map[string]defaultLeaf{}
	collectLeaves(nil, oldDefaults, before)
	collectLeaves(nil, newDefaults, after)
	keys := map[string][]string{}
	for key, leaf := range before {
		keys[key] = leaf.path
	}
	for key, leaf := range after {
		keys[key] = leaf.path
	}
	type change struct {
		ChangedDefault
		switches bool
	}
	var all []change
	for key, path := range keys {
		from, inFrom := before[key]
		to, inTo := after[key]
		if inFrom && inTo && sameValue(from.value, to.value) || userSets(user, path) {
			continue
		}
		c := change{ChangedDefault: ChangedDefault{Path: pathText(path)}}
		if inFrom {
			c.From = valueText(from.value)
		}
		if inTo {
			c.To = valueText(to.value)
		}
		_, fromBool := from.value.(bool)
		_, toBool := to.value.(bool)
		c.switches = fromBool || toBool
		all = append(all, c)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].switches != all[j].switches {
			return all[i].switches
		}
		return all[i].Path < all[j].Path
	})
	for i, c := range all {
		if i == maxChangedDefaults {
			return changes, len(all) - maxChangedDefaults
		}
		changes = append(changes, c.ChangedDefault)
	}
	return changes, 0
}

// defaultLeaf is a value that is not a non-empty map, at its path.
type defaultLeaf struct {
	path  []string
	value any
}

// collectLeaves walks values, keyed by the path's segments (a key may hold a
// dot: prometheus.io/scrape).
func collectLeaves(prefix []string, values map[string]any, out map[string]defaultLeaf) {
	for key, value := range values {
		path := append(append([]string{}, prefix...), key)
		if next, ok := value.(map[string]any); ok && len(next) > 0 {
			collectLeaves(path, next, out)
			continue
		}
		out[strings.Join(path, "\x00")] = defaultLeaf{path: path, value: value}
	}
}

// userSets: user sets path, or an ancestor of it to something other than a
// map (a scalar, a list, null replaces the defaults below it).
func userSets(user map[string]any, path []string) bool {
	current := user
	for i, step := range path {
		value, ok := current[step]
		if !ok {
			return false
		}
		next, isMap := value.(map[string]any)
		if i == len(path)-1 || !isMap {
			return true
		}
		current = next
	}
	return false
}

func sameValue(a, b any) bool {
	ja, errA := json.Marshal(a)
	jb, errB := json.Marshal(b)
	return errA == nil && errB == nil && string(ja) == string(jb)
}

// pathText joins path with dots, a segment holding a dot quoted.
func pathText(path []string) string {
	parts := make([]string, len(path))
	for i, step := range path {
		if strings.Contains(step, ".") {
			step = fmt.Sprintf("%q", step)
		}
		parts[i] = step
	}
	return strings.Join(parts, ".")
}

// valueText is a value on one line: null, a scalar as YAML writes it, else
// JSON; cut to maxDefaultRunes.
func valueText(value any) string {
	var text string
	switch v := value.(type) {
	case nil:
		text = "null"
	case string:
		text = fmt.Sprintf("%q", v)
	case bool, float64, int, int64:
		text = fmt.Sprint(v)
	default:
		raw, err := json.Marshal(v)
		if err != nil {
			text = fmt.Sprint(v)
		} else {
			text = string(raw)
		}
	}
	if utf8.RuneCountInString(text) <= maxDefaultRunes {
		return text
	}
	return string([]rune(text)[:maxDefaultRunes]) + "…"
}
