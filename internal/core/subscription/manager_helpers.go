// Package subscription - SubscriptionManager helper functions
//
// Contains:
// - sanitizeMapForProtobuf() - cleans a map for protobuf
// - sanitizeValueForProtobuf() - cleans a value for protobuf
//
// Refactoring 2025-10-11: extracted from manager.go
package subscription

import (
	"fmt"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ============================================================================
// PROTOBUF SANITIZATION
// ============================================================================

// sanitizeMapForProtobuf cleans a map for protobuf compatibility.
func (sm *SubscriptionManager) sanitizeMapForProtobuf(input map[string]any) (map[string]any, error) {
	result := make(map[string]any)

	for key, value := range input {
		cleanValue, err := sm.sanitizeValueForProtobuf(value)
		if err != nil {
			continue // Skip problem values instead of aborting
		}
		result[key] = cleanValue
	}

	return result, nil
}

// sanitizeValueForProtobuf cleans a value for protobuf compatibility.
func (sm *SubscriptionManager) sanitizeValueForProtobuf(value any) (any, error) {
	if value == nil {
		return nil, nil
	}

	switch v := value.(type) {
	case string, bool, float64, int, int32, int64:
		return v, nil
	case map[string]any:
		return sm.sanitizeMapForProtobuf(v)
	case []any:
		result := make([]any, len(v))
		for i, item := range v {
			cleanItem, err := sm.sanitizeValueForProtobuf(item)
			if err != nil {
				result[i] = fmt.Sprintf("unsupported_type_%T", item)
			} else {
				result[i] = cleanItem
			}
		}
		return result, nil
	case *unstructured.Unstructured:
		// Recursively handle nested unstructured objects
		if v.Object != nil {
			return sm.sanitizeMapForProtobuf(v.Object)
		}
		return nil, nil
	default:
		// Convert unsupported types to strings
		return fmt.Sprintf("%v", v), nil
	}
}
