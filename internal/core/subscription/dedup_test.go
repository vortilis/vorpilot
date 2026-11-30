package subscription

import (
	"testing"
)

func TestRvGreater(t *testing.T) {
	tests := []struct {
		name     string
		rv1      string
		rv2      string
		expected bool
	}{
		// Normal cases
		{"greater", "100", "50", true},
		{"less", "50", "100", false},
		{"equal", "100", "100", false},
		{"zero_zero", "0", "0", false},
		{"zero_greater", "100", "0", true},
		{"zero_less", "0", "100", false},

		// Large numbers (typical K8s resourceVersions)
		{"large_greater", "12345678901234", "12345678901233", true},
		{"large_less", "12345678901233", "12345678901234", false},
		{"large_equal", "12345678901234", "12345678901234", false},

		// Parse error cases (safe fallback = false)
		{"empty_rv1", "", "100", false},
		{"empty_rv2", "100", "", false},
		{"empty_both", "", "", false},
		{"invalid_rv1", "abc", "100", false},
		{"invalid_rv2", "100", "abc", false},
		{"invalid_both", "abc", "xyz", false},
		{"negative_rv1", "-100", "50", false}, // negative is valid int but unusual for K8s
		{"whitespace_rv1", " 100", "50", false},
		{"whitespace_rv2", "100", " 50", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := rvGreater(tt.rv1, tt.rv2)
			if result != tt.expected {
				t.Errorf("rvGreater(%q, %q) = %v, expected %v",
					tt.rv1, tt.rv2, result, tt.expected)
			}
		})
	}
}

func TestShouldSend(t *testing.T) {
	tests := []struct {
		name       string
		newRV      string
		lastSentRV string
		expected   bool
	}{
		// Empty lastSentRV (never sent) - always send
		{"never_sent_empty", "100", "", true},
		{"never_sent_zero", "0", "", true},

		// Normal version comparison
		{"newer_version", "100", "50", true},
		{"older_version", "50", "100", false},
		{"same_version", "100", "100", false},

		// Edge cases with zero
		{"new_is_zero_last_is_zero", "0", "0", false},
		{"new_is_positive_last_is_zero", "100", "0", true},
		{"new_is_zero_last_is_positive", "0", "100", false},

		// Large numbers
		{"large_newer", "9999999999999", "9999999999998", true},
		{"large_older", "9999999999998", "9999999999999", false},

		// Parse error in newRV (fallback = false, don't send)
		{"invalid_new_rv", "abc", "100", false},
		{"empty_new_rv", "", "100", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := shouldSend(tt.newRV, tt.lastSentRV)
			if result != tt.expected {
				t.Errorf("shouldSend(%q, %q) = %v, expected %v",
					tt.newRV, tt.lastSentRV, result, tt.expected)
			}
		})
	}
}

// TestRvGreaterBenchmark verifies that rvGreater is efficient
func BenchmarkRvGreater(b *testing.B) {
	// Typical K8s resourceVersion values
	rv1 := "12345678901234"
	rv2 := "12345678901233"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = rvGreater(rv1, rv2)
	}
}

func BenchmarkShouldSend(b *testing.B) {
	newRV := "12345678901234"
	lastSentRV := "12345678901233"

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = shouldSend(newRV, lastSentRV)
	}
}
