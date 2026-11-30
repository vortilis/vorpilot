// printers_test.go contains tests for the default printer registry setup.
package app

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"vortilis.com/vorpilot/internal/core/printers"
)

func TestNewDefaultPrinterRegistry(t *testing.T) {
	registry := NewDefaultPrinterRegistry()
	require.NotNil(t, registry)

	// 104 GVR keys: one per resource, plus the other served versions of the
	// resources whose API version changed within 1.27–1.37.
	count := registry.Count()
	assert.Equal(t, 104, count, "Expected 104 GVR keys registered")
}

// A cluster of 1.27–1.37 serves these resources under any of these versions,
// and the subscription looks the printer up by the version it serves
// Every version gets the resource's one extractor.
func TestNewDefaultPrinterRegistry_EveryServedVersion(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	for _, tt := range []struct {
		group, resource string
		versions        []string
	}{
		{"networking.k8s.io", "servicecidrs", []string{"v1alpha1", "v1beta1", "v1"}},
		{"networking.k8s.io", "ipaddresses", []string{"v1alpha1", "v1beta1", "v1"}},
		{"storage.k8s.io", "volumeattributesclasses", []string{"v1alpha1", "v1beta1", "v1"}},
		{"admissionregistration.k8s.io", "validatingadmissionpolicies", []string{"v1alpha1", "v1beta1", "v1"}},
		{"admissionregistration.k8s.io", "validatingadmissionpolicybindings", []string{"v1alpha1", "v1beta1", "v1"}},
		{"admissionregistration.k8s.io", "mutatingadmissionpolicies", []string{"v1alpha1", "v1beta1", "v1"}},
		{"admissionregistration.k8s.io", "mutatingadmissionpolicybindings", []string{"v1alpha1", "v1beta1", "v1"}},
		{"certificates.k8s.io", "clustertrustbundles", []string{"v1alpha1", "v1beta1", "v1"}},
		{"certificates.k8s.io", "podcertificaterequests", []string{"v1alpha1", "v1beta1", "v1"}},
		{"coordination.k8s.io", "leasecandidates", []string{"v1alpha1", "v1alpha2", "v1beta1"}},
		{"flowcontrol.apiserver.k8s.io", "flowschemas", []string{"v1beta2", "v1beta3", "v1"}},
		{"flowcontrol.apiserver.k8s.io", "prioritylevelconfigurations", []string{"v1beta2", "v1beta3", "v1"}},
		{"resource.k8s.io", "deviceclasses", []string{"v1alpha3", "v1beta1", "v1beta2", "v1"}},
		{"resource.k8s.io", "resourceclaims", []string{"v1alpha2", "v1alpha3", "v1beta1", "v1beta2", "v1"}},
		{"resource.k8s.io", "resourceclaimtemplates", []string{"v1alpha2", "v1alpha3", "v1beta1", "v1beta2", "v1"}},
		{"resource.k8s.io", "resourceslices", []string{"v1alpha3", "v1beta1", "v1beta2", "v1"}},
		{"resource.k8s.io", "devicetaintrules", []string{"v1alpha3", "v1beta2", "v1"}},
		{"storagemigration.k8s.io", "storageversionmigrations", []string{"v1alpha1", "v1beta1", "v1"}},
	} {
		first, ok := registry.Get(printers.GVRKey(tt.group, tt.versions[0], tt.resource))
		require.True(t, ok, "%s/%s/%s", tt.group, tt.versions[0], tt.resource)
		for _, version := range tt.versions[1:] {
			extractor, ok := registry.Get(printers.GVRKey(tt.group, version, tt.resource))
			require.True(t, ok, "%s/%s/%s", tt.group, version, tt.resource)
			assert.Same(t, first, extractor, "%s/%s/%s shares the resource's extractor", tt.group, version, tt.resource)
		}
	}

	// The 1.30 v1alpha2 ResourceSlice keeps its fields elsewhere: NAME/AGE.
	_, ok := registry.Get("resource.k8s.io/v1alpha2/resourceslices")
	assert.False(t, ok)
}

