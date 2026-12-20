// apis.go: the lifecycle of the built-in API versions — when each beta (and
// alpha) version of a kind was deprecated, when it is removed and what replaces
// it — read from the types themselves. k8s.io/api generates
// APILifecycleDeprecated/Removed/Replacement for every prerelease type, and the
// API server reads the same values to label apiserver_requested_deprecated_apis,
// so the table needs no hand upkeep: it is as current as the k8s.io/api the
// binary is built with (APIDataMinor).
//
// The table is not the whole history: k8s.io/api drops a type some releases
// after its removal (autoscaling/v2beta2 and PodSecurityPolicy are gone from
// 0.37), so a step to a minor below apiTableFloor is not judged from it.
package upgrade

import (
	"reflect"
	"sort"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/scheme"
)

// APIDataMinor is the newest minor the lifecycle table describes: the minor
// of the k8s.io/api module the binary is built with. A test pins it to go.mod,
// so a bump of the module that forgets it fails.
var APIDataMinor = Minor{Major: 1, Minor: 37}

// apiTableFloor is the oldest step target the table covers in full: every
// removal from 1.27 on is still in k8s.io/api (a test pins the known ones), the
// 1.26 removal of autoscaling/v2beta2 is not.
var apiTableFloor = Minor{Major: 1, Minor: 27}

// APIVersion is the lifecycle of one kind at one version.
type APIVersion struct {
	GVK        schema.GroupVersionKind
	Deprecated Minor // zero: not deprecated
	Removed    Minor
	// Replacement names the kind that replaces it; empty when the type names
	// none (the same kind at a newer version of the group usually does).
	Replacement schema.GroupVersionKind
}

type lifecycleRemoved interface{ APILifecycleRemoved() (int, int) }
type lifecycleDeprecated interface{ APILifecycleDeprecated() (int, int) }
type lifecycleReplacement interface {
	APILifecycleReplacement() schema.GroupVersionKind
}

// apiTable is the lifecycle of every prerelease kind that has a removal.
type apiTable struct {
	versions []APIVersion // by removal, then group/version/kind
	byGVK    map[schema.GroupVersionKind]APIVersion
}

var lifecycle = sync.OnceValue(buildAPITable)

// buildAPITable walks client-go's scheme. Kinds without a removal (GA types,
// and types like core v1 Endpoints that are deprecated with no removal planned)
// are not in the table: nothing breaks on a step for them.
func buildAPITable() *apiTable {
	table := &apiTable{byGVK: map[schema.GroupVersionKind]APIVersion{}}
	for gvk, typ := range scheme.Scheme.AllKnownTypes() {
		if gvk.Version == "__internal" || strings.HasSuffix(gvk.Kind, "List") {
			continue
		}
		object := reflect.New(typ).Interface()
		removed, ok := object.(lifecycleRemoved)
		if !ok {
			continue
		}
		entry := APIVersion{GVK: gvk}
		entry.Removed = minorOf(removed.APILifecycleRemoved())
		if entry.Removed.IsZero() {
			continue
		}
		if deprecated, ok := object.(lifecycleDeprecated); ok {
			entry.Deprecated = minorOf(deprecated.APILifecycleDeprecated())
		}
		if replacement, ok := object.(lifecycleReplacement); ok {
			entry.Replacement = replacement.APILifecycleReplacement()
		}
		table.versions = append(table.versions, entry)
		table.byGVK[gvk] = entry
	}
	sort.Slice(table.versions, func(i, j int) bool {
		a, b := table.versions[i], table.versions[j]
		if a.Removed != b.Removed {
			return a.Removed.Less(b.Removed)
		}
		return a.GVK.String() < b.GVK.String()
	})
	return table
}

func minorOf(major, minor int) Minor { return Minor{Major: major, Minor: minor} }

// lookup returns the lifecycle of gvk.
func (t *apiTable) lookup(gvk schema.GroupVersionKind) (APIVersion, bool) {
	entry, ok := t.byGVK[gvk]
	return entry, ok
}

// LookupAPIVersion is the lifecycle of gvk from the table: for a caller
// outside the check that needs what replaces a removed version (mapping a
// Helm release's records).
func LookupAPIVersion(gvk schema.GroupVersionKind) (APIVersion, bool) {
	return lifecycle().lookup(gvk)
}

// TargetGroupKind is where the objects of a versioned kind live in a cluster
// that no longer serves it: its replacement's group and kind, else the same
// group and kind (a newer version of the group serves it).
func (v APIVersion) TargetGroupKind() schema.GroupKind {
	if !v.Replacement.Empty() {
		return v.Replacement.GroupKind()
	}
	return v.GVK.GroupKind()
}
