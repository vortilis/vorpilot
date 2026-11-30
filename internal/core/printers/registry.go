// registry.go provides thread-safe registration and lookup of cell extractors.
//
// The Registry stores CellExtractor implementations indexed by GVR (Group/Version/Resource).
// It provides:
// - Thread-safe registration and lookup
// - Fallback extractor for unknown resources
// - GVR key format: "group/version/resource" (e.g., "apps/v1/deployments", "/v1/pods")
package printers

import (
	"sync"
)

// Registry provides thread-safe storage and lookup of CellExtractor instances.
// Each extractor is registered with a GVR key.
type Registry struct {
	mu         sync.RWMutex
	extractors map[string]CellExtractor
	fallback   CellExtractor
}

// NewRegistry creates a new Registry with the given fallback extractor.
// The fallback is used for unknown resource types.
func NewRegistry(fallback CellExtractor) *Registry {
	return &Registry{
		extractors: make(map[string]CellExtractor),
		fallback:   fallback,
	}
}

// Register adds a CellExtractor for the given GVR.
// GVR format: "group/version/resource" (e.g., "apps/v1/deployments")
// For core resources: "/v1/pods", "/v1/services"
//
// Thread-safe: can be called concurrently.
func (r *Registry) Register(gvr string, extractor CellExtractor) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.extractors[gvr] = extractor
}

// Get returns the CellExtractor for the given GVR.
// Returns (extractor, true) if found, (nil, false) otherwise.
//
// Thread-safe: can be called concurrently.
func (r *Registry) Get(gvr string) (CellExtractor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	extractor, ok := r.extractors[gvr]
	return extractor, ok
}

// GetOrFallback returns the CellExtractor for the given GVR,
// or the fallback extractor if not found.
//
// The namespaced parameter is passed to the fallback extractor
// to determine whether to include NAMESPACE column.
//
// Thread-safe: can be called concurrently.
func (r *Registry) GetOrFallback(gvr string, namespaced bool) CellExtractor {
	r.mu.RLock()
	defer r.mu.RUnlock()

	if extractor, ok := r.extractors[gvr]; ok {
		return extractor
	}

	// Return fallback - for namespaced resources it will include NAMESPACE column
	// The fallback extractor handles this internally based on object metadata
	return r.fallback
}

// List returns all registered GVRs.
// Useful for debugging and introspection.
//
// Thread-safe: can be called concurrently.
func (r *Registry) List() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	gvrs := make([]string, 0, len(r.extractors))
	for gvr := range r.extractors {
		gvrs = append(gvrs, gvr)
	}
	return gvrs
}

// Count returns the number of registered extractors.
//
// Thread-safe: can be called concurrently.
func (r *Registry) Count() int {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return len(r.extractors)
}

// GVRKey builds a GVR key from group, version, and resource.
// Format: "group/version/resource"
// For core resources (group=""), returns "/version/resource"
func GVRKey(group, version, resource string) string {
	return group + "/" + version + "/" + resource
}
