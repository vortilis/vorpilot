// support_test.go: the embedded data loads and covers the products the rules
// name; the current minor's support turns into the right finding per product
// and phase; a target the platform does not offer yet is marked.
package upgrade

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestEmbeddedSupportLoads(t *testing.T) {
	support, err := LoadSupport()
	require.NoError(t, err)
	require.False(t, support.Date.IsZero())
	for _, id := range []string{productKubernetes, productEKS, productGKE, productAKS} {
		product := support.Product(id)
		require.NotNil(t, product, id)
		require.NotEmpty(t, product.Phases, id)
		require.False(t, product.Newest.IsZero(), id)
	}
}

func TestParseSupportRejectsBadData(t *testing.T) {
	_, err := parseSupport([]byte(`{"date": "yesterday", "products": {}}`))
	require.Error(t, err)
	_, err = parseSupport([]byte(`{"date": "2026-12-01", "products": {}}`))
	require.Error(t, err, "no kubernetes product")
}

func TestCurrentSupportFinding(t *testing.T) {
	support := testSupport(t)
	eks := support.Product(productEKS)
	k8s := support.Product(productKubernetes)
	release := func(p *SupportProduct, m string) SupportRelease {
		r, ok := p.Release(minor(m))
		require.True(t, ok)
		return r
	}

	// EKS 1.32: standard ended 2026-03-23, extended until 2027-03-23.
	finding, ok := currentSupportFinding(eks, release(eks, "1.32"), testNow)
	require.True(t, ok)
	require.Equal(t, SeverityWarning, finding.Severity)
	require.Contains(t, finding.Detail, "billed at a higher rate")

	// EKS 1.30: both phases ended.
	finding, ok = currentSupportFinding(eks, release(eks, "1.30"), testNow)
	require.True(t, ok)
	require.Equal(t, SeverityWarning, finding.Severity)
	require.Contains(t, finding.Title, "out of support")

	// Upstream 1.36: in active support until 2027-04-28, nothing to say.
	_, ok = currentSupportFinding(k8s, release(k8s, "1.36"), testNow)
	require.False(t, ok, "1.36 is in active support, far from its end")

	// Upstream 1.35: active support ends 2026-12-28, within 90 days.
	finding, ok = currentSupportFinding(k8s, release(k8s, "1.35"), testNow)
	require.True(t, ok)
	require.Equal(t, SeverityInfo, finding.Severity)

	// Upstream in maintenance is Info, not a warning.
	finding, ok = currentSupportFinding(k8s, release(k8s, "1.35"), time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC))
	require.True(t, ok)
	require.Equal(t, SeverityInfo, finding.Severity)
	require.Contains(t, finding.Detail, "maintenance support lasts until")

	// AKS 1.31: the second phase's end is unknown — no judgement.
	aks := support.Product(productAKS)
	_, ok = currentSupportFinding(aks, release(aks, "1.31"), time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	require.False(t, ok)
}

func TestNewestTarget(t *testing.T) {
	support := testSupport(t)
	require.Equal(t, minor("1.37"), NewestTarget(support, RulesFor(PlatformEKS)), "upstream's newest even when EKS lags")
	require.Equal(t, minor("1.37"), NewestTarget(support, RulesFor(PlatformK3s)))
}
