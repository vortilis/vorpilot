// Package objnum reads integer fields of unstructured Kubernetes objects
// (map[string]any) in both shapes they arrive in: informers and the dynamic
// client carry integers as int64 (the unstructured JSON decoder,
// runtime.DefaultUnstructuredConverter), JSON decoded into a plain map carries
// float64. Asserting one of them is a bug — every Service port
// shown as 0/TCP. Every reader of a numeric field goes through here.
package objnum

import "fmt"

// Int64 returns v as an integer: int64, int32, int, or a float64 (truncated).
// ok=false when v is absent or not a number, so a caller can tell "no
// nodePort" from 0.
func Int64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int32:
		return int64(n), true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}

// Text formats a numeric field: an integer as is, a fractional number (only
// JSON-decoded maps carry one) with %g. ok=false when v is no number.
func Text(v any) (string, bool) {
	if f, ok := v.(float64); ok && f != float64(int64(f)) {
		return fmt.Sprintf("%g", f), true
	}
	n, ok := Int64(v)
	if !ok {
		return "", false
	}
	return fmt.Sprintf("%d", n), true
}