func TestNewDefaultPrinterRegistry_CoreResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	coreResources := []string{
		"/v1/pods",
		"/v1/services",
		"/v1/nodes",
		"/v1/namespaces",
		"/v1/configmaps",
		"/v1/secrets",
		"/v1/persistentvolumes",
		"/v1/persistentvolumeclaims",
		"/v1/events",
		"/v1/endpoints",
		"/v1/serviceaccounts",
		"/v1/replicationcontrollers",
		"/v1/resourcequotas",
		"/v1/podtemplates",
		"/v1/componentstatuses",
	}

	for _, gvr := range coreResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_AppsResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	appsResources := []string{
		"apps/v1/deployments",
		"apps/v1/replicasets",
		"apps/v1/statefulsets",
		"apps/v1/daemonsets",
		"apps/v1/controllerrevisions",
	}

	for _, gvr := range appsResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_BatchResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	batchResources := []string{
		"batch/v1/jobs",
		"batch/v1/cronjobs",
	}

	for _, gvr := range batchResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_NetworkingResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	networkingResources := []string{
		"networking.k8s.io/v1/ingresses",
		"networking.k8s.io/v1/ingressclasses",
		"networking.k8s.io/v1/networkpolicies",
		"networking.k8s.io/v1beta1/servicecidrs",
		"networking.k8s.io/v1beta1/ipaddresses",
	}

	for _, gvr := range networkingResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_StorageResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	storageResources := []string{
		"storage.k8s.io/v1/storageclasses",
		"storage.k8s.io/v1/csinodes",
		"storage.k8s.io/v1/csidrivers",
		"storage.k8s.io/v1/volumeattachments",
		"storage.k8s.io/v1/csistoragecapacities",
		"storage.k8s.io/v1beta1/volumeattributesclasses",
	}

	for _, gvr := range storageResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_RBACResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	rbacResources := []string{
		"rbac.authorization.k8s.io/v1/rolebindings",
		"rbac.authorization.k8s.io/v1/clusterrolebindings",
	}

	for _, gvr := range rbacResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_AutoscalingResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	autoscalingResources := []string{
		"autoscaling/v1/horizontalpodautoscalers",
		"autoscaling/v2/horizontalpodautoscalers",
	}

	for _, gvr := range autoscalingResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_PolicyResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	extractor, ok := registry.Get("policy/v1/poddisruptionbudgets")
	assert.True(t, ok, "Expected extractor for policy/v1/poddisruptionbudgets")
	assert.NotNil(t, extractor)
}

func TestNewDefaultPrinterRegistry_AdmissionResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	admissionResources := []string{
		"admissionregistration.k8s.io/v1/mutatingwebhookconfigurations",
		"admissionregistration.k8s.io/v1/validatingwebhookconfigurations",
		"admissionregistration.k8s.io/v1/validatingadmissionpolicies",
		"admissionregistration.k8s.io/v1/validatingadmissionpolicybindings",
		"admissionregistration.k8s.io/v1alpha1/mutatingadmissionpolicies",
		"admissionregistration.k8s.io/v1alpha1/mutatingadmissionpolicybindings",
	}

	for _, gvr := range admissionResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_CertificatesResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	certsResources := []string{
		"certificates.k8s.io/v1/certificatesigningrequests",
		"certificates.k8s.io/v1alpha1/clustertrustbundles",
	}

	for _, gvr := range certsResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_CoordinationResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	coordResources := []string{
		"coordination.k8s.io/v1/leases",
		"coordination.k8s.io/v1alpha2/leasecandidates",
	}

	for _, gvr := range coordResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_SchedulingResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	extractor, ok := registry.Get("scheduling.k8s.io/v1/priorityclasses")
	assert.True(t, ok)
	assert.NotNil(t, extractor)
}

func TestNewDefaultPrinterRegistry_NodeResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	extractor, ok := registry.Get("node.k8s.io/v1/runtimeclasses")
	assert.True(t, ok)
	assert.NotNil(t, extractor)
}

