// Package subscription - Deduplication helpers for subscription events
//
// This file contains deduplication logic for comparing Kubernetes
// resourceVersions as integers. ResourceVersions are monotonically
// increasing integers stored as strings. Comparing as integers (rv > lastRV)
// ensures only newer versions pass through, skipping stale or duplicate events.
package subscription

import (
	"strconv"
)

// rvGreater returns true if rv1 > rv2 when compared as integers.
// Kubernetes resourceVersions are monotonically increasing integers stored as strings.
// Returns false if either value cannot be parsed (fallback to safe behavior).
//
// Examples:
//
//	rvGreater("100", "50")  -> true  (100 > 50)
//	rvGreater("50", "100")  -> false (50 < 100)
//	rvGreater("100", "100") -> false (equal)
//	rvGreater("abc", "100") -> false (parse error, safe fallback)
func rvGreater(rv1, rv2 string) bool {
	v1, err1 := strconv.ParseInt(rv1, 10, 64)
	v2, err2 := strconv.ParseInt(rv2, 10, 64)

	if err1 != nil || err2 != nil {
		// Cannot compare, assume not greater (safe fallback)
		return false
	}

	return v1 > v2
}

// shouldSend checks if event with newRV should be sent,
// given that lastSentRV was the last sent version for this object.
// Returns true if newRV > lastSentRV (newer version).
//
// Examples:
//
//	shouldSend("100", "")    -> true  (never sent, always send)
//	shouldSend("100", "50")  -> true  (newer version)
//	shouldSend("50", "100")  -> false (older version, skip)
//	shouldSend("100", "100") -> false (same version, skip)
func shouldSend(newRV, lastSentRV string) bool {
	if lastSentRV == "" {
		return true // Never sent, always send
	}
	return rvGreater(newRV, lastSentRV)
}

// ShouldSendExported is an exported wrapper for shouldSend.
// Used only for integration testing purposes.
func ShouldSendExported(newRV, lastSentRV string) bool {
	return shouldSend(newRV, lastSentRV)
}
