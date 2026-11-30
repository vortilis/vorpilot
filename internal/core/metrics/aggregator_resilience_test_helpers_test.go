// aggregator_resilience_test_helpers_test.go contains error-classification helpers
// retained solely for MetricsAggregator unit tests.
package metrics

func (a *MetricsAggregator) classifyError(err error) ErrorCode {
	if err == nil {
		return ErrorCodeUnspecified
	}

	errStr := err.Error()
	if contains(errStr, "503") ||
		contains(errStr, "internal server error") ||
		contains(errStr, "service unavailable") {
		return ErrorCodeMetricsAPIError
	}
	if contains(errStr, "connection refused") ||
		contains(errStr, "timeout") ||
		contains(errStr, "no such host") ||
		contains(errStr, "unable to handle") ||
		contains(errStr, "metrics-server") {
		return ErrorCodeMetricsServerUnavailable
	}
	if contains(errStr, "401") ||
		contains(errStr, "unauthorized") ||
		contains(errStr, "authentication") {
		return ErrorCodeAuthenticationFailed
	}
	if contains(errStr, "403") ||
		contains(errStr, "forbidden") ||
		contains(errStr, "permission denied") {
		return ErrorCodePermissionDenied
	}
	if contains(errStr, "network") ||
		contains(errStr, "cluster") ||
		contains(errStr, "unreachable") {
		return ErrorCodeClusterUnavailable
	}
	return ErrorCodeUnspecified
}

func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || containsInsensitive(s, substr))
}

func containsInsensitive(s, substr string) bool {
	s = toLower(s)
	substr = toLower(substr)
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func toLower(s string) string {
	b := make([]byte, len(s))
	for i := range len(s) {
		c := s[i]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}
