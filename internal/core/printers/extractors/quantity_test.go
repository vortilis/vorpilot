package extractors

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestSumCPU(t *testing.T) {
	tests := []struct {
		name     string
		parts    []string
		expected string
	}{
		// Basic cases
		{"two millicores", []string{"100m", "200m"}, "300m"},
		{"cores and millicores", []string{"1", "500m"}, "1500m"},
		{"single core", []string{"1"}, "1000m"},
		{"decimal cores", []string{"2.5"}, "2500m"},

		// Sub-millicore (sum first, then round)
		{"nanocores sum then round", []string{"100n", "200n"}, "1m"}, // 300n < 1m, rounds up
		{"microcores exact", []string{"500u", "500u"}, "1m"},         // 1000u = 1m exactly

		// Edge cases
		{"empty list", []string{}, "<none>"},
		{"invalid only", []string{"invalid"}, "<none>"},
		{"mixed valid invalid", []string{"100m", "invalid", "200m"}, "300m"},
		{"zero", []string{"0"}, "0m"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := SumCPU(tt.parts)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSumMemory(t *testing.T) {
	tests := []struct {
		name     string
		parts    []string
		expected string
	}{
		// Basic cases
		{"two Mi", []string{"128Mi", "256Mi"}, "384Mi"},
		{"Gi to Mi", []string{"1Gi"}, "1024Mi"},
		{"mixed Gi and Mi", []string{"512Mi", "1Gi"}, "1536Mi"},

		// Bytes conversion
		{"bytes to Mi", []string{"134217728"}, "128Mi"},          // 128 * 1024 * 1024
		{"Ki to Mi round up", []string{"128Ki", "128Ki"}, "1Mi"}, // 256Ki = 262144 bytes → 1Mi

		// Edge cases
		{"empty list", []string{}, "<none>"},
		{"invalid only", []string{"invalid"}, "<none>"},
		{"mixed valid invalid", []string{"128Mi", "invalid", "256Mi"}, "384Mi"},
		{"zero", []string{"0"}, "0Mi"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := SumMemory(tt.parts)
			assert.Equal(t, tt.expected, result)
		})
	}
}

func TestSumQuantity(t *testing.T) {
	tests := []struct {
		name     string
		parts    []string
		expected string
	}{
		// GPU-like resources
		{"two GPUs", []string{"1", "1"}, "2"},
		{"single GPU", []string{"2"}, "2"},
		{"multiple GPUs", []string{"1", "2", "1"}, "4"},

		// Edge cases
		{"empty list", []string{}, "<none>"},
		{"invalid only", []string{"invalid"}, "<none>"},
		{"zero", []string{"0"}, "0"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := SumQuantity(tt.parts)
			assert.Equal(t, tt.expected, result)
		})
	}
}
