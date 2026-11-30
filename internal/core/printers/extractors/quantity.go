// quantity.go provides helper functions for Kubernetes resource quantity parsing and summation.
//
// This package uses k8s.io/apimachinery/pkg/api/resource.Quantity for parsing
// Kubernetes resource quantities (CPU, memory, custom resources) and provides
// functions to sum them with normalized output format.
//
// Output formats:
//   - CPU: always in millicores (e.g., "300m", "1500m")
//   - Memory: always in Mi (e.g., "128Mi", "1024Mi")
//   - Custom resources: integer (e.g., "2" for GPUs)
//
// Usage:
//
//	cpu := SumCPU([]string{"100m", "200m"})     // → "300m"
//	mem := SumMemory([]string{"128Mi", "1Gi"}) // → "1152Mi"
//	gpu := SumQuantity([]string{"1", "1"})     // → "2"
package extractors

import (
	"fmt"

	"k8s.io/apimachinery/pkg/api/resource"
)

// SumCPU sums CPU quantity strings and returns result in millicores.
//
// Supported input formats:
//   - Millicores: "100m", "500m"
//   - Cores: "1", "2.5"
//   - Nanocores: "100n"
//   - Microcores: "500u"
//
// Returns "<none>" if no valid quantities provided.
//
// Note: Values are summed with full precision first, then converted to millicores.
// MilliValue() rounds up sub-millicore totals.
// Example: 500u + 500u = 1000u = 1m (not 2m)
func SumCPU(parts []string) string {
	var total resource.Quantity
	validCount := 0

	for _, p := range parts {
		q, err := resource.ParseQuantity(p)
		if err != nil {
			continue
		}
		total.Add(q)
		validCount++
	}

	if validCount == 0 {
		return NoneValue
	}

	return fmt.Sprintf("%dm", total.MilliValue())
}

// SumMemory sums memory quantity strings and returns result in Mi.
//
// Supported input formats:
//   - Bytes: "134217728" (plain number)
//   - Binary units: "128Ki", "256Mi", "1Gi", "1Ti"
//   - Decimal units: "128M", "1G" (base-10)
//
// Returns "<none>" if no valid quantities provided.
//
// Note: Values are summed with full precision first, then converted to Mi.
// Result is rounded UP to nearest Mi.
// Example: 512Ki + 512Ki = 1024Ki = 1Mi
func SumMemory(parts []string) string {
	var total resource.Quantity
	validCount := 0

	for _, p := range parts {
		q, err := resource.ParseQuantity(p)
		if err != nil {
			continue
		}
		total.Add(q)
		validCount++
	}

	if validCount == 0 {
		return NoneValue
	}

	// Convert to Mi (1 Mi = 1024 * 1024 = 1048576 bytes)
	// Round up: (bytes + 1048575) / 1048576
	const miBytes = 1024 * 1024
	totalBytes := total.Value()
	mi := (totalBytes + miBytes - 1) / miBytes

	return fmt.Sprintf("%dMi", mi)
}

// SumQuantity sums arbitrary quantity strings for custom resources.
//
// Used for countable resources like GPUs, FPGAs, etc.
// Returns integer sum as string.
//
// Returns "<none>" if no valid quantities provided.
func SumQuantity(parts []string) string {
	var total resource.Quantity
	validCount := 0

	for _, p := range parts {
		q, err := resource.ParseQuantity(p)
		if err != nil {
			continue
		}
		total.Add(q)
		validCount++
	}

	if validCount == 0 {
		return NoneValue
	}

	return fmt.Sprintf("%d", total.Value())
}
