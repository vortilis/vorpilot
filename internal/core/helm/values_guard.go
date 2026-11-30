// values_guard.go checks new user values against a release before a
// parent-only upgrade, without the Helm SDK. The upgrade renders only the
// parent (Helm keeps no subchart templates) and carries the subcharts over
// from the previous revision, so values aimed at a subchart would change
// nothing on the cluster while the release record claims they did: they are
// refused. That covers the subchart's own key (its alias, else its name),
// every path of its condition and tags.<tag> for each of its tags — changing
// a condition or a tag is switching the subchart, which this mode cannot do
// either.
//
// Helm does not keep a disabled subchart's alias (only the lock's chart name),
// so a disabled subchart is guarded by its name alone.
package helm

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
)

// SubchartValuesChanges lists, sorted, the subchart keys and condition paths
// whose values differ between the previous and the new user values.
func SubchartValuesChanges(chart Chart, previous, next map[string]any) []string {
	keys, paths := subchartKeys(chart)
	var changed []string
	for key := range keys {
		if !reflect.DeepEqual(previous[key], next[key]) {
			changed = append(changed, key)
		}
	}
	for path := range paths {
		if keys[strings.SplitN(path, ".", 2)[0]] {
			continue // already compared as a whole
		}
		if !reflect.DeepEqual(valueAt(previous, path), valueAt(next, path)) {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// subchartKeys are the values keys of chart's subcharts (alias, else name)
// and the paths that switch them: their conditions and tags.<tag> — a tag
// switches every subchart carrying it (Helm's processDependencyTags), as a
// condition does.
func subchartKeys(chart Chart) (keys, paths map[string]bool) {
	keys, paths = map[string]bool{}, map[string]bool{}
	for _, sub := range Subcharts(chart) {
		key := sub.ValuesKey
		if key == "" {
			key = sub.Name
		}
		keys[key] = true
		for _, path := range strings.Split(sub.Condition, ",") {
			if path = strings.TrimSpace(path); path != "" {
				paths[path] = true
			}
		}
		for _, tag := range sub.Tags {
			if tag = strings.TrimSpace(tag); tag != "" {
				paths["tags."+tag] = true
			}
		}
	}
	return keys, paths
}

// GlobalChanges lists, sorted, the leaf paths under "global" whose values
// differ (added, removed or changed): they reach the parent only.
func GlobalChanges(previous, next map[string]any) []string {
	before, after := map[string]any{}, map[string]any{}
	flatten("global", previous["global"], before)
	flatten("global", next["global"], after)
	var changed []string
	for path, value := range after {
		if old, ok := before[path]; !ok || !reflect.DeepEqual(old, value) {
			changed = append(changed, path)
		}
	}
	for path := range before {
		if _, ok := after[path]; !ok {
			changed = append(changed, path)
		}
	}
	sort.Strings(changed)
	return changed
}

// valueAt is the value at a dotted path, nil when any step is missing.
func valueAt(values map[string]any, path string) any {
	var current any = values
	for _, step := range strings.Split(path, ".") {
		m, ok := current.(map[string]any)
		if !ok {
			return nil
		}
		current = m[step]
	}
	return current
}

// flatten writes the leaves of value under prefix ("a.b": leaf); a map with
// no entries is a leaf of its own, so emptying a map counts as a change.
func flatten(prefix string, value any, out map[string]any) {
	m, ok := value.(map[string]any)
	if !ok || len(m) == 0 {
		if value != nil {
			out[prefix] = value
		}
		return
	}
	for key, inner := range m {
		flatten(fmt.Sprintf("%s.%s", prefix, key), inner, out)
	}
}
