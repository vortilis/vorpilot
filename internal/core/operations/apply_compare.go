// Package operations provides content comparison helpers for dry-run detection.
//
// When using Server-Side Apply with dryRun=true, Kubernetes API does not mutate
// the resource, so resourceVersion stays the same regardless of actual changes.
// These helpers compare existing and result objects by content (excluding volatile
// metadata fields) to correctly detect whether dry-run would produce changes.
package operations

import (
	"reflect"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// objectsContentEqual compares two unstructured objects by content,
// ignoring volatile metadata fields that always differ between
// GET response and dry-run PATCH response.
//
// Excluded fields:
//   - metadata.managedFields: SSA updates timestamp on every apply, even identical
//   - metadata.resourceVersion: unchanged in dry-run by design (no mutation)
//
// All other fields (spec, data, annotations, labels, generation, etc.)
// are compared and correctly signal real changes.
func objectsContentEqual(existing, result *unstructured.Unstructured) bool {
	a := existing.DeepCopy().Object
	b := result.DeepCopy().Object

	stripVolatileMetadata(a)
	stripVolatileMetadata(b)

	return reflect.DeepEqual(a, b)
}

// stripVolatileMetadata removes metadata fields that are not meaningful
// for content comparison between existing and dry-run result objects.
func stripVolatileMetadata(obj map[string]interface{}) {
	metadata, ok := obj["metadata"].(map[string]interface{})
	if !ok {
		return
	}
	delete(metadata, "managedFields")
	delete(metadata, "resourceVersion")
}
