// kinds_test.go keeps the Kind index of the static mapping pointing
// into FallbackGroupResourceToGVR: every entry resolves, and to the resource of
// its own group.
package resources

import (
	"strings"
	"testing"
)

func TestFallbackKindsPointIntoTheGroupTable(t *testing.T) {
	for kindKey, groupKey := range fallbackKinds {
		gvr, ok := FallbackGroupResourceToGVR[groupKey]
		if !ok {
			t.Errorf("%s → %q: not a key of FallbackGroupResourceToGVR", kindKey, groupKey)
			continue
		}
		group := kindKey[:strings.Index(kindKey, "/")]
		if gvr.Group != group {
			t.Errorf("%s → %s: group %q, want %q", kindKey, gvr, gvr.Group, group)
		}
		kind := kindKey[strings.Index(kindKey, "/")+1:]
		if resource, ok := FallbackResourceForKind(group, kind); !ok || resource != gvr.Resource {
			t.Errorf("FallbackResourceForKind(%q, %q) = %q, %v", group, kind, resource, ok)
		}
	}
}