func TestNewDefaultPrinterRegistry_FlowcontrolResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	flowcontrolResources := []string{
		"flowcontrol.apiserver.k8s.io/v1/flowschemas",
		"flowcontrol.apiserver.k8s.io/v1/prioritylevelconfigurations",
	}

	for _, gvr := range flowcontrolResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_DiscoveryResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	extractor, ok := registry.Get("discovery.k8s.io/v1/endpointslices")
	assert.True(t, ok)
	assert.NotNil(t, extractor)
}

func TestNewDefaultPrinterRegistry_DRAResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	draResources := []string{
		"resource.k8s.io/v1alpha3/deviceclasses",
		"resource.k8s.io/v1alpha3/resourceclaims",
		"resource.k8s.io/v1alpha3/resourceclaimtemplates",
		"resource.k8s.io/v1alpha3/resourceslices",
		"resource.k8s.io/v1alpha3/devicetaintrules",
	}

	for _, gvr := range draResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_StorageMigrationResources(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	storageVersionResources := []string{
		"internal.apiserver.k8s.io/v1alpha1/storageversions",
		"storagemigration.k8s.io/v1alpha1/storageversionmigrations",
	}

	for _, gvr := range storageVersionResources {
		extractor, ok := registry.Get(gvr)
		assert.True(t, ok, "Expected extractor for %s", gvr)
		assert.NotNil(t, extractor, "Expected non-nil extractor for %s", gvr)
	}
}

func TestNewDefaultPrinterRegistry_FallbackForUnknown(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	// Unknown resource should use fallback
	extractor := registry.GetOrFallback("unknown.group/v1/unknownresources", true)
	require.NotNil(t, extractor)

	// Fallback should return NAME, AGE columns (NAMESPACE disabled)
	columns := extractor.Columns()
	assert.GreaterOrEqual(t, len(columns), 2, "Fallback should have at least NAME and AGE columns")

	// Check columns contain NAME and AGE
	var hasName, hasAge bool
	for _, col := range columns {
		if col.Name == "NAME" {
			hasName = true
		}
		if col.Name == "AGE" {
			hasAge = true
		}
	}
	assert.True(t, hasName, "Fallback should have NAME column")
	assert.True(t, hasAge, "Fallback should have AGE column")
}

func TestNewDefaultPrinterRegistry_ExtractorColumns(t *testing.T) {
	registry := NewDefaultPrinterRegistry()

	// Verify key extractors have expected columns
	tests := []struct {
		gvr             string
		expectedColumns []string
	}{
		{
			gvr:             "/v1/pods",
			expectedColumns: []string{"NAME", "READY", "STATUS", "RESTARTS", "AGE"},
		},
		{
			gvr:             "apps/v1/deployments",
			expectedColumns: []string{"NAME", "READY", "UP-TO-DATE", "AVAILABLE", "AGE"},
		},
		{
			gvr:             "batch/v1/jobs",
			expectedColumns: []string{"NAME", "STATUS", "COMPLETIONS", "DURATION", "AGE"},
		},
	}

	for _, tt := range tests {
		extractor, ok := registry.Get(tt.gvr)
		require.True(t, ok, "Expected extractor for %s", tt.gvr)

		columns := extractor.Columns()
		columnNames := make([]string, len(columns))
		for i, col := range columns {
			columnNames[i] = col.Name
		}

		for _, expected := range tt.expectedColumns {
			found := false
			for _, name := range columnNames {
				if name == expected {
					found = true
					break
				}
			}
			assert.True(t, found, "Expected column %s in %s, got %v", expected, tt.gvr, columnNames)
		}
	}
}

func TestNewDefaultPrinterRegistry_GVRKeyFormat(t *testing.T) {
	// Verify GVR key format is correct
	tests := []struct {
		group    string
		version  string
		resource string
		expected string
	}{
		{"", "v1", "pods", "/v1/pods"},
		{"apps", "v1", "deployments", "apps/v1/deployments"},
		{"networking.k8s.io", "v1", "ingresses", "networking.k8s.io/v1/ingresses"},
	}

	for _, tt := range tests {
		got := printers.GVRKey(tt.group, tt.version, tt.resource)
		assert.Equal(t, tt.expected, got)
	}
}
